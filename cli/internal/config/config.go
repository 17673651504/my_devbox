/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package config resolves CLI configuration and its on-disk store for the DevBox Manager.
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

// DefaultServer is the DevBox test environment URL, fixed at build time; not runtime configurable.
var DefaultServer = "https://devbox-test.developer.myhuaweicloud.com"

// ApikeyPagePath is the API key management page path on the login portal, shown in hints.
const ApikeyPagePath = "/space/devbox/apikey"

// LoginURL is the DevBox login page URL, fixed at build time like DefaultServer.
var LoginURL = "https://devstation.connect.huaweicloud.com"

const (
	KeyAPIKey   = "api_key"
	KeyUserInfo = "user_info"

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

func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf(i18n.T(i18n.Msg.Config.ResolveHomeFailed), err)
	}
	return filepath.Join(home, ".huawei", "devbox"), nil
}

// Set persists one key under an exclusive cross-process lock, so writers don't lose updates.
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

// Unset removes a key under the same exclusive lock as Set.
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

// withConfigLock serializes read-modify-write cycles on <config>.lock; on failure it runs unlocked.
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

func Key(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// readPersisted returns only stored values; a missing or empty file yields an empty map.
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

// configDirPerm and configFilePerm keep both owner-only: the file may hold API keys.
const (
	configDirPerm  os.FileMode = 0o700
	configFilePerm os.FileMode = 0o600
)

// writePersisted stores values as compact, sorted JSON in the config file.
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

// writeFileAtomic writes via a unique temp file + rename, so an interrupted write never truncates.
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
	// os.CreateTemp is 0600 on Unix; on Windows the user directory's ACL is already owner-scoped.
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
