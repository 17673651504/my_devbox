/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/huaweicloud/devspace-devbox/cli/api/grpc/process"
	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
	"github.com/huaweicloud/devspace-devbox/cli/internal/helpers"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
	"github.com/huaweicloud/devspace-devbox/cli/internal/output"
)

var sandboxCmd = &cobra.Command{
	Use:     "sandbox",
	Aliases: []string{"sbx"},
	Short:   i18n.T(i18n.Msg.Sandbox.SandboxShort),
}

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

// POST /sandboxes. e2b parity: opens a terminal by default; --detach only creates.
var sandboxCreateCmd = &cobra.Command{
	Use:     "create <templateID|alias>",
	Aliases: []string{"cr"},
	Short:   i18n.T(i18n.Msg.Sandbox.CreateShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxCreate),
}

// buildCreateRequest validates flags and builds the request; envMap is the session env from
// -e, not sandbox-level envVars (e2b parity).
func buildCreateRequest(cmd *cobra.Command, templateID string) (manager.NewSandbox, map[string]string, error) {
	req := manager.NewSandbox{TemplateID: templateID}
	if cmd.Flags().Changed("timeout") {
		if err := helpers.ValidateTimeoutSeconds(sandboxCreateTimeout); err != nil {
			return req, nil, err
		}
		req.Timeout = new(sandboxCreateTimeout)
	}
	if cmd.Flags().Changed("build-id") {
		req.BuildID = new(sandboxCreateBuildID)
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
		req.AutoPauseMemory = new(sandboxCreateAutoPauseMemory)
	}

	// Omitted unless the flag is passed, so the server-side default applies.
	if cmd.Flags().Changed("network.allow-public-traffic") {
		req.Network = &manager.SandboxNetwork{AllowPublicTraffic: sandboxCreateNetworkAllowPublic}
	}
	return req, envMap, nil
}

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

	if sandboxCreateDetach {
		fmt.Println(sb.SandboxID)
		return nil
	}

	return helpers.RunTerminalSession(cmd.Context(), cmd.OutOrStdout(), os.Stdin, os.Stdout,
		helpers.TerminalSessionOptions{
			Sandbox: sb,
			Cwd:     sandboxCreateCwd,
			User:    sandboxCreateUser,
			Envs:    envMap,
			Probe:   c.GetSandbox,
		})
}

var (
	sandboxListMetadata     string
	sandboxListStates       []string
	sandboxListTemplate     string
	sandboxListStartedAfter string
	sandboxListOrder        string
	sandboxListLimit        int32
	sandboxListFormat       string
)

// GET /sandboxes.
var sandboxListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   i18n.T(i18n.Msg.Sandbox.ListShort),
	Args:    cobra.NoArgs,
	RunE:    runError(runSandboxList),
}

// sandboxListLimitMax is the API upper bound for --limit.
const sandboxListLimitMax = 1000

const sandboxListDefaultLimit int32 = 100

// defaultSandboxTimeout is the TTL default in seconds for create/timeout/refresh.
const defaultSandboxTimeout = 300

func runSandboxList(cmd *cobra.Command, _ []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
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
	// The server paginates; warn rather than silently dropping results past page one.
	if res.NextToken != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), i18n.T(i18n.Msg.Sandbox.ListTruncated))
	}
	if len(res.Sandboxes) == 0 && out(cmd) == output.FormatText {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.ListEmpty))
		return nil
	}
	return printSandboxList(cmd, res.Sandboxes)
}

// buildListParams validates the flag values and assembles the query parameters.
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
	// e2b parity: 0 means no limit (the parameter is not sent).
	if sandboxListLimit < 0 || sandboxListLimit > sandboxListLimitMax {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidLimit), sandboxListLimit)
	}
	if sandboxListLimit != 0 {
		params.Limit = manager.PInt(sandboxListLimit)
	}
	return params, nil
}

