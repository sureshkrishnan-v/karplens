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

func TestRunDoctor_NilSnapshot(t *testing.T) {
	t.Parallel()

	_, err := analyzer.RunDoctor(nil, time.Now().UTC())
	if !errors.Is(err, analyzer.ErrNilSnapshot) {
		t.Fatalf("expected ErrNilSnapshot, got %v", err)
	}

	var nilReport *analyzer.DoctorReport
	if nilReport.HasFailures() {
		t.Fatalf("expected nil DoctorReport.HasFailures() to be false")
	}
}

func TestRunDoctor_CleanClusterAllPass(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	twoHoursAgo := now.Add(-2 * time.Hour)
	const gi = int64(1024 * 1024 * 1024)

	snap := &model.ClusterSnapshot{
		CapturedAt: now,
		NodeClasses: []model.NodeClassInfo{
			{
				Name:   "default",
				Kind:   "EC2NodeClass",
				AMIIDs: []string{"ami-clean"},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True"},
					{Type: "AMIsReady", Status: "True"},
					{Type: "SubnetsReady", Status: "True"},
					{Type: "SecurityGroupsReady", Status: "True"},
					{Type: "InstanceProfileReady", Status: "True"},
				},
			},
		},
		NodePools: []model.NodePoolInfo{
			{
				Name:         "default",
				NodeClassRef: model.NodeClassRef{Name: "default"},
				Budgets:      []model.DisruptionBudget{{Nodes: "25%"}},
				Limits:       model.ResourceList{CPUMillis: 16000, MemoryBytes: 64 * gi},
				Conditions:   []model.Condition{{Type: "Ready", Status: "True"}},
			},
		},
		Nodes: []model.NodeInfo{
			{
				Name:              "clean-node-1",
				Ready:             true,
				Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
			},
		},
		NodeClaims: []model.NodeClaimInfo{
			{
				Name:         "default-clean-1",
				NodeName:     "clean-node-1",
				NodePoolName: "default",
				ImageID:      "ami-clean",
				Conditions:   []model.Condition{{Type: "Ready", Status: "True"}},
			},
		},
		Pods: []model.PodInfo{
			{
				Name:      "web-1",
				Namespace: "prod",
				NodeName:  "clean-node-1",
				Phase:     "Running",
				OwnerKind: "ReplicaSet",
				Labels:    map[string]string{"app": "web"},
				Requests:  model.ResourceList{CPUMillis: 2500, MemoryBytes: 5 * gi},
			},
		},
		PDBs: []model.PDBInfo{
			{
				Name:               "web-pdb",
				Namespace:          "prod",
				MatchLabels:        map[string]string{"app": "web"},
				CurrentHealthy:     2,
				DesiredHealthy:     1,
				DisruptionsAllowed: 1,
			},
		},
	}

	report, err := analyzer.RunDoctor(snap, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(report.Checks) != 11 {
		t.Fatalf("expected 11 checks, got %d", len(report.Checks))
	}
	if report.PassCount != 11 || report.WarnCount != 0 || report.FailCount != 0 {
		t.Fatalf("expected 11 pass / 0 warn / 0 fail, got pass=%d warn=%d fail=%d",
			report.PassCount, report.WarnCount, report.FailCount)
	}
	if report.HasFailures() {
		t.Fatalf("expected HasFailures()=false on clean cluster")
	}
	for _, c := range report.Checks {
		if c.Severity != analyzer.SeverityPass {
			t.Fatalf("expected %s to PASS, got %s (%s)", c.ID, c.Severity, c.Message)
		}
	}
}

