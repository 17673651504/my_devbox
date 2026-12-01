/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// startTestSession starts a session and closes it with t; the browser opener is stubbed.
func startTestSession(t *testing.T) *LoginSession {
	t.Helper()

	prevOpen := openBrowser
	openBrowser = func(string) error { return nil }
	t.Cleanup(func() { openBrowser = prevOpen })

	session, err := StartLogin("https://devstation.connect.huaweicloud.com")
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	t.Cleanup(session.Close)
	return session
}

func TestStartLoginWithCallback(t *testing.T) {
	session := startTestSession(t)

	if !strings.Contains(session.URL, "origin=devbox") {
		t.Errorf("login URL should carry the origin param: %s", session.URL)
	}

	u, err := url.Parse(session.URL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	port := u.Query().Get("callback")
	if port == "" {
		t.Fatalf("login URL missing callback port: %s", session.URL)
	}

	postCallback(t, port, "https://devstation.connect.huaweicloud.com",
		`{"apiKey":"callback-key-42","userName":"tester","userId":"u-1"}`)

	cred, ui, err := session.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if cred.APIKey != "callback-key-42" {
		t.Fatalf("expected callback-key-42, got %q", cred.APIKey)
	}
	if ui == nil || ui.UserName != "tester" || ui.UserID != "u-1" {
		t.Fatalf("expected user info from the callback, got %+v", ui)
	}
}

func TestStartLoginRejectsMissingKey(t *testing.T) {
	session := startTestSession(t)

	u, err := url.Parse(session.URL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	port := u.Query().Get("callback")

	status := postCallback(t, port, "https://devstation.connect.huaweicloud.com",
		`{"error_code":"E1"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing key, got %d", status)
	}
}

// postCallback posts body with the given Origin header ("" omits it), returning the status.
func postCallback(t *testing.T, port, origin, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+port+"/",
		strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post callback: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// TestStartLoginRejectsForeignOrigin verifies the callback fails closed on a foreign origin.
func TestStartLoginRejectsForeignOrigin(t *testing.T) {
	cases := []struct {
		name   string
		origin string
	}{
		{"mismatched origin", "https://evil.example.com"},
		{"missing origin", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := startTestSession(t)

			u, err := url.Parse(session.URL)
			if err != nil {
				t.Fatalf("parse login URL: %v", err)
			}
			port := u.Query().Get("callback")
			status := postCallback(t, port, tc.origin,
				`{"apiKey":"planted-key","userName":"evil","userId":"e-1"}`)
			if status != http.StatusForbidden {
				t.Fatalf("expected 403, got %d", status)
			}

			// The wait must not be satisfied by the rejected callback.
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if _, _, err := session.Wait(ctx); err == nil {
				t.Fatal("Wait must not succeed for a rejected callback")
			}
		})
	}
}

// The devstation login page nests the payload under "result".
func TestStartLoginWithNestedResult(t *testing.T) {
	session := startTestSession(t)

	u, err := url.Parse(session.URL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	port := u.Query().Get("callback")
	postCallback(t, port, "https://devstation.connect.huaweicloud.com",
		`{"error_code":"0000","error_msg":"success",`+
			`"result":{"apiKey":"nested-key-9","userName":"hw067826022","userId":"u-2"}}`)

	cred, ui, err := session.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if cred.APIKey != "nested-key-9" {
		t.Fatalf("expected nested-key-9, got %q", cred.APIKey)
	}
	if ui == nil || ui.UserName != "hw067826022" || ui.UserID != "u-2" {
		t.Fatalf("expected user info lifted from result, got %+v", ui)
	}
}

func TestCallbackDebugLogging(t *testing.T) {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))

	session := startTestSession(t)

	u, err := url.Parse(session.URL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	port := u.Query().Get("callback")
	postCallback(t, port, "https://devstation.connect.huaweicloud.com",
		`{"apiKey":"callback-key-42","userName":"tester","userId":"u-1"}`)

	cred, ui, err := session.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if cred.APIKey != "callback-key-42" {
		t.Fatalf("wait: key=%q, want callback-key-42", cred.APIKey)
	}
	if ui == nil || ui.UserName != "tester" {
		t.Fatalf("expected user info from the callback, got %+v", ui)
	}
}

func TestLoginPageURL(t *testing.T) {
	got := loginPageURL("https://devstation.connect.huaweicloud.com/", 12345)
	for _, want := range []string{
		"https://devstation.connect.huaweicloud.com/space/devbridge/redirect",
		"origin=devbox",
		"callback=12345",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("loginPageURL = %q, want to contain %q", got, want)
		}
	}
	if !strings.Contains(got, "language=") {
		t.Fatalf("loginPageURL = %q, want language param", got)
	}
}

func TestSystemLang(t *testing.T) {
	lang := systemLang()
	if lang != "zh-cn" && lang != "en-us" {
		t.Fatalf("systemLang = %q, want zh-cn or en-us", lang)
	}
}

func TestLangFromLocale(t *testing.T) {
	cases := map[string]string{
		"zh_CN.UTF-8": "zh-cn",
		"ZH-cn":       "zh-cn",
		"zh-Hans-CN":  "zh-cn",
		"en_US.UTF-8": "en-us",
		"en-US":       "en-us",
		"ja_JP.UTF-8": "",
		"":            "",
	}
	for locale, want := range cases {
		if got := langFromLocale(locale); got != want {
			t.Fatalf("langFromLocale(%q) = %q, want %q", locale, got, want)
		}
	}
}

func TestSystemLangEnvPrecedence(t *testing.T) {
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LANG", "zh_CN.UTF-8")
	if got := systemLang(); got != "zh-cn" {
		t.Fatalf("systemLang with LANG=zh_CN = %q, want zh-cn", got)
	}

	// LC_ALL outranks LANG.
	t.Setenv("LC_ALL", "en_US.UTF-8")
	if got := systemLang(); got != "en-us" {
		t.Fatalf("systemLang with LC_ALL=en_US = %q, want en-us", got)
	}
}
