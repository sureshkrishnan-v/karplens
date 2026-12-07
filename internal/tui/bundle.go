package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/model"
	"github.com/sureshkrishnan-v/karplens/internal/pricing"
)

const (
	// BucketBudgetStarved identifies nodes whose consolidation is blocked solely by an exhausted NodePool budget.
	BucketBudgetStarved = "Budget Starved"
	// BucketBudgetLocked identifies nodes whose consolidation is disabled solely by an intentional 0/0 NodePool budget.
	BucketBudgetLocked = "Budget Locked"
	// BucketPDBDeadlock identifies nodes blocked solely by a zero-disruption PodDisruptionBudget.
	BucketPDBDeadlock = "PDB Deadlock"
	// BucketDoNotDisrupt identifies nodes blocked solely by karpenter.sh/do-not-disrupt=true.
	BucketDoNotDisrupt = "do-not-disrupt"
	// BucketStandaloneHostPath identifies nodes blocked solely by standalone pods or hostPath volumes.
	BucketStandaloneHostPath = "Standalone / hostPath"
	// BucketMultiBlocker identifies nodes blocked by two or more distinct disruption blocker categories.
	BucketMultiBlocker = "Multi-blocker"
)

// WhatIfBucket aggregates blocked monthly consolidation savings for a mutually
// exclusive blocker category.
type WhatIfBucket struct {
	Label      string  `json:"label"`
	NodeCount  int     `json:"nodeCount"`
	MonthlyUSD float64 `json:"monthlyUSD"`
}

// NodePoolSummary aggregates live capacity, spend, and disruption budget health
// for a single Karpenter NodePool.
type NodePoolSummary struct {
	Name                string                     `json:"name"`
	NodeClassRef        string                     `json:"nodeClassRef,omitempty"`
	ConsolidationPolicy string                     `json:"consolidationPolicy,omitempty"`
	ConsolidateAfter    string                     `json:"consolidateAfter,omitempty"`
	Ready               bool                       `json:"ready"`
	NodeCount           int                        `json:"nodeCount"`
	SpotCount           int                        `json:"spotCount"`
	OnDemandCount       int                        `json:"onDemandCount"`
	HourlyUSD           float64                    `json:"hourlyUSD"`
	MonthlyUSD          float64                    `json:"monthlyUSD"`
	BlockedMonthlyUSD   float64                    `json:"blockedMonthlyUSD"`
	CPUUsedMillis       int64                      `json:"cpuUsedMillis"`
	CPULimitMillis      int64                      `json:"cpuLimitMillis"`
	CPUPct              float64                    `json:"cpuPct"`
	MemUsedBytes        int64                      `json:"memUsedBytes"`
	MemLimitBytes       int64                      `json:"memLimitBytes"`
	MemPct              float64                    `json:"memPct"`
	Budget              *analyzer.BudgetEvaluation `json:"budget,omitempty"`
	DriftedBudget       *analyzer.BudgetEvaluation `json:"driftedBudget,omitempty"`
	UnderutilizedBudget *analyzer.BudgetEvaluation `json:"underutilizedBudget,omitempty"`
	Taints              []model.Taint              `json:"taints,omitempty"`
	Requirements        []model.Requirement        `json:"requirements,omitempty"`
}

// PodPackingInfo captures a single pod's resource footprint and disruption
// blocker status on a node for the Visual Pod-Packing Map.
type PodPackingInfo struct {
	Name           string  `json:"name"`
	Namespace      string  `json:"namespace"`
	CPUMillis      int64   `json:"cpuMillis"`
	MemoryBytes    int64   `json:"memoryBytes"`
	CPUUsedMillis  int64   `json:"cpuUsedMillis,omitempty"`
	MemUsedBytes   int64   `json:"memUsedBytes,omitempty"`
	HasUsage       bool    `json:"hasUsage,omitempty"`
	CPULimitMillis int64   `json:"cpuLimitMillis,omitempty"`
	MemLimitBytes  int64   `json:"memLimitBytes,omitempty"`
	CPUPct         float64 `json:"cpuPct"`
	MemPct         float64 `json:"memPct"`
	Blocking       bool    `json:"blocking"`
	BlockReason    string  `json:"blockReason,omitempty"`
	IsDaemonSet    bool    `json:"isDaemonSet,omitempty"`
}

