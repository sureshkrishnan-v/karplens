package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/klog/v2"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
)

func TestCLI_WhyAndPendingDemo(t *testing.T) {
	t.Parallel()

	t.Run("help and version exit 0", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			args []string
		}{
			{name: "no args", args: nil},
			{name: "help", args: []string{"help"}},
			{name: "--help", args: []string{"--help"}},
			{name: "-h", args: []string{"-h"}},
			{name: "version", args: []string{"version"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != 0 {
					t.Fatalf("args %v: expected exit 0, got %d (stderr=%s)", tc.args, code, errBuf.String())
				}
				if errBuf.Len() != 0 {
					t.Fatalf("args %v: expected empty stderr, got %q", tc.args, errBuf.String())
				}
				if strings.Contains(out.String(), "kubectl-karpenter") {
					t.Fatalf("args %v: unexpected legacy brand in output:\n%s", tc.args, out.String())
				}
				if !strings.Contains(out.String(), "karplens") {
					t.Fatalf("args %v: expected karplens in output:\n%s", tc.args, out.String())
				}
			})
		}
	})

	t.Run("why node table", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"why", "--demo", "ip-10-0-1-101.ec2.internal"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", errBuf.String())
		}
		text := out.String()
		for _, want := range []string{"BLOCKED", "ledger-db-pdb", "do-not-disrupt", "CPU:", "Memory:", "Used ", "Req ", "Lim ", "Expires:"} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected %q in why output:\n%s", want, text)
			}
		}
	})

	t.Run("why node flags after positional arg and json output", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"why", "ip-10-0-1-102.ec2.internal", "--demo", "-o", "json", "--timeout", "10s"},
			{"why", "ip-10-0-1-102.ec2.internal", "--demo", "--json", "--timeout", "10s"},
		} {
			var out, errBuf bytes.Buffer
			code := run(args, &out, &errBuf)
			if code != 0 {
				t.Fatalf("args %v: expected exit 0, got %d (stderr=%s)", args, code, errBuf.String())
			}
			var diag analyzer.NodeDiagnosis
			if err := json.Unmarshal(out.Bytes(), &diag); err != nil {
				t.Fatalf("args %v: invalid json output: %v\n%s", args, err, out.String())
			}
			if diag.Verdict != "BUDGET_STARVED" || !diag.Drifted || diag.DriftReason != "AMIDrift" {
				t.Fatalf("args %v: unexpected diagnosis: %+v", args, diag)
			}
		}
	})

	t.Run("why pod by namespace/name", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"why", "--demo", "ml/gpu-trainer-0"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if !strings.Contains(out.String(), "CPU limit reached") {
			t.Fatalf("expected CPU limit reached in output:\n%s", out.String())
		}
	})

	t.Run("pending table and namespace filter", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"pending", "--demo"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		text := out.String()
		if !strings.Contains(text, "ml/gpu-trainer-0") || !strings.Contains(text, "prod/checkout-api-7f9b") {
			t.Fatalf("expected both pending pods in output:\n%s", text)
		}

		for _, args := range [][]string{
			{"pending", "--demo", "-n", "prod", "-o", "json"},
			{"pending", "--demo", "-n", "prod", "--json"},
		} {
			out.Reset()
			errBuf.Reset()
			code = run(args, &out, &errBuf)
			if code != 0 {
				t.Fatalf("args %v: expected exit 0, got %d (stderr=%s)", args, code, errBuf.String())
			}
			var list []analyzer.PendingPodDiagnosis
			if err := json.Unmarshal(out.Bytes(), &list); err != nil {
				t.Fatalf("args %v: invalid json: %v", args, err)
			}
			if len(list) != 1 || list[0].PodName != "checkout-api-7f9b" {
				t.Fatalf("args %v: expected 1 filtered pending pod, got %+v", args, list)
			}
		}
	})

	t.Run("error exit codes and stream separation", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			args     []string
			wantCode int
		}{
			{name: "unknown command", args: []string{"unknown-cmd"}, wantCode: 2},
			{name: "missing target", args: []string{"why", "--demo"}, wantCode: 2},
			{name: "invalid output format", args: []string{"why", "--demo", "-o", "yaml", "ip-10-0-1-101.ec2.internal"}, wantCode: 2},
			{name: "non-positive timeout on why", args: []string{"why", "--demo", "--timeout", "0s", "ip-10-0-1-101.ec2.internal"}, wantCode: 2},
			{name: "non-positive timeout on pending", args: []string{"pending", "--demo", "--timeout", "-5s"}, wantCode: 2},
			{name: "invalid output format on drift", args: []string{"drift", "--demo", "-o", "yaml"}, wantCode: 2},
			{name: "non-positive timeout on doctor", args: []string{"doctor", "--demo", "--timeout", "0s"}, wantCode: 2},
			{name: "invalid output format on cost", args: []string{"cost", "--demo", "-o", "yaml"}, wantCode: 2},
			{name: "nonexistent target", args: []string{"why", "--demo", "nonexistent-node"}, wantCode: 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != tc.wantCode {
					t.Fatalf("args %v: expected exit %d, got %d (stderr=%s)", tc.args, tc.wantCode, code, errBuf.String())
				}
				if out.Len() != 0 {
					t.Fatalf("args %v: expected empty stdout on error, got %q", tc.args, out.String())
				}
				if errBuf.Len() == 0 {
					t.Fatalf("args %v: expected error message on stderr", tc.args)
				}
			})
		}
	})
}

