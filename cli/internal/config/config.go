/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package config resolves the CLI configuration for the DevBox Sandbox
// Manager.
//
// The server URL and login URL are injected at build time (see
// [DefaultServer] and [LoginURL]) and are not configurable at runtime.
//
// The API key is resolved in order of priority:
//
//  1. command-line flags (bound by the caller, see cmd)
//  2. environment variables (DEVBOX_API_KEY)
//  3. the config file ($HOME/.huawei/devbox/config.json)
//
// Persistence uses encoding/json on the
// config file so that only user-set values are written.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

// DefaultServer is the DevBox test environment server URL. It is a var (not
// const) so builds can bake a different value in at build time via the
// Makefile: -ldflags "-X .../internal/config.DefaultServer=...". It is
// intentionally not configurable at runtime.
var DefaultServer = "https://devbox-test.developer.myhuaweicloud.com"

// ApikeyPagePath is the API key management page path on the login portal
// ({LoginURL}{ApikeyPagePath}), shown in login hints when no browser is
// available. The page distinguishes products via the origin parameter.
const ApikeyPagePath = "/space/devbox/apikey"

// LoginURL is the DevBox login page URL. Like [DefaultServer], it is a var so
// builds can bake it via -ldflags "-X .../internal/config.LoginURL=...".
// It is intentionally not configurable at runtime.
var LoginURL = "https://devstation.connect.huaweicloud.com"

const (
	// KeyAPIKey is the config-file key holding the API key fallback.
	KeyAPIKey = "api_key"
	// KeyUserInfo is the config-file key holding the account metadata.
	KeyUserInfo = "user_info"

	// EnvAPIKey is the environment variable overriding the stored API key.
	EnvAPIKey = "HW_DEVBOX_API_KEY"

	configFileName = "config.json"
)

// Path returns the absolute path of the config file (for display).
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// Dir returns the devbox config directory (~/.huawei/devbox),
// aligned with the shared dot-directory layout.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf(i18n.T(i18n.Msg.Config.ResolveHomeFailed), err)
	}
	return filepath.Join(home, ".huawei", "devbox"), nil
}

// Set persists a single key in the config file. The read-modify-write runs
// under an exclusive cross-process lock so concurrent CLI processes cannot
// lose each other's updates.
func Set(key string, value any) error {
	return withConfigLock(func() error {
		values, err := readPersisted()
		if err != nil {
			return err
		}
		values[key] = value
		return writePersisted(values)
	})
}

// Unset removes a key from the config file, under the same exclusive lock as
// Set.
func Unset(key string) error {
	return withConfigLock(func() error {
		values, err := readPersisted()
		if err != nil {
			return err
		}
		delete(values, key)
		return writePersisted(values)
	})
}

// withConfigLock holds an exclusive lock on <config>.lock while fn runs, so
// concurrent read-modify-write cycles (Set/Unset) serialize. The lock file
// is advisory and auto-released when the process exits; failures to obtain
// it degrade to unlocked operation rather than blocking the command.
func withConfigLock(fn func() error) error {
	path, err := Path()
	if err != nil {
		return fn()
	}
	dir, err := Dir()
	if err != nil {
		return fn()
	}
	if err := os.MkdirAll(dir, configDirPerm); err != nil {
		return fn()
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, configFilePerm)
	if err != nil {
		return fn()
	}
	defer func() { _ = lock.Close() }()
	if err := lockFile(lock); err != nil {
		return fn()
	}
	defer func() { _ = unlockFile(lock) }()
	return fn()
}

// LoadAll returns only the values currently stored in the config file.
func LoadAll() (map[string]any, error) {
	return readPersisted()
}

// Key returns the string value (if any) stored at key in m.
func Key(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// readPersisted loads only the values currently stored in the config file.
// A missing or empty file is treated as no persisted values (an empty file is
// what writePersisted leaves after everything is removed).
func readPersisted() (map[string]any, error) {
	values := make(map[string]any)
	path, err := Path()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return values, nil
		}
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Config.ReadConfigFileFailed), err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return values, nil
	}
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Config.ParseConfigFileFailed), err)
	}
	return values, nil
}

// configDirPerm and configFilePerm are the filesystem permissions for the
// config directory and file. The directory is owner-only; the file is
// owner-only because it may contain API keys.
const (
	configDirPerm  os.FileMode = 0o700
	configFilePerm os.FileMode = 0o600
)

// writePersisted stores `values` as compact, sorted JSON in the config file.
func writePersisted(values map[string]any) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, configDirPerm); err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Config.CreateConfigDirFailed), err)
	}

	// Sort keys for deterministic diffs and drop empty values.
	keys := make([]string, 0, len(values))
	for k := range values {
		if isEmptyValue(values[k]) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	path, err := Path()
	if err != nil {
		return err
	}

	// Nothing left to persist: write an empty file instead of "{}".
	if len(keys) == 0 {
		return writeFileAtomic(path, []byte(""))
	}

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		val, err := json.Marshal(values[k])
		if err != nil {
			return fmt.Errorf(i18n.T(i18n.Msg.Config.EncodeConfigFailed), err)
		}
		parts = append(parts, jsonKey(k)+`:`+string(val))
	}

	data := []byte("{" + strings.Join(parts, ",") + "}\n")
	return writeFileAtomic(path, data)
}

// writeFileAtomic writes data via a unique temp file + rename so an
// interrupted write never leaves a truncated config behind and concurrent
// writers cannot collide on the same temp name.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp")
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Config.WriteConfigFileFailed), err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf(i18n.T(i18n.Msg.Config.WriteConfigFileFailed), err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf(i18n.T(i18n.Msg.Config.WriteConfigFileFailed), err)
	}
	// os.CreateTemp is 0600 on Unix; on Windows the inherited ACL of the
	// user directory is already owner-scoped, matching configFilePerm.
	if err := os.Chmod(tmpName, configFilePerm); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf(i18n.T(i18n.Msg.Config.WriteConfigFileFailed), err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf(i18n.T(i18n.Msg.Config.WriteConfigFileFailed), err)
	}
	return nil
}

func jsonKey(k string) string {
	data, err := json.Marshal(k)
	if err != nil {
		return `""`
	}
	return string(data)
}

// isEmptyValue reports whether v is a zero-ish value that should not be
// persisted: nil, empty string, 0 or false. Composite values (maps, slices)
// are always kept.
func isEmptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case int:
		return x == 0
	case float64:
		return x == 0
	default:
		return false
	}
}
