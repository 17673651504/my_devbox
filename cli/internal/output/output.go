/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

// Package output renders results as aligned tables, key/value lines or raw JSON.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jedib0t/go-pretty/v6/table"

	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
)

type Format string

const (
	FormatText Format = "text"
	FormatJSON Format = "json"
)

// ParseFormat normalizes --format; "pretty" and "table" are aliases of text (e2b-compatible).
func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "text", "table", "pretty":
		return FormatText, nil
	case "json":
		return FormatJSON, nil
	default:
		return "", fmt.Errorf(i18n.T(i18n.Msg.Output.UnknownFormat), s)
	}
}

type KV struct {
	Key   string
	Value string
}

// Spec describes one render: KV for an entity, Headers+Rows for a table, JSON for --format json.
type Spec struct {
	KV      []KV
	Headers []string
	Rows    [][]string
	JSON    any
}

func Print(w io.Writer, format Format, spec Spec) error {
	if format == FormatJSON {
		return PrintJSON(w, spec.JSON)
	}
	if spec.KV != nil {
		return printKV(w, spec.KV)
	}
	return printTable(w, spec.Headers, spec.Rows)
}

func PrintJSON(w io.Writer, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf(i18n.T(i18n.Msg.Output.EncodeFailed), err)
	}
	if _, err := fmt.Fprintln(w, string(data)); err != nil {
		return err
	}
	return nil
}

func printKV(w io.Writer, kv []KV) error {
	width := 0
	for _, item := range kv {
		if n := len(item.Key); n > width {
			width = n
		}
	}
	for _, item := range kv {
		if _, err := fmt.Fprintf(w, "%-*s  %s\n", width, item.Key, item.Value); err != nil {
			return err
		}
	}
	return nil
}

func printTable(w io.Writer, headers []string, rows [][]string) error {
	for _, r := range rows {
		if len(r) != len(headers) {
			return fmt.Errorf(i18n.T(i18n.Msg.Output.RowLengthMismatch), len(r), len(headers))
		}
	}
	// go-pretty's Render cannot report write failures, so render into a buffer and write it out.
	var buf bytes.Buffer
	t := table.NewWriter()
	t.SetOutputMirror(&buf)
	t.Style().Options = table.OptionsNoBordersAndSeparators

	headerRow := make(table.Row, len(headers))
	for i, h := range headers {
		headerRow[i] = strings.ToUpper(h)
	}
	t.AppendHeader(headerRow)

	for _, r := range rows {
		row := make(table.Row, len(r))
		for i, cell := range r {
			row[i] = cell
		}
		t.AppendRow(row)
	}
	t.Render()
	_, err := w.Write(buf.Bytes())
	return err
}

func OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func FormatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func FormatTimePtr(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return FormatTime(*t)
}

func JoinList(items []string) string {
	return strings.Join(items, ", ")
}

func FormatMetadata(m *map[string]string) string {
	if m == nil {
		return "{}"
	}
	return JSONString(*m)
}

func JSONString(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(data)
}
