/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package client

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// envdRelayCookie is the relay JWT cookie; only its presence and length are ever logged.
const envdRelayCookie = "relay_token"

const (
	statusOKMin = 200
	statusOKMax = 299
)

// maxLoggedErrorBody bounds the non-2xx body prefix captured for the log.
const maxLoggedErrorBody = 4096

// envdLoggingTransport logs envd traffic at debug level; 2xx streams are never buffered.
type envdLoggingTransport struct {
	base http.RoundTripper
}

// requestLogAttrs logs auth user, relay token presence and a body preview (streams are not read).
func requestLogAttrs(req *http.Request) []any {
	attrs := requestBaseAttrs(req)
	if user, ok := basicAuthUser(req.Header.Get("Authorization")); ok {
		attrs = append(attrs, "auth_user", user)
	}
	if cookie, err := req.Cookie(envdRelayCookie); err == nil {
		attrs = append(attrs, "relay_token", fmt.Sprintf("present(len=%d)", len(cookie.Value)))
	}
	return append(attrs, requestBodyAttrs(req, "<streaming>")...)
}

// logErrorResponse logs a bounded non-2xx prefix and prepends it back to the body.
func logErrorResponse(resp *http.Response, rattrs []any) []any {
	if resp.Body == nil {
		return rattrs
	}
	body, preview, _ := bufferBodyPrefix(resp.Body, maxLoggedErrorBody)
	resp.Body = body
	if preview != "" {
		rattrs = append(rattrs, "body", preview)
	}
	return rattrs
}

func (t *envdLoggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Quiet requests (PTY keystrokes/resizes) skip the log: one pair per keystroke would flood -v.
	if req.Context().Value(quietKey{}) != nil || !debugEnabled(req.Context()) {
		return t.base.RoundTrip(req)
	}

	slog.DebugContext(req.Context(), "devbox envd request", requestLogAttrs(req)...)

	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	if !debugEnabled(req.Context()) {
		return resp, err
	}

	rattrs := append(requestBaseAttrs(req), "elapsed_ms", time.Since(start).Milliseconds())
	if err != nil {
		slog.DebugContext(req.Context(), "devbox envd request failed", append(rattrs, "error", err)...)
		return resp, err
	}
	rattrs = append(rattrs,
		"status", resp.StatusCode,
		"content_type", resp.Header.Get("Content-Type"),
	)
	// Buffer non-2xx bodies; a 2xx stream only ends at EOF, so buffering would stall the session.
	if resp.StatusCode < statusOKMin || resp.StatusCode > statusOKMax {
		rattrs = logErrorResponse(resp, rattrs)
	} else {
		rattrs = append(rattrs, "body", "<stream>")
	}
	slog.DebugContext(req.Context(), "devbox envd response", rattrs...)
	return resp, nil
}

// basicAuthUser decodes "Basic base64(user:pass)" and returns the user (password is empty).
func basicAuthUser(header string) (string, bool) {
	const prefix = "Basic "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(prefix):]))
	if err != nil {
		return "", false
	}
	user, _, _ := strings.Cut(string(decoded), ":")
	return user, user != ""
}
