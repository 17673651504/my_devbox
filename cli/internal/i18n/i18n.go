/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package i18n selects Chinese or English: DEVBOX_LANG starting with "zh" selects Chinese.
package i18n

import (
	"os"
	"strings"
)

// Lang is a supported CLI language code.
type Lang string

const (
	ZH Lang = "zh"
	EN Lang = "en"
)

// Message carries one user-facing string in both supported languages.
type Message struct {
	ZH string
	EN string
}

var currentLang = detectLang()

func detectLang() Lang {
	if env := os.Getenv("DEVBOX_LANG"); env != "" {
		if strings.HasPrefix(strings.ToLower(env), "zh") {
			return ZH
		}
		return EN
	}
	return EN
}

// T returns msg in the current language.
func T(msg Message) string {
	if currentLang == ZH {
		return msg.ZH
	}
	return msg.EN
}
