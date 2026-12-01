/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package i18n

import (
	"reflect"
	"regexp"
	"testing"
)

// placeholderRe matches a fmt-style verb: flags, width/precision, verb letter.
var placeholderRe = regexp.MustCompile(`%[-+ #0]*[\d.]*[a-zA-Z]`)

// placeholders reduces a format string to its ordered verb letters, ignoring width and flags.
func placeholders(s string) []string {
	matches := placeholderRe.FindAllString(s, -1)
	verbs := make([]string, 0, len(matches))
	for _, match := range matches {
		verbs = append(verbs, match[len(match)-1:])
	}
	return verbs
}

// TestMessagePlaceholderParity asserts zh and en variants use the same fmt verbs in the same order.
func TestMessagePlaceholderParity(t *testing.T) {
	walkMessageFields(reflect.ValueOf(Msg), "Msg", t)
}

func walkMessageFields(value reflect.Value, path string, t *testing.T) {
	if value.Kind() != reflect.Struct {
		t.Fatalf("%s: expected struct, got %s", path, value.Kind())
	}
	if value.Type() == reflect.TypeFor[Message]() {
		zh := placeholders(value.FieldByName("ZH").String())
		en := placeholders(value.FieldByName("EN").String())
		if !reflect.DeepEqual(zh, en) {
			t.Errorf(
				"%s: fmt verbs differ\n  ZH: %v\n  EN: %v",
				path, zh, en,
			)
		}
		return
	}
	for i := 0; i < value.NumField(); i++ {
		field := value.Field(i)
		name := path + "." + value.Type().Field(i).Name
		switch field.Kind() {
		case reflect.Struct:
			walkMessageFields(field, name, t)
		case reflect.Pointer:
			if !field.IsNil() && field.Elem().Kind() == reflect.Struct {
				walkMessageFields(field.Elem(), name, t)
			}
		}
	}
}
