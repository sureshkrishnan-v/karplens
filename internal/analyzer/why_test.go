package analyzer_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/demo"
	"github.com/sureshkrishnan-v/karplens/internal/model"
)

func TestAnalyzeNode_DemoCluster(t *testing.T) {
	t.Parallel()

	snap := demo.Snapshot()
	now := snap.CapturedAt

	if len(snap.Nodes) != 6 {
		t.Fatalf("expected 6 demo nodes, got %d", len(snap.Nodes))
	}
	if len(snap.NodePools) != 2 {
		t.Fatalf("expected 2 demo NodePools, got %d", len(snap.NodePools))
	}
	if len(snap.Pods) != 14 {
		t.Fatalf("expected 14 demo pods, got %d", len(snap.Pods))
	}

	t.Run("node 101 blocked by PDB and do-not-disrupt", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "ip-10-0-1-101.ec2.internal", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diag.Verdict != "BLOCKED" {
			t.Fatalf("expected verdict BLOCKED, got %s", diag.Verdict)
		}
		if len(diag.PodBlockers) != 2 {
			t.Fatalf("expected 2 pod blockers, got %d: %+v", len(diag.PodBlockers), diag.PodBlockers)
		}
		if len(diag.DaemonSetPods) != 1 || diag.DaemonSetPods[0] != "kube-system/aws-node-101" {
			t.Fatalf("expected 1 DaemonSet pod, got %v", diag.DaemonSetPods)
		}
		joined := strings.Join(diag.Reasons, " | ")
		if !strings.Contains(joined, "ledger-db-pdb") || !strings.Contains(joined, "do-not-disrupt") {
			t.Fatalf("expected PDB and do-not-disrupt in reasons, got: %s", joined)
		}
		if len(diag.Events) != 1 || diag.Events[0].Reason != "DisruptionBlocked" {
			t.Fatalf("expected 1 DisruptionBlocked event, got %+v", diag.Events)
		}
	})

	t.Run("node 102 AMIDrift blocked by budget starvation", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "ip-10-0-1-102.ec2.internal", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !diag.Drifted || diag.DriftReason != "AMIDrift" {
			t.Fatalf("expected Drifted=true (AMIDrift), got drifted=%v reason=%q", diag.Drifted, diag.DriftReason)
		}
		if diag.Verdict != "BUDGET_STARVED" {
			t.Fatalf("expected verdict BUDGET_STARVED, got %s", diag.Verdict)
		}
		if diag.Budget == nil || !diag.Budget.Starved || diag.Budget.Allowed != 1 || diag.Budget.NotReadyNodes != 1 || diag.Budget.EffectiveAllowed != 0 {
			t.Fatalf("unexpected budget evaluation: %+v", diag.Budget)
		}
	})

	t.Run("node 103 blocked by standalone pod only (emptyDir non-blocking)", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "ip-10-0-1-103.ec2.internal", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diag.Verdict != "BLOCKED" {
			t.Fatalf("expected verdict BLOCKED, got %s", diag.Verdict)
		}
		joined := strings.Join(diag.Reasons, " | ")
		if !strings.Contains(joined, "standalone pod") {
			t.Fatalf("expected standalone pod reason, got: %s", joined)
		}
		if strings.Contains(joined, "emptyDir") {
			t.Fatalf("emptyDir should not block disruption in Karpenter v1, got: %s", joined)
		}
	})

	t.Run("node 104 NotReady", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "ip-10-0-1-104.ec2.internal", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diag.Verdict != "NOT_READY" {
			t.Fatalf("expected verdict NOT_READY, got %s", diag.Verdict)
		}
	})

	t.Run("node 201 healthy consolidatable spot node", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "ip-10-0-2-201.ec2.internal", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diag.Verdict != "CONSOLIDATABLE" {
			t.Fatalf("expected verdict CONSOLIDATABLE, got %s (reasons: %v)", diag.Verdict, diag.Reasons)
		}
		if diag.CapacityType != "spot" || diag.InstanceType != "m6i.large" {
			t.Fatalf("unexpected node metadata: cap=%s inst=%s", diag.CapacityType, diag.InstanceType)
		}
	})
}

