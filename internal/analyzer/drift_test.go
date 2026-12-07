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

func TestAnalyzeDrift_NilSnapshot(t *testing.T) {
	t.Parallel()

	_, err := analyzer.AnalyzeDrift(nil, time.Now().UTC())
	if !errors.Is(err, analyzer.ErrNilSnapshot) {
		t.Fatalf("expected ErrNilSnapshot, got %v", err)
	}
}

func TestAnalyzeDrift_DemoCluster(t *testing.T) {
	t.Parallel()

	snap := demo.Snapshot()
	report, err := analyzer.AnalyzeDrift(snap, snap.CapturedAt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if report.TotalDrifted != 1 {
		t.Fatalf("expected TotalDrifted=1, got %d", report.TotalDrifted)
	}
	if report.BlockedCount != 1 {
		t.Fatalf("expected BlockedCount=1, got %d", report.BlockedCount)
	}
	if report.ReadyCount != 0 {
		t.Fatalf("expected ReadyCount=0, got %d", report.ReadyCount)
	}
	if len(report.Entries) != 1 {
		t.Fatalf("expected 1 drift entry, got %d", len(report.Entries))
	}

	e := report.Entries[0]
	if e.NodeClaimName != "default-102" || e.NodeName != "ip-10-0-1-102.ec2.internal" || e.NodePoolName != "default" {
		t.Fatalf("unexpected entry identity: %+v", e)
	}
	if e.DriftReason != "AMIDrift" {
		t.Fatalf("expected DriftReason=AMIDrift, got %q", e.DriftReason)
	}
	if e.RotationStatus != analyzer.RotationStatusBudgetStarved {
		t.Fatalf("expected RotationStatus=%s, got %s", analyzer.RotationStatusBudgetStarved, e.RotationStatus)
	}
	if !strings.Contains(e.BlockerSummary, "budget starved") {
		t.Fatalf("expected budget starved summary, got %q", e.BlockerSummary)
	}
}

func TestAnalyzeDrift_Cases(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	twoHoursAgo := now.Add(-2 * time.Hour)
	const gi = int64(1024 * 1024 * 1024)

	cases := []struct {
		name           string
		snap           *model.ClusterSnapshot
		at             time.Time
		wantTotal      int
		wantReady      int
		wantBlocked    int
		wantFirstOrder []string
		wantReason     string
		wantStatus     string
		wantBlockerSub string
	}{
		{
			name: "clean cluster has no drift",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{
						Name:        "default",
						Kind:        "EC2NodeClass",
						AMIIDs:      []string{"ami-1"},
						Annotations: map[string]string{"karpenter.k8s.aws/ec2nodeclass-hash": "h1"},
					},
				},
				NodePools: []model.NodePoolInfo{
					{
						Name:         "default",
						NodeClassRef: model.NodeClassRef{Name: "default"},
						Annotations:  map[string]string{"karpenter.sh/nodepool-hash": "np1"},
					},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "node-1",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "default-1",
						NodeName:     "node-1",
						NodePoolName: "default",
						ImageID:      "ami-1",
						Annotations: map[string]string{
							"karpenter.sh/nodepool-hash":          "np1",
							"karpenter.k8s.aws/ec2nodeclass-hash": "h1",
						},
						Conditions: []model.Condition{{Type: "Ready", Status: "True"}},
					},
				},
			},
			at:          now,
			wantTotal:   0,
			wantReady:   0,
			wantBlocked: 0,
		},
		{
			name: "SecurityGroupDrift condition ready to rotate",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{Name: "default", Budgets: []model.DisruptionBudget{{Nodes: "50%"}}},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "node-sg",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-sg",
						NodeName:     "node-sg",
						NodePoolName: "default",
						Conditions: []model.Condition{
							{Type: "Drifted", Status: "True", Reason: "SecurityGroupDrift", Message: "security groups changed"},
						},
					},
				},
			},
			at:          now,
			wantTotal:   1,
			wantReady:   1,
			wantBlocked: 0,
			wantReason:  "SecurityGroupDrift",
			wantStatus:  analyzer.RotationStatusReady,
		},
		{
			name: "nodepool hash mismatch without Drifted condition",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:        "pool-a",
						Annotations: map[string]string{"karpenter.sh/nodepool-hash": "new-hash"},
						Budgets:     []model.DisruptionBudget{{Nodes: "1"}},
					},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "node-a",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "pool-a"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-a",
						NodeName:     "node-a",
						NodePoolName: "pool-a",
						Annotations:  map[string]string{"karpenter.sh/nodepool-hash": "old-hash"},
					},
				},
			},
			at:          now,
			wantTotal:   1,
			wantReady:   1,
			wantBlocked: 0,
			wantReason:  "NodePoolDrifted",
			wantStatus:  analyzer.RotationStatusReady,
		},
		{
			name: "ec2nodeclass hash mismatch blocked by PDB",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{
						Name:        "ec2-default",
						Kind:        "EC2NodeClass",
						Annotations: map[string]string{"karpenter.k8s.aws/ec2nodeclass-hash": "class-v2"},
					},
				},
				NodePools: []model.NodePoolInfo{
					{
						Name:         "pool-b",
						NodeClassRef: model.NodeClassRef{Name: "ec2-default"},
						Budgets:      []model.DisruptionBudget{{Nodes: "1"}},
					},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "node-b",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "pool-b"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-b",
						NodeName:     "node-b",
						NodePoolName: "pool-b",
						Annotations:  map[string]string{"karpenter.k8s.aws/ec2nodeclass-hash": "class-v1"},
					},
				},
				Pods: []model.PodInfo{
					{
						Name:      "db-0",
						Namespace: "prod",
						NodeName:  "node-b",
						Phase:     "Running",
						OwnerKind: "StatefulSet",
						Labels:    map[string]string{"app": "db"},
						Requests:  model.ResourceList{CPUMillis: 500, MemoryBytes: 1 * gi},
					},
				},
				PDBs: []model.PDBInfo{
					{
						Name:               "db-pdb",
						Namespace:          "prod",
						MatchLabels:        map[string]string{"app": "db"},
						CurrentHealthy:     1,
						DesiredHealthy:     1,
						DisruptionsAllowed: 0,
					},
				},
			},
			at:             now,
			wantTotal:      1,
			wantReady:      0,
			wantBlocked:    1,
			wantReason:     "EC2NodeClassDrifted",
			wantStatus:     analyzer.RotationStatusBlocked,
			wantBlockerSub: "db-pdb",
		},
		{
			name: "AMI drift with NotReady node",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{Name: "default", Kind: "EC2NodeClass", AMIIDs: []string{"ami-new"}},
				},
				NodePools: []model.NodePoolInfo{
					{Name: "default", NodeClassRef: model.NodeClassRef{Name: "default"}},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "node-nr",
						Ready:             false,
						Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
						CreationTimestamp: twoHoursAgo,
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-nr",
						NodeName:     "node-nr",
						NodePoolName: "default",
						ImageID:      "ami-old",
					},
				},
			},
			at:             now,
			wantTotal:      1,
			wantReady:      0,
			wantBlocked:    1,
			wantReason:     "AMIDrift",
			wantStatus:     analyzer.RotationStatusBlocked,
			wantBlockerSub: "NotReady",
		},
		{
			name: "nodeclaim without node object honors do-not-disrupt and zero now",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{{Name: "orphan-pool"}},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "orphan-claim",
						NodePoolName: "orphan-pool",
						Annotations:  map[string]string{"karpenter.sh/do-not-disrupt": "true"},
						Conditions:   []model.Condition{{Type: "Drifted", Status: "True", Reason: "SubnetDrift"}},
					},
				},
			},
			at:             time.Time{},
			wantTotal:      1,
			wantReady:      0,
			wantBlocked:    1,
			wantReason:     "SubnetDrift",
			wantStatus:     analyzer.RotationStatusBlocked,
			wantBlockerSub: "do-not-disrupt",
		},
		{
			name: "deterministic sorting by nodepool then nodename",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{Name: "zeta", Budgets: []model.DisruptionBudget{{Nodes: "100%"}}},
					{Name: "alpha", Budgets: []model.DisruptionBudget{{Nodes: "100%"}}},
				},
				Nodes: []model.NodeInfo{
					{Name: "node-2", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "alpha"}, CreationTimestamp: twoHoursAgo},
					{Name: "node-1", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "alpha"}, CreationTimestamp: twoHoursAgo},
					{Name: "node-0", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "zeta"}, CreationTimestamp: twoHoursAgo},
				},
				NodeClaims: []model.NodeClaimInfo{
					{Name: "z-0", NodeName: "node-0", NodePoolName: "zeta", Conditions: []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}}},
					{Name: "a-2", NodeName: "node-2", NodePoolName: "alpha", Conditions: []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}}},
					{Name: "a-1", NodeName: "node-1", NodePoolName: "alpha", Conditions: []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}}},
				},
			},
			at:             now,
			wantTotal:      3,
			wantReady:      3,
			wantBlocked:    0,
			wantFirstOrder: []string{"alpha/node-1", "alpha/node-2", "zeta/node-0"},
			wantReason:     "AMIDrift",
			wantStatus:     analyzer.RotationStatusReady,
		},
		{
			name: "drifted node in nodes=0 pool reports BUDGET_LOCKED",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{Name: "stateful", Budgets: []model.DisruptionBudget{{Nodes: "0"}}},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "stateful-1",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "stateful"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "stateful-claim-1",
						NodeName:     "stateful-1",
						NodePoolName: "stateful",
						Conditions:   []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}},
					},
				},
			},
			at:             now,
			wantTotal:      1,
			wantReady:      0,
			wantBlocked:    1,
			wantReason:     "AMIDrift",
			wantStatus:     analyzer.RotationStatusBudgetLocked,
			wantBlockerSub: "budget locked: 0/0 configured (disruption disabled by budget)",
		},
		{
			name: "AKSNodeClass hash mismatch detected",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{
						Name:        "aks-default",
						Kind:        "AKSNodeClass",
						Group:       "karpenter.azure.com",
						Annotations: map[string]string{"karpenter.azure.com/aksnodeclass-hash": "aks-v2"},
					},
				},
				NodePools: []model.NodePoolInfo{
					{
						Name:         "aks-pool",
						NodeClassRef: model.NodeClassRef{Group: "karpenter.azure.com", Kind: "AKSNodeClass", Name: "aks-default"},
						Budgets:      []model.DisruptionBudget{{Nodes: "1"}},
					},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "aks-node-1",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "aks-pool"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "aks-claim-1",
						NodeName:     "aks-node-1",
						NodePoolName: "aks-pool",
						Annotations:  map[string]string{"karpenter.azure.com/aksnodeclass-hash": "aks-v1"},
					},
				},
			},
			at:          now,
			wantTotal:   1,
			wantReady:   1,
			wantBlocked: 0,
			wantReason:  "AKSNodeClassDrifted",
			wantStatus:  analyzer.RotationStatusReady,
		},
		{
			name: "EKS Auto Mode NodeClass hash mismatch detected",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{
						Name:        "default",
						Kind:        "EC2NodeClass",
						Group:       "karpenter.k8s.aws",
						Annotations: map[string]string{"karpenter.k8s.aws/ec2nodeclass-hash": "ec2-v1"},
					},
					{
						Name:        "default",
						Kind:        "NodeClass",
						Group:       "eks.amazonaws.com",
						Annotations: map[string]string{"eks.amazonaws.com/nodeclass-hash": "eks-v2"},
					},
				},
				NodePools: []model.NodePoolInfo{
					{
						Name:         "auto-pool",
						NodeClassRef: model.NodeClassRef{Group: "eks.amazonaws.com", Kind: "NodeClass", Name: "default"},
						Budgets:      []model.DisruptionBudget{{Nodes: "1"}},
					},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "eks-auto-node-1",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "auto-pool"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "eks-auto-claim-1",
						NodeName:     "eks-auto-node-1",
						NodePoolName: "auto-pool",
						Annotations:  map[string]string{"eks.amazonaws.com/nodeclass-hash": "eks-v1"},
					},
				},
			},
			at:          now,
			wantTotal:   1,
			wantReady:   1,
			wantBlocked: 0,
			wantReason:  "NodeClassDrifted",
			wantStatus:  analyzer.RotationStatusReady,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			report, err := analyzer.AnalyzeDrift(tc.snap, tc.at)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if report.TotalDrifted != tc.wantTotal || report.ReadyCount != tc.wantReady || report.BlockedCount != tc.wantBlocked {
				t.Fatalf("counts mismatch: got total=%d ready=%d blocked=%d, want total=%d ready=%d blocked=%d",
					report.TotalDrifted, report.ReadyCount, report.BlockedCount,
					tc.wantTotal, tc.wantReady, tc.wantBlocked)
			}
			if len(tc.wantFirstOrder) > 0 {
				for i, want := range tc.wantFirstOrder {
					got := report.Entries[i].NodePoolName + "/" + report.Entries[i].NodeName
					if got != want {
						t.Fatalf("entry[%d] order mismatch: got %q, want %q", i, got, want)
					}
				}
			}
			if tc.wantTotal > 0 {
				e := report.Entries[0]
				if tc.wantReason != "" && e.DriftReason != tc.wantReason {
					t.Fatalf("expected DriftReason=%q, got %q", tc.wantReason, e.DriftReason)
				}
				if tc.wantStatus != "" && e.RotationStatus != tc.wantStatus {
					t.Fatalf("expected RotationStatus=%q, got %q", tc.wantStatus, e.RotationStatus)
				}
				if tc.wantBlockerSub != "" && !strings.Contains(e.BlockerSummary, tc.wantBlockerSub) {
					t.Fatalf("expected BlockerSummary containing %q, got %q", tc.wantBlockerSub, e.BlockerSummary)
				}
			}
		})
	}
}