// SnapshotBundle contains all precomputed Karpenter diagnostics, FinOps spend,
// NodePool summaries, per-node pod packing maps, and What-If consolidation
// buckets for a point-in-time ClusterSnapshot.
type SnapshotBundle struct {
	CapturedAt        time.Time                          `json:"capturedAt"`
	Context           string                             `json:"context,omitempty"`
	Cost              *analyzer.CostReport               `json:"cost"`
	Drift             *analyzer.DriftReport              `json:"drift"`
	Doctor            *analyzer.DoctorReport             `json:"doctor"`
	Events            analyzer.EventsReport              `json:"events"`
	Pending           []analyzer.PendingPodDiagnosis     `json:"pending"`
	NodeDiags         map[string]*analyzer.NodeDiagnosis `json:"nodeDiagnoses"`
	NodePods          map[string][]PodPackingInfo        `json:"nodePods,omitempty"`
	NodePools         []NodePoolSummary                  `json:"nodePools"`
	WhatIf            []WhatIfBucket                     `json:"whatIf"`
	StarvedBudgets    int                                `json:"starvedBudgets"`
	ClusterCPUPct     float64                            `json:"clusterCPUPct"`
	ClusterMemPct     float64                            `json:"clusterMemPct"`
	ClusterCPUUsedPct float64                            `json:"clusterCPUUsedPct"`
	ClusterMemUsedPct float64                            `json:"clusterMemUsedPct"`
	HasClusterUsage   bool                               `json:"hasClusterUsage"`
}

