package cmd

import (
	"bytes"
	"testing"
	"time"

	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
)

// TestMetricsLineFormat pins the e2b-aligned single-line rendering.
func TestMetricsLineFormat(t *testing.T) {
	ts := time.Date(2026, 12, 1, 12, 7, 40, 0, time.UTC)
	p := &manager.SandboxMetricsPoint{
		Timestamp:     &ts,
		CpuUsedPct:    0.2,
		CpuCount:      2,
		MemUsed:       58 * 1024 * 1024,
		MemTotal:      473 * 1024 * 1024,
		DiskUsed:      1590 * 1024 * 1024,
		DiskTotal:     22064 * 1024 * 1024,
		TimestampUnix: ts.Unix(),
	}
	var buf bytes.Buffer
	printMetricLine(&buf, p)
	want := "[2026-12-01 12:07:40Z]  CPU:   0.2% /  2 Cores | Memory:    58 / 473   MiB | Disk:  1590 / 22064 MiB\n"
	if buf.String() != want {
		t.Fatalf("line mismatch:\n got: %q\nwant: %q", buf.String(), want)
	}

	// Single core: no plural; zero CPU pads to 5 (e2b padStart).
	p.CpuCount = 1
	p.CpuUsedPct = 0
	buf.Reset()
	printMetricLine(&buf, p)
	if want2 := "[2026-12-01 12:07:40Z]  CPU:     0% /  1 Core | Memory:    58 / 473   MiB | Disk:  1590 / 22064 MiB\n"; buf.String() != want2 {
		t.Fatalf("single-core mismatch:\n got: %q\nwant: %q", buf.String(), want2)
	}
}
