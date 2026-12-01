/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package auth stores credentials (keyring first, config fallback), validates them and logs in.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cli/browser"

	"github.com/huaweicloud/devspace-devbox/cli/internal/config"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
	"github.com/huaweicloud/devspace-devbox/cli/internal/mask"
)

const (
	// CredentialName is the keyring service name and the error sentinel scope.
	CredentialName = "DEVBOX"

	// LoginTimeout bounds how long [*LoginSession.Wait] blocks for the browser callback.
	LoginTimeout = 5 * time.Minute

	// maxCallbackBody bounds the callback body; generous for the apiKey/userName/userId payload.
	maxCallbackBody = 8192
)

// Credential is the stored authentication material.
type Credential struct {
	APIKey string `json:"api_key" yaml:"api_key"`
}

// UserInfo carries optional account metadata returned by the login page.
type UserInfo struct {
	UserName string `json:"user_name" yaml:"user_name"`
	UserID   string `json:"user_id" yaml:"user_id"`
}

// LoginSession runs a local callback server that receives the API key posted by the login page.
type LoginSession struct {
	// URL is the login page address, including the local callback port.
	URL string
	// BrowserOpened is false when no default browser could be launched.
	BrowserOpened bool
	allowedOrigin string

	srv      *http.Server
	listener net.Listener
	resultCh chan callbackBody
	errCh    chan error
}

// callbackBody is the login page's callback payload; the key is top-level or nested under result.
type callbackBody struct {
	ErrorCode string `json:"error_code"`
	ErrorMsg  string `json:"error_msg"`
	APIKey    string `json:"apiKey"`
	UserName  string `json:"userName"`
	UserID    string `json:"userId"`
	Result    *struct {
		APIKey   string `json:"apiKey"`
		UserName string `json:"userName"`
		UserID   string `json:"userId"`
	} `json:"result"`
}

var (
	errMissingAPIKey = errors.New(i18n.T(i18n.Msg.Auth.MissingAPIKey))
	errLoginTimeout  = errors.New(i18n.T(i18n.Msg.Auth.LoginTimeout))
)

const (
	// loginOriginParam selects the DevBox product on the shared login page.
	loginOriginParam = "devbox"

	// loginPagePath is the devstation portal's shared login redirect route.
	loginPagePath = "/space/devbridge/redirect"

	// loginSuccessCode is the success error_code reported in the callback body.
	loginSuccessCode = "0000"
)

// openBrowser launches the login page; a variable so tests can stub it (never open a real page).
var openBrowser = browser.OpenURL

// StartLogin opens the login page and binds a local callback server; use Close and Wait.
func StartLogin(loginBase string) (*LoginSession, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Auth.BindCallbackServer), err)
	}
	port := 0
	if addr, ok := listener.Addr().(*net.TCPAddr); ok {
		port = addr.Port
	}

	s := &LoginSession{
		URL:           loginPageURL(loginBase, port),
		BrowserOpened: true,
		allowedOrigin: strings.TrimRight(loginBase, "/"),
		listener:      listener,
		resultCh:      make(chan callbackBody, 1),
		errCh:         make(chan error, 1),
	}
	s.srv = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleCallback(w, r)
		}),
	}
	go func() {
		if err := s.srv.Serve(listener); err != nil &&
			!errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			s.errCh <- err
		}
	}()

	if err := openBrowser(s.URL); err != nil {
		s.BrowserOpened = false
	}
	return s, nil
}

// Wait blocks until the API key arrives, an error occurs, or ctx is done (use LoginTimeout).
func (s *LoginSession) Wait(ctx context.Context) (Credential, *UserInfo, error) {
	select {
	case cb := <-s.resultCh:
		cred := Credential{APIKey: cb.APIKey}
		var ui *UserInfo
		if cb.UserName != "" || cb.UserID != "" {
			ui = &UserInfo{UserName: cb.UserName, UserID: cb.UserID}
		}
		return cred, ui, nil
	case err := <-s.errCh:
		return Credential{}, nil, err
	case <-ctx.Done():
		return Credential{}, nil, errLoginTimeout
	}
}

func (s *LoginSession) Close() {
	if s.srv != nil {
		_ = s.srv.Close()
	}
}

// rejectCallback answers HTTP 400 with message and reports cause on errCh.
func (s *LoginSession) rejectCallback(w http.ResponseWriter, message string, cause error) {
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(message))
	s.errCh <- cause
}