func TestAnalyzeNode_EdgeCases(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 10, 30, 0, 0, time.UTC)

	if _, err := analyzer.AnalyzeNode(nil, "x", now); !errors.Is(err, analyzer.ErrNilSnapshot) {
		t.Fatalf("expected ErrNilSnapshot for nil snapshot, got %v", err)
	}
	if _, err := analyzer.AnalyzePendingPod(nil, "default", "x"); !errors.Is(err, analyzer.ErrNilSnapshot) {
		t.Fatalf("expected ErrNilSnapshot for nil snapshot on pod, got %v", err)
	}

	snap := &model.ClusterSnapshot{
		Nodes: []model.NodeInfo{
			{
				Name:              "unmanaged-1",
				Ready:             true,
				CreationTimestamp: now.Add(-time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * 1024 * 1024 * 1024},
			},
			{
				Name:              "window-blocked",
				Ready:             true,
				Labels:            map[string]string{"karpenter.sh/nodepool": "biz"},
				CreationTimestamp: now.Add(-time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * 1024 * 1024 * 1024},
			},
			{
				Name:              "fresh-node",
				Ready:             true,
				Labels:            map[string]string{"karpenter.sh/nodepool": "slow"},
				CreationTimestamp: now.Add(-10 * time.Second),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * 1024 * 1024 * 1024},
			},
			{
				Name:              "emptydir-node",
				Ready:             true,
				Labels:            map[string]string{"karpenter.sh/nodepool": "slow"},
				CreationTimestamp: now.Add(-time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * 1024 * 1024 * 1024},
			},
			{
				Name:              "hostpath-node",
				Ready:             true,
				Labels:            map[string]string{"karpenter.sh/nodepool": "slow"},
				CreationTimestamp: now.Add(-time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * 1024 * 1024 * 1024},
			},
		},
		Pods: []model.PodInfo{
			{
				Name:        "scratch-pod",
				Namespace:   "default",
				NodeName:    "emptydir-node",
				Phase:       "Running",
				OwnerKind:   "ReplicaSet",
				HasEmptyDir: true,
				Requests:    model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * 1024 * 1024},
			},
			{
				Name:        "hostpath-pod",
				Namespace:   "default",
				NodeName:    "hostpath-node",
				Phase:       "Running",
				OwnerKind:   "ReplicaSet",
				HasHostPath: true,
				Requests:    model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * 1024 * 1024},
			},
		},
		NodePools: []model.NodePoolInfo{
			{
				Name:                "biz",
				ConsolidationPolicy: "WhenEmptyOrUnderutilized",
				ConsolidateAfter:    "30s",
				Budgets: []model.DisruptionBudget{
					{Nodes: "10%"},
					// Active business-hours freeze: 09:00-17:00 UTC every day -> active at 10:30 UTC.
					{Nodes: "0", Schedule: "0 9 * * *", Duration: "8h"},
				},
			},
			{
				Name:                "slow",
				ConsolidationPolicy: "WhenEmptyOrUnderutilized",
				ConsolidateAfter:    "5m",
				Budgets:             []model.DisruptionBudget{{Nodes: "50%"}},
			},
		},
	}

	if _, err := analyzer.AnalyzeNode(snap, "missing-node", now); !errors.Is(err, analyzer.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing node, got %v", err)
	}
	if _, err := analyzer.AnalyzePendingPod(snap, "default", "missing-pod"); !errors.Is(err, analyzer.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing pod, got %v", err)
	}

	cases := []struct {
		name        string
		nodeName    string
		at          time.Time
		wantVerdict string
		wantAllowed *int
	}{
		{name: "unmanaged node", nodeName: "unmanaged-1", at: now, wantVerdict: "UNMANAGED"},
		{name: "cron window freeze active", nodeName: "window-blocked", at: now, wantVerdict: "BUDGET_LOCKED", wantAllowed: intPtr(0)},
		{name: "outside cron window", nodeName: "window-blocked", at: time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC), wantVerdict: "CONSOLIDATABLE", wantAllowed: intPtr(1)},
		{name: "waiting consolidateAfter", nodeName: "fresh-node", at: now, wantVerdict: "WAITING_CONSOLIDATE_AFTER"},
		{name: "emptyDir pod does not block", nodeName: "emptydir-node", at: now, wantVerdict: "CONSOLIDATABLE"},
		{name: "hostPath pod blocks", nodeName: "hostpath-node", at: now, wantVerdict: "BLOCKED"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			diag, err := analyzer.AnalyzeNode(snap, tc.nodeName, tc.at)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if diag.Verdict != tc.wantVerdict {
				t.Fatalf("expected verdict %s, got %s (budget=%+v)", tc.wantVerdict, diag.Verdict, diag.Budget)
			}
			if tc.wantAllowed != nil && (diag.Budget == nil || diag.Budget.Allowed != *tc.wantAllowed) {
				t.Fatalf("expected budget allowed=%d, got %+v", *tc.wantAllowed, diag.Budget)
			}
			if tc.wantVerdict == "BUDGET_LOCKED" {
				if diag.Budget == nil || !diag.Budget.Locked || diag.Budget.Starved {
					t.Fatalf("expected Locked=true Starved=false, got %+v", diag.Budget)
				}
				if diag.Budget.Summary != "0/0 configured (disruption disabled by budget)" {
					t.Fatalf("unexpected locked budget summary: %q", diag.Budget.Summary)
				}
			}
		})
	}
}