// BuildBundle runs the full read-only diagnostic and FinOps analysis suite on
// snap and returns an immutable SnapshotBundle for the TUI and static renderer.
func BuildBundle(snap *model.ClusterSnapshot, cat *pricing.Catalog, now time.Time) (*SnapshotBundle, error) {
	if snap == nil {
		return nil, analyzer.ErrNilSnapshot
	}
	if cat == nil {
		cat = pricing.NewEmbeddedCatalog()
	}
	if now.IsZero() {
		now = snap.CapturedAt
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	costReport, err := analyzer.AnalyzeCost(snap, cat, now)
	if err != nil {
		return nil, fmt.Errorf("analyze cost: %w", err)
	}
	driftReport, err := analyzer.AnalyzeDrift(snap, now)
	if err != nil {
		return nil, fmt.Errorf("analyze drift: %w", err)
	}
	doctorReport, err := analyzer.RunDoctor(snap, now)
	if err != nil {
		return nil, fmt.Errorf("run doctor: %w", err)
	}
	eventsReport := analyzer.AnalyzeEvents(snap)
	pending := analyzer.AnalyzeAllPending(snap)

	var (
		totalCPUReq       int64
		totalCPUAlloc     int64
		totalMemReq       int64
		totalMemAlloc     int64
		totalCPUUsed      int64
		totalCPUUsedAlloc int64
		totalMemUsed      int64
		totalMemUsedAlloc int64
		hasClusterUsage   bool
	)
	nodeDiags := make(map[string]*analyzer.NodeDiagnosis, len(snap.Nodes))
	for i := range snap.Nodes {
		name := snap.Nodes[i].Name
		diag, err := analyzer.AnalyzeNode(snap, name, now)
		if err != nil {
			return nil, fmt.Errorf("analyze node %q: %w", name, err)
		}
		nodeDiags[name] = diag
		if diag.ManagedByKarpenter {
			totalCPUReq += diag.CPURequestedMillis
			totalCPUAlloc += diag.CPUAllocatableMillis
			totalMemReq += diag.MemRequestedBytes
			totalMemAlloc += diag.MemAllocatableBytes
			if diag.HasUsage {
				hasClusterUsage = true
				totalCPUUsed += diag.CPUUsedMillis
				totalCPUUsedAlloc += diag.CPUAllocatableMillis
				totalMemUsed += diag.MemUsedBytes
				totalMemUsedAlloc += diag.MemAllocatableBytes
			}
		}
	}

	clusterCPUPct := 0.0
	if totalCPUAlloc > 0 {
		clusterCPUPct = round1(float64(totalCPUReq) * 100.0 / float64(totalCPUAlloc))
	}
	clusterMemPct := 0.0
	if totalMemAlloc > 0 {
		clusterMemPct = round1(float64(totalMemReq) * 100.0 / float64(totalMemAlloc))
	}
	clusterCPUUsedPct := 0.0
	if hasClusterUsage && totalCPUUsedAlloc > 0 {
		clusterCPUUsedPct = round1(float64(totalCPUUsed) * 100.0 / float64(totalCPUUsedAlloc))
	}
	clusterMemUsedPct := 0.0
	if hasClusterUsage && totalMemUsedAlloc > 0 {
		clusterMemUsedPct = round1(float64(totalMemUsed) * 100.0 / float64(totalMemUsedAlloc))
	}

	nodePods := buildNodePodsMap(snap, nodeDiags)

	poolCosts := make(map[string]analyzer.NodePoolCost, len(costReport.NodePools))
	for _, pc := range costReport.NodePools {
		poolCosts[pc.NodePoolName] = pc
	}

	pools := make([]model.NodePoolInfo, len(snap.NodePools))
	copy(pools, snap.NodePools)
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })

	poolSummaries := make([]NodePoolSummary, 0, len(pools))
	starvedBudgets := 0
	for i := range pools {
		np := &pools[i]
		pc := poolCosts[np.Name]

		driftedBudget := analyzer.EvaluateNodePoolBudget(snap, np, "Drifted", now)
		underBudget := analyzer.EvaluateNodePoolBudget(snap, np, "Underutilized", now)
		emptyBudget := analyzer.EvaluateNodePoolBudget(snap, np, "Empty", now)
		primaryBudget := selectWorstBudget(driftedBudget, underBudget, emptyBudget)
		if primaryBudget != nil && primaryBudget.Starved {
			starvedBudgets++
		}

		cpuPct := 0.0
		if np.Limits.CPUMillis > 0 {
			cpuPct = round1(float64(np.Resources.CPUMillis) * 100.0 / float64(np.Limits.CPUMillis))
		}
		memPct := 0.0
		if np.Limits.MemoryBytes > 0 {
			memPct = round1(float64(np.Resources.MemoryBytes) * 100.0 / float64(np.Limits.MemoryBytes))
		}

		ready := true
		if c := model.FindCondition(np.Conditions, "Ready"); c != nil {
			ready = c.Status == "True"
		}

		classRef := np.NodeClassRef.Name
		if np.NodeClassRef.Kind != "" && np.NodeClassRef.Name != "" {
			classRef = np.NodeClassRef.Kind + "/" + np.NodeClassRef.Name
		}

		poolSummaries = append(poolSummaries, NodePoolSummary{
			Name:                np.Name,
			NodeClassRef:        classRef,
			ConsolidationPolicy: np.ConsolidationPolicy,
			ConsolidateAfter:    np.ConsolidateAfter,
			Ready:               ready,
			NodeCount:           pc.NodeCount,
			SpotCount:           pc.SpotCount,
			OnDemandCount:       pc.OnDemandCount,
			HourlyUSD:           pc.HourlyUSD,
			MonthlyUSD:          pc.MonthlyUSD,
			BlockedMonthlyUSD:   pc.BlockedMonthlyUSD,
			CPUUsedMillis:       np.Resources.CPUMillis,
			CPULimitMillis:      np.Limits.CPUMillis,
			CPUPct:              cpuPct,
			MemUsedBytes:        np.Resources.MemoryBytes,
			MemLimitBytes:       np.Limits.MemoryBytes,
			MemPct:              memPct,
			Budget:              primaryBudget,
			DriftedBudget:       driftedBudget,
			UnderutilizedBudget: underBudget,
			Taints:              np.Taints,
			Requirements:        np.Requirements,
		})
	}

	capturedAt := snap.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = now
	}

	bundle := &SnapshotBundle{
		CapturedAt:        capturedAt,
		Context:           snap.Context,
		Cost:              costReport,
		Drift:             driftReport,
		Doctor:            doctorReport,
		Events:            eventsReport,
		Pending:           pending,
		NodeDiags:         nodeDiags,
		NodePods:          nodePods,
		NodePools:         poolSummaries,
		StarvedBudgets:    starvedBudgets,
		ClusterCPUPct:     clusterCPUPct,
		ClusterMemPct:     clusterMemPct,
		ClusterCPUUsedPct: clusterCPUUsedPct,
		ClusterMemUsedPct: clusterMemUsedPct,
		HasClusterUsage:   hasClusterUsage,
	}
	bundle.WhatIf = ComputeWhatIfSavings(bundle)
	return bundle, nil
}

