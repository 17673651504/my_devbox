/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package cmd

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/huaweicloud/devspace-devbox/cli/internal/api/grpc/process"
	"github.com/huaweicloud/devspace-devbox/cli/internal/api/rest/manager"
	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
	"github.com/huaweicloud/devspace-devbox/cli/internal/helpers"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
	"github.com/huaweicloud/devspace-devbox/cli/internal/output"
)

// sandboxCmd implements `devbox sandbox`.
var sandboxCmd = &cobra.Command{
	// The "sandbox|sbx" in Use is only for help display; matching relies on Aliases.
	Use:     "sandbox|sbx",
	Aliases: []string{"sandbox", "sbx"},
	Short:   i18n.T(i18n.Msg.Sandbox.SandboxShort),
}

// sandboxCreateCmd's flag bound variables.
var (
	sandboxCreateTimeout            int32
	sandboxCreateMetadata           []string
	sandboxCreateEnv                []string
	sandboxCreateBuildID            string
	sandboxCreateOnTimeout          string
	sandboxCreateAutoResume         bool
	sandboxCreateNetworkAllowPublic bool
	sandboxCreateDetach             bool
	sandboxCreateCwd                string
	sandboxCreateUser               string
	sandboxCreateAutoPauseMemory    bool
)

// sandboxCreateCmd implements `devbox sandbox create <templateID|alias>`, corresponding to POST /sandboxes.
// Aligned with e2b: by default the terminal opens right after creation; --detach only creates.
var sandboxCreateCmd = &cobra.Command{
	Use:     "create|cr <templateID|alias>",
	Aliases: []string{"create", "cr"},
	Short:   i18n.T(i18n.Msg.Sandbox.CreateShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxCreate),
}

// buildCreateRequest validates the create flags and assembles the Manager
// request. envMap holds the terminal session environment parsed from -e.
func buildCreateRequest(cmd *cobra.Command, templateID string) (manager.NewSandbox, map[string]string, error) {
	req := manager.NewSandbox{TemplateID: templateID}
	if cmd.Flags().Changed("timeout") {
		if err := helpers.ValidateTimeoutSeconds(sandboxCreateTimeout); err != nil {
			return req, nil, err
		}
		req.Timeout = manager.PInt32(sandboxCreateTimeout)
	}
	if cmd.Flags().Changed("build-id") {
		req.BuildID = manager.PString(sandboxCreateBuildID)
	}
	metadata, err := helpers.ParseMetadata(sandboxCreateMetadata)
	if err != nil {
		return req, nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidMetadata), err)
	}
	req.Metadata = metadata
	envMap, err := helpers.ParseKV(sandboxCreateEnv)
	if err != nil {
		return req, nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidEnv), err)
	}
	// Aligned with e2b: -e only sets the terminal session's environment variables (sandbox-level envVars are not written).
	if cmd.Flags().Changed("lifecycle.ontimeout") {
		ot := manager.SandboxLifecycleOnTimeout(sandboxCreateOnTimeout)
		if !ot.Valid() {
			return req, nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidOnTimeout), sandboxCreateOnTimeout)
		}
		if sandboxCreateAutoResume && sandboxCreateOnTimeout != string(manager.Pause) {
			return req, nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.AutoResumeRequires))
		}
		req.Lifecycle = &manager.SandboxLifecycle{OnTimeout: ot, AutoResume: sandboxCreateAutoResume}
	} else if cmd.Flags().Changed("lifecycle.autoresume") {
		return req, nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.AutoResumeRequires))
	}
	// Aligned with e2b: autoPauseMemory=false persists only the filesystem and
	// cannot be combined with autoResume.
	if cmd.Flags().Changed("lifecycle.autopausememory") {
		if sandboxCreateAutoResume && !sandboxCreateAutoPauseMemory {
			return req, nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.AutoPauseMemoryConflict))
		}
		req.AutoPauseMemory = manager.PBool(sandboxCreateAutoPauseMemory)
	}

	// Only submitted when the user explicitly passes the flag; omitted otherwise.
	if cmd.Flags().Changed("network.allow-public-traffic") {
		req.Network = &manager.SandboxNetwork{AllowPublicTraffic: sandboxCreateNetworkAllowPublic}
	}
	return req, envMap, nil
}

// runSandboxCreate validates the input, creates the sandbox and opens the
// interactive terminal unless --detach is given.
func runSandboxCreate(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateTemplateID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	req, envMap, err := buildCreateRequest(cmd, args[0])
	if err != nil {
		return err
	}
	sb, err := c.CreateSandbox(cmd.Context(), req)
	if err != nil {
		return err
	}

	// --detach: create only, print the sandbox ID and exit.
	if sandboxCreateDetach {
		fmt.Println(sb.SandboxID)
		return nil
	}

	// Default: open the interactive terminal.
	return helpers.RunTerminalSession(cmd.Context(), cmd.OutOrStdout(), os.Stdin, os.Stdout,
		helpers.TerminalSessionOptions{
			Sandbox: sb,
			Cwd:     sandboxCreateCwd,
			User:    sandboxCreateUser,
			Envs:    envMap,
			Probe:   c.GetSandbox,
		})
}