// printSandboxList renders JSON (sensitive fields redacted) or a fixed-column table.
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

var sandboxInfoFormat string

// GET /sandboxes/{id}.
var sandboxInfoCmd = &cobra.Command{
	Use:     "info <sandboxID>",
	Aliases: []string{"in"},
	Short:   i18n.T(i18n.Msg.Sandbox.InfoShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxInfo),
}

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
		{Key: "Tunnel ID", Value: output.OrDash(helpers.StrFromPtr(sb.TunnelId))},
		{Key: "Domain", Value: output.OrDash(helpers.StrFromPtr(sb.Domain))},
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
	Use:     "metrics <sandboxID>",
	Aliases: []string{"mt"},
	Short:   i18n.T(i18n.Msg.Sandbox.MetricsShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxMetrics),
}

// metricsPointRow renders one metrics point as a table row.
// metricsToMB converts bytes to MiB, matching e2b's toMB (integer division).
func metricsToMB(v int64) float64 {
	return float64(v) / 1024 / 1024
}

// metricsTimestamp renders "[2026-12-01 12:07:40Z]" like e2b's asTimestamp:
// ISO without millis and with the T replaced by a space.
func metricsTimestamp(t time.Time) string {
	return "[" + t.UTC().Format("2006-01-02 15:04:05Z") + "]"
}

// printMetricLine renders one metrics sample as e2b's single-line pretty
// format: "[ts]  CPU:  0.2% /  2 Cores | Memory:  58 /  473 MiB | Disk: 1590 / 22064 MiB".
func printMetricLine(w io.Writer, p *manager.SandboxMetricsPoint) {
	cpuCount := p.CpuCount
	plural := ""
	if cpuCount > 1 {
		plural = "s"
	}
	fmt.Fprintf(w, "%s  CPU: %5s%% / %2d Core%s | Memory: %5.0f / %-5.0f MiB | Disk: %5.0f / %-5.0f MiB\n",
		metricsTimestamp(p.Timestamp.UTC()),
		strconv.FormatFloat(float64(p.CpuUsedPct), 'f', -1, 32),
		cpuCount, plural,
		metricsToMB(p.MemUsed), metricsToMB(p.MemTotal),
		metricsToMB(p.DiskUsed), metricsToMB(p.DiskTotal),
	)
}

// metricsJSONPoint mirrors e2b's JSON output: exactly the 8 E2B-compatible
// fields, timestamp first in ISO format. Devbox extensions (cpuPossible,
// cpuTarget, envdVersion, ...) are omitted from the CLI display.
type metricsJSONPoint struct {
	Timestamp  string  `json:"timestamp"`
	CpuUsedPct float32 `json:"cpuUsedPct"`
	CpuCount   int32   `json:"cpuCount"`
	MemUsed    int64   `json:"memUsed"`
	MemTotal   int64   `json:"memTotal"`
	MemCache   int64   `json:"memCache"`
	DiskUsed   int64   `json:"diskUsed"`
	DiskTotal  int64   `json:"diskTotal"`
}

// printMetricsPoints renders samples in e2b's format: a one-time header, then
// one line per sample (pretty) or one JSON object per line (json).
func printMetricsPoints(cmd *cobra.Command, points []manager.SandboxMetricsPoint) {
	w := cmd.OutOrStdout()
	if out(cmd) == output.FormatJSON {
		for i := range points {
			p := &points[i]
			data, err := json.Marshal(metricsJSONPoint{
				Timestamp:  p.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z"),
				CpuUsedPct: p.CpuUsedPct,
				CpuCount:   p.CpuCount,
				MemUsed:    p.MemUsed,
				MemTotal:   p.MemTotal,
				MemCache:   p.MemCache,
				DiskUsed:   p.DiskUsed,
				DiskTotal:  p.DiskTotal,
			})
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintln(w, string(data))
		}
		return
	}
	for i := range points {
		printMetricLine(w, &points[i])
	}
}

