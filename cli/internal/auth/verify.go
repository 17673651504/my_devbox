/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package auth

import (
	"context"
	"errors"

	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
)

// VerifyAPIKey validates apiKey against server: ErrUnauthorized on 401, wrapped errors otherwise.
func VerifyAPIKey(ctx context.Context, server, apiKey string) error {
	if apiKey == "" {
		return client.ErrUnauthorized
	}
	return client.VerifyAPIKey(ctx, server, apiKey)
}

func IsUnauthorized(err error) bool {
	return errors.Is(err, client.ErrUnauthorized)
}
