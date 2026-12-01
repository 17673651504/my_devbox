/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package auth

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"

	"github.com/zalando/go-keyring"

	"github.com/huaweicloud/devspace-devbox/cli/internal/config"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

const keyringAccount = "default"

// StoreCredential prefers the OS keyring and falls back to the plain-text config file.
func StoreCredential(cred *Credential, userInfo *UserInfo) error {
	if cred == nil || cred.APIKey == "" {
		return fmt.Errorf("%s", i18n.T(i18n.Msg.Client.NothingToStore))
	}

	blob := base64.StdEncoding.EncodeToString([]byte(cred.APIKey))
	if err := keyring.Set(CredentialName, keyringAccount, blob); err != nil {
		// Keyring unavailable: fall back to the config file in plain text, so warn the user.
		path, pathErr := config.Path()
		display := path
		if pathErr != nil {
			display = "~/.huawei/devbox/config.json"
		}
		_, _ = fmt.Fprintf(os.Stderr, i18n.T(i18n.Msg.Auth.KeyringFallback)+"\n", display)
		if err := config.Set(config.KeyAPIKey, cred.APIKey); err != nil {
			return fmt.Errorf(i18n.T(i18n.Msg.Client.StoreCredentialFailed), err)
		}
	} else {
		// Keyring succeeded: drop any stale copy from the config file.
		_ = config.Unset(config.KeyAPIKey)
	}

	if userInfo != nil {
		// Account metadata lives in the config file regardless of keyring.
		_ = config.Set(config.KeyUserInfo, userInfoToMap(userInfo))
	}
	return nil
}

// LoadCredential returns the stored API key, keyring first; an error when none exists.
func LoadCredential() (*Credential, error) {
	if blob, err := keyring.Get(CredentialName, keyringAccount); err == nil && blob != "" {
		if data, err := base64.StdEncoding.DecodeString(blob); err == nil {
			return &Credential{APIKey: string(data)}, nil
		}
	}
	cfg, err := config.LoadAll()
	if err != nil {
		return nil, fmt.Errorf(i18n.T(i18n.Msg.Client.LoadCredentialFailed), err)
	}
	if key := config.Key(cfg, config.KeyAPIKey); key != "" {
		return &Credential{APIKey: key}, nil
	}
	return nil, fmt.Errorf("%s", i18n.T(i18n.Msg.Client.NoCredential))
}

func LoadUserInfo() (*UserInfo, error) {
	cfg, err := config.LoadAll()
	if err != nil {
		return nil, err
	}
	return UserInfoFromMap(cfg), nil
}

// DeleteCredential removes the key from keyring and config; other failures surface.
func DeleteCredential() error {
	if err := keyring.Delete(CredentialName, keyringAccount); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	if err := config.Unset(config.KeyAPIKey); err != nil {
		return err
	}
	return config.Unset(config.KeyUserInfo)
}

func userInfoToMap(ui *UserInfo) map[string]any {
	return map[string]any{
		"user_name": ui.UserName,
		"user_id":   ui.UserID,
	}
}

func UserInfoFromMap(m map[string]any) *UserInfo {
	if m == nil {
		return nil
	}
	raw, ok := m[config.KeyUserInfo].(map[string]any)
	if !ok {
		return nil
	}
	ui := &UserInfo{}
	if v, ok := raw["user_name"].(string); ok {
		ui.UserName = v
	}
	if v, ok := raw["user_id"].(string); ok {
		ui.UserID = v
	}
	if ui.UserName == "" && ui.UserID == "" {
		return nil
	}
	return ui
}
