// Package helpers provides shared CLI utilities: validation, shell quoting, stdin and sessions.
package helpers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/huaweicloud/devspace-devbox/cli/api/grpc/process"
	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
	"github.com/huaweicloud/devspace-devbox/cli/internal/terminal"
)

// ValidateTimeoutSeconds accepts 10-86400 seconds; an explicit 0 is invalid, not "unset".
func ValidateTimeoutSeconds(v int32) error {
	if v < 10 || v > 86400 {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidTimeout), v)
	}
	return nil
}

func ValidateSandboxID(s string) error {
	if len(s) != 36 {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidSandboxID), s)
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidSandboxID), s)
		}
	}
	return nil
}

func ValidateTemplateID(s string) error {
	if s == "" || len(s) > 64 {
		return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidTemplateID), s)
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidTemplateID), s)
		}
	}
	return nil
}

func ParseStates(values []string) ([]manager.SandboxState, error) {
	states := make([]manager.SandboxState, 0, len(values))
	for _, s := range values {
		st := manager.SandboxState(s)
		if !st.Valid() {
			return nil, fmt.Errorf(i18n.T(i18n.Msg.Sandbox.InvalidState), s)
		}
		states = append(states, st)
	}
	return states, nil
}

// ParseKV splits on the first "=", so the value may contain further "=" characters.
func ParseKV(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf(i18n.T(i18n.Msg.Parse.ExpectedKeyValue), p)
		}
		out[k] = v
	}
	return out, nil
}

func ParseMetadata(pairs []string) (*map[string]string, error) {
	m, err := ParseKV(pairs)
	if err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, nil
	}
	return &m, nil
}

func StrFromPtr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SandboxJSON renders the sandbox as JSON without credentials (connectToken, tokenExpiration).
func SandboxJSON(sb *manager.Sandbox) map[string]any {
	data, err := json.Marshal(sb)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	delete(m, "connectToken")
	delete(m, "tokenExpiration")
	return m
}

// unsafeShellChar matches characters needing shell quoting (e2b's UNSAFE_SHELL_CHAR).
var unsafeShellChar = regexp.MustCompile(`[^\w@%+=:,./-]`)

// ShellQuote quotes one argument per POSIX rules.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if unsafeShellChar.MatchString(s) {
		return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
	}
	return s
}

// PipedStdin reports whether stdin is a pipe, socket or redirected file, not a terminal.
func PipedStdin() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeCharDevice != 0 {
		return false
	}
	return info.Mode()&(os.ModeNamedPipe|os.ModeSocket) != 0 || info.Mode().IsRegular()
}

// BuildRemoteCommand joins args for /bin/bash -c, POSIX-quoting all but a single argument.
func BuildRemoteCommand(args []string) (string, error) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return "", fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.MissingCommand))
	}
	if len(args) == 1 {
		return args[0], nil
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = ShellQuote(a)
	}
	return strings.Join(quoted, " "), nil
}

func MissingDomainError() error {
	return fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.MissingDomain))
}

// TerminalSessionOptions bundles one terminal session: connection info plus cwd, user, envs.
type TerminalSessionOptions struct {
	Sandbox *manager.Sandbox
	Cwd     string
	User    string
	Envs    map[string]string
	Probe   SandboxProbe
}

// RunTerminalSession opens the terminal for opts.Sandbox; a nil opts.Probe skips arbitration.
func RunTerminalSession(ctx context.Context, msgs io.Writer, in, out *os.File, opts TerminalSessionOptions) error {
	sb := opts.Sandbox
	if sb == nil || sb.Domain == nil || *sb.Domain == "" {
		return MissingDomainError()
	}
	if sb.ConnectToken == nil || *sb.ConnectToken == "" {
		return fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.MissingConnectToken))
	}
	pc, err := client.NewProcessClient(client.SandboxConnection{
		Domain:       *sb.Domain,
		SandboxID:    sb.SandboxID,
		ConnectToken: *sb.ConnectToken,
		User:         opts.User,
	}, nil)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(msgs, i18n.T(i18n.Msg.Sandbox.ConnectingTo)+"\n", sb.SandboxID)
	end, err := terminal.New(pc, in, out, opts.Cwd, opts.Envs).Run(ctx)
	if err != nil {
		return translateSessionError(ctx, msgs, sb.SandboxID, err, opts.Probe)
	}
	if end != nil && end.ExitCode != 0 {
		_, _ = fmt.Fprintf(msgs, i18n.T(i18n.Msg.Sandbox.RemoteShellExited)+"\n", end.ExitCode, end.Status)
	}
	_, _ = fmt.Fprintf(msgs, i18n.T(i18n.Msg.Sandbox.ClosingConnection)+"\n", sb.SandboxID)
	return nil
}