func intPtr(v int) *int { return &v }

func TestAnalyzePending_DemoCluster(t *testing.T) {
	t.Parallel()
	snap := demo.Snapshot()
	all := analyzer.AnalyzeAllPending(snap)
	if len(all) != 2 {
		t.Fatalf("expected 2 pending pods, got %d", len(all))
	}

	// Sorted deterministically: ml/gpu-trainer-0 then prod/checkout-api-7f9b.
	gpu := all[0]
	if gpu.Namespace != "ml" || gpu.PodName != "gpu-trainer-0" {
		t.Fatalf("unexpected first pending pod: %s/%s", gpu.Namespace, gpu.PodName)
	}
	for _, pr := range gpu.PoolResults {
		if pr.Verdict != "REJECTED" {
			t.Fatalf("expected gpu-trainer-0 to be REJECTED by %s, got %s", pr.NodePoolName, pr.Verdict)
		}
		joined := strings.Join(pr.Reasons, "; ")
		if pr.NodePoolName == "default" && !strings.Contains(joined, "accelerator=nvidia-l4") {
			t.Fatalf("expected selector rejection on default pool, got: %s", joined)
		}
		if pr.NodePoolName == "gpu-pool" && !strings.Contains(joined, "CPU limit reached") {
			t.Fatalf("expected CPU limit rejection on gpu-pool, got: %s", joined)
		}
	}

	checkout := all[1]
	if checkout.Namespace != "prod" || checkout.PodName != "checkout-api-7f9b" {
		t.Fatalf("unexpected second pending pod: %s/%s", checkout.Namespace, checkout.PodName)
	}
	for _, pr := range checkout.PoolResults {
		if pr.Verdict != "REJECTED" {
			t.Fatalf("expected checkout-api-7f9b to be REJECTED by %s, got %s", pr.NodePoolName, pr.Verdict)
		}
		joined := strings.Join(pr.Reasons, "; ")
		if pr.NodePoolName == "gpu-pool" && !strings.Contains(joined, "missing toleration") {
			t.Fatalf("expected missing toleration on gpu-pool, got: %s", joined)
		}
	}
}

func TestAnalyzePendingPod_NodeClassUnreadyAndMatch(t *testing.T) {
	t.Parallel()
	snap := &model.ClusterSnapshot{
		NodeClasses: []model.NodeClassInfo{
			{
				Name:       "broken-nc",
				Kind:       "EC2NodeClass",
				Conditions: []model.Condition{{Type: "Ready", Status: "False", Reason: "SubnetsNotReady"}},
			},
		},
		NodePools: []model.NodePoolInfo{
			{
				Name:         "broken",
				NodeClassRef: model.NodeClassRef{Name: "broken-nc"},
				Conditions:   []model.Condition{{Type: "NodeClassReady", Status: "False", Reason: "NodeClassNotReady", Message: "subnets empty"}},
			},
			{
				Name: "healthy",
				Requirements: []model.Requirement{
					{Key: "kubernetes.io/arch", Operator: "In", Values: []string{"amd64"}},
					{Key: "tier", Operator: "NotIn", Values: []string{"legacy"}},
					{Key: "zone-tag", Operator: "Exists"},
				},
				Taints: []model.Taint{{Key: "team", Value: "core", Effect: "NoSchedule"}},
				Limits: model.ResourceList{CPUMillis: 8000, MemoryBytes: 16 * 1024 * 1024 * 1024},
			},
		},
		Pods: []model.PodInfo{
			{
				Name:         "app-1",
				Namespace:    "default",
				Phase:        "Pending",
				NodeSelector: map[string]string{"kubernetes.io/arch": "amd64", "tier": "web", "zone-tag": "a"},
				Tolerations:  []model.Toleration{{Operator: "Exists"}},
				Requests:     model.ResourceList{CPUMillis: 1000, MemoryBytes: 1024 * 1024 * 1024},
			},
		},
	}

	diag, err := analyzer.AnalyzePendingPod(snap, "default", "app-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(diag.PoolResults) != 2 {
		t.Fatalf("expected 2 pool results, got %d", len(diag.PoolResults))
	}
	if diag.PoolResults[0].NodePoolName != "broken" || diag.PoolResults[0].Verdict != "REJECTED" {
		t.Fatalf("expected broken pool REJECTED, got %+v", diag.PoolResults[0])
	}
	if diag.PoolResults[1].NodePoolName != "healthy" || diag.PoolResults[1].Verdict != "MATCH" {
		t.Fatalf("expected healthy pool MATCH, got %+v", diag.PoolResults[1])
	}
}

