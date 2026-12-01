/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/huaweicloud/devspace-devbox/cli/internal/auth"
	"github.com/huaweicloud/devspace-devbox/cli/internal/config"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

const authStatusVerifyTimeout = 15 * time.Second

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: i18n.T(i18n.Msg.Auth.AuthShort),
}

// loginCmd resolves credentials in order: --api-key, stored credentials, then browser login.
var loginCmd = &cobra.Command{
	Use:   "login",
	Short: i18n.T(i18n.Msg.Auth.LoginShort),
	Long:  i18n.T(i18n.Msg.Auth.LoginLong),
	Args:  cobra.NoArgs,
	RunE: runError(func(cmd *cobra.Command, args []string) error {
		apiKey, _ := cmd.Flags().GetString("api-key")

		if apiKey != "" {
			if err := auth.VerifyAPIKey(cmd.Context(), config.DefaultServer, apiKey); err != nil {
				return auth.LoginVerifyError(i18n.T(i18n.Msg.Auth.LoginFailed), err)
			}
			if err := auth.StoreCredential(&auth.Credential{APIKey: apiKey}, nil); err != nil {
				return err
			}
			fmt.Println(i18n.T(i18n.Msg.Auth.LoginSuccess))
			return nil
		}

		if cred := auth.ReadValidAPIKey(); cred != nil && cred.APIKey != "" {
			if err := auth.VerifyAPIKey(cmd.Context(), config.DefaultServer, cred.APIKey); err != nil {
				return auth.LoginVerifyError(i18n.T(i18n.Msg.Auth.LoginVerifyFailed), err)
			}
			fmt.Println(i18n.T(i18n.Msg.Auth.LoginReused))
			return nil
		}

		// Browser login; the login page and check address come from build-time config.
		return auth.BrowserLogin(cmd.Context())
	}),
}

var logoutCmd = &cobra.Command{
	Use:   "logout",
	Short: i18n.T(i18n.Msg.Auth.LogoutShort),
	Args:  cobra.NoArgs,
	RunE: runError(func(cmd *cobra.Command, args []string) error {
		if err := auth.DeleteCredential(); err != nil {
			return err
		}
		fmt.Println(i18n.T(i18n.Msg.Auth.LogoutSuccess))
		return nil
	}),
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: i18n.T(i18n.Msg.Auth.StatusShort),
	Args:  cobra.NoArgs,
	RunE: runError(func(cmd *cobra.Command, args []string) error {
		// Answers go to stdout; failure hints go to stderr, keeping stdout clean for scripts.
		cred, err := auth.LoadCredential()
		if err != nil {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), i18n.T(i18n.Msg.Auth.NotLoggedIn))
			return nil
		}

		ctx, cancel := context.WithTimeout(cmd.Context(), authStatusVerifyTimeout)
		defer cancel()
		if err := auth.VerifyAPIKey(ctx, config.DefaultServer, cred.APIKey); err != nil {
			if auth.IsUnauthorized(err) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), i18n.T(i18n.Msg.Auth.CredInvalidHint))
				return nil
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), i18n.T(i18n.Msg.Auth.StatusVerifyFailed)+"\n", err)
			return nil
		}
		fmt.Println(i18n.T(i18n.Msg.Auth.LoggedIn))
		if ui, err := auth.LoadUserInfo(); err == nil && ui != nil && ui.UserName != "" {
			fmt.Printf(i18n.T(i18n.Msg.Auth.UserName)+"\n", ui.UserName)
		}
		return nil
	}),
}

func init() {
	loginCmd.Flags().String("api-key", "",
		i18n.T(i18n.Msg.Auth.APIKeyFlag)+" ("+config.EnvAPIKey+")")

	authCmd.AddCommand(loginCmd, logoutCmd, statusCmd)
}