// sandboxListCmd's flag bound variables.
var (
	sandboxListMetadata     string
	sandboxListStates       []string
	sandboxListTemplate     string
	sandboxListStartedAfter string
	sandboxListOrder        string
	sandboxListLimit        int32
	sandboxListFormat       string
)

// sandboxListCmd implements `devbox sandbox list`, corresponding to GET /sandboxes.
var sandboxListCmd = &cobra.Command{
	Use:     "list|ls",
	Aliases: []string{"list", "ls"},
	Short:   i18n.T(i18n.Msg.Sandbox.ListShort),
	Args:    cobra.NoArgs,
	RunE:    runError(runSandboxList),
}

// sandboxListLimitMax is the API upper bound for the list limit parameter.
const sandboxListLimitMax = 1000

// sandboxListDefaultLimit is the default --limit value for sandbox list.
const sandboxListDefaultLimit int32 = 100

// defaultSandboxTimeout is the default TTL in seconds for sandbox create and
// timeout commands (aligned with the service default).
const defaultSandboxTimeout = 300

// runSandboxList validates the filters, queries the sandboxes and prints them
// as a table or JSON.
func runSandboxList(cmd *cobra.Command, _ []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	// Validate order/time before assembling params so nothing is set twice.
	if sandboxListOrder != "" && sandboxListOrder != "asc" && sandboxListOrder != "desc" {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidOrder), sandboxListOrder)
	}
	if sandboxListStartedAfter != "" {
		if _, err := time.Parse(time.RFC3339, sandboxListStartedAfter); err != nil {
			return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidStartedAfter), sandboxListStartedAfter)
		}
	}
	params, err := buildListParams(cmd)
	if err != nil {
		return err
	}

	res, err := c.ListSandboxes(cmd.Context(), params)
	if err != nil {
		return err
	}
	// The server paginates: surface a truncated result instead of silently
	// dropping everything beyond the current page.
	if res.NextToken != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), i18n.T(i18n.Msg.Sandbox.ListTruncated))
	}
	if len(res.Sandboxes) == 0 && out(cmd) == output.FormatText {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.ListEmpty))
		return nil
	}
	return printSandboxList(cmd, res.Sandboxes)
}

// buildListParams validates the list flag values and assembles the query
// parameters; validation happens before assembly so nothing is set twice.
func buildListParams(cmd *cobra.Command) (*manager.ListSandboxesParams, error) {
	if sandboxListOrder != "" && sandboxListOrder != "asc" && sandboxListOrder != "desc" {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidOrder), sandboxListOrder)
	}
	if sandboxListStartedAfter != "" {
		if _, err := time.Parse(time.RFC3339, sandboxListStartedAfter); err != nil {
			return nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidStartedAfter), sandboxListStartedAfter)
		}
	}
	params := &manager.ListSandboxesParams{
		Metadata:     manager.OptString(sandboxListMetadata),
		Template:     manager.OptString(sandboxListTemplate),
		StartedAfter: manager.OptString(sandboxListStartedAfter),
		Order:        manager.OptString(sandboxListOrder),
	}
	if cmd.Flags().Changed("state") {
		states, err := helpers.ParseStates(sandboxListStates)
		if err != nil {
			return nil, err
		}
		params.State = &states
	}
	// Aligned with e2b: 0 means no limit (the limit parameter is not sent).
	if sandboxListLimit < 0 || sandboxListLimit > sandboxListLimitMax {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidLimit), sandboxListLimit)
	}
	if sandboxListLimit != 0 {
		params.Limit = manager.PInt(sandboxListLimit)
	}
	return params, nil
}

// printSandboxList renders sandboxes as JSON (sensitive fields redacted) or a
// fixed-column table.
func printSandboxList(cmd *cobra.Command, sandboxes []manager.Sandbox) error {
	jsonSandboxes := make([]map[string]any, 0, len(sandboxes))
	for i := range sandboxes {
		jsonSandboxes = append(jsonSandboxes, helpers.SandboxJSON(&sandboxes[i]))
	}
	rows := make([][]string, 0, len(sandboxes))
	for _, sb := range sandboxes {
		rows = append(rows, []string{
			sb.SandboxID,
			sb.TemplateID,
			output.FormatTime(sb.StartedAt),
			output.FormatTimePtr(sb.EndAt),
			string(sb.State),
			strconv.Itoa(int(sb.CpuCount)),
			strconv.Itoa(int(sb.MemoryMB)),
			strconv.Itoa(int(sb.DiskSizeMB)),
			output.FormatMetadata(sb.Metadata),
		})
	}
	return output.Print(cmd.OutOrStdout(), out(cmd), output.Spec{
		JSON: jsonSandboxes,
		Headers: []string{
			"SANDBOX ID", "TEMPLATE ID", "STARTED AT", "END AT",
			"STATE", "VCPUS", "RAM(MB)", "DISK(MB)", "METADATA",
		},
		Rows: rows,
	})
}