func buildNodePodsMap(snap *model.ClusterSnapshot, nodeDiags map[string]*analyzer.NodeDiagnosis) map[string][]PodPackingInfo {
	if snap == nil {
		return nil
	}
	blockersByNode := make(map[string]map[string]string, len(nodeDiags))
	for nodeName, diag := range nodeDiags {
		if diag == nil || len(diag.PodBlockers) == 0 {
			continue
		}
		bm := make(map[string]string, len(diag.PodBlockers))
		for _, pb := range diag.PodBlockers {
			bm[pb.Namespace+"/"+pb.PodName] = strings.Join(pb.Reasons, "; ")
		}
		blockersByNode[nodeName] = bm
	}

	out := make(map[string][]PodPackingInfo, len(snap.Nodes))
	for i := range snap.Pods {
		p := &snap.Pods[i]
		if p.NodeName == "" || p.Phase == "Succeeded" || p.Phase == "Failed" {
			continue
		}
		diag := nodeDiags[p.NodeName]
		var cpuPct, memPct float64
		if diag != nil {
			if diag.CPUAllocatableMillis > 0 {
				cpuPct = round1(float64(p.Requests.CPUMillis) * 100.0 / float64(diag.CPUAllocatableMillis))
			}
			if diag.MemAllocatableBytes > 0 {
				memPct = round1(float64(p.Requests.MemoryBytes) * 100.0 / float64(diag.MemAllocatableBytes))
			}
		}
		key := p.Namespace + "/" + p.Name
		reason := ""
		blocking := false
		if bm, ok := blockersByNode[p.NodeName]; ok {
			if r, found := bm[key]; found {
				blocking = true
				reason = r
			}
		}
		out[p.NodeName] = append(out[p.NodeName], PodPackingInfo{
			Name:           p.Name,
			Namespace:      p.Namespace,
			CPUMillis:      p.Requests.CPUMillis,
			MemoryBytes:    p.Requests.MemoryBytes,
			CPUUsedMillis:  p.Usage.CPUMillis,
			MemUsedBytes:   p.Usage.MemoryBytes,
			HasUsage:       p.HasUsage,
			CPULimitMillis: p.Limits.CPUMillis,
			MemLimitBytes:  p.Limits.MemoryBytes,
			CPUPct:         cpuPct,
			MemPct:         memPct,
			Blocking:       blocking,
			BlockReason:    reason,
			IsDaemonSet:    strings.EqualFold(p.OwnerKind, "DaemonSet"),
		})
	}

	for nodeName := range out {
		pods := out[nodeName]
		sort.SliceStable(pods, func(i, j int) bool {
			if pods[i].Blocking != pods[j].Blocking {
				return pods[i].Blocking
			}
			if pods[i].IsDaemonSet != pods[j].IsDaemonSet {
				return !pods[i].IsDaemonSet
			}
			if pods[i].CPUPct != pods[j].CPUPct {
				return pods[i].CPUPct > pods[j].CPUPct
			}
			return pods[i].Name < pods[j].Name
		})
		out[nodeName] = pods
	}
	return out
}

// ComputeWhatIfSavings partitions every blocked node's monthly savings into
// mutually exclusive blocker buckets whose sum always equals
// bundle.Cost.BlockedMonthlyUSD.
func ComputeWhatIfSavings(bundle *SnapshotBundle) []WhatIfBucket {
	if bundle == nil || bundle.Cost == nil || bundle.Cost.BlockedMonthlyUSD <= 0 {
		return nil
	}

	order := []string{
		BucketBudgetStarved,
		BucketBudgetLocked,
		BucketPDBDeadlock,
		BucketDoNotDisrupt,
		BucketStandaloneHostPath,
		BucketMultiBlocker,
	}
	buckets := make(map[string]*WhatIfBucket, len(order))
	for _, label := range order {
		buckets[label] = &WhatIfBucket{Label: label}
	}

	for _, nc := range bundle.Cost.Nodes {
		if nc.BlockedSavingsUSD <= 0 {
			continue
		}
		label := classifyWhatIfBucket(nc, bundle.NodeDiags[nc.NodeName])
		b := buckets[label]
		b.NodeCount++
		b.MonthlyUSD += nc.BlockedSavingsUSD
	}

	out := make([]WhatIfBucket, 0, len(order))
	sum := 0.0
	largestIdx := -1
	for _, label := range order {
		b := buckets[label]
		if b.NodeCount == 0 {
			continue
		}
		b.MonthlyUSD = round2(b.MonthlyUSD)
		sum += b.MonthlyUSD
		if largestIdx == -1 || b.MonthlyUSD > out[largestIdx].MonthlyUSD {
			largestIdx = len(out)
		}
		out = append(out, *b)
	}

	// Reconcile any cent-level rounding delta so sum(buckets) == Cost.BlockedMonthlyUSD.
	diff := round2(bundle.Cost.BlockedMonthlyUSD - round2(sum))
	if diff != 0 && largestIdx >= 0 {
		out[largestIdx].MonthlyUSD = round2(out[largestIdx].MonthlyUSD + diff)
	}

	return out
}

