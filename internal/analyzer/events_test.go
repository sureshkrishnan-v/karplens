package analyzer_test

import (
	"testing"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/demo"
	"github.com/sureshkrishnan-v/karplens/internal/model"
)

func TestAnalyzeEvents_NilAndEmpty(t *testing.T) {
	t.Parallel()

	rep := analyzer.AnalyzeEvents(nil)
	if rep.TotalEvents != 0 || len(rep.Events) != 0 || len(rep.MidDrainNodes) != 0 {
		t.Fatalf("expected empty report for nil snapshot, got %+v", rep)
	}

	empty := analyzer.AnalyzeEvents(&model.ClusterSnapshot{})
	if empty.TotalEvents != 0 || len(empty.Events) != 0 || len(empty.MidDrainNodes) != 0 {
		t.Fatalf("expected empty report for empty snapshot, got %+v", empty)
	}
}

func TestAnalyzeEvents_CategorizeDeduplicateAndSort(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 15, 14, 5, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 15, 14, 10, 0, 0, time.UTC)
	t4 := time.Date(2026, 6, 15, 14, 15, 0, 0, time.UTC)

	snap := &model.ClusterSnapshot{
		Events: []model.EventInfo{
			// Unrelated event should be ignored.
			{
				Namespace:     "default",
				InvolvedKind:  "Pod",
				InvolvedName:  "web-1",
				Reason:        "Pulled",
				Message:       "Successfully pulled image",
				LastTimestamp: t4,
				Count:         1,
			},
			// Duplicate SPOT events -> should deduplicate and sum counts + keep latest timestamp.
			{
				InvolvedKind:  "Node",
				InvolvedName:  "spot-node-1",
				Reason:        "SpotInterrupted",
				Message:       "EC2 Spot Instance interruption warning received",
				Type:          "Warning",
				LastTimestamp: t1,
				Count:         1,
			},
			{
				InvolvedKind:  "Node",
				InvolvedName:  "spot-node-1",
				Reason:        "SpotInterrupted",
				Message:       "EC2 Spot Instance interruption warning received",
				Type:          "Warning",
				LastTimestamp: t4,
				Count:         2,
			},
			// SPOT rebalance recommendation.
			{
				InvolvedKind:  "Node",
				InvolvedName:  "spot-node-2",
				Reason:        "SpotRebalanceRecommendation",
				Message:       "Spot rebalance recommendation received",
				Type:          "Warning",
				LastTimestamp: t2,
				Count:         0, // 0 defaults to 1
			},
			// CAPACITY event.
			{
				Namespace:     "prod",
				InvolvedKind:  "Pod",
				InvolvedName:  "api-0",
				Reason:        "InsufficientCapacity",
				Message:       "insufficient capacity for c7i.xlarge in us-east-1a",
				Type:          "Warning",
				LastTimestamp: t3,
				Count:         4,
			},
			// DISRUPTION event.
			{
				InvolvedKind:  "Node",
				InvolvedName:  "node-drain-1",
				Reason:        "FailedDraining",
				Message:       "failed draining node due to PDB",
				Type:          "Warning",
				LastTimestamp: t2,
				Count:         3,
			},
		},
	}

	rep := analyzer.AnalyzeEvents(snap)
	if rep.TotalEvents != 4 || len(rep.Events) != 4 {
		t.Fatalf("expected 4 deduplicated events, got total=%d len=%d (%+v)", rep.TotalEvents, len(rep.Events), rep.Events)
	}
	if rep.SpotCount != 2 || rep.CapacityCount != 1 || rep.DisruptCount != 1 {
		t.Fatalf("unexpected category counts: spot=%d capacity=%d disrupt=%d", rep.SpotCount, rep.CapacityCount, rep.DisruptCount)
	}

	// Verify newest-first ordering and deduplicated count.
	if rep.Events[0].Reason != "SpotInterrupted" || rep.Events[0].Category != analyzer.EventCategorySpot ||
		rep.Events[0].Count != 3 || !rep.Events[0].LastTimestamp.Equal(t4) {
		t.Fatalf("unexpected first event: %+v", rep.Events[0])
	}
	if rep.Events[1].Reason != "InsufficientCapacity" || rep.Events[1].Category != analyzer.EventCategoryCapacity ||
		rep.Events[1].InvolvedObject != "prod/api-0" || rep.Events[1].Count != 4 {
		t.Fatalf("unexpected second event: %+v", rep.Events[1])
	}
	// Tie-breaker at t2: DISRUPTION < SPOT alphabetically.
	if rep.Events[2].Reason != "FailedDraining" || rep.Events[2].Category != analyzer.EventCategoryDisruption {
		t.Fatalf("unexpected third event: %+v", rep.Events[2])
	}
	if rep.Events[3].Reason != "SpotRebalanceRecommendation" || rep.Events[3].Count != 1 {
		t.Fatalf("unexpected fourth event: %+v", rep.Events[3])
	}
}

