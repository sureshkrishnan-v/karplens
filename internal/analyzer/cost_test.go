package analyzer_test

import (
	"errors"
	"testing"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/model"
	"github.com/sureshkrishnan-v/karplens/internal/pricing"
)

func TestAnalyzeCost_NilAndEmpty(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	t.Run("nil snapshot", func(t *testing.T) {
		t.Parallel()
		_, err := analyzer.AnalyzeCost(nil, pricing.NewEmbeddedCatalog(), now)
		if !errors.Is(err, analyzer.ErrNilSnapshot) {
			t.Fatalf("err = %v, want ErrNilSnapshot", err)
		}
	})

	t.Run("empty snapshot with nil catalog", func(t *testing.T) {
		t.Parallel()
		rep, err := analyzer.AnalyzeCost(&model.ClusterSnapshot{}, nil, now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.TotalNodes != 0 || rep.TotalMonthlyUSD != 0 || rep.SpotPct != 0 {
			t.Errorf("unexpected non-zero report: %+v", rep)
		}
		if len(rep.Nodes) != 0 || len(rep.NodePools) != 0 {
			t.Errorf("expected empty slices, got nodes=%d pools=%d", len(rep.Nodes), len(rep.NodePools))
		}
	})
}

func TestAnalyzeCost_VerdictsAndBlockedSavings(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	created := now.Add(-2 * time.Hour)
	cat := pricing.NewEmbeddedCatalog()

	cases := []struct {
		name               string
		snap               *model.ClusterSnapshot
		wantVerdict        string
		wantUnderutilized  bool
		wantBlockedSavings float64
		wantPriceKnown     bool
		wantHasBlocker     bool
	}{
		{
			name: "healthy well-utilized node",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					makeKarpNode("node-healthy", "default", "m6i.xlarge", "on-demand", true, created),
				},
				NodePools: []model.NodePoolInfo{
					{Name: "default", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
				},
				Pods: []model.PodInfo{
					makeWorkloadPod("app", "web-1", "node-healthy", 2500, 10<<30, nil),
				},
			},
			wantVerdict:        "HEALTHY",
			wantUnderutilized:  false,
			wantBlockedSavings: 0,
			wantPriceKnown:     true,
			wantHasBlocker:     false,
		},
		{
			name: "consolidatable empty node",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					makeKarpNode("node-empty", "default", "m6i.xlarge", "spot", true, created),
				},
				NodePools: []model.NodePoolInfo{
					{Name: "default", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
				},
			},
			wantVerdict:        "CONSOLIDATABLE",
			wantUnderutilized:  true,
			wantBlockedSavings: 0,
			wantPriceKnown:     true,
			wantHasBlocker:     false,
		},
		{
			name: "blocked underutilized node locks monthly savings",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					makeKarpNode("node-blocked", "default", "m6i.xlarge", "on-demand", true, created),
				},
				NodePools: []model.NodePoolInfo{
					{Name: "default", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
				},
				Pods: []model.PodInfo{
					makeWorkloadPod("app", "sticky-1", "node-blocked", 400, 1<<30, map[string]string{
						"karpenter.sh/do-not-disrupt": "true",
					}),
				},
			},
			wantVerdict:        "BLOCKED",
			wantUnderutilized:  true,
			wantBlockedSavings: 140.16, // 0.192 * 730
			wantPriceKnown:     true,
			wantHasBlocker:     true,
		},
		{
			name: "blocked well-utilized node has zero blocked waste",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					makeKarpNode("node-busy-blocked", "default", "m6i.xlarge", "on-demand", true, created),
				},
				NodePools: []model.NodePoolInfo{
					{Name: "default", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
				},
				Pods: []model.PodInfo{
					makeWorkloadPod("app", "busy-1", "node-busy-blocked", 3000, 12<<30, map[string]string{
						"karpenter.sh/do-not-disrupt": "true",
					}),
				},
			},
			wantVerdict:        "BLOCKED",
			wantUnderutilized:  false,
			wantBlockedSavings: 0,
			wantPriceKnown:     true,
			wantHasBlocker:     true,
		},
		{
			name: "budget locked empty node locks monthly savings",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					makeKarpNode("node-locked", "strict", "c6i.xlarge", "on-demand", true, created),
				},
				NodePools: []model.NodePoolInfo{
					{
						Name:                "strict",
						ConsolidationPolicy: "WhenEmptyOrUnderutilized",
						ConsolidateAfter:    "1m",
						Budgets:             []model.DisruptionBudget{{Nodes: "0"}},
					},
				},
			},
			wantVerdict:        "BUDGET_LOCKED",
			wantUnderutilized:  true,
			wantBlockedSavings: 124.10, // 0.17 * 730
			wantPriceKnown:     true,
			wantHasBlocker:     true,
		},
		{
			name: "unknown instance type reports unpriced",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					makeKarpNode("node-unknown", "default", "z99.giant", "on-demand", true, created),
				},
				NodePools: []model.NodePoolInfo{
					{Name: "default", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
				},
			},
			wantVerdict:        "CONSOLIDATABLE",
			wantUnderutilized:  true,
			wantBlockedSavings: 0,
			wantPriceKnown:     false,
			wantHasBlocker:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rep, err := analyzer.AnalyzeCost(tc.snap, cat, now)
			if err != nil {
				t.Fatalf("AnalyzeCost error: %v", err)
			}
			if len(rep.Nodes) != 1 {
				t.Fatalf("len(Nodes) = %d, want 1", len(rep.Nodes))
			}
			n := rep.Nodes[0]
			if n.Verdict != tc.wantVerdict {
				t.Errorf("Verdict = %q, want %q", n.Verdict, tc.wantVerdict)
			}
			if n.UnderutilizedWaste != tc.wantUnderutilized {
				t.Errorf("UnderutilizedWaste = %v, want %v", n.UnderutilizedWaste, tc.wantUnderutilized)
			}
			if n.BlockedSavingsUSD != tc.wantBlockedSavings {
				t.Errorf("BlockedSavingsUSD = %v, want %v", n.BlockedSavingsUSD, tc.wantBlockedSavings)
			}
			if n.PriceKnown != tc.wantPriceKnown {
				t.Errorf("PriceKnown = %v, want %v", n.PriceKnown, tc.wantPriceKnown)
			}
			if tc.wantHasBlocker && n.BlockerSummary == "" {
				t.Errorf("expected non-empty BlockerSummary")
			}
			if !tc.wantHasBlocker && n.BlockerSummary != "" {
				t.Errorf("expected empty BlockerSummary, got %q", n.BlockerSummary)
			}
		})
	}
}