func classifyWhatIfBucket(nc analyzer.NodeCost, diag *analyzer.NodeDiagnosis) string {
	var (
		hasBudgetStarved        bool
		hasBudgetLocked         bool
		hasPDB                  bool
		hasDoNotDisrupt         bool
		hasStandaloneOrHostPath bool
	)

	if nc.Verdict == "BUDGET_STARVED" {
		hasBudgetStarved = true
	} else if nc.Verdict == "BUDGET_LOCKED" {
		hasBudgetLocked = true
	}
	if diag != nil {
		if diag.Budget != nil {
			if diag.Budget.Starved {
				hasBudgetStarved = true
			} else if diag.Budget.Locked {
				hasBudgetLocked = true
			}
		}
		for _, nb := range diag.NodeBlockers {
			if strings.Contains(strings.ToLower(nb), "do-not-disrupt") {
				hasDoNotDisrupt = true
			}
		}
		for _, pb := range diag.PodBlockers {
			for _, r := range pb.Reasons {
				low := strings.ToLower(r)
				switch {
				case strings.Contains(low, "pdb "):
					hasPDB = true
				case strings.Contains(low, "do-not-disrupt"):
					hasDoNotDisrupt = true
				case strings.Contains(low, "hostpath"), strings.Contains(low, "standalone"):
					hasStandaloneOrHostPath = true
				}
			}
		}
	}

	count := 0
	if hasBudgetStarved {
		count++
	}
	if hasBudgetLocked {
		count++
	}
	if hasPDB {
		count++
	}
	if hasDoNotDisrupt {
		count++
	}
	if hasStandaloneOrHostPath {
		count++
	}

	switch {
	case count > 1:
		return BucketMultiBlocker
	case hasBudgetStarved:
		return BucketBudgetStarved
	case hasBudgetLocked:
		return BucketBudgetLocked
	case hasPDB:
		return BucketPDBDeadlock
	case hasDoNotDisrupt:
		return BucketDoNotDisrupt
	case hasStandaloneOrHostPath:
		return BucketStandaloneHostPath
	default:
		return BucketMultiBlocker
	}
}

// ExportReportJSON atomically writes bundle as indented JSON to path with 0600
// file permissions.
func ExportReportJSON(bundle *SnapshotBundle, path string) error {
	if bundle == nil {
		return errors.New("tui: cannot export nil bundle")
	}
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("tui: export path is required")
	}

	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report json: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(trimmed)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".karplens-report-*.tmp")
	if err != nil {
		return fmt.Errorf("create export temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod export temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write export temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync export temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close export temp file: %w", err)
	}
	if err := os.Rename(tmpPath, trimmed); err != nil {
		return fmt.Errorf("rename export file: %w", err)
	}
	cleanup = false
	return nil
}

func selectWorstBudget(evals ...*analyzer.BudgetEvaluation) *analyzer.BudgetEvaluation {
	var best *analyzer.BudgetEvaluation
	for _, ev := range evals {
		if ev == nil {
			continue
		}
		if best == nil {
			best = ev
			continue
		}
		evRank := budgetSeverityRank(ev)
		bestRank := budgetSeverityRank(best)
		if evRank > bestRank {
			best = ev
			continue
		}
		if evRank == bestRank && ev.EffectiveAllowed < best.EffectiveAllowed {
			best = ev
		}
	}
	return best
}

func budgetSeverityRank(ev *analyzer.BudgetEvaluation) int {
	if ev.Starved {
		return 2
	}
	if ev.Locked {
		return 1
	}
	return 0
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
