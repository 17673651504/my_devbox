/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package cmd

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
	"github.com/huaweicloud/devspace-devbox/cli/internal/output"
)

var templateCmd = &cobra.Command{
	Use:     "template",
	Aliases: []string{"tpl"},
	Short:   i18n.T(i18n.Msg.Template.TemplateShort),
}

var templateListFormat string

// GET /templates.
var templateListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   i18n.T(i18n.Msg.Template.ListShort),
	Args:    cobra.NoArgs,
	RunE: runError(func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		tpls, err := c.ListTemplates(cmd.Context())
		if err != nil {
			return err
		}
		if len(tpls) == 0 && out(cmd) == output.FormatText {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), i18n.T(i18n.Msg.Template.ListEmpty))
			return nil
		}
		rows := make([][]string, 0, len(tpls))
		for _, t := range tpls {
			rows = append(rows, []string{
				t.TemplateID,
				t.Name,
				output.JoinList(t.Aliases),
				t.BuildID,
				strconv.Itoa(int(t.CpuCount)),
				strconv.Itoa(int(t.MemoryMB)),
				strconv.Itoa(int(t.DiskSizeMB)),
			})
		}
		return output.Print(cmd.OutOrStdout(), out(cmd), output.Spec{
			JSON:    tpls,
			Headers: []string{"TEMPLATE ID", "NAME", "ALIASES", "BUILD ID", "VCPUS", "RAM(MB)", "DISK(MB)"},
			Rows:    rows,
		})
	}),
}

func init() {
	templateListCmd.Flags().StringVarP(&templateListFormat, "format", "f", "pretty",
		i18n.T(i18n.Msg.Sandbox.FlagFormat))
	templateCmd.AddCommand(templateListCmd)
}