func TestAnalyzeNode_UsageAndLimits(t *testing.T) {
	t.Parallel()

	const gi = 1024 * 1024 * 1024
	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)

	t.Run("node usage takes precedence over pod usage and limits exclude terminated pods", func(t *testing.T) {
		t.Parallel()
		snap := &model.ClusterSnapshot{
			Nodes: []model.NodeInfo{
				{
					Name:        "n-node-metrics",
					Ready:       true,
					Labels:      map[string]string{"karpenter.sh/nodepool": "default"},
					Allocatable: model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
					Usage:       model.ResourceList{CPUMillis: 800, MemoryBytes: 4 * gi},
					HasUsage:    true,
				},
			},
			Pods: []model.PodInfo{
				{
					Name: "p1", Namespace: "prod", NodeName: "n-node-metrics", Phase: "Running", OwnerKind: "ReplicaSet",
					Requests: model.ResourceList{CPUMillis: 1000, MemoryBytes: 4 * gi},
					Limits:   model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi},
					Usage:    model.ResourceList{CPUMillis: 500, MemoryBytes: 2 * gi},
					HasUsage: true,
				},
				{
					Name: "done-job", Namespace: "prod", NodeName: "n-node-metrics", Phase: "Succeeded", OwnerKind: "Job",
					Requests: model.ResourceList{CPUMillis: 1000, MemoryBytes: 4 * gi},
					Limits:   model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
				},
			},
		}

		diag, err := analyzer.AnalyzeNode(snap, "n-node-metrics", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if !diag.HasUsage {
			t.Fatal("expected HasUsage=true")
		}
		if diag.CPUUsedMillis != 800 || diag.CPUUsedPct != 20.0 || diag.MemUsedBytes != 4*gi || diag.MemUsedPct != 25.0 {
			t.Fatalf("expected node-level usage (800m/20%%, 4Gi/25%%), got CPU=%dm(%.1f%%) Mem=%d(%.1f%%)",
				diag.CPUUsedMillis, diag.CPUUsedPct, diag.MemUsedBytes, diag.MemUsedPct)
		}
		if diag.CPULimitMillis != 2000 || diag.CPULimitPct != 50.0 || diag.MemLimitBytes != 8*gi || diag.MemLimitPct != 50.0 {
			t.Fatalf("expected non-terminated pod limits (2000m/50%%, 8Gi/50%%), got CPU=%dm(%.1f%%) Mem=%d(%.1f%%)",
				diag.CPULimitMillis, diag.CPULimitPct, diag.MemLimitBytes, diag.MemLimitPct)
		}
	})

	t.Run("falls back to summing pod usage when node usage is absent", func(t *testing.T) {
		t.Parallel()
		snap := &model.ClusterSnapshot{
			Nodes: []model.NodeInfo{
				{
					Name:        "n-pod-fallback",
					Ready:       true,
					Labels:      map[string]string{"karpenter.sh/nodepool": "default"},
					Allocatable: model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi},
				},
			},
			Pods: []model.PodInfo{
				{
					Name: "p1", Namespace: "prod", NodeName: "n-pod-fallback", Phase: "Running", OwnerKind: "ReplicaSet",
					Requests: model.ResourceList{CPUMillis: 500, MemoryBytes: 2 * gi},
					Limits:   model.ResourceList{CPUMillis: 1000, MemoryBytes: 4 * gi},
					Usage:    model.ResourceList{CPUMillis: 200, MemoryBytes: 1 * gi},
					HasUsage: true,
				},
				{
					Name: "p2", Namespace: "prod", NodeName: "n-pod-fallback", Phase: "Running", OwnerKind: "ReplicaSet",
					Requests: model.ResourceList{CPUMillis: 500, MemoryBytes: 2 * gi},
					Limits:   model.ResourceList{CPUMillis: 1000, MemoryBytes: 4 * gi},
					Usage:    model.ResourceList{CPUMillis: 300, MemoryBytes: 1 * gi},
					HasUsage: true,
				},
			},
		}

		diag, err := analyzer.AnalyzeNode(snap, "n-pod-fallback", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if !diag.HasUsage || diag.CPUUsedMillis != 500 || diag.CPUUsedPct != 25.0 || diag.MemUsedBytes != 2*gi || diag.MemUsedPct != 25.0 {
			t.Fatalf("expected pod usage sum fallback (500m/25%%, 2Gi/25%%), got %+v", diag)
		}
	})

	t.Run("HasUsage is false when no metrics are present", func(t *testing.T) {
		t.Parallel()
		snap := &model.ClusterSnapshot{
			Nodes: []model.NodeInfo{
				{
					Name:        "n-no-metrics",
					Ready:       true,
					Labels:      map[string]string{"karpenter.sh/nodepool": "default"},
					Allocatable: model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				},
			},
			Pods: []model.PodInfo{
				{
					Name: "p1", Namespace: "prod", NodeName: "n-no-metrics", Phase: "Running", OwnerKind: "ReplicaSet",
					Requests: model.ResourceList{CPUMillis: 1000, MemoryBytes: 4 * gi},
					Limits:   model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi},
				},
			},
		}

		diag, err := analyzer.AnalyzeNode(snap, "n-no-metrics", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if diag.HasUsage || diag.CPUUsedMillis != 0 || diag.CPUUsedPct != 0 {
			t.Fatalf("expected HasUsage=false and zero usage, got %+v", diag)
		}
		if diag.CPULimitMillis != 2000 || diag.CPULimitPct != 50.0 {
			t.Fatalf("expected limits still computed when metrics absent, got %+v", diag)
		}
	})

	t.Run("demo over-provisioned GPU node has high Req and low Used", func(t *testing.T) {
		t.Parallel()
		snap := demo.Snapshot()
		diag, err := analyzer.AnalyzeNode(snap, "ip-10-0-3-301.ec2.internal", snap.CapturedAt)
		if err != nil {
			t.Fatalf("AnalyzeNode(301) failed: %v", err)
		}
		if !diag.HasUsage {
			t.Fatal("expected demo node 301 HasUsage=true")
		}
		if diag.CPUUtilizationPct <= 80.0 || diag.CPUUsedPct >= 30.0 {
			t.Fatalf("expected over-provisioned node 301 (Req>80%%, Used<30%%), got Req=%.1f%% Used=%.1f%%",
				diag.CPUUtilizationPct, diag.CPUUsedPct)
		}
		if diag.CPULimitPct <= diag.CPUUtilizationPct {
			t.Fatalf("expected CPULimitPct > CPUUtilizationPct, got Lim=%.1f%% Req=%.1f%%",
				diag.CPULimitPct, diag.CPUUtilizationPct)
		}
	})
}