// sandboxInfoCmd implements `devbox sandbox info <sandboxID>`, corresponding to GET /sandboxes/{id}.
var sandboxInfoFormat string

var sandboxInfoCmd = &cobra.Command{
	Use:     "info|in <sandboxID>",
	Aliases: []string{"info", "in"},
	Short:   i18n.T(i18n.Msg.Sandbox.InfoShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxInfo),
}

// runSandboxInfo fetches one sandbox and prints its details as key-value
// pairs or JSON.
func runSandboxInfo(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	sb, err := c.GetSandbox(cmd.Context(), args[0])
	if err != nil {
		return err
	}
	kv := []output.KV{
		{Key: "Sandbox ID", Value: sb.SandboxID},
		{Key: "Template ID", Value: sb.TemplateID},
		{Key: "State", Value: string(sb.State)},
		{Key: "Started at", Value: output.FormatTime(sb.StartedAt)},
		{Key: "End at", Value: output.FormatTimePtr(sb.EndAt)},
		{Key: "vCPUs", Value: strconv.Itoa(int(sb.CpuCount))},
		{Key: "RAM(MB)", Value: strconv.Itoa(int(sb.MemoryMB))},
		{Key: "Disk(MB)", Value: strconv.Itoa(int(sb.DiskSizeMB))},
		{Key: "Lifecycle", Value: output.JSONString(sb.Lifecycle)},
		{Key: "Metadata", Value: output.FormatMetadata(sb.Metadata)},
		{Key: "Tunnel ID", Value: output.Dash(helpers.StrFromPtr(sb.TunnelId))},
		{Key: "Domain", Value: output.Dash(helpers.StrFromPtr(sb.Domain))},
	}
	return output.Print(cmd.OutOrStdout(), out(cmd), output.Spec{JSON: helpers.SandboxJSON(sb), KV: kv})
}

// sandboxMetricsCmd's flag bound variables.
var (
	sandboxMetricsFollow bool
	sandboxMetricsFormat string
	metricsPollInterval  = 5 * time.Second
)

// sandboxMetricsCmd implements `devbox sandbox metrics <sandboxID>`, corresponding to
// GET /sandboxes/{sandboxID}/metrics (Manager queries the ClickHouse time series).
var sandboxMetricsCmd = &cobra.Command{
	Use:     "metrics|mt <sandboxID>",
	Aliases: []string{"metrics", "mt"},
	Short:   i18n.T(i18n.Msg.Sandbox.MetricsShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxMetrics),
}

// metricsPointRow renders one metrics point as a table row.
func metricsPointRow(p *manager.SandboxMetricsPoint) []string {
	return []string{
		output.FormatTimePtr(p.Timestamp),
		strconv.FormatInt(p.TimestampUnix, 10),
		strconv.FormatFloat(float64(p.CpuUsedPct), 'f', -1, 32),
		strconv.Itoa(int(p.CpuCount)),
		strconv.FormatInt(p.MemUsed, 10),
		strconv.FormatInt(p.MemTotal, 10),
		strconv.FormatInt(p.DiskUsed, 10),
		strconv.FormatInt(p.DiskTotal, 10),
	}
}

func printMetricsPoints(cmd *cobra.Command, points []manager.SandboxMetricsPoint) error {
	rows := make([][]string, 0, len(points))
	for i := range points {
		rows = append(rows, metricsPointRow(&points[i]))
	}
	return output.Print(cmd.OutOrStdout(), out(cmd), output.Spec{
		JSON:    points,
		Headers: []string{"TIMESTAMP", "UNIX", "CPU(%)", "VCPUS", "MEM USED", "MEM TOTAL", "DISK USED", "DISK TOTAL"},
		Rows:    rows,
	})
}