func TestCLI_DriftDoctorCostDemo(t *testing.T) {
	t.Parallel()

	t.Run("subcommand help exits 0", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			args []string
		}{
			{name: "why --help", args: []string{"why", "--help"}},
			{name: "pending --help", args: []string{"pending", "--help"}},
			{name: "drift --help", args: []string{"drift", "--help"}},
			{name: "doctor --help", args: []string{"doctor", "--help"}},
			{name: "events --help", args: []string{"events", "--help"}},
			{name: "cost --help", args: []string{"cost", "--help"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != 0 {
					t.Fatalf("args %v: expected exit 0, got %d (stderr=%s)", tc.args, code, errBuf.String())
				}
				if out.Len() != 0 {
					t.Fatalf("args %v: expected empty stdout on flag help, got %q", tc.args, out.String())
				}
				if !strings.Contains(errBuf.String(), "-demo") {
					t.Fatalf("args %v: expected flag usage on stderr, got %q", tc.args, errBuf.String())
				}
			})
		}
	})

	t.Run("usage documents all subcommands", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"help"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		text := out.String()
		for _, cmd := range []string{"karplens <command>", "why", "pending", "drift", "doctor", "events", "cost", "top", "--mouse", "--debug-log", "pricing", "version", "KARP001-KARP011"} {
			if !strings.Contains(text, cmd) {
				t.Fatalf("expected usage to document %q:\n%s", cmd, text)
			}
		}
	})

	t.Run("drift demo table and json", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			args   []string
			isJSON bool
		}{
			{name: "table", args: []string{"drift", "--demo"}},
			{name: "-o json", args: []string{"drift", "--demo", "-o", "json"}, isJSON: true},
			{name: "--json", args: []string{"drift", "--demo", "--json"}, isJSON: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != 0 {
					t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
				}
				if errBuf.Len() != 0 {
					t.Fatalf("expected empty stderr, got %q", errBuf.String())
				}
				if tc.isJSON {
					var rep analyzer.DriftReport
					if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
						t.Fatalf("invalid json: %v\n%s", err, out.String())
					}
					if rep.TotalDrifted < 1 || len(rep.Entries) != rep.TotalDrifted {
						t.Fatalf("unexpected drift report: %+v", rep)
					}
					return
				}
				text := out.String()
				for _, want := range []string{"NODE", "NODEPOOL", "DRIFT REASONS", "EXPIRES", "ROTATION", "BLOCKER", "AMIDrift"} {
					if !strings.Contains(text, want) {
						t.Fatalf("expected %q in drift table output:\n%s", want, text)
					}
				}
			})
		}
	})

	t.Run("doctor demo table and json exit 1 on failures", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			args   []string
			isJSON bool
		}{
			{name: "table", args: []string{"doctor", "--demo"}},
			{name: "-o json", args: []string{"doctor", "--demo", "-o", "json"}, isJSON: true},
			{name: "--json", args: []string{"doctor", "--demo", "--json"}, isJSON: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != 1 {
					t.Fatalf("expected exit 1 on doctor failures, got %d (stdout=%s, stderr=%s)", code, out.String(), errBuf.String())
				}
				if errBuf.Len() != 0 {
					t.Fatalf("expected empty stderr, got %q", errBuf.String())
				}
				if tc.isJSON {
					var rep analyzer.DoctorReport
					if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
						t.Fatalf("invalid json: %v\n%s", err, out.String())
					}
					if !rep.HasFailures() || len(rep.Checks) < 7 {
						t.Fatalf("unexpected doctor report: %+v", rep)
					}
					return
				}
				text := out.String()
				for _, want := range []string{"ID", "TITLE", "MESSAGE", "HINT", "KARP001", "KARP007", "[FAIL]", "PASS,", "WARN,", "FAIL"} {
					if !strings.Contains(text, want) {
						t.Fatalf("expected %q in doctor table output:\n%s", want, text)
					}
				}
			})
		}
	})

	t.Run("cost demo table and json", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			args   []string
			isJSON bool
		}{
			{name: "table", args: []string{"cost", "--demo"}},
			{name: "-o json", args: []string{"cost", "--demo", "-o", "json"}, isJSON: true},
			{name: "--json", args: []string{"cost", "--demo", "--json"}, isJSON: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != 0 {
					t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
				}
				if errBuf.Len() != 0 {
					t.Fatalf("expected empty stderr, got %q", errBuf.String())
				}
				if tc.isJSON {
					var rep analyzer.CostReport
					if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
						t.Fatalf("invalid json: %v\n%s", err, out.String())
					}
					if rep.TotalNodes < 1 || rep.TotalMonthlyUSD <= 0 || len(rep.NodePools) < 1 {
						t.Fatalf("unexpected cost report: %+v", rep)
					}
					return
				}
				text := out.String()
				for _, want := range []string{"NODEPOOL", "NODES", "SPOT/OD", "HOURLY", "MONTHLY", "BLOCKED $/MO", "CPU(U/R/L)", "MEM(U/R/L)", "Total Monthly", "Spot %", "Blocked Consolidation Savings"} {
					if !strings.Contains(text, want) {
						t.Fatalf("expected %q in cost table output:\n%s", want, text)
					}
				}
			})
		}
	})
}

