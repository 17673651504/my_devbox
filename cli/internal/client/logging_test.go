/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package client

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/huaweicloud/devspace-devbox/cli/internal/mask"
)

func TestLoggingTransportReplaysBufferedBodies(t *testing.T) {
	var buf strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	const payload = `{"sandboxID":"abc"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Echo the request body so the test proves the server still saw it intact.
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	transport := &loggingTransport{base: http.DefaultTransport}
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/sandboxes", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != payload {
		t.Fatalf("response body must be replayed intact, got %q", body)
	}
	if n := strings.Count(buf.String(), "body="); n != 2 {
		t.Fatalf("request and response bodies must both be logged, got %d body attrs: %s", n, buf.String())
	}
}

func TestMaskSensitiveKeys(t *testing.T) {
	token := "eyJhbGciOiJIUzI1NiJ9.secret.signature"
	masked := mask.Key(token)

	obj := maskSensitiveKeys(`{"sandboxID":"abc","connectToken":"` + token + `"}`)
	if strings.Contains(obj, token) {
		t.Fatal("object body must not contain the clear connect token")
	}
	if !strings.Contains(obj, masked) {
		t.Fatalf("object body must contain the masked token %q, got %s", masked, obj)
	}
	if !strings.Contains(obj, `"sandboxID":"abc"`) {
		t.Fatal("non-sensitive fields must stay unchanged")
	}

	arr := maskSensitiveKeys(`[{"connectToken":"` + token + `"},{"envdAccessToken":"` + token + `"}]`)
	if strings.Contains(arr, token) {
		t.Fatal("array body must not contain the clear token")
	}
	if strings.Count(arr, masked) != 2 {
		t.Fatalf("both array items must be masked with %q, got %s", masked, arr)
	}

	raw := `<html>service unavailable</html>`
	if got := maskSensitiveKeys(raw); got != raw {
		t.Fatalf("non-JSON body must be unchanged, got %s", got)
	}

	num := maskSensitiveKeys(`{"connectToken":123}`)
	if num != `{"connectToken":123}` {
		t.Fatalf("non-string sensitive value must stay unchanged, got %s", num)
	}
}