func TestAnalyzePendingPod_ProvisioningFailures(t *testing.T) {
	t.Parallel()

	const gi = int64(1024 * 1024 * 1024)

	cases := []struct {
		name           string
		snap           *model.ClusterSnapshot
		wantSummarySub []string
		wantReasonSub  []string
	}{
		{
			name: "surfaces NodeRegistrationHealthy=False on matched pool",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:         "spot",
						Requirements: []model.Requirement{{Key: "kubernetes.io/arch", Operator: "In", Values: []string{"amd64"}}},
						Conditions: []model.Condition{
							{Type: "Ready", Status: "True"},
							{
								Type:    "NodeRegistrationHealthy",
								Status:  "False",
								Reason:  "RegistrationFailure",
								Message: "kubelet bootstrap failed on VPC endpoint",
							},
						},
					},
				},
				Pods: []model.PodInfo{
					{
						Name:         "api-0",
						Namespace:    "prod",
						Phase:        "Pending",
						NodeSelector: map[string]string{"kubernetes.io/arch": "amd64"},
						Requests:     model.ResourceList{CPUMillis: 500, MemoryBytes: gi},
					},
				},
			},
			wantSummarySub: []string{"provisioning is failing", "NodeRegistrationHealthy=False", "RegistrationFailure", "kubelet bootstrap failed"},
			wantReasonSub:  []string{"NodeRegistrationHealthy=False", "RegistrationFailure"},
		},
		{
			name: "surfaces NodeClaim Launched=False ICE and Registered=False on matched pool",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:         "spot",
						Requirements: []model.Requirement{{Key: "kubernetes.io/arch", Operator: "In", Values: []string{"amd64"}}},
						Conditions:   []model.Condition{{Type: "Ready", Status: "True"}},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "spot-abc12",
						NodePoolName: "spot",
						Conditions: []model.Condition{
							{
								Type:    "Launched",
								Status:  "False",
								Reason:  "InsufficientCapacityError",
								Message: "no capacity for c7i.xlarge in us-east-1b",
							},
						},
					},
					{
						Name:         "spot-def34",
						NodePoolName: "spot",
						Conditions: []model.Condition{
							{Type: "Launched", Status: "True"},
							{Type: "Registered", Status: "False", Reason: "NodeNotRegistered", Message: "security group blocked port 443"},
						},
					},
				},
				Pods: []model.PodInfo{
					{
						Name:         "api-0",
						Namespace:    "prod",
						Phase:        "Pending",
						NodeSelector: map[string]string{"kubernetes.io/arch": "amd64"},
						Requests:     model.ResourceList{CPUMillis: 500, MemoryBytes: gi},
					},
				},
			},
			wantSummarySub: []string{
				"provisioning is failing",
				"spot-abc12", "InsufficientCapacityError",
				"spot-def34", "NodeNotRegistered",
			},
			wantReasonSub: []string{
				"NodeClaim spot-abc12 Launched=False",
				"NodeClaim spot-def34 Registered=False",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			results := analyzer.AnalyzeAllPending(tc.snap)
			if len(results) != 1 {
				t.Fatalf("expected 1 pending diagnosis, got %d", len(results))
			}
			d := results[0]
			if len(d.PoolResults) != 1 || d.PoolResults[0].Verdict != "MATCH" {
				t.Fatalf("expected matched pool result, got %+v", d.PoolResults)
			}
			for _, sub := range tc.wantSummarySub {
				if !strings.Contains(d.Summary, sub) {
					t.Fatalf("expected summary %q to contain %q", d.Summary, sub)
				}
			}
			joinedReasons := strings.Join(d.PoolResults[0].Reasons, " | ")
			for _, sub := range tc.wantReasonSub {
				if !strings.Contains(joinedReasons, sub) {
					t.Fatalf("expected pool reasons %q to contain %q", joinedReasons, sub)
				}
			}
		})
	}
}