func TestCLI_TopAndPricing(t *testing.T) {
	t.Parallel()

	t.Run("top and pricing help exit 0", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			args []string
			want string
		}{
			{name: "top --help", args: []string{"top", "--help"}, want: "-no-tui"},
			{name: "top --help mouse flag", args: []string{"top", "--help"}, want: "-mouse"},
			{name: "pricing --help", args: []string{"pricing", "--help"}, want: "-instance"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var out, errBuf bytes.Buffer
				code := run(tc.args, &out, &errBuf)
				if code != 0 {
					t.Fatalf("args %v: expected exit 0, got %d (stderr=%s)", tc.args, code, errBuf.String())
				}
				if out.Len() != 0 {
					t.Fatalf("args %v: expected empty stdout, got %q", tc.args, out.String())
				}
				if !strings.Contains(errBuf.String(), tc.want) {
					t.Fatalf("args %v: expected %q on stderr, got %q", tc.args, tc.want, errBuf.String())
				}
			})
		}
	})

	t.Run("top --demo --no-tui renders static summary", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"top", "--demo", "--no-tui"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", errBuf.String())
		}
		text := out.String()
		for _, want := range []string{
			"Cluster KPIs",
			"Monthly Spend:",
			"What-If Consolidation Savings:",
			"Nodes (sorted by Blocked $/mo DESC):",
			"Doctor Summary:",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected %q in top --demo --no-tui output:\n%s", want, text)
			}
		}
	})

	t.Run("pricing --instance m6i.xlarge prints rates", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"pricing", "--instance", "m6i.xlarge"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", errBuf.String())
		}
		text := out.String()
		for _, want := range []string{"Instance:", "m6i.xlarge", "Provider:", "aws", "On-Demand:", "Spot:"} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected %q in pricing output:\n%s", want, text)
			}
		}
	})

	t.Run("pricing default summary and error handling", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"pricing"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if !strings.Contains(out.String(), "Pricing Catalog:") {
			t.Fatalf("expected Pricing Catalog summary:\n%s", out.String())
		}

		out.Reset()
		errBuf.Reset()
		code = run([]string{"pricing", "--instance", "does-not-exist.99xlarge"}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("expected exit 1 for unknown instance, got %d", code)
		}
		if out.Len() != 0 || errBuf.Len() == 0 {
			t.Fatalf("expected stderr error and empty stdout, got out=%q err=%q", out.String(), errBuf.String())
		}

		out.Reset()
		errBuf.Reset()
		code = run([]string{"top", "--demo", "--interval", "0s"}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("expected exit 2 for invalid interval, got %d", code)
		}
	})
}

