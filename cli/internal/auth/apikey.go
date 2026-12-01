/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package auth

import (
	"os"
	"sync/atomic"
)

const envAPIKey = "HW_DEVBOX_API_KEY"

// Written once at startup (flag binding), read from request paths; atomic keeps it race-free.
var overrideAPIKey atomic.Value

func SetOverrideAPIKey(key string) {
	overrideAPIKey.Store(key)
}

func overrideKey() string {
	if v := overrideAPIKey.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// ReadValidAPIKey resolves the key: flag override, env var, then stored credential; nil if none.
func ReadValidAPIKey() *Credential {
	if key := overrideKey(); key != "" {
		return &Credential{APIKey: key}
	}
	if cred := loadFromEnv(); cred != nil {
		return cred
	}
	if cred, err := LoadCredential(); err == nil && cred != nil {
		return cred
	}
	return nil
}

func loadFromEnv() *Credential {
	apiKey := os.Getenv(envAPIKey)
	if apiKey == "" {
		return nil
	}
	return &Credential{APIKey: apiKey}
}
