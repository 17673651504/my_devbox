//go:build windows

/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package auth

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// langFromLocale maps a locale such as "zh_CN.UTF-8" or "zh-CN" to a login page
// language, or "" when the locale is not supported.
func langFromLocale(locale string) string {
	locale = strings.ToLower(locale)
	switch {
	case strings.HasPrefix(locale, "zh"):
		return "zh-cn"
	case strings.HasPrefix(locale, "en"):
		return "en-us"
	}
	return ""
}

// systemLang resolves the login page language: LC_ALL/LC_MESSAGES/LANG first, then
// the Windows UI language.
func systemLang() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if lang := langFromLocale(os.Getenv(key)); lang != "" {
			return lang
		}
	}
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(langs) == 0 {
		return "en-us"
	}
	if lang := langFromLocale(langs[0]); lang != "" {
		return lang
	}
	return "en-us"
}
