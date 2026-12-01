/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package cmd defines the cobra command tree; each command var registers itself in init().
package cmd

import (
	"errors"
	"log/slog"
	"net/http"
	"os"

	"github.com/spf13/cobra"

	"github.com/huaweicloud/devspace-devbox/cli/internal/auth"
	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
	"github.com/huaweicloud/devspace-devbox/cli/internal/config"
	"github.com/huaweicloud/devspace-devbox/cli/internal/helpers"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
	"github.com/huaweicloud/devspace-devbox/cli/internal/output"
)

// Version is injected via -ldflags "-X .../cmd.Version=...".
var Version = "dev"

var RootCmd = &cobra.Command{
	Use:     "devbox",
	Short:   i18n.T(i18n.Msg.Common.RootShort),
	Long:    i18n.T(i18n.Msg.Common.RootLong),
	Version: Version,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if f := cmd.Flags().Lookup("format"); f != nil {
			if _, err := output.ParseFormat(f.Value.String()); err != nil {
				return err
			}
		}
		if verbose, err := cmd.Flags().GetBool("verbose"); err == nil && verbose {
			slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))
		}
		return nil
	},
}

func init() {
	// -v enables debug logs (including API traffic) and keeps cobra's --version off -v.
	RootCmd.PersistentFlags().BoolP("verbose", "v", false, i18n.T(i18n.Msg.Common.FlagVerbose))

	// --version prints the bare version string, without the default "devbox.exe version " prefix.
	RootCmd.SetVersionTemplate("{{.Version}}\n")

	RootCmd.AddCommand(authCmd, sandboxCmd, templateCmd)
}

// runError silences cobra's usage/error output; exit-code carriers are left to main.
func runError(fn func(cmd *cobra.Command, args []string) error) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		err := fn(cmd, args)
		if err != nil {
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			if _, ok := errors.AsType[*helpers.ExitCodeError](err); !ok {
				cmd.PrintErrln(err)
			}
		}
		return err
	}
}

// newClient builds the API client; the key is the flag, HW_DEVBOX_API_KEY or stored credentials.
func newClient() (*client.Client, error) {
	apiKey := ""
	if cred := auth.ReadValidAPIKey(); cred != nil {
		apiKey = cred.APIKey
	}
	// Set here, not in init, to avoid an init-time cross-package dependency.
	client.UserAgent = "devbox-cli/" + Version
	return client.New(config.DefaultServer, apiKey, &http.Client{Timeout: client.DefaultHTTPTimeout})
}

// out returns the parsed --format value, falling back to text when unregistered or invalid.
func out(cmd *cobra.Command) output.Format {
	f, err := cmd.Flags().GetString("format")
	if err != nil {
		return output.FormatText
	}
	format, err := output.ParseFormat(f)
	if err != nil {
		return output.FormatText
	}
	return format
}
