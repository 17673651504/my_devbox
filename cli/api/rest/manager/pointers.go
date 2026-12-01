/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package manager

func PInt(v int32) *int {
	i := int(v)
	return &i
}

func PInt32(v int32) *int32 { return &v }

func PString(s string) *string { return &s }

// OptString returns nil for an empty string so callers can omit the field.
func OptString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