// runSandboxMetrics fetches the historical metrics series and prints one line
// per sample (aligned with e2b). Aligned with e2b: --follow keeps streaming
// new samples until the sandbox stops running; each poll resumes from the
// last seen timestamp.
func runSandboxMetrics(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if out(cmd) != output.FormatJSON {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\nMetrics for sandbox %s:\n", args[0])
	}
	points, err := c.GetSandboxMetrics(cmd.Context(), args[0], nil)
	if err != nil {
		return err
	}
	printMetricsPoints(cmd, points)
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
		printMetricsPoints(cmd, fresh)
	}
}

var (
	sandboxKillAll      bool
	sandboxKillState    []string
	sandboxKillMetadata string
)

// DELETE /sandboxes/{id}. IDs are killed one by one, or --all kills a filtered batch
// (mutually exclusive with IDs).
var sandboxKillCmd = &cobra.Command{
	Use:     "kill [sandboxID...]",
	Aliases: []string{"kl"},
	Short:   i18n.T(i18n.Msg.Sandbox.KillShort),
	Args:    cobra.ArbitraryArgs,
	RunE:    runError(runSandboxKill),
}

// resolveKillTargets returns the IDs to delete: the explicit args, or with --all every
// page of a listing filtered by state (default running) and metadata.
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
		params.NextToken = new(res.NextToken)
	}
	return ids, nil
}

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
			// A failure does not abort the remaining kills; the command still exits non-zero.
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

// POST /sandboxes/{id}/pause.
var sandboxPauseCmd = &cobra.Command{
	Use:     "pause <sandboxID>",
	Aliases: []string{"ps"},
	Short:   i18n.T(i18n.Msg.Sandbox.PauseShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxPause),
}

func runSandboxPause(cmd *cobra.Command, args []string) error {
	if err := helpers.ValidateSandboxID(args[0]); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if sandboxPauseMode != "" && sandboxPauseMode != "full" && sandboxPauseMode != "filesystem" {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidPauseMode), sandboxPauseMode)
	}
	var body *manager.PauseSandboxJSONBody
	if cmd.Flags().Changed("memory") || cmd.Flags().Changed("mode") {
		body = &manager.PauseSandboxJSONBody{}
		if cmd.Flags().Changed("memory") {
			body.Memory = new(sandboxPauseMemory)
		}
		if cmd.Flags().Changed("mode") {
			body.Mode = new(sandboxPauseMode)
		}
	}
	if err := c.PauseSandbox(cmd.Context(), args[0], body); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.Paused)+"\n", args[0])
	return nil
}

// POST /sandboxes/{id}/resume.
var sandboxResumeCmd = &cobra.Command{
	Use:     "resume <sandboxID>",
	Aliases: []string{"rs"},
	Short:   i18n.T(i18n.Msg.Sandbox.ResumeShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxResume),
}

// translateTunnelError maps the Manager's 409 tunnel error codes on connect/resume to
// localized messages; others pass through.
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

// prepareSandboxRef validates the ID and builds the -t option; when omitted the sandbox
// keeps its current TTL.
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
		opt.Timeout = new(timeoutValue)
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
		opt.Memory = new(sandboxResumeMemory)
	}
	_, err = c.ResumeSandbox(cmd.Context(), args[0], opt)
	if err != nil {
		return translateTunnelError(err, args[0])
	}
	// Single-line output, no fields (e2b parity).
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.Resumed)+"\n", args[0])
	return nil
}

var (
	sandboxConnectTimeout int32
	sandboxConnectCwd     string
	sandboxConnectEnv     []string
	sandboxConnectUser    string
	sandboxConnectMemory  bool
)

// POST /sandboxes/{id}/connect.
var sandboxConnectCmd = &cobra.Command{
	Use:     "connect <sandboxID>",
	Aliases: []string{"cn"},
	Short:   i18n.T(i18n.Msg.Sandbox.ConnectShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxConnect),
}

