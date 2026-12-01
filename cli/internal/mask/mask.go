/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package mask renders secret strings for safe display in logs.
package mask

import "strings"

// wholeMaskMaxLen is the longest secret masked entirely, with no head/tail fragments.
const wholeMaskMaxLen = 8

// fragmentLen is the number of characters shown on each side of "****".
const fragmentLen = 4

// Key renders only the head and tail fragments of a secret, with a fixed "****" in
// between; secrets of wholeMaskMaxLen characters or fewer are masked entirely.
func Key(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= wholeMaskMaxLen {
		return strings.Repeat("*", len(key))
	}
	return key[:fragmentLen] + "****" + key[len(key)-fragmentLen:]
}