func TestAnalyzeCost_AggregationAndDeterministicSorting(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	created := now.Add(-3 * time.Hour)
	cat := pricing.NewEmbeddedCatalog()

	snap := &model.ClusterSnapshot{
		CapturedAt: now,
		Nodes: []model.NodeInfo{
			// Unmanaged node must be ignored.
			{
				Name:        "system-node-0",
				Ready:       true,
				Labels:      map[string]string{"node.kubernetes.io/instance-type": "m6i.xlarge"},
				Allocatable: model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 << 30},
			},
			// Two identical-cost nodes in "general" to verify Name asc tie-break.
			makeKarpNode("node-b", "general", "m6i.xlarge", "on-demand", true, created),
			makeKarpNode("node-a", "general", "m6i.xlarge", "on-demand", true, created),
			// Spot node in "general".
			makeKarpNode("node-spot", "general", "m6i.xlarge", "spot", true, created),
			// Expensive GPU node in "gpu".
			makeKarpNode("node-gpu", "gpu", "g6.4xlarge", "on-demand", true, created),
		},
		NodePools: []model.NodePoolInfo{
			{Name: "general", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
			{Name: "gpu", ConsolidationPolicy: "WhenEmptyOrUnderutilized", ConsolidateAfter: "1m"},
		},
		Pods: []model.PodInfo{
			// Block node-a while underutilized so its $140.16/mo is counted as blocked savings.
			makeWorkloadPod("app", "blocker-a", "node-a", 200, 1<<30, map[string]string{
				"karpenter.sh/do-not-disrupt": "true",
			}),
			// Keep node-gpu healthy.
			makeWorkloadPod("ml", "trainer", "node-gpu", 3000, 12<<30, nil),
		},
	}

	rep, err := analyzer.AnalyzeCost(snap, cat, now)
	if err != nil {
		t.Fatalf("AnalyzeCost error: %v", err)
	}

	// Totals: 4 Karpenter nodes (system-node-0 skipped), 1 spot, 3 on-demand.
	if rep.TotalNodes != 4 || rep.SpotNodes != 1 || rep.OnDemandNodes != 3 {
		t.Fatalf("node counts = (total=%d, spot=%d, od=%d), want (4, 1, 3)",
			rep.TotalNodes, rep.SpotNodes, rep.OnDemandNodes)
	}
	if rep.SpotPct != 25.0 {
		t.Errorf("SpotPct = %v, want 25.0", rep.SpotPct)
	}

	// Expected monthly costs:
	// node-gpu:  1.3232 * 730 = 965.936 -> 965.94
	// node-a:    0.192  * 730 = 140.16
	// node-b:    0.192  * 730 = 140.16
	// node-spot: 0.067  * 730 = 48.91
	// Total: 1295.166 -> 1295.17
	if rep.TotalMonthlyUSD != 1295.17 {
		t.Errorf("TotalMonthlyUSD = %v, want 1295.17", rep.TotalMonthlyUSD)
	}
	if rep.SpotMonthlyUSD != 48.91 {
		t.Errorf("SpotMonthlyUSD = %v, want 48.91", rep.SpotMonthlyUSD)
	}
	if rep.OnDemandMonthlyUSD != 1246.26 {
		t.Errorf("OnDemandMonthlyUSD = %v, want 1246.26", rep.OnDemandMonthlyUSD)
	}
	if rep.BlockedMonthlyUSD != 140.16 {
		t.Errorf("BlockedMonthlyUSD = %v, want 140.16", rep.BlockedMonthlyUSD)
	}

	// Deterministic node ordering: MonthlyUSD desc, then NodeName asc.
	wantNodeOrder := []string{"node-gpu", "node-a", "node-b", "node-spot"}
	for i, wantName := range wantNodeOrder {
		if rep.Nodes[i].NodeName != wantName {
			t.Errorf("Nodes[%d].NodeName = %q, want %q", i, rep.Nodes[i].NodeName, wantName)
		}
	}

	// Deterministic NodePool ordering: "gpu" ($965.94) before "general" ($329.23).
	if len(rep.NodePools) != 2 {
		t.Fatalf("len(NodePools) = %d, want 2", len(rep.NodePools))
	}
	if rep.NodePools[0].NodePoolName != "gpu" || rep.NodePools[0].MonthlyUSD != 965.94 {
		t.Errorf("NodePools[0] = %+v, want gpu ($965.94)", rep.NodePools[0])
	}
	if rep.NodePools[1].NodePoolName != "general" ||
		rep.NodePools[1].NodeCount != 3 ||
		rep.NodePools[1].SpotCount != 1 ||
		rep.NodePools[1].OnDemandCount != 2 ||
		rep.NodePools[1].MonthlyUSD != 329.23 ||
		rep.NodePools[1].BlockedMonthlyUSD != 140.16 {
		t.Errorf("NodePools[1] = %+v, unexpected general pool aggregation", rep.NodePools[1])
	}
}

func makeKarpNode(name, pool, instanceType, capacityType string, ready bool, created time.Time) model.NodeInfo {
	return model.NodeInfo{
		Name:              name,
		Ready:             ready,
		CreationTimestamp: created,
		Labels: map[string]string{
			"karpenter.sh/nodepool":            pool,
			"node.kubernetes.io/instance-type": instanceType,
			"karpenter.sh/capacity-type":       capacityType,
			"topology.kubernetes.io/zone":      "us-east-1a",
		},
		Allocatable: model.ResourceList{
			CPUMillis:   4000,
			MemoryBytes: 16 << 30,
		},
	}
}

func makeWorkloadPod(ns, name, nodeName string, cpuMillis, memBytes int64, annotations map[string]string) model.PodInfo {
	return model.PodInfo{
		Name:        name,
		Namespace:   ns,
		NodeName:    nodeName,
		Phase:       "Running",
		OwnerKind:   "ReplicaSet",
		OwnerName:   name + "-rs",
		Annotations: annotations,
		Requests: model.ResourceList{
			CPUMillis:   cpuMillis,
			MemoryBytes: memBytes,
		},
	}
}
