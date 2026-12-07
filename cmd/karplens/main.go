// Package main implements the karplens read-only Karpenter v1 diagnostics CLI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"k8s.io/klog/v2"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/demo"
	"github.com/sureshkrishnan-v/karplens/internal/k8s"
	"github.com/sureshkrishnan-v/karplens/internal/model"
	"github.com/sureshkrishnan-v/karplens/internal/pricing"
	"github.com/sureshkrishnan-v/karplens/internal/tui"
)

var version = "v1.0.0"

func main() {
	silenceKlog()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// silenceKlog suppresses k8s.io/client-go klog output so stray stderr lines
// (for example, context deadline exceeded on best-effort metrics.k8s.io calls)
// cannot corrupt Bubble Tea's alt-screen TUI or pollute CLI output.
func silenceKlog() {
	fs := flag.NewFlagSet("klog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	klog.InitFlags(fs)
	if err := fs.Parse([]string{"-logtostderr=false", "-alsologtostderr=false", "-stderrthreshold=FATAL"}); err != nil {
		// Best-effort flag configuration; SetOutput still redirects log output.
		klog.SetOutput(io.Discard)
		return
	}
	klog.SetOutput(io.Discard)
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "karplens %s\n", version)
		return 0
	case "why", "why-not":
		return runWhy(args[1:], stdout, stderr)
	case "pending":
		return runPending(args[1:], stdout, stderr)
	case "drift":
		return runDrift(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "events":
		return runEvents(args[1:], stdout, stderr)
	case "cost":
		return runCost(args[1:], stdout, stderr)
	case "top":
		return runTop(args[1:], stdout, stderr)
	case "pricing":
		return runPricing(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `karplens — Read-only Karpenter v1 debugger, drift analyzer, and FinOps CLI

Usage:
  karplens <command> [flags]

Commands:
  why <node-or-pod>   Explain why a node is not consolidating/drifting or why a pod is Pending
  pending             Diagnose all Pending pods against every Karpenter NodePool
  drift               Inspect drifted Karpenter NodeClaims and rotation blockers
  doctor              Run Karpenter v1 cluster health checks (KARP001-KARP011)
  events              Streamline Karpenter Spot, capacity, disruption events and mid-drain nodes
  cost                Estimate Karpenter compute spend, Spot mix, and blocked consolidation savings
  top                 Launch interactive Karpenter FinOps & diagnostics TUI (--no-tui, --mouse, --debug-log <file>)
  pricing             Inspect or refresh the multi-cloud instance pricing cache
  version             Print version information
  help                Show this help message

Common Flags:
  --demo              Run against the built-in synthetic Karpenter v1 cluster
  -n, --namespace     Namespace for pod lookup or pending filter
  -o, --output        Output format: table (default) or json
  --json              Output as JSON (alias for -o json)
  --kubeconfig        Path to kubeconfig file
  --context           Kubernetes context name
  --timeout           Kubernetes API request timeout (default 30s)
`)
}

const defaultTimeout = 30 * time.Second

type commonFlags struct {
	demo       bool
	namespace  string
	output     string
	jsonOutput bool
	kubeconfig string
	context    string
	timeout    time.Duration
}

func registerCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	fs.BoolVar(&cf.demo, "demo", false, "Use built-in synthetic Karpenter v1 cluster")
	fs.StringVar(&cf.namespace, "n", "", "Namespace for pod lookup or filtering")
	fs.StringVar(&cf.namespace, "namespace", "", "Namespace for pod lookup or filtering")
	fs.StringVar(&cf.output, "o", "table", "Output format: table or json")
	fs.StringVar(&cf.output, "output", "table", "Output format: table or json")
	fs.BoolVar(&cf.jsonOutput, "json", false, "Output as JSON (alias for -o json)")
	fs.StringVar(&cf.kubeconfig, "kubeconfig", "", "Path to kubeconfig file")
	fs.StringVar(&cf.context, "context", "", "Kubernetes context name")
	fs.DurationVar(&cf.timeout, "timeout", defaultTimeout, "Kubernetes API request timeout")
}

func commonValueFlags() map[string]bool {
	return map[string]bool{
		"-n": true, "--n": true,
		"-namespace": true, "--namespace": true,
		"-o": true, "--o": true,
		"-output": true, "--output": true,
		"-kubeconfig": true, "--kubeconfig": true,
		"-context": true, "--context": true,
		"-timeout": true, "--timeout": true,
	}
}

func validateCommonFlags(cf *commonFlags, stderr io.Writer) int {
	if cf.jsonOutput {
		cf.output = "json"
	}
	if cf.output != "table" && cf.output != "json" {
		_, _ = fmt.Fprintf(stderr, "invalid output format %q (expected table or json)\n", cf.output)
		return 2
	}
	if cf.timeout <= 0 {
		_, _ = fmt.Fprintf(stderr, "invalid timeout %s (must be positive)\n", cf.timeout)
		return 2
	}
	return 0
}

func runWhy(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("why", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	registerCommonFlags(fs, &cf)

	reordered := reorderFlags(args, commonValueFlags())

	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if code := validateCommonFlags(&cf, stderr); code != 0 {
		return code
	}

	if fs.NArg() < 1 {
		_, _ = fmt.Fprintln(stderr, "usage: karplens why <node-or-pod> [--demo] [-n namespace] [-o table|json]")
		return 2
	}
	target := fs.Arg(0)

	snap, err := loadSnapshot(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}

	// If target contains "/" (namespace/pod), treat explicitly as pod.
	if ns, podName, ok := strings.Cut(target, "/"); ok {
		diag, err := analyzer.AnalyzePendingPod(snap, ns, podName)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		return writePendingSingle(stdout, stderr, cf.output, diag)
	}

	// Prefer node match when -n is not explicitly set.
	if cf.namespace == "" && hasNode(snap, target) {
		diag, err := analyzer.AnalyzeNode(snap, target, snap.CapturedAt)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		return writeNodeDiagnosis(stdout, stderr, cf.output, diag)
	}

	// Otherwise try pod diagnosis.
	podDiag, err := analyzer.AnalyzePendingPod(snap, cf.namespace, target)
	if err == nil {
		return writePendingSingle(stdout, stderr, cf.output, podDiag)
	}
	if !errors.Is(err, analyzer.ErrNotFound) {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	// Fallback to combined node/pod not-found message for clarity.
	_, _ = fmt.Fprintf(stderr, "error: %q not found as a node or pod in cluster snapshot\n", target)
	return 1
}

func runPending(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pending", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	registerCommonFlags(fs, &cf)

	reordered := reorderFlags(args, commonValueFlags())

	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if code := validateCommonFlags(&cf, stderr); code != 0 {
		return code
	}

	snap, err := loadSnapshot(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}

	all := analyzer.AnalyzeAllPending(snap)
	if cf.namespace != "" {
		filtered := make([]analyzer.PendingPodDiagnosis, 0, len(all))
		for _, p := range all {
			if p.Namespace == cf.namespace {
				filtered = append(filtered, p)
			}
		}
		all = filtered
	}

	if cf.output == "json" {
		return writeJSON(stdout, stderr, all)
	}

	if len(all) == 0 {
		_, _ = fmt.Fprintln(stdout, "No unschedulable Pending pods found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "POD\tNODEPOOL\tVERDICT\tREASONS")
	for _, diag := range all {
		podRef := fmt.Sprintf("%s/%s", diag.Namespace, diag.PodName)
		if len(diag.PoolResults) == 0 {
			_, _ = fmt.Fprintf(tw, "%s\t-\tNO_POOLS\t%s\n", podRef, diag.Summary)
			continue
		}
		for i, pr := range diag.PoolResults {
			label := podRef
			if i > 0 {
				label = ""
			}
			reasons := "-"
			if len(pr.Reasons) > 0 {
				reasons = strings.Join(pr.Reasons, "; ")
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", label, pr.NodePoolName, pr.Verdict, reasons)
		}
	}
	_ = tw.Flush()
	return 0
}

func runDrift(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("drift", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	registerCommonFlags(fs, &cf)

	reordered := reorderFlags(args, commonValueFlags())
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if code := validateCommonFlags(&cf, stderr); code != 0 {
		return code
	}

	snap, err := loadSnapshot(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}

	report, err := analyzer.AnalyzeDrift(snap, snap.CapturedAt)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error analyzing drift: %v\n", err)
		return 1
	}

	if cf.output == "json" {
		return writeJSON(stdout, stderr, report)
	}

	if len(report.Entries) == 0 {
		_, _ = fmt.Fprintln(stdout, "No drifted Karpenter NodeClaims found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NODE\tNODEPOOL\tDRIFT REASONS\tEXPIRES\tROTATION\tBLOCKER")
	for _, e := range report.Entries {
		nodeName := e.NodeName
		if nodeName == "" {
			nodeName = e.NodeClaimName
		}
		reasons := valueOrDash(e.DriftReason)
		if len(e.DriftSources) > 0 {
			reasons = strings.Join(e.DriftSources, ", ")
		}
		expiresCol := "-"
		if e.HasExpiry {
			expiresCol = formatExpiryDuration(e.ExpiresIn)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			valueOrDash(nodeName),
			valueOrDash(e.NodePoolName),
			reasons,
			expiresCol,
			e.RotationStatus,
			valueOrDash(e.BlockerSummary),
		)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintf(stdout, "\nSummary: %d drifted (%d ready to rotate, %d blocked)\n",
		report.TotalDrifted, report.ReadyCount, report.BlockedCount)
	return 0
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	registerCommonFlags(fs, &cf)

	reordered := reorderFlags(args, commonValueFlags())
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if code := validateCommonFlags(&cf, stderr); code != 0 {
		return code
	}

	snap, err := loadSnapshot(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}

	report, err := analyzer.RunDoctor(snap, snap.CapturedAt)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error running doctor checks: %v\n", err)
		return 1
	}

	if cf.output == "json" {
		if code := writeJSON(stdout, stderr, report); code != 0 {
			return code
		}
		if report.HasFailures() {
			return 1
		}
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "STATUS\tID\tTITLE\tMESSAGE\tHINT")
	for _, c := range report.Checks {
		_, _ = fmt.Fprintf(tw, "[%s]\t%s\t%s\t%s\t%s\n",
			c.Severity,
			c.ID,
			c.Title,
			c.Message,
			valueOrDash(c.Hint),
		)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintf(stdout, "\nSummary: %d PASS, %d WARN, %d FAIL\n",
		report.PassCount, report.WarnCount, report.FailCount)

	if report.HasFailures() {
		return 1
	}
	return 0
}

func runEvents(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("events", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	registerCommonFlags(fs, &cf)

	reordered := reorderFlags(args, commonValueFlags())
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if code := validateCommonFlags(&cf, stderr); code != 0 {
		return code
	}

	snap, err := loadSnapshot(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}

	report := analyzer.AnalyzeEvents(snap)
	if cf.output == "json" {
		return writeJSON(stdout, stderr, report)
	}

	if len(report.Events) == 0 && len(report.MidDrainNodes) == 0 {
		_, _ = fmt.Fprintln(stdout, "No Karpenter disruption events or mid-drain nodes found.")
		return 0
	}

	if len(report.MidDrainNodes) > 0 {
		_, _ = fmt.Fprintln(stdout, "Mid-Drain Nodes (karpenter.sh/disrupted:NoSchedule):")
		mtw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(mtw, "NODE\tNODEPOOL\tINSTANCE\tREMAINING PODS")
		for _, md := range report.MidDrainNodes {
			pods := "-"
			if len(md.RemainingPods) > 0 {
				pods = strings.Join(md.RemainingPods, ", ")
			}
			_, _ = fmt.Fprintf(mtw, "%s\t%s\t%s\t%s\n",
				md.NodeName,
				valueOrDash(md.NodePoolName),
				valueOrDash(md.InstanceType),
				pods,
			)
		}
		_ = mtw.Flush()
		if len(report.Events) > 0 {
			_, _ = fmt.Fprintln(stdout)
		}
	}

	if len(report.Events) > 0 {
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "TIME\tCATEGORY\tREASON\tOBJECT\tCOUNT\tMESSAGE")
		for _, ev := range report.Events {
			ts := "-"
			if !ev.LastTimestamp.IsZero() {
				ts = ev.LastTimestamp.UTC().Format(time.RFC3339)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n",
				ts,
				ev.Category,
				ev.Reason,
				valueOrDash(ev.InvolvedObject),
				ev.Count,
				ev.Message,
			)
		}
		_ = tw.Flush()
	}

	_, _ = fmt.Fprintf(stdout, "\nSummary: %d event(s) (%d SPOT, %d CAPACITY, %d DISRUPTION), %d mid-drain node(s)\n",
		report.TotalEvents, report.SpotCount, report.CapacityCount, report.DisruptCount, len(report.MidDrainNodes))
	return 0
}

func runCost(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cost", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var offline bool
	registerCommonFlags(fs, &cf)
	fs.BoolVar(&offline, "offline", false, "Disable background pricing cache refresh")

	reordered := reorderFlags(args, commonValueFlags())
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if code := validateCommonFlags(&cf, stderr); code != 0 {
		return code
	}

	snap, err := loadSnapshot(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}

	region := detectClusterRegion(snap)
	cat := pricing.LoadWithCache(pricing.DefaultCachePath(), region, offline || cf.demo)
	report, err := analyzer.AnalyzeCost(snap, cat, snap.CapturedAt)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error analyzing cost: %v\n", err)
		return 1
	}

	if cf.output == "json" {
		return writeJSON(stdout, stderr, report)
	}

	if report.TotalNodes == 0 {
		_, _ = fmt.Fprintln(stdout, "No Karpenter-managed nodes found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NODEPOOL\tNODES\tSPOT/OD\tHOURLY\tMONTHLY\tBLOCKED $/MO")
	for _, np := range report.NodePools {
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d/%d\t$%.4f\t$%.2f\t$%.2f\n",
			np.NodePoolName,
			np.NodeCount,
			np.SpotCount,
			np.OnDemandCount,
			np.HourlyUSD,
			np.MonthlyUSD,
			np.BlockedMonthlyUSD,
		)
	}
	_ = tw.Flush()

	_, _ = fmt.Fprintln(stdout, "\nPer-Node Waste Summary:")
	ntw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(ntw, "NODE\tNODEPOOL\tINSTANCE\tTYPE\tCPU(U/R/L)\tMEM(U/R/L)\tMONTHLY\tVERDICT\tBLOCKED $/MO\tBLOCKER")
	for _, n := range report.Nodes {
		cpuCol := fmt.Sprintf("-/%.0f%%/%.0f%%", n.CPUUtilizationPct, n.CPULimitPct)
		memCol := fmt.Sprintf("-/%.0f%%/%.0f%%", n.MemUtilizationPct, n.MemLimitPct)
		if n.HasUsage {
			cpuCol = fmt.Sprintf("%.0f%%/%.0f%%/%.0f%%", n.CPUUsedPct, n.CPUUtilizationPct, n.CPULimitPct)
			memCol = fmt.Sprintf("%.0f%%/%.0f%%/%.0f%%", n.MemUsedPct, n.MemUtilizationPct, n.MemLimitPct)
		}
		_, _ = fmt.Fprintf(ntw, "%s\t%s\t%s\t%s\t%s\t%s\t$%.2f\t%s\t$%.2f\t%s\n",
			n.NodeName,
			valueOrDash(n.NodePoolName),
			valueOrDash(n.InstanceType),
			valueOrDash(n.CapacityType),
			cpuCol,
			memCol,
			n.MonthlyUSD,
			n.Verdict,
			n.BlockedSavingsUSD,
			valueOrDash(n.BlockerSummary),
		)
	}
	_ = ntw.Flush()

	_, _ = fmt.Fprintln(stdout, "\nCluster Totals:")
	_, _ = fmt.Fprintf(stdout, "  Total Monthly:                 $%.2f ($%.4f/hr across %d nodes: %d spot, %d on-demand)\n",
		report.TotalMonthlyUSD, report.TotalHourlyUSD, report.TotalNodes, report.SpotNodes, report.OnDemandNodes)
	_, _ = fmt.Fprintf(stdout, "  Spot %%:                        %.1f%%\n", report.SpotPct)
	_, _ = fmt.Fprintf(stdout, "  Blocked Consolidation Savings: $%.2f/mo\n", report.BlockedMonthlyUSD)
	if report.PhantomNodes > 0 {
		_, _ = fmt.Fprintf(stdout, "  Phantom Utilized Nodes:        %d (high requests >=50%%, low actual usage <20%%; Karpenter consolidates on requests)\n", report.PhantomNodes)
	}
	if report.UnpricedNodes > 0 {
		_, _ = fmt.Fprintf(stdout, "  Unpriced Nodes:                %d\n", report.UnpricedNodes)
	}
	return 0
}

func runTop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("top", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		demoMode    bool
		interval    time.Duration
		noTUI       bool
		enableMouse bool
		offline     bool
		kubeconfig  string
		kubeCtx     string
		timeout     time.Duration
		debugLog    string
	)
	fs.BoolVar(&demoMode, "demo", false, "Use built-in synthetic Karpenter v1 cluster")
	fs.DurationVar(&interval, "interval", 10*time.Second, "Auto-refresh interval for live cluster mode")
	fs.BoolVar(&noTUI, "no-tui", false, "Print a static FinOps & diagnostics summary instead of launching the TUI")
	fs.BoolVar(&enableMouse, "mouse", false, "Enable mouse clicks and scroll wheel (disables plain terminal drag-to-copy)")
	fs.BoolVar(&offline, "offline", false, "Disable background pricing cache refresh")
	fs.StringVar(&kubeconfig, "kubeconfig", "", "Path to kubeconfig file")
	fs.StringVar(&kubeCtx, "context", "", "Kubernetes context name")
	fs.DurationVar(&timeout, "timeout", defaultTimeout, "Kubernetes API request timeout")
	fs.StringVar(&debugLog, "debug-log", "", "Write timestamped TUI debug logs to file")

	valueFlags := map[string]bool{
		"-interval": true, "--interval": true,
		"-kubeconfig": true, "--kubeconfig": true,
		"-context": true, "--context": true,
		"-timeout": true, "--timeout": true,
		"-debug-log": true, "--debug-log": true,
	}
	reordered := reorderFlags(args, valueFlags)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if interval <= 0 {
		_, _ = fmt.Fprintf(stderr, "invalid interval %s (must be positive)\n", interval)
		return 2
	}
	if timeout <= 0 {
		_, _ = fmt.Fprintf(stderr, "invalid timeout %s (must be positive)\n", timeout)
		return 2
	}

	var debugLogFn func(format string, args ...any)
	if strings.TrimSpace(debugLog) != "" {
		fn, logCloser, err := newDebugLogger(debugLog)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error opening debug log %q: %v\n", debugLog, err)
			return 1
		}
		defer logCloser.Close()
		debugLogFn = fn
		debugLogFn("startup version=%s interval=%s demo=%t no_tui=%t mouse=%t", version, interval, demoMode, noTUI, enableMouse)
	}

	cf := commonFlags{
		demo:       demoMode,
		kubeconfig: kubeconfig,
		context:    kubeCtx,
		timeout:    timeout,
	}
	loadStart := time.Now()
	snap, err := loadSnapshot(cf)
	if err != nil {
		if debugLogFn != nil {
			debugLogFn("initial LoadSnapshot failed duration=%s err=%v", time.Since(loadStart), err)
		}
		_, _ = fmt.Fprintf(stderr, "error loading cluster snapshot: %v\n", err)
		return 1
	}
	if debugLogFn != nil {
		debugLogFn("initial LoadSnapshot ok duration=%s nodes=%d", time.Since(loadStart), len(snap.Nodes))
	}

	region := detectClusterRegion(snap)
	cat := pricing.LoadWithCache(pricing.DefaultCachePath(), region, offline || demoMode)

	bundle, err := tui.BuildBundle(snap, cat, snap.CapturedAt)
	if err != nil {
		if debugLogFn != nil {
			debugLogFn("BuildBundle failed err=%v", err)
		}
		_, _ = fmt.Fprintf(stderr, "error building diagnostic bundle: %v\n", err)
		return 1
	}

	var refreshFn func(ctx context.Context) (*tui.SnapshotBundle, error)
	if !demoMode {
		refreshFn = func(ctx context.Context) (*tui.SnapshotBundle, error) {
			reqCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			freshSnap, err := k8s.LoadFromKubeconfig(reqCtx, kubeconfig, kubeCtx)
			if err != nil {
				return nil, err
			}
			return tui.BuildBundle(freshSnap, cat, freshSnap.CapturedAt)
		}
	}

	err = tui.Run(context.Background(), tui.RunOptions{
		Demo:        demoMode,
		NoTUI:       noTUI,
		EnableMouse: enableMouse,
		Interval:    interval,
		Initial:     bundle,
		RefreshFn:   refreshFn,
		Stdout:      stdout,
		Stdin:       os.Stdin,
		DebugLog:    debugLogFn,
	})
	if err != nil {
		if debugLogFn != nil {
			debugLogFn("tui.Run exited with err=%v", err)
		}
		_, _ = fmt.Fprintf(stderr, "error running top: %v\n", err)
		return 1
	}
	return 0
}

func newDebugLogger(path string) (func(format string, args ...any), io.Closer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	var mu sync.Mutex
	logFn := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339Nano), fmt.Sprintf(format, args...))
	}
	return logFn, f, nil
}

func runPricing(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pricing", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		update   bool
		provider string
		region   string
		instance string
	)
	fs.BoolVar(&update, "update", false, "Fetch fresh public pricing feeds and update the local cache")
	fs.StringVar(&provider, "provider", pricing.ProviderAll, "Cloud provider to refresh: aws, azure, or all")
	fs.StringVar(&region, "region", pricing.DefaultAWSRegion, "Cloud region for pricing lookup or refresh")
	fs.StringVar(&instance, "instance", "", "Inspect hourly and monthly pricing for a specific instance type")

	valueFlags := map[string]bool{
		"-provider": true, "--provider": true,
		"-region": true, "--region": true,
		"-instance": true, "--instance": true,
	}
	reordered := reorderFlags(args, valueFlags)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	normProvider := strings.ToLower(strings.TrimSpace(provider))
	switch normProvider {
	case "", pricing.ProviderAWS, pricing.ProviderAzure, pricing.ProviderAll:
	default:
		_, _ = fmt.Fprintf(stderr, "invalid provider %q (expected aws, azure, or all)\n", provider)
		return 2
	}

	cachePath := pricing.DefaultCachePath()
	cat := pricing.LoadWithCache(cachePath, region, true)

	if update {
		ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
		defer cancel()

		resolved := pricing.DetectProvider(normProvider, region)
		switch resolved {
		case pricing.ProviderAWS:
			if err := cat.RefreshFromURL(ctx, pricing.DefaultAWSFeedURL, region, cachePath); err != nil {
				_, _ = fmt.Fprintf(stderr, "error refreshing AWS pricing feed: %v\n", err)
				return 1
			}
		case pricing.ProviderAzure:
			if err := cat.RefreshFromURL(ctx, pricing.DefaultAzureFeedURL, region, cachePath); err != nil {
				_, _ = fmt.Fprintf(stderr, "error refreshing Azure pricing feed: %v\n", err)
				return 1
			}
		default:
			awsErr := cat.RefreshFromURL(ctx, pricing.DefaultAWSFeedURL, pricing.DefaultAWSRegion, cachePath)
			azureErr := cat.RefreshFromURL(ctx, pricing.DefaultAzureFeedURL, pricing.DefaultAzureRegion, cachePath)
			if awsErr != nil && azureErr != nil {
				_, _ = fmt.Fprintf(stderr, "error refreshing pricing feeds: aws=%v; azure=%v\n", awsErr, azureErr)
				return 1
			}
		}
		_, _ = fmt.Fprintf(stdout, "Updated pricing cache (%d instance types) -> %s\n", cat.Len(), valueOrDash(cachePath))
	}

	if strings.TrimSpace(instance) != "" {
		p, ok := cat.Lookup(instance)
		if !ok {
			_, _ = fmt.Fprintf(stderr, "error: instance type %q not found in pricing catalog\n", instance)
			return 1
		}
		odMonthly := p.OnDemandHourlyUSD * analyzer.HoursPerMonth
		spotMonthly := p.SpotHourlyUSD * analyzer.HoursPerMonth
		savingsPct := 0.0
		if p.OnDemandHourlyUSD > 0 && p.SpotHourlyUSD > 0 {
			savingsPct = (1.0 - p.SpotHourlyUSD/p.OnDemandHourlyUSD) * 100.0
		}
		_, _ = fmt.Fprintf(stdout, "Instance:   %s\n", strings.TrimSpace(instance))
		_, _ = fmt.Fprintf(stdout, "Provider:   %s\n", valueOrDash(p.Provider))
		_, _ = fmt.Fprintf(stdout, "On-Demand:  $%.4f/hr  ($%.2f/mo)\n", p.OnDemandHourlyUSD, odMonthly)
		if p.SpotHourlyUSD > 0 {
			_, _ = fmt.Fprintf(stdout, "Spot:       $%.4f/hr  ($%.2f/mo, %.1f%% savings)\n", p.SpotHourlyUSD, spotMonthly, savingsPct)
		} else {
			_, _ = fmt.Fprintln(stdout, "Spot:       -")
		}
		return 0
	}

	if !update {
		cacheStatus := "not cached (using embedded catalog)"
		if cachePath != "" {
			if info, err := os.Stat(cachePath); err == nil {
				cacheStatus = fmt.Sprintf("cached (%s, updated %s)", cachePath, info.ModTime().UTC().Format(time.RFC3339))
			}
		}
		_, _ = fmt.Fprintf(stdout, "Pricing Catalog: %d instance types loaded\n", cat.Len())
		_, _ = fmt.Fprintf(stdout, "Cache Status:    %s\n", cacheStatus)
		_, _ = fmt.Fprintf(stdout, "AWS Feed:        %s\n", pricing.DefaultAWSFeedURL)
		_, _ = fmt.Fprintf(stdout, "Azure Feed:      %s\n", pricing.DefaultAzureFeedURL)
		_, _ = fmt.Fprintln(stdout, "\nUse --instance <type> to inspect rates or --update [--provider aws|azure|all] [--region <region>] to refresh.")
	}
	return 0
}

func detectClusterRegion(snap *model.ClusterSnapshot) string {
	if snap == nil {
		return ""
	}
	for i := range snap.Nodes {
		labels := snap.Nodes[i].Labels
		if r := labels["topology.kubernetes.io/region"]; r != "" {
			return pricing.RegionFromZone(r)
		}
		if z := labels["topology.kubernetes.io/zone"]; z != "" {
			return pricing.RegionFromZone(z)
		}
	}
	for i := range snap.NodeClaims {
		if z := snap.NodeClaims[i].Zone; z != "" {
			return pricing.RegionFromZone(z)
		}
	}
	return ""
}

func loadSnapshot(cf commonFlags) (*model.ClusterSnapshot, error) {
	if cf.demo {
		return demo.Snapshot(), nil
	}
	timeout := cf.timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return k8s.LoadFromKubeconfig(ctx, cf.kubeconfig, cf.context)
}

func writeNodeDiagnosis(stdout, stderr io.Writer, format string, d *analyzer.NodeDiagnosis) int {
	if format == "json" {
		return writeJSON(stdout, stderr, d)
	}

	_, _ = fmt.Fprintf(stdout, "Node:        %s\n", d.NodeName)
	if d.NodeClaimName != "" {
		_, _ = fmt.Fprintf(stdout, "NodeClaim:   %s\n", d.NodeClaimName)
	}
	if d.NodePoolName != "" {
		_, _ = fmt.Fprintf(stdout, "NodePool:    %s\n", d.NodePoolName)
	}
	_, _ = fmt.Fprintf(stdout, "Instance:    %s (%s, %s)\n", valueOrDash(d.InstanceType), valueOrDash(d.CapacityType), valueOrDash(d.Zone))
	stateStr := d.State
	if d.Drifted && d.DriftReason != "" {
		stateStr = fmt.Sprintf("%s (%s)", d.State, d.DriftReason)
	}
	_, _ = fmt.Fprintf(stdout, "State:       %s\n", stateStr)
	_, _ = fmt.Fprintf(stdout, "Verdict:     %s\n", d.Verdict)
	cpuUsed := "Used N/A"
	memUsed := "Used N/A"
	if d.HasUsage {
		cpuUsed = fmt.Sprintf("Used %.1f%% (%dm)", d.CPUUsedPct, d.CPUUsedMillis)
		memUsed = fmt.Sprintf("Used %.1f%% (%s)", d.MemUsedPct, formatBytes(d.MemUsedBytes))
	}
	_, _ = fmt.Fprintf(stdout, "CPU:         %s | Req %.1f%% (%dm) | Lim %.1f%% (%dm) / %dm\n",
		cpuUsed, d.CPUUtilizationPct, d.CPURequestedMillis, d.CPULimitPct, d.CPULimitMillis, d.CPUAllocatableMillis)
	_, _ = fmt.Fprintf(stdout, "Memory:      %s | Req %.1f%% (%s) | Lim %.1f%% (%s) / %s\n",
		memUsed, d.MemUtilizationPct, formatBytes(d.MemRequestedBytes), d.MemLimitPct, formatBytes(d.MemLimitBytes), formatBytes(d.MemAllocatableBytes))

	if d.ConsolidationPolicy != "" {
		_, _ = fmt.Fprintf(stdout, "Policy:      %s (consolidateAfter=%s, elapsed=%t)\n",
			d.ConsolidationPolicy, valueOrDash(d.ConsolidateAfter), d.ConsolidateAfterElapsed)
	}
	if d.HasExpiry {
		_, _ = fmt.Fprintf(stdout, "Expires:     %s (%s)\n",
			formatExpiryDuration(d.ExpiresIn), d.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if d.PhantomUtilization {
		_, _ = fmt.Fprintf(stdout, "Phantom:     %s\n", d.PhantomSummary)
	}

	if d.Budget != nil {
		budgetTag := ""
		switch {
		case d.Budget.Starved:
			budgetTag = " [BUDGET_STARVED]"
		case d.Budget.Locked:
			budgetTag = " [BUDGET_LOCKED]"
		}
		_, _ = fmt.Fprintf(stdout, "Budget:      %s for %s%s\n", d.Budget.Summary, d.Budget.Reason, budgetTag)
	}

	if len(d.NodeBlockers) > 0 {
		_, _ = fmt.Fprintln(stdout, "\nNode Blockers:")
		for _, b := range d.NodeBlockers {
			_, _ = fmt.Fprintf(stdout, "  - %s\n", b)
		}
	}

	if len(d.PodBlockers) > 0 {
		_, _ = fmt.Fprintln(stdout, "\nBlocking Pods:")
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "  POD\tREASONS")
		for _, pb := range d.PodBlockers {
			_, _ = fmt.Fprintf(tw, "  %s/%s\t%s\n", pb.Namespace, pb.PodName, strings.Join(pb.Reasons, "; "))
		}
		_ = tw.Flush()
	}

	if len(d.DaemonSetPods) > 0 {
		_, _ = fmt.Fprintf(stdout, "\nDaemonSet Pods (informational, non-blocking): %s\n", strings.Join(d.DaemonSetPods, ", "))
	}

	if len(d.Events) > 0 {
		_, _ = fmt.Fprintln(stdout, "\nRecent Karpenter Events:")
		for _, ev := range d.Events {
			_, _ = fmt.Fprintf(stdout, "  - [%s] %s: %s\n", ev.LastTimestamp.Format(time.RFC3339), ev.Reason, ev.Message)
		}
	}

	return 0
}

func writePendingSingle(stdout, stderr io.Writer, format string, d *analyzer.PendingPodDiagnosis) int {
	if format == "json" {
		return writeJSON(stdout, stderr, d)
	}

	_, _ = fmt.Fprintf(stdout, "Pod:      %s/%s\n", d.Namespace, d.PodName)
	_, _ = fmt.Fprintf(stdout, "Summary:  %s\n", d.Summary)
	_, _ = fmt.Fprintln(stdout, "\nNodePool Evaluation:")
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "  NODEPOOL\tVERDICT\tREASONS")
	for _, pr := range d.PoolResults {
		reasons := "-"
		if len(pr.Reasons) > 0 {
			reasons = strings.Join(pr.Reasons, "; ")
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", pr.NodePoolName, pr.Verdict, reasons)
	}
	_ = tw.Flush()

	if len(d.Events) > 0 {
		_, _ = fmt.Fprintln(stdout, "\nRecent Events:")
		for _, ev := range d.Events {
			_, _ = fmt.Fprintf(stdout, "  - [%s] %s: %s\n", ev.LastTimestamp.Format(time.RFC3339), ev.Reason, ev.Message)
		}
	}
	return 0
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		_, _ = fmt.Fprintf(stderr, "error encoding json: %v\n", err)
		return 1
	}
	return 0
}

func hasNode(snap *model.ClusterSnapshot, name string) bool {
	for i := range snap.Nodes {
		if snap.Nodes[i].Name == name {
			return true
		}
	}
	return false
}

// reorderFlags moves flags before positional arguments so users can pass flags
// either before or after <node-or-pod> with Go's stdlib flag package.
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	flags := make([]string, 0, len(args))
	positional := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && valueFlags[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

func valueOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func formatBytes(b int64) string {
	const gi = 1024 * 1024 * 1024
	const mi = 1024 * 1024
	if b >= gi {
		return fmt.Sprintf("%.1fGi", float64(b)/float64(gi))
	}
	if b >= mi {
		return fmt.Sprintf("%dMi", b/mi)
	}
	return fmt.Sprintf("%dB", b)
}

func formatExpiryDuration(d time.Duration) string {
	expired := d <= 0
	if expired {
		d = -d
	}
	totalMinutes := int(d.Minutes())
	days := totalMinutes / (24 * 60)
	hours := (totalMinutes % (24 * 60)) / 60
	mins := totalMinutes % 60

	var span string
	switch {
	case days > 0:
		span = fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		span = fmt.Sprintf("%dh%dm", hours, mins)
	default:
		span = fmt.Sprintf("%dm", mins)
	}
	if expired {
		return fmt.Sprintf("EXPIRED (%s ago)", span)
	}
	return fmt.Sprintf("in %s", span)
}