func TestAnalyzeNode_UnconsolidatableSpotEvent(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	const gi = int64(1024 * 1024 * 1024)

	snap := &model.ClusterSnapshot{
		CapturedAt: now,
		NodePools: []model.NodePoolInfo{
			{
				Name:                "spot",
				ConsolidationPolicy: "WhenEmptyOrUnderutilized",
				ConsolidateAfter:    "30s",
				Budgets:             []model.DisruptionBudget{{Nodes: "50%"}},
			},
		},
		Nodes: []model.NodeInfo{
			{
				Name:  "spot-node-1",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "spot",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
				},
				CreationTimestamp: now.Add(-2 * time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
			},
			{
				Name:  "spot-drifted-1",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "spot",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
				},
				CreationTimestamp: now.Add(-2 * time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
			},
		},
		NodeClaims: []model.NodeClaimInfo{
			{
				Name:         "spot-claim-1",
				NodeName:     "spot-node-1",
				NodePoolName: "spot",
				InstanceType: "m6i.xlarge",
				CapacityType: "spot",
			},
			{
				Name:         "spot-claim-drifted",
				NodeName:     "spot-drifted-1",
				NodePoolName: "spot",
				InstanceType: "m6i.xlarge",
				CapacityType: "spot",
				Conditions:   []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}},
			},
		},
		Pods: []model.PodInfo{
			{
				Name:      "worker-1",
				Namespace: "app",
				NodeName:  "spot-node-1",
				Phase:     "Running",
				OwnerKind: "ReplicaSet",
				Requests:  model.ResourceList{CPUMillis: 500, MemoryBytes: 1 * gi},
			},
			{
				Name:      "worker-2",
				Namespace: "app",
				NodeName:  "spot-drifted-1",
				Phase:     "Running",
				OwnerKind: "ReplicaSet",
				Requests:  model.ResourceList{CPUMillis: 500, MemoryBytes: 1 * gi},
			},
		},
		Events: []model.EventInfo{
			{
				InvolvedKind:  "Node",
				InvolvedName:  "spot-node-1",
				Reason:        "Unconsolidatable",
				Message:       "SpotToSpotConsolidation is disabled, can't replace a spot node with a spot node",
				LastTimestamp: now.Add(-2 * time.Minute),
			},
			{
				InvolvedKind:  "Node",
				InvolvedName:  "spot-drifted-1",
				Reason:        "Unconsolidatable",
				Message:       "SpotToSpotConsolidation is disabled, can't replace a spot node with a spot node",
				LastTimestamp: now.Add(-2 * time.Minute),
			},
		},
	}

	t.Run("spot node with Unconsolidatable event is not labeled CONSOLIDATABLE", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "spot-node-1", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if diag.Verdict != "UNCONSOLIDATABLE" {
			t.Fatalf("expected verdict UNCONSOLIDATABLE, got %s (reasons: %v)", diag.Verdict, diag.Reasons)
		}
		if !strings.Contains(strings.Join(diag.Reasons, " | "), "SpotToSpotConsolidation is disabled") {
			t.Fatalf("expected SpotToSpotConsolidation reason, got %v", diag.Reasons)
		}
	})

	t.Run("cost analyzer does not count UNCONSOLIDATABLE spot node as consolidatable or blocked savings", func(t *testing.T) {
		t.Parallel()
		costRep, err := analyzer.AnalyzeCost(snap, nil, now)
		if err != nil {
			t.Fatalf("AnalyzeCost failed: %v", err)
		}
		var found *analyzer.NodeCost
		for i := range costRep.Nodes {
			if costRep.Nodes[i].NodeName == "spot-node-1" {
				found = &costRep.Nodes[i]
				break
			}
		}
		if found == nil {
			t.Fatal("spot-node-1 not found in cost report")
		}
		if found.Verdict != "HEALTHY" || found.BlockedSavingsUSD != 0 {
			t.Fatalf("expected HEALTHY with 0 blocked savings, got verdict=%s blocked=%.2f", found.Verdict, found.BlockedSavingsUSD)
		}
	})

	t.Run("drifted spot node still reports DRIFTED_ELIGIBLE despite Unconsolidatable event", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "spot-drifted-1", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if diag.Verdict != "DRIFTED_ELIGIBLE" {
			t.Fatalf("expected verdict DRIFTED_ELIGIBLE, got %s", diag.Verdict)
		}
	})
}