// runSandboxMetrics fetches the historical metrics series and prints a table
// (one row per sample) or JSON. Aligned with e2b: --follow keeps streaming new
// samples until the sandbox stops running; each poll resumes from the last
// seen timestamp.
func runSandboxMetrics(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	points, err := c.GetSandboxMetrics(cmd.Context(), args[0], nil)
	if err != nil {
		return err
	}
	if err := printMetricsPoints(cmd, points); err != nil {
		return err
	}
	if !sandboxMetricsFollow {
		return nil
	}

	// Aligned with e2b --follow: keep polling for new samples until the
	// sandbox stops running, resuming from the last seen timestamp.
	var last time.Time
	for _, p := range points {
		if p.Timestamp != nil && p.Timestamp.After(last) {
			last = *p.Timestamp
		}
	}
	for {
		time.Sleep(metricsPollInterval)
		sbx, err := c.GetSandbox(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if sbx.State != manager.Running {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.MetricsFollowStopped))
			return nil
		}
		start := last.Unix()
		points, err := c.GetSandboxMetrics(cmd.Context(), args[0], &manager.GetSandboxMetricsParams{Start: &start})
		if err != nil {
			return err
		}
		fresh := make([]manager.SandboxMetricsPoint, 0, len(points))
		for _, p := range points {
			if p.Timestamp != nil && p.Timestamp.After(last) {
				fresh = append(fresh, p)
				last = *p.Timestamp
			}
		}
		if err := printMetricsPoints(cmd, fresh); err != nil {
			return err
		}
	}
}

// sandboxKillCmd's flag bound variables.
var (
	sandboxKillAll      bool
	sandboxKillState    []string
	sandboxKillMetadata string
)

// sandboxKillCmd implements `devbox sandbox kill [sandboxID...]`, corresponding to DELETE /sandboxes/{id}.
// Aligned with e2b: multiple IDs are killed one by one, or --all kills in batch
// filtered by state/metadata (mutually exclusive with IDs).
var sandboxKillCmd = &cobra.Command{
	Use:     "kill|kl [sandboxID...]",
	Aliases: []string{"kill", "kl"},
	Short:   i18n.T(i18n.Msg.Sandbox.KillShort),
	Args:    cobra.ArbitraryArgs,
	RunE:    runError(runSandboxKill),
}

// resolveKillTargets returns the sandbox IDs to delete: the explicit args, or
// with --all a full listing filtered by state/metadata (the state defaults to
// running). The two targeting modes are mutually exclusive.
func resolveKillTargets(cmd *cobra.Command, c *client.Client, args []string) ([]string, error) {
	if !sandboxKillAll {
		if len(args) == 0 {
			return nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.KillRequiresArgs))
		}
		return args, nil
	}
	if len(args) > 0 {
		return nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.KillAllConflict))
	}
	states := []manager.SandboxState{manager.Running}
	if cmd.Flags().Changed("state") {
		parsed, err := helpers.ParseStates(sandboxKillState)
		if err != nil {
			return nil, err
		}
		states = parsed
	}
	params := &manager.ListSandboxesParams{
		State:    &states,
		Metadata: manager.OptString(sandboxKillMetadata),
	}
	var ids []string
	for {
		res, listErr := c.ListSandboxes(cmd.Context(), params)
		if listErr != nil {
			return nil, listErr
		}
		for _, sb := range res.Sandboxes {
			ids = append(ids, sb.SandboxID)
		}
		if res.NextToken == "" {
			break
		}
		params.NextToken = manager.PString(res.NextToken)
	}
	return ids, nil
}

// runSandboxKill resolves the target sandbox IDs (explicit args or --all
// filtered by state/metadata) and deletes them one by one.
func runSandboxKill(cmd *cobra.Command, args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	ids, err := resolveKillTargets(cmd, c, args)
	if err != nil {
		return err
	}

	for _, id := range ids {
		if err := helpers.ValidateSandboxID(id); err != nil {
			return err
		}
	}
	failed := 0
	for _, id := range ids {
		if err := c.DeleteSandbox(cmd.Context(), id); err != nil {
			// Aligned with e2b: failures do not abort the remaining kills,
			// but the command exits non-zero when any deletion failed.
			failed++
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %v\n", id, err)
			continue
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.Killed)+"\n", id)
	}
	if failed > 0 {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.KillPartialFailed), failed, len(ids))
	}
	return nil
}

// sandboxResumeCmd's flag bound variables.
var (
	sandboxResumeTimeout int32
	sandboxResumeMemory  bool
)

// sandboxPauseCmd's flag bound variables.
var (
	sandboxPauseMemory bool
	sandboxPauseMode   string
)

// sandboxPauseCmd implements `devbox sandbox pause <sandboxID>`, corresponding to POST /sandboxes/{id}/pause.
var sandboxPauseCmd = &cobra.Command{
	Use:     "pause|ps <sandboxID>",
	Aliases: []string{"pause", "ps"},
	Short:   i18n.T(i18n.Msg.Sandbox.PauseShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxPause),
}