func TestRunDoctor_DemoCluster(t *testing.T) {
	t.Parallel()

	snap := demo.Snapshot()
	report, err := analyzer.RunDoctor(snap, snap.CapturedAt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(report.Checks) != 11 {
		t.Fatalf("expected 11 doctor checks, got %d", len(report.Checks))
	}
	if !report.HasFailures() {
		t.Fatalf("expected demo cluster to report failures")
	}
	if report.PassCount != 4 || report.WarnCount != 5 || report.FailCount != 2 {
		t.Fatalf("unexpected summary counts: pass=%d warn=%d fail=%d",
			report.PassCount, report.WarnCount, report.FailCount)
	}

	want := map[string]struct {
		severity analyzer.CheckSeverity
		count    int
	}{
		"KARP001": {severity: analyzer.SeverityPass, count: 0},
		"KARP002": {severity: analyzer.SeverityFail, count: 1},
		"KARP003": {severity: analyzer.SeverityWarn, count: 1},
		"KARP004": {severity: analyzer.SeverityWarn, count: 1},
		"KARP005": {severity: analyzer.SeverityPass, count: 0},
		"KARP006": {severity: analyzer.SeverityFail, count: 2},
		"KARP007": {severity: analyzer.SeverityWarn, count: 1},
		"KARP008": {severity: analyzer.SeverityPass, count: 0},
		"KARP009": {severity: analyzer.SeverityPass, count: 0},
		"KARP010": {severity: analyzer.SeverityWarn, count: 1},
		"KARP011": {severity: analyzer.SeverityWarn, count: 1},
	}

	for _, c := range report.Checks {
		w, ok := want[c.ID]
		if !ok {
			t.Fatalf("unexpected check ID %q", c.ID)
		}
		if c.Severity != w.severity || c.Count != w.count {
			t.Fatalf("check %s mismatch: got severity=%s count=%d (targets=%v), want severity=%s count=%d",
				c.ID, c.Severity, c.Count, c.Targets, w.severity, w.count)
		}
	}
}

func TestRunDoctor_IndividualChecks(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	twoHoursAgo := now.Add(-2 * time.Hour)
	deletingAt := now.Add(-1 * time.Minute)
	const gi = int64(1024 * 1024 * 1024)

	cases := []struct {
		name           string
		snap           *model.ClusterSnapshot
		checkID        string
		wantSeverity   analyzer.CheckSeverity
		wantCount      int
		wantTargetSubs []string
	}{
		{
			name: "KARP001 detects failing NodeClass conditions",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{
						Name: "broken-ec2",
						Kind: "EC2NodeClass",
						Conditions: []model.Condition{
							{Type: "Ready", Status: "False", Reason: "SubnetsNotReady"},
							{Type: "SubnetsReady", Status: "False", Reason: "EmptySubnets"},
							{Type: "InstanceProfileReady", Status: "False"},
						},
					},
				},
			},
			checkID:        "KARP001",
			wantSeverity:   analyzer.SeverityFail,
			wantCount:      1,
			wantTargetSubs: []string{"EC2NodeClass/broken-ec2", "SubnetsReady=False", "InstanceProfileReady=False"},
		},
		{
			name: "KARP002 detects budget starvation from Deleting node",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{Name: "app", Budgets: []model.DisruptionBudget{{Nodes: "1"}}},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "node-del",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "app"},
						DeletionTimestamp: &deletingAt,
					},
				},
			},
			checkID:        "KARP002",
			wantSeverity:   analyzer.SeverityFail,
			wantCount:      1,
			wantTargetSubs: []string{"app", "1 Deleting"},
		},
		{
			name: "KARP003 warns on deadlocked PDB on Karpenter node",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					{Name: "k-node", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "default"}},
					{Name: "unmanaged-node", Ready: true},
				},
				Pods: []model.PodInfo{
					{Name: "api-0", Namespace: "prod", NodeName: "k-node", Phase: "Running", Labels: map[string]string{"app": "api"}, Requests: model.ResourceList{CPUMillis: 500, MemoryBytes: gi}},
					{Name: "other-0", Namespace: "prod", NodeName: "unmanaged-node", Phase: "Running", Labels: map[string]string{"app": "other"}, Requests: model.ResourceList{CPUMillis: 500, MemoryBytes: gi}},
				},
				PDBs: []model.PDBInfo{
					{Name: "api-pdb", Namespace: "prod", MatchLabels: map[string]string{"app": "api"}, CurrentHealthy: 1, DesiredHealthy: 1, DisruptionsAllowed: 0},
					{Name: "other-pdb", Namespace: "prod", MatchLabels: map[string]string{"app": "other"}, CurrentHealthy: 1, DesiredHealthy: 1, DisruptionsAllowed: 0},
				},
			},
			checkID:        "KARP003",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"prod/api-pdb"},
		},
		{
			name: "KARP004 warns on underutilized node pinned at node level",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{{Name: "default"}},
				Nodes: []model.NodeInfo{
					{
						Name:              "pinned-under",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
						Annotations:       map[string]string{"karpenter.sh/do-not-disrupt": "true"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
					{
						Name:              "pinned-full",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
						Annotations:       map[string]string{"karpenter.sh/do-not-disrupt": "true"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				Pods: []model.PodInfo{
					{Name: "tiny", Namespace: "default", NodeName: "pinned-under", Phase: "Running", OwnerKind: "ReplicaSet", Requests: model.ResourceList{CPUMillis: 100, MemoryBytes: 128 * 1024 * 1024}},
					{Name: "big", Namespace: "default", NodeName: "pinned-full", Phase: "Running", OwnerKind: "ReplicaSet", Requests: model.ResourceList{CPUMillis: 3000, MemoryBytes: 6 * gi}},
				},
			},
			checkID:        "KARP004",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"pinned-under", "pinned by node"},
		},
		{
			name: "KARP005 warns on non-DaemonSet pods missing CPU or memory requests",
			snap: &model.ClusterSnapshot{
				Nodes: []model.NodeInfo{
					{Name: "k-node", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "default"}},
				},
				Pods: []model.PodInfo{
					{Name: "ds-agent", Namespace: "kube-system", NodeName: "k-node", Phase: "Running", OwnerKind: "DaemonSet"},
					{Name: "done-job", Namespace: "batch", NodeName: "k-node", Phase: "Succeeded", OwnerKind: "Job"},
					{Name: "no-both", Namespace: "app", NodeName: "k-node", Phase: "Running", OwnerKind: "ReplicaSet"},
					{Name: "no-cpu", Namespace: "app", NodeName: "k-node", Phase: "Running", OwnerKind: "ReplicaSet", Requests: model.ResourceList{MemoryBytes: gi}},
					{Name: "no-mem", Namespace: "app", NodeName: "k-node", Phase: "Running", OwnerKind: "ReplicaSet", Requests: model.ResourceList{CPUMillis: 500}},
				},
			},
			checkID:        "KARP005",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      3,
			wantTargetSubs: []string{"app/no-both", "missing cpu, memory", "app/no-cpu", "missing cpu", "app/no-mem", "missing memory"},
		},
		{
			name: "KARP006 passes when pending pod matches at least one NodePool",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:         "general",
						Requirements: []model.Requirement{{Key: "kubernetes.io/arch", Operator: "In", Values: []string{"amd64"}}},
						Limits:       model.ResourceList{CPUMillis: 8000, MemoryBytes: 16 * gi},
					},
				},
				Pods: []model.PodInfo{
					{
						Name:         "ok-pending",
						Namespace:    "default",
						Phase:        "Pending",
						NodeSelector: map[string]string{"kubernetes.io/arch": "amd64"},
						Requests:     model.ResourceList{CPUMillis: 1000, MemoryBytes: gi},
					},
				},
			},
			checkID:      "KARP006",
			wantSeverity: analyzer.SeverityPass,
			wantCount:    0,
		},
		{
			name: "KARP007 warns when drifted NodeClaim is blocked by standalone pod",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{Name: "default", Budgets: []model.DisruptionBudget{{Nodes: "50%"}}},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "drifted-blocked",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-1",
						NodeName:     "drifted-blocked",
						NodePoolName: "default",
						Conditions:   []model.Condition{{Type: "Drifted", Status: "True", Reason: "AMIDrift"}},
					},
				},
				Pods: []model.PodInfo{
					{
						Name:      "manual-pod",
						Namespace: "ops",
						NodeName:  "drifted-blocked",
						Phase:     "Running",
						Requests:  model.ResourceList{CPUMillis: 500, MemoryBytes: gi},
					},
				},
			},
			checkID:        "KARP007",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"default/drifted-blocked", "AMIDrift", "standalone pod"},
		},
		{
			name: "KARP002 passes for intentional nodes=0 locked budget on stateful NodePool",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{Name: "stateful", Budgets: []model.DisruptionBudget{{Nodes: "0"}}},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "stateful-node-1",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "stateful"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
					{
						Name:              "stateful-node-2",
						Ready:             false,
						Labels:            map[string]string{"karpenter.sh/nodepool": "stateful"},
						CreationTimestamp: twoHoursAgo,
						Allocatable:       model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
					},
				},
			},
			checkID:      "KARP002",
			wantSeverity: analyzer.SeverityPass,
			wantCount:    0,
		},
		{
			name: "KARP001 dynamically reports EKS Auto Mode and AKS False and Unknown conditions",
			snap: &model.ClusterSnapshot{
				NodeClasses: []model.NodeClassInfo{
					{
						Name:  "auto-default",
						Kind:  "NodeClass",
						Group: "eks.amazonaws.com",
						Conditions: []model.Condition{
							{Type: "NodeRoleReady", Status: "False", Reason: "RoleNotFound"},
							{Type: "SubnetReady", Status: "Unknown", Reason: "AwaitingReconciliation"},
							{Type: "SecurityGroupReady", Status: "True"},
						},
					},
					{
						Name:  "aks-default",
						Kind:  "AKSNodeClass",
						Group: "karpenter.azure.com",
						Conditions: []model.Condition{
							{Type: "KubernetesVersionReady", Status: "False", Reason: "VersionUnavailable"},
							{Type: "NodeImageReady", Status: "Unknown"},
						},
					},
				},
			},
			checkID:      "KARP001",
			wantSeverity: analyzer.SeverityFail,
			wantCount:    2,
			wantTargetSubs: []string{
				"NodeClass/auto-default",
				"NodeRoleReady=False (RoleNotFound)",
				"SubnetReady=Unknown (AwaitingReconciliation)",
				"AKSNodeClass/aks-default",
				"KubernetesVersionReady=False (VersionUnavailable)",
				"NodeImageReady=Unknown",
			},
		},
		{
			name: "KARP008 fails on NodePool with NodeRegistrationHealthy=False",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name: "broken-pool",
						Conditions: []model.Condition{
							{
								Type:    "NodeRegistrationHealthy",
								Status:  "False",
								Reason:  "RegistrationFailure",
								Message: "kubelet failed to join cluster after 15m",
							},
						},
					},
					{
						Name: "healthy-pool",
						Conditions: []model.Condition{
							{Type: "NodeRegistrationHealthy", Status: "True"},
						},
					},
				},
			},
			checkID:        "KARP008",
			wantSeverity:   analyzer.SeverityFail,
			wantCount:      1,
			wantTargetSubs: []string{"broken-pool", "NodeRegistrationHealthy=False", "RegistrationFailure", "kubelet failed to join cluster"},
		},
		{
			name: "KARP009 fails on NodeClaim Launched=False (ICE) and Registered=False",
			snap: &model.ClusterSnapshot{
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-ice",
						NodePoolName: "spot",
						Conditions: []model.Condition{
							{
								Type:    "Launched",
								Status:  "False",
								Reason:  "InsufficientCapacityError",
								Message: "no capacity for m6i.xlarge in us-east-1a",
							},
						},
					},
					{
						Name:         "claim-boot",
						NodePoolName: "general",
						Conditions: []model.Condition{
							{Type: "Launched", Status: "True"},
							{Type: "Registered", Status: "False", Reason: "NodeNotRegistered", Message: "bootstrap timeout"},
						},
					},
				},
			},
			checkID:      "KARP009",
			wantSeverity: analyzer.SeverityFail,
			wantCount:    2,
			wantTargetSubs: []string{
				"spot/claim-ice", "Launched=False", "InsufficientCapacityError",
				"general/claim-boot", "Registered=False", "NodeNotRegistered",
			},
		},
		{
			name: "KARP009 warns on Initialized=False and stuck terminating NodeClaim > 5m",
			snap: &model.ClusterSnapshot{
				CapturedAt: now,
				NodeClaims: []model.NodeClaimInfo{
					{
						Name:         "claim-init",
						NodePoolName: "default",
						Conditions: []model.Condition{
							{Type: "Launched", Status: "True"},
							{Type: "Registered", Status: "True"},
							{Type: "Initialized", Status: "False", Reason: "StartupTaintPresent"},
						},
					},
					{
						Name:              "claim-stuck-del",
						NodePoolName:      "default",
						Deleting:          true,
						DeletionTimestamp: timePtr(now.Add(-12 * time.Minute)),
					},
					{
						Name:              "claim-recent-del",
						NodePoolName:      "default",
						Deleting:          true,
						DeletionTimestamp: timePtr(now.Add(-2 * time.Minute)),
					},
				},
			},
			checkID:      "KARP009",
			wantSeverity: analyzer.SeverityWarn,
			wantCount:    2,
			wantTargetSubs: []string{
				"default/claim-init", "Initialized=False", "StartupTaintPresent",
				"default/claim-stuck-del", "stuck terminating for 12m",
			},
		},
		{
			name: "KARP010 fails when NodePool CPU or GPU limit >= 95%",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:      "hot-cpu",
						Limits:    model.ResourceList{CPUMillis: 100000, MemoryBytes: 256 * gi},
						Resources: model.ResourceList{CPUMillis: 96000, MemoryBytes: 100 * gi},
					},
					{
						Name:      "hot-gpu",
						Limits:    model.ResourceList{Extra: map[string]int64{"nvidia.com/gpu": 4}},
						Resources: model.ResourceList{Extra: map[string]int64{"nvidia.com/gpu": 4}},
					},
					{
						Name:      "no-limits",
						Resources: model.ResourceList{CPUMillis: 50000},
					},
				},
			},
			checkID:      "KARP010",
			wantSeverity: analyzer.SeverityFail,
			wantCount:    2,
			wantTargetSubs: []string{
				"hot-cpu", "cpu=96.0%",
				"hot-gpu", "nvidia.com/gpu=100.0%",
			},
		},
		{
			name: "KARP010 warns when NodePool memory limit is between 85% and 95%",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:      "warm-mem",
						Limits:    model.ResourceList{CPUMillis: 100000, MemoryBytes: 100 * gi},
						Resources: model.ResourceList{CPUMillis: 40000, MemoryBytes: 88 * gi},
					},
				},
			},
			checkID:        "KARP010",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"warm-mem", "memory=88.0%"},
		},
		{
			name: "KARP010 passes when pools have no limits or are under 85%",
			snap: &model.ClusterSnapshot{
				NodePools: []model.NodePoolInfo{
					{
						Name:      "plenty",
						Limits:    model.ResourceList{CPUMillis: 100000, MemoryBytes: 200 * gi},
						Resources: model.ResourceList{CPUMillis: 50000, MemoryBytes: 100 * gi},
					},
					{
						Name:      "unlimited",
						Resources: model.ResourceList{CPUMillis: 50000},
					},
				},
			},
			checkID:      "KARP010",
			wantSeverity: analyzer.SeverityPass,
			wantCount:    0,
		},
		{
			name: "KARP011 warns on expiration cliff when >= 3 nodes expire within 24h",
			snap: &model.ClusterSnapshot{
				CapturedAt: now,
				NodePools: []model.NodePoolInfo{
					{Name: "batch", ExpireAfter: "336h"},
				},
				Nodes: []model.NodeInfo{
					{Name: "b-1", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "batch"}, CreationTimestamp: now.Add(-300 * time.Hour)},
					{Name: "b-2", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "batch"}, CreationTimestamp: now.Add(-295 * time.Hour)},
					{Name: "b-3", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "batch"}, CreationTimestamp: now.Add(-290 * time.Hour)},
				},
			},
			checkID:        "KARP011",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"batch", "expiration cliff", "3/3 nodes"},
		},
		{
			name: "KARP011 warns on expiration cliff when >= 25% of pool (>= 2 nodes) expire within 24h",
			snap: &model.ClusterSnapshot{
				CapturedAt: now,
				NodePools: []model.NodePoolInfo{
					{Name: "web", ExpireAfter: "720h"},
				},
				Nodes: []model.NodeInfo{
					{Name: "w-1", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "web"}, CreationTimestamp: now.Add(-700 * time.Hour)},
					{Name: "w-2", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "web"}, CreationTimestamp: now.Add(-690 * time.Hour)},
					{Name: "w-3", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "web"}, CreationTimestamp: now.Add(-400 * time.Hour)},
					{Name: "w-4", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "web"}, CreationTimestamp: now.Add(-200 * time.Hour)},
				},
			},
			checkID:        "KARP011",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"web", "2/4 nodes", "50.0%"},
		},
		{
			name: "KARP011 warns when already expired node is stuck behind blocker",
			snap: &model.ClusterSnapshot{
				CapturedAt: now,
				NodePools: []model.NodePoolInfo{
					{Name: "pinned", ExpireAfter: "24h"},
				},
				Nodes: []model.NodeInfo{
					{
						Name:              "old-node-1",
						Ready:             true,
						Labels:            map[string]string{"karpenter.sh/nodepool": "pinned"},
						Annotations:       map[string]string{"karpenter.sh/do-not-disrupt": "true"},
						CreationTimestamp: now.Add(-48 * time.Hour),
					},
				},
			},
			checkID:        "KARP011",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"pinned", "expired node(s) stuck behind blockers", "old-node-1 (BLOCKED)"},
		},
		{
			name: "KARP011 warns when terminationGracePeriod exceeds scheduled budget duration",
			snap: &model.ClusterSnapshot{
				CapturedAt: now,
				NodePools: []model.NodePoolInfo{
					{
						Name:                   "graceful",
						ExpireAfter:            "Never",
						TerminationGracePeriod: "30m",
						Budgets: []model.DisruptionBudget{
							{Nodes: "10%", Schedule: "0 2 * * *", Duration: "15m"},
						},
					},
				},
			},
			checkID:        "KARP011",
			wantSeverity:   analyzer.SeverityWarn,
			wantCount:      1,
			wantTargetSubs: []string{"graceful", "terminationGracePeriod (30m) exceeds scheduled disruption budget duration (15m"},
		},
		{
			name: "KARP011 passes when expirations are staggered and grace period fits budget",
			snap: &model.ClusterSnapshot{
				CapturedAt: now,
				NodePools: []model.NodePoolInfo{
					{
						Name:                   "staggered",
						ExpireAfter:            "720h",
						TerminationGracePeriod: "10m",
						Budgets: []model.DisruptionBudget{
							{Nodes: "10%", Schedule: "0 2 * * *", Duration: "1h"},
						},
					},
					{
						Name:        "never-expire",
						ExpireAfter: "Never",
					},
				},
				Nodes: []model.NodeInfo{
					{Name: "s-1", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "staggered"}, CreationTimestamp: now.Add(-500 * time.Hour)},
					{Name: "s-2", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "staggered"}, CreationTimestamp: now.Add(-300 * time.Hour)},
					{Name: "s-3", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "staggered"}, CreationTimestamp: now.Add(-100 * time.Hour)},
					{Name: "n-1", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "never-expire"}, CreationTimestamp: now.Add(-900 * time.Hour)},
					{Name: "n-2", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "never-expire"}, CreationTimestamp: now.Add(-900 * time.Hour)},
					{Name: "n-3", Ready: true, Labels: map[string]string{"karpenter.sh/nodepool": "never-expire"}, CreationTimestamp: now.Add(-900 * time.Hour)},
				},
			},
			checkID:      "KARP011",
			wantSeverity: analyzer.SeverityPass,
			wantCount:    0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			report, err := analyzer.RunDoctor(tc.snap, now)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			var found *analyzer.DoctorCheck
			for i := range report.Checks {
				if report.Checks[i].ID == tc.checkID {
					found = &report.Checks[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("check %s not found in report", tc.checkID)
			}
			if found.Severity != tc.wantSeverity || found.Count != tc.wantCount {
				t.Fatalf("check %s mismatch: got severity=%s count=%d targets=%v, want severity=%s count=%d",
					tc.checkID, found.Severity, found.Count, found.Targets, tc.wantSeverity, tc.wantCount)
			}
			joined := strings.Join(found.Targets, " | ")
			for _, sub := range tc.wantTargetSubs {
				if !strings.Contains(joined, sub) {
					t.Fatalf("expected targets %q to contain %q", joined, sub)
				}
			}
			if tc.checkID == "KARP007" && found.Severity == analyzer.SeverityWarn {
				if !strings.Contains(found.Hint, "karplens why <node>") || strings.Contains(found.Hint, "kubectl karpenter") || strings.Contains(found.Hint, "why-not") {
					t.Fatalf("unexpected KARP007 hint: %q", found.Hint)
				}
			}
		})
	}
}

func timePtr(t time.Time) *time.Time {
	return &t
}
