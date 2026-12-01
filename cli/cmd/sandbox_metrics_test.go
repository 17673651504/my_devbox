package cmd

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
)

// TestMetricsLineFormat pins the e2b-aligned single-line rendering. The point
// timestamp is built in the local zone so the expected clock time is machine
// independent (display shows local time).
func TestMetricsLineFormat(t *testing.T) {
	ts := time.Date(2026, 12, 1, 12, 7, 40, 0, time.Local)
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
	want := "[2026-12-01 12:07:40]  CPU:   0.2% /  2 Cores | Memory:    58 / 473   MiB | Disk:  1590 / 22064 MiB\n"
	if buf.String() != want {
		t.Fatalf("line mismatch:\n got: %q\nwant: %q", buf.String(), want)
	}

	// Single core: no plural; zero CPU pads to 5 (e2b padStart).
	p.CpuCount = 1
	p.CpuUsedPct = 0
	buf.Reset()
	printMetricLine(&buf, p)
	if want2 := "[2026-12-01 12:07:40]  CPU:     0% /  1 Core | Memory:    58 / 473   MiB | Disk:  1590 / 22064 MiB\n"; buf.String() != want2 {
		t.Fatalf("single-core mismatch:\n got: %q\nwant: %q", buf.String(), want2)
	}
}

// TestMetricsJSONFields pins the e2b-aligned 8-field JSON output.
func TestMetricsJSONFields(t *testing.T) {
	ts := time.Date(2026, 12, 1, 12, 7, 40, 0, time.UTC)
	p := manager.SandboxMetricsPoint{
		Timestamp:         &ts,
		TimestampUnix:     ts.Unix(),
		CpuUsedPct:        0.2,
		CpuCount:          2,
		CpuPossible:       new(int32),
		CpuTarget:         new(int32),
		CpuWritePendingMs: new(int64),
		MemUsed:           58 * 1024 * 1024,
		MemTotal:          473 * 1024 * 1024,
		MemCache:          1024,
		DiskUsed:          1590 * 1024 * 1024,
		DiskTotal:         22064 * 1024 * 1024,
		EnvdVersion:       new(string),
	}
	*p.CpuPossible = 4

	// Via the json printing path through a fake command context is heavy;
	// assert the marshaled shape of metricsJSONPoint instead.
	data, err := json.Marshal(metricsJSONPoint{
		Timestamp:  p.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z"),
		CpuUsedPct: p.CpuUsedPct,
		CpuCount:   p.CpuCount,
		MemUsed:    p.MemUsed,
		MemTotal:   p.MemTotal,
		MemCache:   p.MemCache,
		DiskUsed:   p.DiskUsed,
		DiskTotal:  p.DiskTotal,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"timestamp":"2026-12-01T12:07:40.000Z","cpuUsedPct":0.2,"cpuCount":2,"memUsed":60817408,"memTotal":495976448,"memCache":1024,"diskUsed":1667235840,"diskTotal":23135780864}`
	if string(data) != want {
		t.Fatalf("json mismatch:\n got: %s\nwant: %s", data, want)
	}
}