// runSandboxPause pauses one sandbox; --memory/--mode select the snapshot
// kind (aligned with e2b: --memory=false or --mode filesystem persists only
// the filesystem and the sandbox cold-boots on resume).
func runSandboxPause(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	if sandboxPauseMode != "" && sandboxPauseMode != "full" && sandboxPauseMode != "filesystem" {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidPauseMode), sandboxPauseMode)
	}
	var body *manager.PauseSandboxJSONBody
	if cmd.Flags().Changed("memory") || cmd.Flags().Changed("mode") {
		body = &manager.PauseSandboxJSONBody{}
		if cmd.Flags().Changed("memory") {
			body.Memory = manager.PBool(sandboxPauseMemory)
		}
		if cmd.Flags().Changed("mode") {
			body.Mode = manager.PString(sandboxPauseMode)
		}
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if err := c.PauseSandbox(cmd.Context(), args[0], body); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.Paused)+"\n", args[0])
	return nil
}

// sandboxResumeCmd implements `devbox sandbox resume <sandboxID>`, corresponding to POST /sandboxes/{id}/resume.
var sandboxResumeCmd = &cobra.Command{
	Use:     "resume|rs <sandboxID>",
	Aliases: []string{"resume", "rs"},
	Short:   i18n.T(i18n.Msg.Sandbox.ResumeShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxResume),
}

// runSandboxResume resumes one paused sandbox; an explicit -t overrides the TTL.
// translateTunnelError maps the Manager's HTTP 409 tunnel error codes on
// connect/resume (see the sandboxes API "tunnel errors" section) to
// actionable localized messages; any other error passes through unchanged.
func translateTunnelError(err error, sandboxID string) error {
	switch client.APIErrorCode(err) {
	case client.TunnelExpiredCode:
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.TunnelExpired), sandboxID)
	case client.TunnelValidityInsufficientCode:
		return fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.TunnelValidityInsufficient))
	default:
		return err
	}
}

// prepareSandboxRef validates the sandbox id and builds the timeout option for
// the commands that establish a session: with -t omitted the timeout field is
// not sent (the sandbox keeps its current TTL); an explicit value is validated
// and set.
func prepareSandboxRef(
	cmd *cobra.Command, args []string, timeoutValue int32,
) (*client.Client, manager.TimeoutOption, error) {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return nil, manager.TimeoutOption{}, err
	}
	c, err := newClient()
	if err != nil {
		return nil, manager.TimeoutOption{}, err
	}
	opt := manager.TimeoutOption{}
	if cmd.Flags().Changed("timeout") {
		if err := helpers.ValidateTimeoutSeconds(timeoutValue); err != nil {
			return nil, manager.TimeoutOption{}, err
		}
		opt.Timeout = manager.PInt32(timeoutValue)
	}
	return c, opt, nil
}

func runSandboxResume(cmd *cobra.Command, args []string) error {
	c, opt, err := prepareSandboxRef(cmd, args, sandboxResumeTimeout)
	if err != nil {
		return err
	}
	// Aligned with e2b: --memory=false cold-boots from the filesystem snapshot
	// instead of restoring the memory snapshot.
	if cmd.Flags().Changed("memory") {
		opt.Memory = manager.PBool(sandboxResumeMemory)
	}
	_, err = c.ResumeSandbox(cmd.Context(), args[0], opt)
	if err != nil {
		return translateTunnelError(err, args[0])
	}
	// Aligned with e2b: single-line output, no fields.
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.Resumed)+"\n", args[0])
	return nil
}

// sandboxConnectCmd's flag bound variables.
var (
	sandboxConnectTimeout int32
	sandboxConnectCwd     string
	sandboxConnectEnv     []string
	sandboxConnectUser    string
	sandboxConnectMemory  bool
)

// sandboxConnectCmd implements `devbox sandbox connect <sandboxID>`, corresponding to POST /sandboxes/{id}/connect.
// After obtaining the connection credentials the interactive terminal opens (aligned with e2b's connect):
// the local terminal becomes the sandbox shell; type exit to leave.
var sandboxConnectCmd = &cobra.Command{
	Use:     "connect|cn <sandboxID>",
	Aliases: []string{"connect", "cn"},
	Short:   i18n.T(i18n.Msg.Sandbox.ConnectShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxConnect),
}

// runSandboxConnect obtains the connection credentials and opens the
// interactive terminal (aligned with e2b's connect): the local terminal
// becomes the sandbox shell; type exit to leave.
func runSandboxConnect(cmd *cobra.Command, args []string) error {
	c, opt, err := prepareSandboxRef(cmd, args, sandboxConnectTimeout)
	if err != nil {
		return err
	}
	// Aligned with e2b: --memory=false cold-boots from the filesystem snapshot
	// instead of restoring the memory snapshot.
	if cmd.Flags().Changed("memory") {
		opt.Memory = manager.PBool(sandboxConnectMemory)
	}
	sb, err := c.ConnectSandbox(cmd.Context(), args[0], opt)
	if err != nil {
		return translateTunnelError(err, args[0])
	}
	envMap, err := helpers.ParseKV(sandboxConnectEnv)
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidEnv), err)
	}
	return helpers.RunTerminalSession(cmd.Context(), cmd.OutOrStdout(), os.Stdin, os.Stdout,
		helpers.TerminalSessionOptions{
			Sandbox: sb,
			Cwd:     sandboxConnectCwd,
			User:    sandboxConnectUser,
			Envs:    envMap,
			Probe:   c.GetSandbox,
		})
}

