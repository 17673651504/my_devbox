/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package terminal wires the local terminal to a sandbox PTY, like an SSH session.
package terminal

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/term"

	"github.com/huaweicloud/devspace-devbox/cli/api/grpc/process"
	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
)

// maxStartAttempts bounds StartPTY retries when the shell exits with no output (paused wake-up).
const maxStartAttempts = 3

const (
	defaultCols        = 80
	defaultRows        = 24
	pumpInterval       = 10 * time.Millisecond
	resizePollInterval = 500 * time.Millisecond
	flushGracePeriod   = 100 * time.Millisecond
)

// enableVT turns on ANSI escape processing on out; a no-op on Unix, overridden on Windows.
var enableVT = func(f *os.File) error { return nil }

// Session runs one interactive terminal against a sandbox PTY.
type Session struct {
	pc   *client.ProcessClient
	in   *os.File
	out  *os.File
	cwd  string
	envs map[string]string

	sawOutput atomic.Bool

	// mu guards oldState, restored by both the signal goroutine and the caller.
	mu       sync.Mutex
	oldState *term.State
}

// New wires a Session to pc and the local files; an empty cwd uses the sandbox default dir.
func New(pc *client.ProcessClient, in, out *os.File, cwd string, envs map[string]string) *Session {
	return &Session{pc: pc, in: in, out: out, cwd: cwd, envs: envs}
}

// Run pumps the remote shell until it exits or ctx is done; the terminal is always restored.
func (s *Session) Run(ctx context.Context) (*process.ProcessEvent_EndEvent, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if term.IsTerminal(int(s.in.Fd())) {
		if old, err := term.MakeRaw(int(s.in.Fd())); err == nil {
			s.mu.Lock()
			s.oldState = old
			s.mu.Unlock()
			defer s.restoreTerm()
			_ = enableVT(s.out)
		}
	}

	// Restore the terminal on SIGTERM/SIGHUP or console close; in raw mode Ctrl+C goes to the PTY.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-sigCh:
			s.restoreTerm()
			cancel()
		case <-ctx.Done():
		}
	}()

	cols, rows := defaultCols, defaultRows
	if w, h, err := term.GetSize(int(s.out.Fd())); err == nil && w > 0 && h > 0 {
		cols, rows = w, h
	}

	for attempt := 1; ; attempt++ {
		s.sawOutput.Store(false)
		end, err := s.runOnce(ctx, cols, rows)
		if err != nil && !s.sawOutput.Load() && attempt < maxStartAttempts {
			// Retry transport errors before any output (eg. a transient gateway error while waking up).
			time.Sleep(time.Second)
			continue
		}
		if err != nil {
			return nil, err
		}
		if end != nil && !s.sawOutput.Load() && attempt < maxStartAttempts {
			// The shell exited without output: the sandbox may still be waking up (autoResume).
			time.Sleep(time.Second)
			continue
		}
		return end, nil
	}
}

// restoreTerm returns the terminal to cooked mode; concurrent and repeatable (first call wins).
func (s *Session) restoreTerm() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.oldState != nil {
		_ = term.Restore(int(s.in.Fd()), s.oldState)
		s.oldState = nil
	}
}

// ptyConfig builds the remote shell: interactive login bash with TERM=xterm-256color.
func (s *Session) ptyConfig() *process.ProcessConfig {
	envs := s.envs
	if envs == nil {
		envs = map[string]string{}
	}
	if _, ok := envs["TERM"]; !ok {
		envs["TERM"] = "xterm-256color"
	}
	cfg := &process.ProcessConfig{
		Cmd:  "/bin/bash",
		Args: []string{"-i", "-l"},
		Envs: envs,
	}
	if s.cwd != "" {
		cfg.Cwd = &s.cwd
	}
	return cfg
}