// SandboxProbe queries the Manager for a sandbox's state to arbitrate stream failures.
type SandboxProbe func(ctx context.Context, sandboxID string) (*manager.Sandbox, error)

// translateSessionError turns a cut stream into a notice when the sandbox is gone or paused.
func translateSessionError(ctx context.Context, msgs io.Writer, sandboxID string, err error, probe SandboxProbe) error {
	if err == nil || probe == nil {
		return err
	}
	var exitErr *ExitCodeError
	if errors.As(err, &exitErr) {
		return err
	}
	sb, probeErr := probe(ctx, sandboxID)
	if probeErr != nil {
		var apiErr *client.APIError
		if errors.As(probeErr, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			_, _ = fmt.Fprintf(msgs, i18n.T(i18n.Msg.Sandbox.SessionEndedSandboxGone)+"\n", sandboxID)
			return nil
		}
		return err
	}
	if sb != nil && sb.State == manager.Paused {
		_, _ = fmt.Fprintf(msgs, i18n.T(i18n.Msg.Sandbox.SessionEndedSandboxPaused)+"\n", sandboxID)
		return nil
	}
	return err
}

// execUnknownExitCode marks an unobservable remote result, distinct from any real exit code.
const execUnknownExitCode = 125

// translateExecError is translateSessionError for exec, which must not converge to exit 0.
func translateExecError(ctx context.Context, msgs io.Writer, sandboxID string, err error, probe SandboxProbe) error {
	translated := translateSessionError(ctx, msgs, sandboxID, err, probe)
	if translated == nil && err != nil {
		_, _ = fmt.Fprintf(msgs, i18n.T(i18n.Msg.Sandbox.ExecResultUnknown)+"\n", execUnknownExitCode)
		return &ExitCodeError{ExitCode: execUnknownExitCode}
	}
	return translated
}

// ExitCodeError carries an exit code to main without os.Exit; it is not printed to users.
type ExitCodeError struct {
	ExitCode int
}

func (e *ExitCodeError) Error() string {
	return fmt.Sprintf("exit status %d", e.ExitCode)
}

// ExecOptions bundles one exec session: output writers, piped stdin and stream arbitration.
type ExecOptions struct {
	Stdout    io.Writer
	Stderr    io.Writer
	Piped     bool
	SandboxID string
	Probe     SandboxProbe
}

// execEventHandler handles one event: start spawns forwarders, data is forwarded, end exits.
func execEventHandler(
	ctx context.Context, pc *client.ProcessClient, body *process.ProcessEvent, started *bool, opts ExecOptions,
) (int32, bool) {
	switch e := body.GetEvent().(type) {
	case *process.ProcessEvent_Start:
		pid := e.Start.GetPid()
		if *started {
			return 0, false
		}
		*started = true
		startSignalForwarder(ctx, pc, pid)
		if opts.Piped {
			go streamLocalStdin(ctx, pc, pid)
		}
	case *process.ProcessEvent_Data:
		writeProcessEventOutput(e.Data, opts.Stdout, opts.Stderr)
	case *process.ProcessEvent_End:
		if e.End.GetError() != "" {
			_, _ = fmt.Fprintln(opts.Stderr, e.End.GetError())
		}
		return e.End.GetExitCode(), true
	case *process.ProcessEvent_Keepalive:
	}
	return 0, false
}