// sandboxTimeoutCmd's flag bound variables.
var sandboxTimeoutValue int32

// sandboxTimeoutCmd implements `devbox sandbox timeout <sandboxID>`, corresponding to POST /sandboxes/{id}/timeout.
var sandboxTimeoutCmd = &cobra.Command{
	Use:     "timeout|to <sandboxID>",
	Aliases: []string{"timeout", "to"},
	Short:   i18n.T(i18n.Msg.Sandbox.TimeoutShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxTimeout),
}

// runSandboxTimeout sets the sandbox TTL; -t is optional: omitted uses the
// default 300, an explicit value is range-checked (10-86400).
func runSandboxTimeout(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if cmd.Flags().Changed("timeout") {
		if err := helpers.ValidateTimeoutSeconds(sandboxTimeoutValue); err != nil {
			return err
		}
	}
	if err := c.SetSandboxTimeout(cmd.Context(), args[0], manager.TimeoutOption{
		Timeout: manager.PInt32(sandboxTimeoutValue),
	}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.TimeoutSet)+"\n", args[0], sandboxTimeoutValue)
	return nil
}

// sandboxRefreshCmd's flag bound variables.
var sandboxRefreshDuration int32

// sandboxRefreshCmd implements `devbox sandbox refresh <sandboxID>`, corresponding to POST /sandboxes/{id}/refreshes.
var sandboxRefreshCmd = &cobra.Command{
	Use:     "refresh|rf <sandboxID>",
	Aliases: []string{"refresh", "rf"},
	Short:   i18n.T(i18n.Msg.Sandbox.RefreshShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxRefresh),
}

// runSandboxRefresh extends the sandbox TTL; -d is optional: omitted uses the
// default 300, an explicit value is range-checked (10-86400).
func runSandboxRefresh(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if cmd.Flags().Changed("duration") {
		if err := helpers.ValidateTimeoutSeconds(sandboxRefreshDuration); err != nil {
			return err
		}
	}
	if err := c.RefreshSandbox(cmd.Context(), args[0], manager.RefreshSandboxJSONRequestBody(
		manager.RefreshSandboxJSONBody{Duration: sandboxRefreshDuration},
	)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.Refreshed)+"\n", args[0], sandboxRefreshDuration)
	return nil
}

// sandboxExecCmd's flag bound variables.
var (
	sandboxExecBackground bool
	sandboxExecCwd        string
	sandboxExecEnv        []string
	sandboxExecUser       string
)

// sandboxExecCmd implements `devbox sbx exec <sandboxID> <command...>`.
// Aligned with e2b: everything after the sandbox ID is passed through to the remote command,
// so devbox options must come before the sandbox ID; the command runs via /bin/bash -l -c inside the sandbox
// and a non-zero exit code is returned as the local exit code.
var sandboxExecCmd = &cobra.Command{
	Use:     "exec|ex <sandboxID> <command...>",
	Aliases: []string{"exec", "ex"},
	Short:   i18n.T(i18n.Msg.Sandbox.ExecShort),
	Long:    i18n.T(i18n.Msg.Sandbox.ExecLong),
	Args:    cobra.MinimumNArgs(2),
	RunE:    runError(runSandboxExec),
}

// connectForExec obtains the connection credentials for exec (a paused sandbox
// is resumed automatically; no sandbox TTL is set) and builds the process
// client for the given sandbox user.
func connectForExec(
	ctx context.Context, c *client.Client, sandboxID string, user string,
) (*client.ProcessClient, error) {
	sb, err := c.ConnectSandbox(ctx, sandboxID, manager.TimeoutOption{})
	if err != nil {
		return nil, err
	}
	if sb.Domain == nil || *sb.Domain == "" {
		return nil, helpers.MissingDomainError()
	}
	if sb.ConnectToken == nil || *sb.ConnectToken == "" {
		return nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.MissingConnectToken))
	}
	return client.NewProcessClient(client.SandboxConnection{
		Domain:       *sb.Domain,
		SandboxID:    sandboxID,
		ConnectToken: *sb.ConnectToken,
		User:         user,
	}, nil)
}