// runOnce starts one PTY stream and pumps I/O until it ends.
func (s *Session) runOnce(ctx context.Context, cols, rows int) (*process.ProcessEvent_EndEvent, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	endCh := make(chan *process.ProcessEvent_EndEvent, 1)

	stream, err := s.pc.StartPTY(ctx, s.ptyConfig(), cols, rows)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()

	var pid atomic.Uint32

	go s.pumpPTYOutput(cancel, stream, errCh, endCh, &pid)
	go s.pumpPTYInput(ctx, cancel, errCh, &pid)
	go s.pollPTYResize(ctx, &pid, cols, rows)

	<-ctx.Done()
	// Grace period so pending remote output flushes before the terminal restore.
	time.Sleep(flushGracePeriod)

	select {
	case err := <-errCh:
		return nil, err
	case end := <-endCh:
		return end, nil
	default:
		return nil, nil
	}
}

// pumpPTYOutput renders remote PTY output until the process ends.
func (s *Session) pumpPTYOutput(cancel context.CancelFunc, stream *connect.ServerStreamForClient[process.StartResponse], errCh chan<- error, endCh chan<- *process.ProcessEvent_EndEvent, pid *atomic.Uint32) {
	for stream.Receive() {
		ev := stream.Msg().GetEvent()
		if ev == nil {
			continue
		}
		switch e := ev.GetEvent().(type) {
		case *process.ProcessEvent_Start:
			pid.Store(e.Start.GetPid())
		case *process.ProcessEvent_Data:
			if !s.renderPTYOutput(cancel, errCh, ptyOutputFrame(e.Data)) {
				return
			}
		case *process.ProcessEvent_End:
			endCh <- e.End
			cancel()
			return
		default:
		}
	}
	if err := stream.Err(); err != nil {
		errCh <- err
	}
	cancel()
}

func ptyOutputFrame(data *process.ProcessEvent_DataEvent) []byte {
	out := data.GetPty()
	if len(out) == 0 {
		out = data.GetStdout()
	}
	if len(out) == 0 {
		out = data.GetStderr()
	}
	return out
}

// renderPTYOutput writes one PTY frame; false means the session must stop.
func (s *Session) renderPTYOutput(cancel context.CancelFunc, errCh chan<- error, data []byte) bool {
	if len(data) == 0 {
		return true
	}
	// Only real output counts: an empty Data frame must not suppress the Run retry.
	s.sawOutput.Store(true)
	if _, err := s.out.Write(data); err != nil {
		errCh <- err
		cancel()
		return false
	}
	return true
}

// pumpPTYInput forwards keystrokes once the PID is known; send errors end the session.
func (s *Session) pumpPTYInput(ctx context.Context, cancel context.CancelFunc, errCh chan<- error, pid *atomic.Uint32) {
	for pid.Load() == 0 {
		if ctx.Err() != nil {
			return
		}
		time.Sleep(pumpInterval)
	}
	buf := make([]byte, 512)
	for {
		n, err := s.in.Read(buf)
		if n > 0 {
			if serr := s.pc.SendPtyInput(ctx, pid.Load(), buf[:n]); serr != nil {
				errCh <- serr
				cancel()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// pollPTYResize keeps the remote PTY size in sync; Windows has no SIGWINCH, so it polls.
func (s *Session) pollPTYResize(ctx context.Context, pid *atomic.Uint32, cols, rows int) {
	for pid.Load() == 0 {
		if ctx.Err() != nil {
			return
		}
		time.Sleep(pumpInterval)
	}
	lastCols, lastRows := cols, rows
	ticker := time.NewTicker(resizePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.applyPTYResize(ctx, pid, &lastCols, &lastRows) {
				return
			}
		}
	}
}

// applyPTYResize updates the remote PTY on a size change; false stops polling.
func (s *Session) applyPTYResize(ctx context.Context, pid *atomic.Uint32, lastCols, lastRows *int) bool {
	w, h, err := term.GetSize(int(s.out.Fd()))
	if err != nil || w <= 0 || h <= 0 || (w == *lastCols && h == *lastRows) {
		return true
	}
	*lastCols, *lastRows = w, h
	return s.pc.UpdateSize(ctx, pid.Load(), w, h) == nil
}
