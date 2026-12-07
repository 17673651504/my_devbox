package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/huaweicloud/devspace-devbox/cli/api/rest/manager"
	"github.com/huaweicloud/devspace-devbox/cli/internal/client"
	"github.com/huaweicloud/devspace-devbox/cli/internal/i18n"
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

	// e2b renders MiB as float division + Number.toFixed(0), whose .5 ties
	// round up (math.Round); Go's %.0f alone would round half to even.
	p.CpuCount = 2
	p.CpuUsedPct = 0.2
	p.MemUsed = 58*1024*1024 + 512*1024 // 58.5 MiB
	buf.Reset()
	printMetricLine(&buf, p)
	if want3 := "[2026-12-01 12:07:40]  CPU:   0.2% /  2 Cores | Memory:    59 / 473   MiB | Disk:  1590 / 22064 MiB\n"; buf.String() != want3 {
		t.Fatalf("half-MiB rounding mismatch:\n got: %q\nwant: %q", buf.String(), want3)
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

// metricsTestServer serves a fixed historical series and a stopped sandbox so
// the follow loop hits its exit branch on the first poll.
func metricsTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ts := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sandboxes/sbx-1/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w,
			`[{"timestamp":%q,"timestampUnix":%d,"cpuCount":2,"cpuUsedPct":0.2,"memTotal":%d,"memUsed":%d,"memCache":1024,"diskTotal":%d,"diskUsed":%d}]`,
			ts.Format(time.RFC3339Nano), ts.Unix(),
			473*1024*1024, 58*1024*1024, 22064*1024*1024, 1590*1024*1024,
		)
	})
	mux.HandleFunc("GET /sandboxes/sbx-1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w,
			`{"sandboxID":"sbx-1","state":"stopped","templateID":"base","cpuCount":2,"memoryMB":512,"diskSizeMB":10240,"startedAt":%q,"endAt":null,"lifecycle":{"autoResume":false,"onTimeout":"kill"}}`,
			ts.Add(-time.Hour).Format(time.RFC3339Nano),
		)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// TestMetricsFollowExitsWhenStopped pins the --follow semantics: the loop polls
// the Manager state each round (5s cadence, overridden to 0 here) and exits
// with the stopped message once the sandbox is no longer running.
func TestMetricsFollowExitsWhenStopped(t *testing.T) {
	server := metricsTestServer(t)
	c, err := client.New(server.URL, "test-key", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	old := metricsPollInterval
	metricsPollInterval = 0
	defer func() { metricsPollInterval = old }()
	sandboxMetricsFollow = true
	defer func() { sandboxMetricsFollow = false }()

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := runSandboxMetricsWithClient(cmd, "sbx-1", c); err != nil {
		t.Fatalf("follow should exit cleanly after the sandbox stops: %v", err)
	}

	out := buf.String()
	if want := "Metrics for sandbox sbx-1:"; !bytes.Contains([]byte(out), []byte(want)) {
		t.Fatalf("missing header %q in output:\n%s", want, out)
	}
	// Local-timezone rendering of the initial sample.
	if want := fmt.Sprintf("[%s]", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04:05")); !bytes.Contains([]byte(out), []byte(want)) {
		t.Fatalf("missing local timestamp %q in output:\n%s", want, out)
	}
	if want := i18n.T(i18n.Msg.Sandbox.MetricsFollowStopped); !bytes.Contains([]byte(out), []byte(want)) {
		t.Fatalf("missing follow-stopped message %q in output:\n%s", want, out)
	}
}

// TestMetricsReportsInvalidCredentials pins the error path: a rejected API key
// surfaces as the decoded 401 APIError, not a silent empty output.
func TestMetricsReportsInvalidCredentials(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sandboxes/sbx-1/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintln(w, `{"error":"unauthorized","message":"invalid api key"}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	c, err := client.New(server.URL, "bad-key", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&bytes.Buffer{})
	err = runSandboxMetricsWithClient(cmd, "sbx-1", c)

	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *client.APIError, got %v", err)
	}
	if apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected status 401, got %d", apiErr.StatusCode)
	}
	if errors.Is(err, client.ErrUnauthorized) {
		return
	}
	t.Fatalf("expected ErrUnauthorized match, got %v", err)
}
