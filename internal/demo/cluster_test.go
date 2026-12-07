package demo_test

import (
	"reflect"
	"testing"

	"github.com/sureshkrishnan-v/karplens/internal/demo"
	"github.com/sureshkrishnan-v/karplens/internal/model"
)

func TestSnapshot_DeterministicAndIsolated(t *testing.T) {
	t.Parallel()

	first := demo.Snapshot()
	second := demo.Snapshot()

	if !reflect.DeepEqual(first, second) {
		t.Fatal("expected consecutive demo.Snapshot() calls to be deeply equal")
	}

	// Mutating the first snapshot must not affect subsequent calls.
	first.Context = "mutated"
	first.Nodes[0].Name = "mutated-node"
	third := demo.Snapshot()
	if !reflect.DeepEqual(second, third) {
		t.Fatal("expected demo.Snapshot() to return an isolated copy")
	}
}

func TestSnapshot_Integrity(t *testing.T) {
	t.Parallel()

	snap := demo.Snapshot()

	if snap.CapturedAt.IsZero() {
		t.Fatal("expected non-zero CapturedAt")
	}
	if snap.Context == "" {
		t.Fatal("expected non-empty Context")
	}

	if len(snap.NodePools) == 0 || len(snap.NodeClaims) == 0 || len(snap.NodeClasses) == 0 ||
		len(snap.Nodes) == 0 || len(snap.Pods) == 0 || len(snap.PDBs) == 0 || len(snap.Events) == 0 {
		t.Fatalf("expected all demo collections to be non-empty: pools=%d claims=%d classes=%d nodes=%d pods=%d pdbs=%d events=%d",
			len(snap.NodePools), len(snap.NodeClaims), len(snap.NodeClasses),
			len(snap.Nodes), len(snap.Pods), len(snap.PDBs), len(snap.Events))
	}

	// Verify expected demo nodes exist.
	nodeSet := make(map[string]model.NodeInfo, len(snap.Nodes))
	for _, n := range snap.Nodes {
		nodeSet[n.Name] = n
	}
	wantNodes := []string{
		"ip-10-0-1-101.ec2.internal",
		"ip-10-0-1-102.ec2.internal",
		"ip-10-0-1-103.ec2.internal",
		"ip-10-0-1-104.ec2.internal",
		"ip-10-0-2-201.ec2.internal",
		"ip-10-0-3-301.ec2.internal",
	}
	for _, name := range wantNodes {
		if _, ok := nodeSet[name]; !ok {
			t.Fatalf("expected demo node %q to exist", name)
		}
	}

	// Verify expected pending pods exist.
	podSet := make(map[string]model.PodInfo, len(snap.Pods))
	for _, p := range snap.Pods {
		podSet[p.Namespace+"/"+p.Name] = p
		if p.Phase == "Running" && p.NodeName != "" {
			if _, ok := nodeSet[p.NodeName]; !ok {
				t.Fatalf("running pod %s/%s references unknown node %q", p.Namespace, p.Name, p.NodeName)
			}
		}
	}
	for _, key := range []string{"ml/gpu-trainer-0", "prod/checkout-api-7f9b"} {
		p, ok := podSet[key]
		if !ok || p.Phase != "Pending" {
			t.Fatalf("expected pending demo pod %q, got ok=%v phase=%q", key, ok, p.Phase)
		}
	}

	// Verify NodeClasses have standard readiness conditions and are referenced cleanly.
	classSet := make(map[string]model.NodeClassInfo, len(snap.NodeClasses))
	for _, nc := range snap.NodeClasses {
		classSet[nc.Name] = nc
		for _, cond := range []string{"Ready", "AMIsReady", "SubnetsReady", "SecurityGroupsReady", "InstanceProfileReady"} {
			if !model.IsConditionTrue(nc.Conditions, cond) {
				t.Fatalf("expected NodeClass %q condition %s=True", nc.Name, cond)
			}
		}
	}

	poolSet := make(map[string]model.NodePoolInfo, len(snap.NodePools))
	for _, np := range snap.NodePools {
		poolSet[np.Name] = np
		if _, ok := classSet[np.NodeClassRef.Name]; !ok {
			t.Fatalf("NodePool %q references unknown NodeClass %q", np.Name, np.NodeClassRef.Name)
		}
	}

	for _, claim := range snap.NodeClaims {
		if _, ok := poolSet[claim.NodePoolName]; !ok {
			t.Fatalf("NodeClaim %q references unknown NodePool %q", claim.Name, claim.NodePoolName)
		}
		if _, ok := nodeSet[claim.NodeName]; !ok {
			t.Fatalf("NodeClaim %q references unknown Node %q", claim.Name, claim.NodeName)
		}
		if len(claim.Labels) == 0 || len(claim.Annotations) == 0 {
			t.Fatalf("expected NodeClaim %q to have non-empty labels and annotations", claim.Name)
		}
	}
}