// ExecForeground forwards output, waits for exit and returns the remote exit code as local.
func ExecForeground(ctx context.Context, pc *client.ProcessClient, stream *connect.ServerStreamForClient[process.StartResponse], opts ExecOptions) error {
	defer func() { _ = stream.Close() }()

	started := false
	ended := false
	exitCode := int32(0)
	for stream.Receive() {
		body := stream.Msg().GetEvent()
		if body == nil {
			continue
		}
		if code, done := execEventHandler(ctx, pc, body, &started, opts); done {
			exitCode = code
			ended = true
		}
	}
	if err := stream.Err(); err != nil {
		return translateExecError(ctx, opts.Stderr, opts.SandboxID, err, opts.Probe)
	}
	if !ended {
		// No end event: the exit code is unknown, so fail loudly instead of a silent exit 1.
		_, _ = fmt.Fprintf(opts.Stderr, i18n.T(i18n.Msg.Sandbox.ExecNoEndEvent)+"\n", execUnknownExitCode)
		return &ExitCodeError{ExitCode: execUnknownExitCode}
	}
	return &ExitCodeError{ExitCode: int(exitCode)}
}

// ExecBackground waits for the PID, forwards piped input, prints the PID and returns.
func ExecBackground(ctx context.Context, pc *client.ProcessClient, stream *connect.ServerStreamForClient[process.StartResponse], opts ExecOptions) error {
	var pid uint32
	for stream.Receive() {
		body := stream.Msg().GetEvent()
		if body == nil {
			continue
		}
		if e, ok := body.GetEvent().(*process.ProcessEvent_Start); ok {
			pid = e.Start.GetPid()
			break
		}
	}
	if err := stream.Err(); err != nil {
		return translateExecError(ctx, opts.Stderr, opts.SandboxID, err, opts.Probe)
	}
	if pid == 0 {
		return fmt.Errorf("%s", i18n.T(i18n.Msg.Sandbox.NoProcessID))
	}
	if opts.Piped {
		streamLocalStdin(ctx, pc, pid)
	}
	_ = stream.Close()
	_, _ = fmt.Fprintln(opts.Stderr, pid)
	return nil
}

// startSignalForwarder maps local SIGINT/SIGTERM to a remote SIGKILL, ending the stream.
func startSignalForwarder(ctx context.Context, pc *client.ProcessClient, pid uint32) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		defer signal.Stop(sigCh)
		select {
		case <-sigCh:
			killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = pc.SendSignal(killCtx, pid, process.Signal_SIGNAL_SIGKILL)
		case <-ctx.Done():
		}
	}()
}

// streamLocalStdin forwards piped stdin in 64KB chunks and sends CloseStdin after EOF.
func streamLocalStdin(ctx context.Context, pc *client.ProcessClient, pid uint32) {
	buf := make([]byte, 64*1024)
	for {
		n, readErr := os.Stdin.Read(buf)
		if n > 0 && !sendStdinChunk(ctx, pc, pid, buf[:n]) {
			return
		}
		if readErr != nil {
			break
		}
	}
	if err := pc.CloseStdin(ctx, pid); err != nil && !client.IsNotFound(err) {
		_, _ = fmt.Fprintf(os.Stderr, i18n.T(i18n.Msg.Sandbox.CloseStdinFailed)+"\n", err)
	}
}

// sendStdinChunk forwards one chunk; false means forwarding must stop (process gone or failed).
func sendStdinChunk(ctx context.Context, pc *client.ProcessClient, pid uint32, chunk []byte) bool {
	err := pc.SendInput(ctx, pid, chunk)
	if err == nil {
		return true
	}
	if client.IsNotFound(err) {
		_, _ = fmt.Fprintln(os.Stderr, i18n.T(i18n.Msg.Sandbox.StdinAfterExit))
	} else {
		_, _ = fmt.Fprintf(os.Stderr, i18n.T(i18n.Msg.Sandbox.StdinForwardFailed)+"\n", err)
	}
	return false
}

func writeProcessEventOutput(data *process.ProcessEvent_DataEvent, stdout, stderr io.Writer) {
	if data == nil {
		return
	}
	switch out := data.GetOutput().(type) {
	case *process.ProcessEvent_DataEvent_Stdout:
		_, _ = stdout.Write(out.Stdout)
	case *process.ProcessEvent_DataEvent_Stderr:
		_, _ = stderr.Write(out.Stderr)
	case *process.ProcessEvent_DataEvent_Pty:
		_, _ = stdout.Write(out.Pty)
	}
}
