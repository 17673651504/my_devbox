/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package client wraps the generated client (api): auth, error decoding, pagination.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

// ErrUnauthorized is returned by [VerifyAPIKey] when the API key is rejected (HTTP 401).
var ErrUnauthorized = errors.New(i18n.T(i18n.Msg.Client.Unauthorized))

// UserAgent is sent with every Manager API request; cmd sets it to the CLI version.
var UserAgent = "devbox-cli/dev"

const (
	headerAPIKey = "X-API-Key"
	// HeaderNextToken carries the next page token returned by list endpoints.
	HeaderNextToken = "X-Next-Token"
)

// Client talks to the DevBox Sandbox Manager API.
type Client struct {
	manager *manager.ClientWithResponses
}

// Tunnel error codes the Manager returns with 409 on connect/resume when the tunnel cannot serve.
const (
	// TunnelExpiredCode means the tunnel expired; reconnecting cannot restore its address.
	TunnelExpiredCode = "tunnel_expired"
	// TunnelValidityInsufficientCode means the remaining validity cannot cover the runtime + 5m.
	TunnelValidityInsufficientCode = "tunnel_validity_insufficient"
)

// APIError exposes the HTTP status, business code (body "error") and message of a Manager failure.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf(i18n.T(i18n.Msg.Client.APIErrorFormat), e.StatusCode, http.StatusText(e.StatusCode), e.Message)
}

// Is makes a 401 APIError match ErrUnauthorized, whatever code path built it.
func (e *APIError) Is(target error) bool {
	return target == ErrUnauthorized && e.StatusCode == http.StatusUnauthorized
}

// APIErrorCode returns the business code carried by err, or "" when err has none.
func APIErrorCode(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

// UpgradeRequiredError means the server rejected the CLI version with HTTP 426.
type UpgradeRequiredError struct {
	// Message is the server-provided explanation, empty when unparseable.
	Message string
}

// Error returns Message followed by the one-click upgrade commands, or the localized hint.
func (e *UpgradeRequiredError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = i18n.T(i18n.Msg.Client.UpgradeRequired)
	}
	return fmt.Sprintf("\n%s\n%s\n%s\n", msg, i18n.T(i18n.Msg.Client.UpdateLabel), installCommands())
}

// DefaultHTTPTimeout is the Manager API timeout, also used when the caller passes no client.
const DefaultHTTPTimeout = 30 * time.Second

const maxErrorExcerpt = 512

// New builds a Client for server; an empty apiKey skips the auth header.
func New(server, apiKey string, httpClient *http.Client) (*Client, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultHTTPTimeout}
	}
	if httpClient.Transport == nil {
		httpClient.Transport = http.DefaultTransport
	}
	// Wrap only once, or reusing the same http.Client duplicates debug log lines.
	if _, ok := httpClient.Transport.(*loggingTransport); !ok {
		httpClient.Transport = &loggingTransport{base: httpClient.Transport}
	}
	u, err := url.Parse(server)
	if err != nil {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.InvalidServerURL), server, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.InvalidServerURLScheme), server)
	}
	if u.Host == "" {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.InvalidServerURLHost), server)
	}
	apiClient, err := manager.NewClientWithResponses(
		server,
		manager.WithHTTPClient(httpClient),
		manager.WithRequestEditorFn(func(ctx context.Context, req *http.Request) error {
			req.Header.Set("User-Agent", UserAgent)
			if apiKey != "" {
				req.Header.Set(headerAPIKey, apiKey)
			}
			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.CreateClientFailed), err)
	}
	return &Client{manager: apiClient}, nil
}

// checkStatus converts a non-2xx response into an *APIError; a 426 maps to UpgradeRequiredError.
func checkStatus(resp *http.Response, body []byte) error {
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return nil
	}

	code, msg := serverError(body)
	if resp.StatusCode == http.StatusUpgradeRequired {
		return &UpgradeRequiredError{Message: msg}
	}

	apiErr := &APIError{StatusCode: resp.StatusCode, Code: code}
	if msg != "" {
		apiErr.Message = msg
		return apiErr
	}
	msg = strings.TrimSpace(string(body))
	if len(msg) > maxErrorExcerpt {
		msg = msg[:maxErrorExcerpt] + "..."
	}
	apiErr.Message = i18n.T(i18n.Msg.Client.ErrorResponsePrefix) + msg
	return apiErr
}

// serverError parses {"error","message"} bodies; non-JSON bodies yield empty strings.
func serverError(body []byte) (code, msg string) {
	var e manager.Error
	if err := json.Unmarshal(body, &e); err == nil {
		code, msg = e.Error, e.Message
	}
	return code, msg
}
