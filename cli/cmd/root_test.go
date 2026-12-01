/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// walkCommands visits c and every descendant.
func walkCommands(c *cobra.Command, fn func(*cobra.Command)) {
	fn(c)
	for _, child := range c.Commands() {
		walkCommands(child, fn)
	}
}

// TestCommandNamesAreFreeOfAliasSyntax pins the convention that replaces the former
// copy of cobra's usage template: Name() is the first word of Use, and cobra uses it
// for CommandPath and for shell-completion candidates, so a display-only "name|alias"
// in Use leaks a token no shell can run. Aliases belong in Aliases only.
func TestCommandNamesAreFreeOfAliasSyntax(t *testing.T) {
	walkCommands(RootCmd, func(c *cobra.Command) {
		if strings.Contains(c.Name(), "|") {
			t.Errorf("command %q: Name() must not contain %q, move the alias to Aliases", c.Name(), "|")
		}
		for _, alias := range c.Aliases {
			if strings.Contains(alias, "|") {
				t.Errorf("command %q: alias %q must not contain %q", c.Name(), alias, "|")
			}
			if alias == c.Name() {
				t.Errorf("command %q: alias repeats the command name", c.Name())
			}
		}
	})
}

// TestHelpListsAliases covers what the removed usage template gave up: cobra's stock
// template prints the Aliases section, so each aliased command still advertises its
// short form on its own help page.
func TestHelpListsAliases(t *testing.T) {
	cases := []struct {
		cmd  *cobra.Command
		want string
	}{
		{sandboxCmd, "sandbox, sbx"},
		{templateCmd, "template, tpl"},
	}
	for _, tc := range cases {
		usage := tc.cmd.UsageString()
		if !strings.Contains(usage, "Aliases:") || !strings.Contains(usage, tc.want) {
			t.Errorf("%s help should list %q under Aliases:\n%s", tc.cmd.Name(), tc.want, usage)
		}
	}
}