// resolveAPIKey returns the callback key, lifting the nested result payload when present.
func resolveAPIKey(cb *callbackBody) string {
	key := cb.APIKey
	if key == "" && cb.Result != nil {
		key = cb.Result.APIKey
		cb.UserName = cb.Result.UserName
		cb.UserID = cb.Result.UserID
	}
	return key
}

// handleCallback receives the login page's callback; its response bodies are read
// in the browser, so they stay fixed text and are not translated.
func (s *LoginSession) handleCallback(w http.ResponseWriter, r *http.Request) {
	// Fail closed: only the login page origin may drive the callback, or a planted key gets in.
	if reqOrigin := r.Header.Get("Origin"); reqOrigin != s.allowedOrigin {
		slog.Warn("login callback rejected: origin mismatch",
			"remote", r.RemoteAddr,
			"origin", reqOrigin,
		)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("forbidden"))
		return
	}

	w.Header().Set("Access-Control-Allow-Origin", s.allowedOrigin)
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var cb callbackBody
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCallbackBody))
	if err != nil || json.Unmarshal(data, &cb) != nil {
		s.rejectCallback(w, "bad request", errMissingAPIKey)
		return
	}

	// Log the full body with apiKey masked; the clear text is never output.
	slog.Debug("login callback: body received",
		"remote", r.RemoteAddr,
		"body", maskBodyKeys(data),
	)
	// A business error code (eg. key limit exceeded) must point the user at the API key page.
	if cb.ErrorCode != "" && cb.ErrorCode != loginSuccessCode {
		s.rejectCallback(w, "login failed",
			fmt.Errorf(i18n.T(i18n.Msg.Auth.CallbackBizError),
				cb.ErrorCode, cb.ErrorMsg, apikeyPageURL()))
		return
	}

	key := resolveAPIKey(&cb)
	if key == "" {
		s.rejectCallback(w, "missing api key", errMissingAPIKey)
		return
	}

	// "OK" is a fixed success token the login page expects; do not translate.
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
	cb.APIKey = key
	s.resultCh <- cb
}

// maskBodyKeys renders the callback body as JSON with every apiKey field masked.
func maskBodyKeys(data []byte) string {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return string(data)
	}
	maskJSONKeys(m)
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return string(data)
	}
	return string(out)
}

func maskJSONKeys(m map[string]any) {
	if m == nil {
		return
	}
	for k, v := range m {
		if k == "apiKey" {
			if s, ok := v.(string); ok {
				m[k] = mask.Key(s)
			}
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			maskJSONKeys(sub)
		}
	}
}

// loginPageURL builds the login page URL with origin/language/callback params.
func loginPageURL(loginBase string, port int) string {
	params := url.Values{}
	params.Set("origin", loginOriginParam)
	params.Set("language", systemLang())
	params.Set("callback", fmt.Sprintf("%d", port))
	return strings.TrimRight(loginBase, "/") + loginPagePath + "?" + params.Encode()
}

// apikeyPageURL builds the API key management page URL shown in login hints.
func apikeyPageURL() string {
	return strings.TrimRight(config.LoginURL, "/") + config.ApikeyPagePath
}

// BrowserLogin opens the page, waits for the key, verifies it and stores the credential.
func BrowserLogin(ctx context.Context) error {
	loginBase := config.LoginURL

	session, err := StartLogin(loginBase)
	if err != nil {
		return err
	}
	defer session.Close()

	if session.BrowserOpened {
		fmt.Println(i18n.T(i18n.Msg.Auth.BrowserOpened))
	} else {
		// No browser: fail fast and point the user at the API key page.
		return fmt.Errorf(i18n.T(i18n.Msg.Auth.NoBrowserHint), apikeyPageURL())
	}

	loginCtx, cancel := context.WithTimeout(ctx, LoginTimeout)
	defer cancel()
	cred, userInfo, err := session.Wait(loginCtx)
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Auth.LoginFailed)+"%w", err)
	}

	if err := VerifyAPIKey(ctx, config.DefaultServer, cred.APIKey); err != nil {
		return LoginVerifyError(i18n.T(i18n.Msg.Auth.LoginKeyInvalid), err)
	}
	if err := StoreCredential(&cred, userInfo); err != nil {
		return err
	}
	fmt.Println(i18n.T(i18n.Msg.Auth.LoginSuccess))
	return nil
}

// LoginVerifyError maps a 401 to the unified invalid-key message.
func LoginVerifyError(prefix string, err error) error {
	if IsUnauthorized(err) {
		return fmt.Errorf("%s", i18n.T(i18n.Msg.Auth.LoginAPIKeyInvalid))
	}
	return fmt.Errorf(prefix+"%w", err)
}
