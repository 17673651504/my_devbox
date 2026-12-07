/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

package output

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
)

// MetricsToMB converts bytes to MiB, matching e2b's toMB (float division,
// no bit shifts: e2b uses /1024/1024 because disk sizes can exceed 2^32).
func MetricsToMB(v int64) float64 {
	return float64(v) / 1024 / 1024
}

// MetricsTimestamp renders "[2026-12-01 20:07:40]" in the local timezone
// (e2b shows UTC; we show local for readability).
func MetricsTimestamp(t time.Time) string {
	return "[" + t.Local().Format("2006-01-02 15:04:05") + "]"
}

// PrintMetricLine renders one metrics sample as e2b's single-line pretty
// format: "[ts]  CPU:  0.2% /  2 Cores | Memory:  58 /  473 MiB | Disk: 1590 / 22064 MiB".
// MiB rendering mirrors e2b's Number.toFixed(0): math.Round breaks .5 ties
// upward, matching JS (Go's %.0f alone would round half to even).
func PrintMetricLine(w io.Writer, p *manager.SandboxMetricsPoint) {
	cpuCount := p.CpuCount
	plural := ""
	if cpuCount > 1 {
		plural = "s"
	}
	_, _ = fmt.Fprintf(w, "%s  CPU: %5s%% / %2d Core%s | Memory: %5.0f / %-5.0f MiB | Disk: %5.0f / %-5.0f MiB\n",
		MetricsTimestamp(p.Timestamp.UTC()),
		strconv.FormatFloat(float64(p.CpuUsedPct), 'f', -1, 32),
		cpuCount, plural,
		math.Round(MetricsToMB(p.MemUsed)), math.Round(MetricsToMB(p.MemTotal)),
		math.Round(MetricsToMB(p.DiskUsed)), math.Round(MetricsToMB(p.DiskTotal)),
	)
}

// metricsJSONPoint mirrors e2b's JSON output: exactly the 8 E2B-compatible
// fields, timestamp first in ISO format. Devbox extensions (cpuPossible,
// cpuTarget, envdVersion, ...) are omitted from the CLI display.
type metricsJSONPoint struct {
	Timestamp  string  `json:"timestamp"`
	CPUUsedPct float32 `json:"cpuUsedPct"`
	CPUCount   int32   `json:"cpuCount"`
	MemUsed    int64   `json:"memUsed"`
	MemTotal   int64   `json:"memTotal"`
	MemCache   int64   `json:"memCache"`
	DiskUsed   int64   `json:"diskUsed"`
	DiskTotal  int64   `json:"diskTotal"`
}

// PrintMetricsPoints renders samples in e2b's format: one line per sample
// (pretty) or one JSON object per line (json).
func PrintMetricsPoints(w io.Writer, format Format, points []manager.SandboxMetricsPoint) {
	if format == FormatJSON {
		for i := range points {
			p := &points[i]
			data, err := json.Marshal(metricsJSONPoint{
				Timestamp:  p.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z"),
				CPUUsedPct: p.CpuUsedPct,
				CPUCount:   p.CpuCount,
				MemUsed:    p.MemUsed,
				MemTotal:   p.MemTotal,
				MemCache:   p.MemCache,
				DiskUsed:   p.DiskUsed,
				DiskTotal:  p.DiskTotal,
			})
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintln(w, string(data))
		}
		return
	}
	for i := range points {
		PrintMetricLine(w, &points[i])
	}
}

// PrintSandboxList renders the sandbox list as a table (text) or raw JSON,
// shared by `sbx ls` and other listing paths.
func PrintSandboxList(w io.Writer, format Format, sandboxes []manager.Sandbox, jsonRows []map[string]any) error {
	rows := make([][]string, 0, len(sandboxes))
	for _, sb := range sandboxes {
		rows = append(rows, []string{
			sb.SandboxID,
			sb.TemplateID,
			FormatTime(sb.StartedAt),
			FormatTimePtr(sb.EndAt),
			string(sb.State),
			strconv.Itoa(int(sb.CpuCount)),
			strconv.Itoa(int(sb.MemoryMB)),
			strconv.Itoa(int(sb.DiskSizeMB)),
			FormatMetadata(sb.Metadata),
		})
	}
	return Print(w, format, Spec{
		JSON: jsonRows,
		Headers: []string{
			"SANDBOX ID", "TEMPLATE ID", "STARTED AT", "END AT",
			"STATE", "VCPUS", "RAM(MB)", "DISK(MB)", "METADATA",
		},
		Rows: rows,
	})
}
