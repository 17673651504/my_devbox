/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/huaweicloud/devspace-devbox/cli/internal/mask"
)

// maxLoggedBody bounds body bytes written to the debug log; larger bodies still pass through.
const maxLoggedBody = 2048

// maxBodyForLog bounds the body size buffered for logging; larger bodies log a placeholder.
const maxBodyForLog = 1 << 20 // 1 MiB

// loggingTransport logs API traffic at debug level for -v; the API key is never logged in clear.
type loggingTransport struct {
	base http.RoundTripper
}

// debugEnabled reports whether debug logging is on for ctx; both transports skip work otherwise.
func debugEnabled(ctx context.Context) bool {
	return slog.Default().Enabled(ctx, slog.LevelDebug)
}

// requestBaseAttrs returns the method and URL attributes shared by every request/response log.
func requestBaseAttrs(req *http.Request) []any {
	return []any{"method", req.Method, "url", req.URL.String()}
}

// apiKeyAttr returns the masked API key attribute; the key is never logged in clear.
func apiKeyAttr(req *http.Request) []any {
	if key := req.Header.Get(headerAPIKey); key != "" {
		return []any{"x_api_key", mask.Key(key)}
	}
	return nil
}

func (t *loggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	t.logRequest(req)
	resp, err := t.base.RoundTrip(req)
	t.logResponse(req, resp, start, err)
	return resp, err
}

// logRequest buffers small bodies so the round trip still sees the full payload.
func (t *loggingTransport) logRequest(req *http.Request) {
	if !debugEnabled(req.Context()) {
		return
	}
	attrs := requestBaseAttrs(req)
	attrs = append(attrs, requestBodyAttrs(req, fmt.Sprintf("<omitted: %d bytes>", req.ContentLength))...)
	attrs = append(attrs, apiKeyAttr(req)...)
	slog.DebugContext(req.Context(), "devbox api request", attrs...)
}

// logResponse buffers small bodies so the caller still sees the full payload.
func (t *loggingTransport) logResponse(req *http.Request, resp *http.Response, start time.Time, err error) {
	if !debugEnabled(req.Context()) {
		return
	}
	attrs := append(requestBaseAttrs(req), "elapsed_ms", time.Since(start).Milliseconds())
	attrs = append(attrs, apiKeyAttr(req)...)
	if err != nil {
		slog.DebugContext(req.Context(), "devbox api request failed", append(attrs, "error", err)...)
		return
	}

	if resp.Body != nil && resp.ContentLength <= maxBodyForLog {
		var preview string
		var readErr error
		resp.Body, preview, readErr = bufferBodyPrefix(resp.Body, maxBodyForLog)
		if readErr != nil {
			attrs = append(attrs, "body", fmt.Sprintf("<unreadable: %v>", readErr))
		} else if preview != "" {
			attrs = append(attrs, "body", preview)
		}
	} else if resp.Body != nil {
		attrs = append(attrs, "body", fmt.Sprintf("<omitted: %d bytes>", resp.ContentLength))
	}

	slog.DebugContext(req.Context(), "devbox api response",
		append(attrs,
			"status", resp.StatusCode,
			"content_length", resp.ContentLength,
		)...)
}

// bufferBodyPrefix reads at most limit bytes of body for the log and returns a body that replays
// them before the remaining stream, so the caller still sees the full payload.
func bufferBodyPrefix(body io.ReadCloser, limit int64) (io.ReadCloser, string, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit))
	restored := &prefixedReadCloser{
		Reader:   io.MultiReader(bytes.NewReader(data), body),
		original: body,
	}
	if len(data) == 0 {
		return restored, "", err
	}
	return restored, bodyPreview(data), err
}

// prefixedReadCloser prepends the buffered prefix and delegates Close to the original body.
type prefixedReadCloser struct {
	io.Reader // MultiReader(buffered prefix, original body)
	original  io.ReadCloser
}

func (p *prefixedReadCloser) Close() error {
	return p.original.Close()
}

// bodyPreview masks credential fields and bounds body bytes for the debug log.
func bodyPreview(data []byte) string {
	return truncateBody(maskSensitiveKeys(string(data)), len(data))
}

// requestBodyAttrs returns the "body" attribute for a request, buffering small bodies so the
// round trip still sees the full payload. Bodies of unknown length or above maxBodyForLog are
// never read; they are logged as unreadBody instead, or skipped when unreadBody is empty.
func requestBodyAttrs(req *http.Request, unreadBody string) []any {
	if req.Body == nil {
		return nil
	}
	if req.ContentLength >= 0 && req.ContentLength <= maxBodyForLog {
		if data, err := io.ReadAll(req.Body); err == nil {
			_ = req.Body.Close()
			req.Body = io.NopCloser(bytes.NewReader(data))
			if len(data) > 0 {
				// Bodies may carry env credentials: mask sensitive keys before logging.
				return []any{"body", bodyPreview(data)}
			}
			return nil
		}
	}
	if unreadBody == "" {
		return nil
	}
	return []any{"body", unreadBody}
}

func truncateBody(body string, total int) string {
	if len(body) > maxLoggedBody {
		return body[:maxLoggedBody] + fmt.Sprintf("... (%d bytes total)", total)
	}
	return body
}

// sensitiveBodyKeys lists the JSON credential fields masked before any body reaches the log.
var sensitiveBodyKeys = map[string]struct{}{
	"connectToken":    {},
	"envdAccessToken": {},
}

// maskSensitiveKeys masks credential fields inside a JSON body; non-JSON bodies pass through.
func maskSensitiveKeys(body string) string {
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return body
	}
	out, err := json.Marshal(maskJSONValue(v))
	if err != nil {
		return body
	}
	return string(out)
}

func maskJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return maskJSONMap(t)
	case []any:
		for i, item := range t {
			t[i] = maskJSONValue(item)
		}
		return t
	default:
		return v
	}
}

func maskJSONMap(m map[string]any) map[string]any {
	for k, item := range m {
		if _, sensitive := sensitiveBodyKeys[k]; sensitive {
			if s, ok := item.(string); ok && s != "" {
				m[k] = mask.Key(s)
			}
			continue
		}
		m[k] = maskJSONValue(item)
	}
	return m
}
