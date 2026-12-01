//go:build !windows

/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package auth

import (
	"os"
	"strings"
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

// systemLang resolves the login page language from LC_ALL/LC_MESSAGES/LANG, default en-us.
func systemLang() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if lang := langFromLocale(os.Getenv(key)); lang != "" {
			return lang
		}
	}
	return "en-us"
}