func TestSilenceKlog(t *testing.T) {
	origStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	defer func() {
		os.Stderr = origStderr
	}()

	silenceKlog()
	klog.Errorf("Unexpected error when reading response body: context deadline exceeded")
	klog.Flush()

	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	_ = r.Close()

	if len(got) != 0 {
		t.Fatalf("expected klog stderr to be silenced, got %q", string(got))
	}
}

func TestCLI_EventsDemo(t *testing.T) {
	t.Parallel()

	t.Run("events demo table", func(t *testing.T) {
		t.Parallel()
		var out, errBuf bytes.Buffer
		code := run([]string{"events", "--demo"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", errBuf.String())
		}
		text := out.String()
		for _, want := range []string{"TIME", "CATEGORY", "REASON", "OBJECT", "COUNT", "MESSAGE", "CAPACITY", "DISRUPTION", "Summary: 5 event(s)"} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected %q in events table output:\n%s", want, text)
			}
		}
	})

	t.Run("events demo --json and -o json", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"events", "--demo", "--json"},
			{"events", "--demo", "-o", "json"},
		} {
			var out, errBuf bytes.Buffer
			code := run(args, &out, &errBuf)
			if code != 0 {
				t.Fatalf("args %v: expected exit 0, got %d (stderr=%s)", args, code, errBuf.String())
			}
			var rep analyzer.EventsReport
			if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
				t.Fatalf("args %v: invalid json: %v\n%s", args, err, out.String())
			}
			if rep.TotalEvents != 5 || rep.CapacityCount != 2 || rep.DisruptCount != 3 {
				t.Fatalf("args %v: unexpected events report: %+v", args, rep)
			}
		}
	})

	t.Run("events invalid flags exit 2", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"events", "--demo", "-o", "yaml"},
			{"events", "--demo", "--timeout", "0s"},
		} {
			var out, errBuf bytes.Buffer
			code := run(args, &out, &errBuf)
			if code != 2 {
				t.Fatalf("args %v: expected exit 2, got %d", args, code)
			}
			if out.Len() != 0 || errBuf.Len() == 0 {
				t.Fatalf("args %v: expected stderr error and empty stdout", args)
			}
		}
	})
}

func TestCLI_TopDebugLog(t *testing.T) {
	t.Parallel()

	t.Run("top --demo --no-tui --debug-log writes timestamped entries", func(t *testing.T) {
		t.Parallel()
		logPath := filepath.Join(t.TempDir(), "debug.log")
		var out, errBuf bytes.Buffer
		code := run([]string{"top", "--demo", "--no-tui", "--debug-log", logPath}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", errBuf.String())
		}

		info, err := os.Stat(logPath)
		if err != nil {
			t.Fatalf("stat debug log: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions, got %04o", perm)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read debug log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected at least 2 log lines, got %d:\n%s", len(lines), string(data))
		}
		for _, line := range lines {
			ts, _, ok := strings.Cut(line, " ")
			if !ok {
				t.Fatalf("expected space-delimited timestamp in line %q", line)
			}
			if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
				t.Fatalf("invalid RFC3339Nano timestamp %q in line %q: %v", ts, line, err)
			}
		}
		content := string(data)
		for _, want := range []string{"startup version=", "interval=", "initial LoadSnapshot ok", "nodes="} {
			if !strings.Contains(content, want) {
				t.Fatalf("expected %q in debug log:\n%s", want, content)
			}
		}
	})

	t.Run("newDebugLogger is goroutine-safe", func(t *testing.T) {
		t.Parallel()
		logPath := filepath.Join(t.TempDir(), "concurrent.log")
		logFn, closer, err := newDebugLogger(logPath)
		if err != nil {
			t.Fatalf("newDebugLogger: %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < 10; j++ {
					logFn("worker=%d iter=%d", id, j)
				}
			}(i)
		}
		wg.Wait()
		if err := closer.Close(); err != nil {
			t.Fatalf("close debug log: %v", err)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read concurrent log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) != 80 {
			t.Fatalf("expected 80 lines, got %d", len(lines))
		}
	})
}
