package client

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/huaweicloud/devspace-devbox/cli/api/grpc/process"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

// defaultEnvdPort is the envd port baked into sandbox domains and the relay default.
const defaultEnvdPort = 49983

// relayTokenCookie is the cookie name expected by the sandbox relay gateway.
const relayTokenCookie = "relay_token"

// relayInterceptor attaches the relay cookie, sandbox headers and user to process requests.
type relayInterceptor struct {
	sandboxID    string
	connectToken string
	sandboxPort  int
	user         string
}

func (i *relayInterceptor) attach(h http.Header) {
	h.Set("Cookie", relayTokenCookie+"="+i.connectToken)
	h.Set("E2B-Sandbox-Id", i.sandboxID)
	h.Set("E2B-Sandbox-Port", strconv.Itoa(i.sandboxPort))
	if i.user != "" {
		// Basic auth carries only the username; the password stays empty.
		encoded := base64.StdEncoding.EncodeToString([]byte(i.user + ":"))
		h.Set("Authorization", "Basic "+encoded)
	}
}

func (i *relayInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		i.attach(req.Header())
		return next(ctx, req)
	}
}

func (i *relayInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		i.attach(conn.RequestHeader())
		return conn
	}
}

func (i *relayInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// ProcessClient talks to the sandbox envd process service; http.Client must have no global timeout.
type ProcessClient struct {
	rpc process.ProcessClient
}

// SandboxConnection describes how to reach one sandbox's envd data plane.
type SandboxConnection struct {
	// Domain is the relay domain embedding the envd port (eg. https://<tunnel>-49983.host).
	Domain string
	// SandboxID identifies the sandbox on the relay gateway.
	SandboxID string
	// ConnectToken is the relay credential sent as the relay_token cookie.
	ConnectToken string
	// User selects the sandbox user via HTTP Basic auth; empty means the sandbox default.
	User string
}

// NewProcessClient builds a client for conn's domain and logs traffic at debug level.
func NewProcessClient(conn SandboxConnection, httpClient *http.Client) (*ProcessClient, error) {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	if httpClient.Transport == nil {
		httpClient.Transport = http.DefaultTransport
	}
	// Wrap only once, or reusing the same http.Client duplicates debug log lines.
	if _, ok := httpClient.Transport.(*envdLoggingTransport); !ok {
		httpClient.Transport = &envdLoggingTransport{base: httpClient.Transport}
	}
	u, err := url.Parse(conn.Domain)
	if err != nil {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.InvalidSandboxDomain), conn.Domain, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.InvalidDomainScheme), conn.Domain)
	}
	rpc := process.NewProcessClient(
		httpClient,
		conn.Domain,
		connect.WithInterceptors(&relayInterceptor{
			sandboxID:    conn.SandboxID,
			connectToken: conn.ConnectToken,
			sandboxPort:  envdPortFromDomain(u),
			user:         conn.User,
		}),
		// JSON codec: matches the processes API docs, keeps -v bodies readable, accepted by envd.
		connect.WithProtoJSON(),
	)
	return &ProcessClient{rpc: rpc}, nil
}

// envdPortFromDomain parses <tunnelId>-<port>.host, splitting on the last hyphen.
func envdPortFromDomain(u *url.URL) int {
	labels := strings.Split(u.Hostname(), ".")
	if len(labels) == 0 {
		return defaultEnvdPort
	}
	label := labels[0]
	if idx := strings.LastIndex(label, "-"); idx >= 0 {
		if n, err := strconv.Atoi(label[idx+1:]); err == nil && n > 0 {
			return n
		}
	}
	return defaultEnvdPort
}

// Start starts a process and returns its event stream, ending on exit or cancellation.
func (p *ProcessClient) Start(ctx context.Context, cfg *process.ProcessConfig, stdin bool) (*connect.ServerStreamForClient[process.StartResponse], error) {
	req := connect.NewRequest(&process.StartRequest{
		Process: cfg,
		Stdin:   &stdin,
	})
	return p.rpc.Start(ctx, req)
}

// StartPTY starts an interactive shell with a PTY of the given size.
func (p *ProcessClient) StartPTY(ctx context.Context, cfg *process.ProcessConfig, cols, rows int) (*connect.ServerStreamForClient[process.StartResponse], error) {
	stdin := true
	req := connect.NewRequest(&process.StartRequest{
		Process: cfg,
		Stdin:   &stdin,
		Pty:     &process.PTY{Size: &process.PTY_Size{Cols: uint32(cols), Rows: uint32(rows)}},
	})
	return p.rpc.Start(ctx, req)
}

// quietKey marks the context of requests that must stay out of the debug log.
type quietKey struct{}

// quietContext keeps envd traffic out of the debug log (PTY sends one request per keystroke).
func quietContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, quietKey{}, true)
}

func (p *ProcessClient) SendPtyInput(ctx context.Context, pid uint32, data []byte) error {
	ctx = quietContext(ctx)
	_, err := p.rpc.SendInput(ctx, connect.NewRequest(&process.SendInputRequest{
		Process: &process.ProcessSelector{
			Selector: &process.ProcessSelector_Pid{Pid: pid},
		},
		Input: &process.ProcessInput{
			Input: &process.ProcessInput_Pty{Pty: data},
		},
	}))
	return err
}

func (p *ProcessClient) UpdateSize(ctx context.Context, pid uint32, cols, rows int) error {
	ctx = quietContext(ctx)
	_, err := p.rpc.Update(ctx, connect.NewRequest(&process.UpdateRequest{
		Process: &process.ProcessSelector{
			Selector: &process.ProcessSelector_Pid{Pid: pid},
		},
		Pty: &process.PTY{Size: &process.PTY_Size{Cols: uint32(cols), Rows: uint32(rows)}},
	}))
	return err
}

func (p *ProcessClient) SendInput(ctx context.Context, pid uint32, data []byte) error {
	_, err := p.rpc.SendInput(ctx, connect.NewRequest(&process.SendInputRequest{
		Process: &process.ProcessSelector{
			Selector: &process.ProcessSelector_Pid{Pid: pid},
		},
		Input: &process.ProcessInput{
			Input: &process.ProcessInput_Stdin{Stdin: data},
		},
	}))
	return err
}

// CloseStdin signals EOF to a non-PTY process so it can consume its input.
func (p *ProcessClient) CloseStdin(ctx context.Context, pid uint32) error {
	_, err := p.rpc.CloseStdin(ctx, connect.NewRequest(&process.CloseStdinRequest{
		Process: &process.ProcessSelector{
			Selector: &process.ProcessSelector_Pid{Pid: pid},
		},
	}))
	return err
}

func (p *ProcessClient) SendSignal(ctx context.Context, pid uint32, sig process.Signal) error {
	_, err := p.rpc.SendSignal(ctx, connect.NewRequest(&process.SendSignalRequest{
		Process: &process.ProcessSelector{
			Selector: &process.ProcessSelector_Pid{Pid: pid},
		},
		Signal: sig,
	}))
	return err
}

// IsNotFound reports whether err is an envd not_found error (eg. the process already exited).
func IsNotFound(err error) bool {
	return connect.CodeOf(err) == connect.CodeNotFound
}
