/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

func TestAPIErrorIsUnauthorized(t *testing.T) {
	err := &APIError{StatusCode: http.StatusUnauthorized, Message: "bad key"}
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatal("401 APIError must match ErrUnauthorized via errors.Is")
	}

	err = &APIError{StatusCode: http.StatusForbidden, Message: "no"}
	if errors.Is(err, ErrUnauthorized) {
		t.Fatal("non-401 APIError must not match ErrUnauthorized")
	}

	if !matchesUnauthorized(ErrUnauthorized) {
		t.Fatal("ErrUnauthorized itself must match")
	}
}

func matchesUnauthorized(err error) bool {
	return errors.Is(err, ErrUnauthorized)
}

// TestUserAgentInjected covers the Manager User-Agent and the header-free key check.
func TestUserAgentInjected(t *testing.T) {
	UserAgent = "devbox-cli/0.1.0-release"

	var gotAPI, gotCheck string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == DefaultCheckPath {
			gotCheck = r.Header.Get("User-Agent")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		gotAPI = r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c, err := New(srv.URL, "", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.manager.ListTemplatesWithResponse(context.Background()); err != nil {
		t.Fatalf("ListTemplates: %v", err)
	}
	if gotAPI != "devbox-cli/0.1.0-release" {
		t.Fatalf("API User-Agent = %q, want %q", gotAPI, "devbox-cli/0.1.0-release")
	}

	if err := VerifyAPIKey(context.Background(), srv.URL, "devbox_key"); err != nil {
		t.Fatalf("VerifyAPIKey: %v", err)
	}
	if strings.HasPrefix(gotCheck, "devbox-cli/") {
		t.Fatalf("check request must not carry the devbox-cli User-Agent, got %q", gotCheck)
	}
}

// TestCheckStatusUpgradeRequired covers the 426 mapping: server message and localized hint.
func TestCheckStatusUpgradeRequired(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusUpgradeRequired}

	err := checkStatus(resp, []byte(`{"message":"minimum version 0.2.0"}`))
	var ue *UpgradeRequiredError
	if !errors.As(err, &ue) {
		t.Fatalf("426 must map to UpgradeRequiredError, got %T", err)
	}
	if ue.Message != "minimum version 0.2.0" {
		t.Fatalf("Message = %q, want the server message", ue.Message)
	}
	for _, want := range []string{"minimum version 0.2.0", "Update:", "OBS", "GitCode", "GitHub"} {
		if !strings.Contains(ue.Error(), want) {
			t.Fatalf("Error() = %q, want it to contain %q", ue.Error(), want)
		}
	}
	wantCmd := "curl -fsSL"
	if runtime.GOOS == "windows" {
		wantCmd = "irm "
	}
	if !strings.Contains(ue.Error(), wantCmd) {
		t.Fatalf("Error() = %q, want it to contain %q", ue.Error(), wantCmd)
	}

	err = checkStatus(resp, []byte("not json"))
	if !errors.As(err, &ue) {
		t.Fatalf("426 must map to UpgradeRequiredError, got %T", err)
	}
	if !strings.Contains(ue.Error(), i18n.T(i18n.Msg.Client.UpgradeRequired)) {
		t.Fatalf("Error() = %q, want the localized hint", ue.Error())
	}
}