func TestAnalyzeEvents_MidDrainNodes(t *testing.T) {
	t.Parallel()

	snap := &model.ClusterSnapshot{
		Nodes: []model.NodeInfo{
			{
				Name: "node-draining-b",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "spot",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"karpenter.sh/capacity-type":       "spot",
				},
				Taints: []model.Taint{
					{Key: "karpenter.sh/disrupted", Effect: "NoSchedule"},
				},
			},
			{
				Name: "node-draining-a",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"node.kubernetes.io/instance-type": "c6i.large",
				},
				Taints: []model.Taint{
					{Key: "karpenter.sh/disrupted", Effect: "NoSchedule"},
				},
			},
			{
				Name: "node-healthy",
				Labels: map[string]string{
					"karpenter.sh/nodepool": "default",
				},
			},
		},
		Pods: []model.PodInfo{
			{Name: "ds-agent", Namespace: "kube-system", NodeName: "node-draining-a", Phase: "Running", OwnerKind: "DaemonSet"},
			{Name: "worker-2", Namespace: "app", NodeName: "node-draining-a", Phase: "Running", OwnerKind: "ReplicaSet"},
			{Name: "worker-1", Namespace: "app", NodeName: "node-draining-a", Phase: "Running", OwnerKind: "ReplicaSet"},
			{Name: "done-job", Namespace: "app", NodeName: "node-draining-a", Phase: "Succeeded", OwnerKind: "Job"},
		},
	}

	rep := analyzer.AnalyzeEvents(snap)
	if len(rep.MidDrainNodes) != 2 {
		t.Fatalf("expected 2 mid-drain nodes, got %d (%+v)", len(rep.MidDrainNodes), rep.MidDrainNodes)
	}
	if rep.MidDrainNodes[0].NodeName != "node-draining-a" || rep.MidDrainNodes[0].NodePoolName != "default" || rep.MidDrainNodes[0].InstanceType != "c6i.large" {
		t.Fatalf("unexpected first mid-drain node: %+v", rep.MidDrainNodes[0])
	}
	if len(rep.MidDrainNodes[0].RemainingPods) != 2 ||
		rep.MidDrainNodes[0].RemainingPods[0] != "app/worker-1" ||
		rep.MidDrainNodes[0].RemainingPods[1] != "app/worker-2" {
		t.Fatalf("expected sorted non-DaemonSet running pods, got %v", rep.MidDrainNodes[0].RemainingPods)
	}
	if rep.MidDrainNodes[1].NodeName != "node-draining-b" || len(rep.MidDrainNodes[1].RemainingPods) != 0 {
		t.Fatalf("unexpected second mid-drain node: %+v", rep.MidDrainNodes[1])
	}
}

func TestAnalyzeEvents_DemoSnapshot(t *testing.T) {
	t.Parallel()

	rep := analyzer.AnalyzeEvents(demo.Snapshot())
	if rep.TotalEvents != 5 || rep.CapacityCount != 2 || rep.DisruptCount != 3 || rep.SpotCount != 0 {
		t.Fatalf("unexpected demo events report: %+v", rep)
	}
}