// runSandboxExec runs a remote command inside the sandbox via
// /bin/bash -l -c and returns the remote exit code as the local exit code.
func runSandboxExec(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	cmdStr, err := helpers.BuildRemoteCommand(args[1:])
	if err != nil {
		return err
	}
	envMap, err := helpers.ParseKV(sandboxExecEnv)
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidEnv), err)
	}
	pc, err := connectForExec(cmd.Context(), c, args[0], sandboxExecUser)
	if err != nil {
		return err
	}
	cfg := &process.ProcessConfig{
		Cmd:  "/bin/bash",
		Args: []string{"-l", "-c", cmdStr},
		Envs: envMap,
		Cwd:  manager.OptString(sandboxExecCwd),
	}
	piped := helpers.PipedStdin()
	stream, err := pc.Start(cmd.Context(), cfg, piped)
	if err != nil {
		return err
	}
	execOpts := helpers.ExecOptions{
		Stdout:    cmd.OutOrStdout(),
		Stderr:    cmd.ErrOrStderr(),
		Piped:     piped,
		SandboxID: args[0],
		Probe:     c.GetSandbox,
	}
	if sandboxExecBackground {
		return helpers.ExecBackground(cmd.Context(), pc, stream, execOpts)
	}
	return helpers.ExecForeground(cmd.Context(), pc, stream, execOpts)
}

// addSessionFlags registers the per-session flags shared by the commands that
// open a terminal or run a command: working directory, environment variables
// and the sandbox user. The env usage text differs per command (session,
// terminal or command environment).
func addSessionFlags(flags *pflag.FlagSet, cwd *string, env *[]string, envUsage i18n.Message, user *string) {
	flags.StringVarP(cwd, "cwd", "c", "", i18n.T(i18n.Msg.Sandbox.FlagCwd))
	flags.StringArrayVarP(env, "env", "e", nil, i18n.T(envUsage))
	flags.StringVarP(user, "user", "u", "", i18n.T(i18n.Msg.Sandbox.FlagUser))
}

func init() {
	registerSandboxCreateFlags()
	registerSandboxListFlags()
	registerSandboxMetricsFlags()
	registerSandboxKillFlags()
	registerSandboxSessionFlags()
	registerSandboxExecFlags()
	sandboxCmd.AddCommand(
		sandboxCreateCmd,
		sandboxListCmd,
		sandboxInfoCmd,
		sandboxMetricsCmd,
		sandboxKillCmd,
		sandboxPauseCmd,
		sandboxResumeCmd,
		sandboxConnectCmd,
		sandboxExecCmd,
		sandboxTimeoutCmd,
		sandboxRefreshCmd,
	)
}

// registerSandboxCreateFlags registers the `sandbox create` flag set.
func registerSandboxCreateFlags() {
	sandboxCreateCmd.Flags().Int32VarP(&sandboxCreateTimeout, "timeout", "t", defaultSandboxTimeout,
		i18n.T(i18n.Msg.Sandbox.FlagTimeout))
	sandboxCreateCmd.Flags().StringArrayVarP(&sandboxCreateMetadata, "metadata", "m", nil,
		i18n.T(i18n.Msg.Sandbox.FlagMetadata))
	sandboxCreateCmd.Flags().StringVarP(&sandboxCreateBuildID, "build-id", "b", "",
		i18n.T(i18n.Msg.Sandbox.FlagBuildID))
	sandboxCreateCmd.Flags().StringVar(&sandboxCreateOnTimeout, "lifecycle.ontimeout", "",
		i18n.T(i18n.Msg.Sandbox.FlagOnTimeout))
	sandboxCreateCmd.Flags().BoolVar(&sandboxCreateAutoResume, "lifecycle.autoresume", false,
		i18n.T(i18n.Msg.Sandbox.FlagAutoResume))
	sandboxCreateCmd.Flags().BoolVar(&sandboxCreateNetworkAllowPublic, "network.allow-public-traffic", false,
		i18n.T(i18n.Msg.Sandbox.FlagNetworkPublic))
	sandboxCreateCmd.Flags().BoolVar(&sandboxCreateAutoPauseMemory, "lifecycle.autopausememory", false,
		i18n.T(i18n.Msg.Sandbox.FlagAutoPauseMemory))
	sandboxCreateCmd.Flags().BoolVarP(&sandboxCreateDetach, "detach", "d", false,
		i18n.T(i18n.Msg.Sandbox.FlagDetach))
	addSessionFlags(sandboxCreateCmd.Flags(), &sandboxCreateCwd, &sandboxCreateEnv,
		i18n.Msg.Sandbox.FlagEnvSession, &sandboxCreateUser)
}

