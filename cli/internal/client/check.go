/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

const (
	// DefaultCheckPath is the key validation path on the bridge domain (/v1/api-keys/check).
	DefaultCheckPath = "/v1/api-keys/check"
)

// verifyHTTPTimeout keeps key verification fast, independent of the API client.
const verifyHTTPTimeout = 10 * time.Second

var checkHTTPClient = &http.Client{
	Timeout:   verifyHTTPTimeout,
	Transport: &loggingTransport{base: http.DefaultTransport},
}

// VerifyAPIKey checks apiKey at {server}/v1/api-keys/check: nil on 200/204, ErrUnauthorized on 401.
func VerifyAPIKey(ctx context.Context, server, apiKey string) error {
	if apiKey == "" {
		return ErrUnauthorized
	}

	url := strings.TrimRight(server, "/") + DefaultCheckPath

	// The check endpoint is POST (no GET route), with an empty JSON body.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Client.BuildVerifyRequest), err)
	}
	req.Header.Set(headerAPIKey, apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := checkHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Client.VerifyFailed), err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent:
		return nil
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusUpgradeRequired:
		return &UpgradeRequiredError{}
	default:
		return fmt.Errorf(i18n.T(i18n.Msg.Client.VerifyUnexpectedStatus), resp.StatusCode, http.StatusText(resp.StatusCode))
	}
}