// runSandboxConnect obtains credentials, then hands the local terminal to the sandbox shell.
func runSandboxConnect(cmd *cobra.Command, args []string) error {
	c, opt, err := prepareSandboxRef(cmd, args, sandboxConnectTimeout)
	if err != nil {
		return err
	}
	// Aligned with e2b: --memory=false cold-boots from the filesystem snapshot
	// instead of restoring the memory snapshot.
	if cmd.Flags().Changed("memory") {
		opt.Memory = new(sandboxConnectMemory)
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

var sandboxTimeoutValue int32

// POST /sandboxes/{id}/timeout.
var sandboxTimeoutCmd = &cobra.Command{
	Use:     "timeout <sandboxID>",
	Aliases: []string{"to"},
	Short:   i18n.T(i18n.Msg.Sandbox.TimeoutShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxTimeout),
}

// runSandboxTimeout sets the sandbox TTL in seconds; an explicit -t is range-checked.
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
		Timeout: new(sandboxTimeoutValue),
	}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), i18n.T(i18n.Msg.Sandbox.TimeoutSet)+"\n", args[0], sandboxTimeoutValue)
	return nil
}

var sandboxRefreshDuration int32

// POST /sandboxes/{id}/refreshes.
var sandboxRefreshCmd = &cobra.Command{
	Use:     "refresh <sandboxID>",
	Aliases: []string{"rf"},
	Short:   i18n.T(i18n.Msg.Sandbox.RefreshShort),
	Args:    cobra.ExactArgs(1),
	RunE:    runError(runSandboxRefresh),
}

// runSandboxRefresh extends the sandbox TTL; an explicit -d is range-checked.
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

var (
	sandboxExecBackground bool
	sandboxExecCwd        string
	sandboxExecEnv        []string
	sandboxExecUser       string
)

// Everything after the sandbox ID passes through to the remote command (e2b parity), so
// devbox flags must precede it. Runs via /bin/bash -l -c and returns the remote exit code.
var sandboxExecCmd = &cobra.Command{
	Use:     "exec <sandboxID> <command...>",
	Aliases: []string{"ex"},
	Short:   i18n.T(i18n.Msg.Sandbox.ExecShort),
	Long:    i18n.T(i18n.Msg.Sandbox.ExecLong),
	Args:    cobra.MinimumNArgs(2),
	RunE:    runError(runSandboxExec),
}

// connectForExec connects to the sandbox (resuming it if paused, without a TTL) and builds
// the process client for the given user.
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

// addSessionFlags registers the shared -c/-e/-u flags; envUsage differs per command.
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
	sandboxMetricsCmd.Flags().StringVar(&sandboxMetricsFormat, "format", "pretty",
		i18n.T(i18n.Msg.Sandbox.FlagFormat))
}

func registerSandboxKillFlags() {
	sandboxKillCmd.Flags().BoolVarP(&sandboxKillAll, "all", "a", false,
		i18n.T(i18n.Msg.Sandbox.FlagKillAll))
	sandboxKillCmd.Flags().StringSliceVarP(&sandboxKillState, "state", "s", nil,
		i18n.T(i18n.Msg.Sandbox.FlagKillState))
	sandboxKillCmd.Flags().StringVarP(&sandboxKillMetadata, "metadata", "m", "",
		i18n.T(i18n.Msg.Sandbox.FlagKillMetadata))
}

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

func registerSandboxExecFlags() {
	sandboxExecCmd.Flags().BoolVarP(&sandboxExecBackground, "background", "b", false,
		i18n.T(i18n.Msg.Sandbox.FlagBackground))
	addSessionFlags(sandboxExecCmd.Flags(), &sandboxExecCwd, &sandboxExecEnv, i18n.Msg.Sandbox.FlagEnv, &sandboxExecUser)
	sandboxExecCmd.Flags().SetInterspersed(false)
}