// registerSandboxListFlags registers the `sandbox list` flag set.
func registerSandboxListFlags() {
	sandboxListCmd.Flags().StringVarP(&sandboxListMetadata, "metadata", "m", "",
		i18n.T(i18n.Msg.Sandbox.FlagMetadataFilter))
	sandboxListCmd.Flags().StringVarP(&sandboxListTemplate, "template", "t", "",
		i18n.T(i18n.Msg.Sandbox.FlagTemplateFilter))
	sandboxListCmd.Flags().StringVar(&sandboxListStartedAfter, "started-after", "",
		i18n.T(i18n.Msg.Sandbox.FlagStartedAfter))
	sandboxListCmd.Flags().StringVarP(&sandboxListOrder, "order", "o", "",
		i18n.T(i18n.Msg.Sandbox.FlagOrder))
	sandboxListCmd.Flags().StringSliceVarP(&sandboxListStates, "state", "s", nil,
		i18n.T(i18n.Msg.Sandbox.FlagState))
	sandboxListCmd.Flags().Int32VarP(&sandboxListLimit, "limit", "l", sandboxListDefaultLimit,
		i18n.T(i18n.Msg.Sandbox.FlagLimit))
	sandboxListCmd.Flags().StringVarP(&sandboxListFormat, "format", "f", "pretty",
		i18n.T(i18n.Msg.Sandbox.FlagFormat))
}

// registerSandboxMetricsFlags registers the `sandbox metrics` flag set.
func registerSandboxMetricsFlags() {
	sandboxMetricsCmd.Flags().BoolVarP(&sandboxMetricsFollow, "follow", "f", false,
		i18n.T(i18n.Msg.Sandbox.FlagMetricsFollow))
	sandboxMetricsCmd.Flags().StringVarP(&sandboxMetricsFormat, "format", "", "pretty",
		i18n.T(i18n.Msg.Sandbox.FlagFormat))
}

// registerSandboxKillFlags registers the `sandbox kill` flag set.
func registerSandboxKillFlags() {
	sandboxKillCmd.Flags().BoolVarP(&sandboxKillAll, "all", "a", false,
		i18n.T(i18n.Msg.Sandbox.FlagKillAll))
	sandboxKillCmd.Flags().StringSliceVarP(&sandboxKillState, "state", "s", nil,
		i18n.T(i18n.Msg.Sandbox.FlagKillState))
	sandboxKillCmd.Flags().StringVarP(&sandboxKillMetadata, "metadata", "m", "",
		i18n.T(i18n.Msg.Sandbox.FlagKillMetadata))
}

// registerSandboxSessionFlags registers the flag sets of the remaining sandbox
// lifecycle and session commands.
func registerSandboxSessionFlags() {
	sandboxResumeCmd.Flags().Int32VarP(&sandboxResumeTimeout, "timeout", "t", 0,
		i18n.T(i18n.Msg.Sandbox.FlagTimeoutKeep))
	sandboxResumeCmd.Flags().BoolVar(&sandboxResumeMemory, "memory", false,
		i18n.T(i18n.Msg.Sandbox.FlagMemory))

	sandboxPauseCmd.Flags().BoolVar(&sandboxPauseMemory, "memory", false,
		i18n.T(i18n.Msg.Sandbox.FlagPauseMemory))
	sandboxPauseCmd.Flags().StringVar(&sandboxPauseMode, "mode", "",
		i18n.T(i18n.Msg.Sandbox.FlagPauseMode))

	sandboxConnectCmd.Flags().Int32VarP(&sandboxConnectTimeout, "timeout", "t", 0,
		i18n.T(i18n.Msg.Sandbox.FlagTimeoutKeep))
	sandboxConnectCmd.Flags().BoolVar(&sandboxConnectMemory, "memory", false,
		i18n.T(i18n.Msg.Sandbox.FlagMemory))
	addSessionFlags(sandboxConnectCmd.Flags(), &sandboxConnectCwd, &sandboxConnectEnv,
		i18n.Msg.Sandbox.FlagEnvTerm, &sandboxConnectUser)

	sandboxTimeoutCmd.Flags().Int32VarP(&sandboxTimeoutValue, "timeout", "t", defaultSandboxTimeout,
		i18n.T(i18n.Msg.Sandbox.FlagNewTimeout))
	sandboxInfoCmd.Flags().StringVarP(&sandboxInfoFormat, "format", "f", "pretty",
		i18n.T(i18n.Msg.Sandbox.FlagFormat))

	sandboxRefreshCmd.Flags().Int32VarP(&sandboxRefreshDuration, "duration", "d", defaultSandboxTimeout,
		i18n.T(i18n.Msg.Sandbox.FlagDuration))
}

// registerSandboxExecFlags registers the `sbx exec` flag set.
func registerSandboxExecFlags() {
	sandboxExecCmd.Flags().BoolVarP(&sandboxExecBackground, "background", "b", false,
		i18n.T(i18n.Msg.Sandbox.FlagBackground))
	addSessionFlags(sandboxExecCmd.Flags(), &sandboxExecCwd, &sandboxExecEnv, i18n.Msg.Sandbox.FlagEnv, &sandboxExecUser)
	// Everything after the sandbox ID is passed through to the remote command.
	sandboxExecCmd.Flags().SetInterspersed(false)
}