func TestAnalyzeNode_ExpiryAndPhantomUtilization(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	const gi = int64(1024 * 1024 * 1024)

	snap := &model.ClusterSnapshot{
		CapturedAt: now,
		NodePools: []model.NodePoolInfo{
			{
				Name:        "default",
				ExpireAfter: "336h",
			},
			{
				Name:        "never-pool",
				ExpireAfter: "Never",
			},
		},
		Nodes: []model.NodeInfo{
			{
				Name:  "phantom-node",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
				},
				CreationTimestamp: now.Add(-100 * time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Usage:             model.ResourceList{CPUMillis: 400, MemoryBytes: 2 * gi}, // 10% CPU, 12.5% Mem
				HasUsage:          true,
			},
			{
				Name:  "never-node",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "never-pool",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
				},
				CreationTimestamp: now.Add(-100 * time.Hour),
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Usage:             model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi}, // 50% actual
				HasUsage:          true,
			},
		},
		NodeClaims: []model.NodeClaimInfo{
			{
				Name:              "default-phantom",
				NodeName:          "phantom-node",
				NodePoolName:      "default",
				CreationTimestamp: now.Add(-100 * time.Hour),
				Conditions:        []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}},
			},
			{
				Name:              "never-claim",
				NodeName:          "never-node",
				NodePoolName:      "never-pool",
				CreationTimestamp: now.Add(-100 * time.Hour),
			},
		},
		Pods: []model.PodInfo{
			{
				Name:      "ds-agent",
				Namespace: "kube-system",
				NodeName:  "phantom-node",
				Phase:     "Running",
				OwnerKind: "DaemonSet",
				Requests:  model.ResourceList{CPUMillis: 100, MemoryBytes: 256 * 1024 * 1024},
				Usage:     model.ResourceList{CPUMillis: 50, MemoryBytes: 128 * 1024 * 1024},
				HasUsage:  true,
			},
			{
				Name:      "heavy-overreq",
				Namespace: "payments",
				NodeName:  "phantom-node",
				Phase:     "Running",
				OwnerKind: "ReplicaSet",
				Requests:  model.ResourceList{CPUMillis: 2400, MemoryBytes: 8 * gi},
				Usage:     model.ResourceList{CPUMillis: 200, MemoryBytes: 1 * gi},
				HasUsage:  true,
			},
			{
				Name:      "small-overreq",
				Namespace: "payments",
				NodeName:  "phantom-node",
				Phase:     "Running",
				OwnerKind: "ReplicaSet",
				Requests:  model.ResourceList{CPUMillis: 600, MemoryBytes: 2 * gi},
				Usage:     model.ResourceList{CPUMillis: 100, MemoryBytes: 512 * 1024 * 1024},
				HasUsage:  true,
			},
			{
				Name:      "busy-app",
				Namespace: "prod",
				NodeName:  "never-node",
				Phase:     "Running",
				OwnerKind: "ReplicaSet",
				Requests:  model.ResourceList{CPUMillis: 2400, MemoryBytes: 8 * gi},
				Usage:     model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi},
				HasUsage:  true,
			},
		},
	}

	t.Run("detects phantom utilization and computes expiry countdown", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "phantom-node", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if !diag.HasExpiry || diag.ExpiresIn != 236*time.Hour {
			t.Fatalf("expected HasExpiry=true and ExpiresIn=236h, got has=%t in=%s", diag.HasExpiry, diag.ExpiresIn)
		}
		if !diag.PhantomUtilization {
			t.Fatalf("expected PhantomUtilization=true (cpuReq=%.1f%% cpuUsed=%.1f%% memReq=%.1f%% memUsed=%.1f%%)",
				diag.CPUUtilizationPct, diag.CPUUsedPct, diag.MemUtilizationPct, diag.MemUsedPct)
		}
		for _, want := range []string{"payments/heavy-overreq", "payments/small-overreq", "Karpenter consolidates on pod requests"} {
			if !strings.Contains(diag.PhantomSummary, want) {
				t.Fatalf("expected PhantomSummary to contain %q, got %q", want, diag.PhantomSummary)
			}
		}
		if strings.Contains(diag.PhantomSummary, "ds-agent") {
			t.Fatalf("DaemonSet pod should not be named in PhantomSummary: %q", diag.PhantomSummary)
		}
	})

	t.Run("Never expireAfter disables expiry and normal usage clears phantom flag", func(t *testing.T) {
		t.Parallel()
		diag, err := analyzer.AnalyzeNode(snap, "never-node", now)
		if err != nil {
			t.Fatalf("AnalyzeNode failed: %v", err)
		}
		if diag.HasExpiry {
			t.Fatalf("expected HasExpiry=false for expireAfter=Never, got %+v", diag)
		}
		if diag.PhantomUtilization {
			t.Fatalf("expected PhantomUtilization=false for utilized node, got %q", diag.PhantomSummary)
		}
	})

	t.Run("drift surfaces ExpiresIn and cost propagates PhantomUtilization", func(t *testing.T) {
		t.Parallel()
		driftRep, err := analyzer.AnalyzeDrift(snap, now)
		if err != nil {
			t.Fatalf("AnalyzeDrift failed: %v", err)
		}
		if len(driftRep.Entries) != 1 || !driftRep.Entries[0].HasExpiry || driftRep.Entries[0].ExpiresIn != 236*time.Hour {
			t.Fatalf("expected drifted entry with ExpiresIn=236h, got %+v", driftRep.Entries)
		}

		costRep, err := analyzer.AnalyzeCost(snap, nil, now)
		if err != nil {
			t.Fatalf("AnalyzeCost failed: %v", err)
		}
		if costRep.PhantomNodes != 1 {
			t.Fatalf("expected PhantomNodes=1, got %d", costRep.PhantomNodes)
		}
		foundPhantom := false
		for _, n := range costRep.Nodes {
			if n.NodeName == "phantom-node" && n.PhantomUtilization {
				foundPhantom = true
			}
		}
		if !foundPhantom {
			t.Fatalf("expected phantom-node to have PhantomUtilization=true in cost report")
		}
	})
}
