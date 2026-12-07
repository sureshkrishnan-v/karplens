package k8s_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"

	"github.com/sureshkrishnan-v/karplens/internal/k8s"
	"github.com/sureshkrishnan-v/karplens/internal/model"
)

func newTestDynamicClient(objects ...runtime.Object) *dynfake.FakeDynamicClient {
	scheme := runtime.NewScheme()
	listKinds := map[schema.GroupVersionResource]string{
		k8s.NodePoolGVR:     "NodePoolList",
		k8s.NodeClaimGVR:    "NodeClaimList",
		k8s.EC2NodeClassGVR: "EC2NodeClassList",
		k8s.AKSNodeClassGVR: "AKSNodeClassList",
		k8s.EKSNodeClassGVR: "NodeClassList",
		k8s.NodeMetricsGVR:  "NodeMetricsList",
		k8s.PodMetricsGVR:   "PodMetricsList",
	}
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(scheme, listKinds, objects...)
}

func TestTuneRestConfig(t *testing.T) {
	t.Parallel()

	t.Run("nil config is a no-op", func(t *testing.T) {
		t.Parallel()
		k8s.TuneRestConfig(nil)
	})

	cases := []struct {
		name      string
		in        *rest.Config
		wantQPS   float32
		wantBurst int
	}{
		{name: "applies defaults when unset", in: &rest.Config{}, wantQPS: k8s.DefaultQPS, wantBurst: k8s.DefaultBurst},
		{name: "applies defaults when negative", in: &rest.Config{QPS: -1, Burst: -5}, wantQPS: k8s.DefaultQPS, wantBurst: k8s.DefaultBurst},
		{name: "preserves explicit values", in: &rest.Config{QPS: 50, Burst: 100}, wantQPS: 50, wantBurst: 100},
		{name: "fills missing burst only", in: &rest.Config{QPS: 30}, wantQPS: 30, wantBurst: k8s.DefaultBurst},
		{name: "fills missing qps only", in: &rest.Config{Burst: 80}, wantQPS: k8s.DefaultQPS, wantBurst: 80},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k8s.TuneRestConfig(tc.in)
			if tc.in.QPS != tc.wantQPS || tc.in.Burst != tc.wantBurst {
				t.Fatalf("got QPS=%v Burst=%d, want QPS=%v Burst=%d", tc.in.QPS, tc.in.Burst, tc.wantQPS, tc.wantBurst)
			}
		})
	}
}

func TestLoadFromKubeconfig(t *testing.T) {
	t.Parallel()

	t.Run("invalid kubeconfig path returns error", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "does-not-exist.kubeconfig")
		_, err := k8s.LoadFromKubeconfig(context.Background(), missing, "")
		if err == nil {
			t.Fatal("expected error for nonexistent kubeconfig path, got nil")
		}
		if !strings.Contains(err.Error(), "load kubeconfig") {
			t.Fatalf("expected wrapped load kubeconfig error, got: %v", err)
		}
	})

	t.Run("malformed kubeconfig returns error", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "bad.kubeconfig")
		if err := os.WriteFile(path, []byte(":::not-valid-yaml:::"), 0o600); err != nil {
			t.Fatalf("write temp kubeconfig: %v", err)
		}
		_, err := k8s.LoadFromKubeconfig(context.Background(), path, "")
		if err == nil {
			t.Fatal("expected error for malformed kubeconfig, got nil")
		}
	})

	t.Run("valid kubeconfig with canceled context fails cleanly", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "valid.kubeconfig")
		cfg := `apiVersion: v1
kind: Config
current-context: test-ctx
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:1
    insecure-skip-tls-verify: true
contexts:
- name: test-ctx
  context:
    cluster: test-cluster
    user: test-user
users:
- name: test-user
  user:
    token: fake-token
`
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatalf("write valid kubeconfig: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := k8s.LoadFromKubeconfig(ctx, path, "")
		if err == nil {
			t.Fatal("expected error when context is canceled, got nil")
		}
		if !strings.Contains(err.Error(), "list nodes") {
			t.Fatalf("expected list nodes error from canceled context, got: %v", err)
		}
	})
}

func TestLoadSnapshot_FullFakeCluster(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	delTime := metav1.NewTime(now.Add(-1 * time.Minute))
	evTime := metav1.NewMicroTime(now.Add(-5 * time.Minute))
	createTime := metav1.NewTime(now.Add(-10 * time.Minute))
	isController := true

	kubeClient := kubefake.NewSimpleClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "node-1",
				Labels:            map[string]string{"karpenter.sh/nodepool": "default"},
				Annotations:       map[string]string{"karpenter.sh/do-not-disrupt": "true"},
				CreationTimestamp: createTime,
				DeletionTimestamp: &delTime,
			},
			Spec: corev1.NodeSpec{
				Unschedulable: true,
				Taints: []corev1.Taint{
					{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
				},
			},
			Status: corev1.NodeStatus{
				Allocatable: corev1.ResourceList{
					corev1.ResourceCPU:                    resource.MustParse("4"),
					corev1.ResourceMemory:                 resource.MustParse("8Gi"),
					corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
				},
				Capacity: corev1.ResourceList{
					corev1.ResourceCPU:                    resource.MustParse("4"),
					corev1.ResourceMemory:                 resource.MustParse("8Gi"),
					corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
				},
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionTrue, LastTransitionTime: createTime},
				},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "web-0",
				Namespace:   "prod",
				Labels:      map[string]string{"app": "web"},
				Annotations: map[string]string{"karpenter.sh/do-not-disrupt": "true"},
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "StatefulSet", Name: "web", Controller: &isController},
				},
			},
			Spec: corev1.PodSpec{
				NodeName:     "node-1",
				NodeSelector: map[string]string{"workload": "general"},
				InitContainers: []corev1.Container{
					{
						Name: "init-heavy",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:                    resource.MustParse("1500m"),
								corev1.ResourceMemory:                 resource.MustParse("2Gi"),
								corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("2"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:                    resource.MustParse("3"),
								corev1.ResourceMemory:                 resource.MustParse("4Gi"),
								corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("2"),
							},
						},
					},
				},
				Containers: []corev1.Container{
					{
						Name: "app",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:                    resource.MustParse("500m"),
								corev1.ResourceMemory:                 resource.MustParse("512Mi"),
								corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:                    resource.MustParse("2"),
								corev1.ResourceMemory:                 resource.MustParse("1Gi"),
								corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
							},
						},
					},
				},
				Tolerations: []corev1.Toleration{
					{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
				},
				Volumes: []corev1.Volume{
					{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					{Name: "host", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/var/log"}}},
				},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue, Reason: "ContainersReady"},
				},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "fallback-owner-pod",
				Namespace: "prod",
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Job", Name: "batch-1"},
				},
			},
			Spec:   corev1.PodSpec{NodeName: "node-1"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Name: "web-pdb", Namespace: "prod"},
			Spec: policyv1.PodDisruptionBudgetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			},
			Status: policyv1.PodDisruptionBudgetStatus{
				CurrentHealthy:     1,
				DesiredHealthy:     1,
				DisruptionsAllowed: 0,
			},
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-last", Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
			Reason:         "DisruptionBlocked",
			Message:        "PDB web-pdb blocks eviction",
			Type:           corev1.EventTypeNormal,
			LastTimestamp:  metav1.NewTime(now),
			Count:          2,
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-eventtime", Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-0"},
			Reason:         "Scheduled",
			Message:        "Successfully assigned",
			EventTime:      evTime,
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-creation", Namespace: "default", CreationTimestamp: createTime},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-0"},
			Reason:         "Created",
			Message:        "Container created",
		},
	)

	np := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata": map[string]any{
				"name":        "default",
				"labels":      map[string]any{"team": "platform"},
				"annotations": map[string]any{"karpenter.sh/nodepool-hash": "abc123"},
			},
			"spec": map[string]any{
				"weight": int64(20),
				"disruption": map[string]any{
					"consolidationPolicy": "WhenEmptyOrUnderutilized",
					"consolidateAfter":    "30s",
					"budgets": []any{
						"malformed-entry",
						map[string]any{
							"nodes":    "10%",
							"schedule": "0 9 * * mon-fri",
							"duration": "8h",
							"reasons":  []any{"Drifted", "Underutilized"},
						},
					},
				},
				"limits": map[string]any{
					"cpu":            "32",
					"memory":         "128Gi",
					"nvidia.com/gpu": "4",
					"bad-qty":        "not-a-quantity",
				},
				"template": map[string]any{
					"metadata": map[string]any{
						"labels": map[string]any{"workload": "general"},
					},
					"spec": map[string]any{
						"nodeClassRef": map[string]any{
							"group": "karpenter.k8s.aws",
							"kind":  "EC2NodeClass",
							"name":  "default",
						},
						"requirements": []any{
							"malformed-req",
							map[string]any{"key": "kubernetes.io/arch", "operator": "In", "values": []any{"amd64"}},
						},
						"taints": []any{
							"malformed-taint",
							map[string]any{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"},
						},
					},
				},
			},
			"status": map[string]any{
				"resources": map[string]any{"cpu": "4", "memory": "8Gi"},
				"conditions": []any{
					"malformed-cond",
					map[string]any{
						"type":               "Ready",
						"status":             "True",
						"lastTransitionTime": "2026-06-15T12:00:00Z",
					},
				},
			},
		},
	}

	nc := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodeClaim",
			"metadata": map[string]any{
				"name":              "default-abcde",
				"deletionTimestamp": "2026-06-15T14:29:00Z",
				"labels": map[string]any{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
				},
				"annotations": map[string]any{
					"karpenter.sh/nodepool-hash":          "abc123",
					"karpenter.k8s.aws/ec2nodeclass-hash": "def456",
				},
			},
			"status": map[string]any{
				"nodeName":    "node-1",
				"providerID":  "aws:///us-east-1a/i-0123456789abcdef0",
				"imageID":     "ami-12345",
				"allocatable": map[string]any{"cpu": "3920m", "memory": "15Gi"},
				"capacity":    map[string]any{"cpu": "4", "memory": "16Gi"},
				"conditions": []any{
					map[string]any{
						"type":               "Drifted",
						"status":             "True",
						"reason":             "AMIDrift",
						"message":            "AMI drifted",
						"lastTransitionTime": "2026-06-15T14:00:00Z",
					},
				},
			},
		},
	}

	ec2 := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.k8s.aws/v1",
			"kind":       "EC2NodeClass",
			"metadata": map[string]any{
				"name":        "default",
				"annotations": map[string]any{"karpenter.k8s.aws/ec2nodeclass-hash": "def456"},
			},
			"status": map[string]any{
				"amis": []any{
					"malformed-ami",
					map[string]any{"id": "ami-99999"},
				},
				"conditions": []any{
					map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": "2026-06-15T12:00:00Z"},
					map[string]any{"type": "AMIsReady", "status": "True", "lastTransitionTime": "2026-06-15T12:00:00Z"},
					map[string]any{"type": "SubnetsReady", "status": "True", "lastTransitionTime": "2026-06-15T12:00:00Z"},
					map[string]any{"type": "SecurityGroupsReady", "status": "True", "lastTransitionTime": "2026-06-15T12:00:00Z"},
					map[string]any{"type": "InstanceProfileReady", "status": "True", "lastTransitionTime": "2026-06-15T12:00:00Z"},
				},
			},
		},
	}

	aks := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.azure.com/v1beta1",
			"kind":       "AKSNodeClass",
			"metadata": map[string]any{
				"name":        "azure-default",
				"annotations": map[string]any{"karpenter.azure.com/aksnodeclass-hash": "az123"},
			},
			"status": map[string]any{
				"conditions": []any{
					map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": "2026-06-15T12:00:00Z"},
				},
			},
		},
	}

	dynClient := newTestDynamicClient(np, nc, ec2, aks)

	snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
	if err != nil {
		t.Fatalf("LoadSnapshot failed: %v", err)
	}

	// Nodes
	if len(snap.Nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(snap.Nodes))
	}
	n := snap.Nodes[0]
	if !n.Ready || !n.Unschedulable || n.DeletionTimestamp == nil || len(n.Taints) != 1 || n.Allocatable.Extra["nvidia.com/gpu"] != 1 {
		t.Fatalf("unexpected node fields: %+v", n)
	}

	// Pods (sorted: fallback-owner-pod, web-0)
	if len(snap.Pods) != 2 {
		t.Fatalf("expected 2 pods, got %d", len(snap.Pods))
	}
	if snap.Pods[0].OwnerKind != "Job" || snap.Pods[0].OwnerName != "batch-1" {
		t.Fatalf("expected non-controller owner fallback, got %+v", snap.Pods[0])
	}
	web := snap.Pods[1]
	if !web.HasEmptyDir || !web.HasHostPath || web.OwnerKind != "StatefulSet" || len(web.Tolerations) != 1 || len(web.Conditions) != 1 {
		t.Fatalf("unexpected web pod fields: %+v", web)
	}
	// Init container had higher CPU (1500m), Mem (2Gi), and GPU (2) than app container.
	if web.Requests.CPUMillis != 1500 || web.Requests.MemoryBytes != 2*1024*1024*1024 || web.Requests.Extra["nvidia.com/gpu"] != 2 {
		t.Fatalf("expected init container max requests, got %+v", web.Requests)
	}
	if web.Limits.CPUMillis != 3000 || web.Limits.MemoryBytes != 4*1024*1024*1024 || web.Limits.Extra["nvidia.com/gpu"] != 2 {
		t.Fatalf("expected init container max limits, got %+v", web.Limits)
	}

	// PDBs
	if len(snap.PDBs) != 1 || snap.PDBs[0].DisruptionsAllowed != 0 || snap.PDBs[0].MatchLabels["app"] != "web" {
		t.Fatalf("unexpected pdbs: %+v", snap.PDBs)
	}

	// Events (sorted by timestamp descending: ev-last, ev-eventtime, ev-creation)
	if len(snap.Events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(snap.Events))
	}
	if snap.Events[0].Reason != "DisruptionBlocked" || snap.Events[1].Reason != "Scheduled" || snap.Events[2].Reason != "Created" {
		t.Fatalf("unexpected event order/fallback timestamps: %+v", snap.Events)
	}

	// NodePools
	if len(snap.NodePools) != 1 {
		t.Fatalf("expected 1 nodepool, got %d", len(snap.NodePools))
	}
	gotNP := snap.NodePools[0]
	if gotNP.Weight == nil || *gotNP.Weight != 20 || gotNP.TemplateLabels["workload"] != "general" ||
		len(gotNP.Taints) != 1 || len(gotNP.Requirements) != 1 || len(gotNP.Budgets) != 1 ||
		gotNP.Budgets[0].Schedule != "0 9 * * mon-fri" || gotNP.Limits.Extra["nvidia.com/gpu"] != 4 {
		t.Fatalf("unexpected nodepool: %+v", gotNP)
	}

	// NodeClaims
	if len(snap.NodeClaims) != 1 {
		t.Fatalf("expected 1 nodeclaim, got %d", len(snap.NodeClaims))
	}
	gotNC := snap.NodeClaims[0]
	if gotNC.NodeName != "node-1" || gotNC.ProviderID == "" || gotNC.DeletionTimestamp == nil ||
		gotNC.Annotations["karpenter.sh/nodepool-hash"] != "abc123" ||
		gotNC.Allocatable.CPUMillis != 3920 || gotNC.Capacity.CPUMillis != 4000 ||
		!model.IsConditionTrue(gotNC.Conditions, "Drifted") {
		t.Fatalf("unexpected nodeclaim: %+v", gotNC)
	}

	// NodeClasses (sorted by Kind then Name: AKSNodeClass, EC2NodeClass)
	if len(snap.NodeClasses) != 2 {
		t.Fatalf("expected 2 nodeclasses, got %d", len(snap.NodeClasses))
	}
	if snap.NodeClasses[0].Kind != "AKSNodeClass" || snap.NodeClasses[0].Group != "karpenter.azure.com" {
		t.Fatalf("unexpected AKSNodeClass: %+v", snap.NodeClasses[0])
	}
	gotEC2 := snap.NodeClasses[1]
	if gotEC2.Kind != "EC2NodeClass" || len(gotEC2.AMIIDs) != 1 || gotEC2.AMIIDs[0] != "ami-99999" {
		t.Fatalf("unexpected EC2NodeClass: %+v", gotEC2)
	}
	for _, condType := range []string{"Ready", "AMIsReady", "SubnetsReady", "SecurityGroupsReady", "InstanceProfileReady"} {
		if !model.IsConditionTrue(gotEC2.Conditions, condType) {
			t.Fatalf("expected EC2NodeClass condition %s=True, got %+v", condType, gotEC2.Conditions)
		}
	}
}

func TestLoadSnapshot_DeterministicSorting(t *testing.T) {
	t.Parallel()

	tsSame := metav1.NewTime(time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC))
	tsNewer := metav1.NewTime(time.Date(2026, 6, 15, 14, 5, 0, 0, time.UTC))

	kubeClient := kubefake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-b"}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-z", Namespace: "ns-b"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-b", Namespace: "ns-a"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "ns-a"}},
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "pdb-z", Namespace: "ns-b"}},
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "pdb-b", Namespace: "ns-a"}},
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "pdb-a", Namespace: "ns-a"}},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns-b"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "p1"}, Reason: "R", Message: "m", LastTimestamp: tsSame},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e2", Namespace: "ns-a"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "p1"}, Reason: "R", Message: "m2", LastTimestamp: tsSame},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e3", Namespace: "ns-a"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "p1"}, Reason: "R", Message: "m1", LastTimestamp: tsSame},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e4", Namespace: "ns-a"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "p1"}, Reason: "A", Message: "m", LastTimestamp: tsSame},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e5", Namespace: "ns-a"}, InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "n1"}, Reason: "R", Message: "m", LastTimestamp: tsSame},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e6", Namespace: "ns-a"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "p0"}, Reason: "R", Message: "m", LastTimestamp: tsSame},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e7", Namespace: "ns-z"}, InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "n0"}, Reason: "R", Message: "newest", LastTimestamp: tsNewer},
	)

	dynClient := newTestDynamicClient(
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodePool", "metadata": map[string]any{"name": "np-b"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodePool", "metadata": map[string]any{"name": "np-a"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodeClaim", "metadata": map[string]any{"name": "nc-b"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodeClaim", "metadata": map[string]any{"name": "nc-a"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.k8s.aws/v1", "kind": "EC2NodeClass", "metadata": map[string]any{"name": "ec2-b"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.k8s.aws/v1", "kind": "EC2NodeClass", "metadata": map[string]any{"name": "ec2-a"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.azure.com/v1beta1", "kind": "AKSNodeClass", "metadata": map[string]any{"name": "aks-a"}}},
	)

	snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
	if err != nil {
		t.Fatalf("LoadSnapshot failed: %v", err)
	}

	if len(snap.Nodes) != 2 || snap.Nodes[0].Name != "node-a" || snap.Nodes[1].Name != "node-b" {
		t.Fatalf("nodes not sorted deterministically: %+v", snap.Nodes)
	}
	if len(snap.Pods) != 3 ||
		snap.Pods[0].Namespace != "ns-a" || snap.Pods[0].Name != "pod-a" ||
		snap.Pods[1].Namespace != "ns-a" || snap.Pods[1].Name != "pod-b" ||
		snap.Pods[2].Namespace != "ns-b" || snap.Pods[2].Name != "pod-z" {
		t.Fatalf("pods not sorted deterministically: %+v", snap.Pods)
	}
	if len(snap.PDBs) != 3 ||
		snap.PDBs[0].Namespace != "ns-a" || snap.PDBs[0].Name != "pdb-a" ||
		snap.PDBs[1].Namespace != "ns-a" || snap.PDBs[1].Name != "pdb-b" ||
		snap.PDBs[2].Namespace != "ns-b" || snap.PDBs[2].Name != "pdb-z" {
		t.Fatalf("pdbs not sorted deterministically: %+v", snap.PDBs)
	}
	if len(snap.NodePools) != 2 || snap.NodePools[0].Name != "np-a" || snap.NodePools[1].Name != "np-b" {
		t.Fatalf("nodepools not sorted deterministically: %+v", snap.NodePools)
	}
	if len(snap.NodeClaims) != 2 || snap.NodeClaims[0].Name != "nc-a" || snap.NodeClaims[1].Name != "nc-b" {
		t.Fatalf("nodeclaims not sorted deterministically: %+v", snap.NodeClaims)
	}
	if len(snap.NodeClasses) != 3 ||
		snap.NodeClasses[0].Kind != "AKSNodeClass" ||
		snap.NodeClasses[1].Name != "ec2-a" ||
		snap.NodeClasses[2].Name != "ec2-b" {
		t.Fatalf("nodeclasses not sorted deterministically: %+v", snap.NodeClasses)
	}
	if len(snap.Events) != 7 || snap.Events[0].Message != "newest" || snap.Events[1].InvolvedKind != "Node" || snap.Events[6].Namespace != "ns-b" {
		t.Fatalf("events not sorted deterministically: %+v", snap.Events)
	}
}

func TestLoadSnapshot_NilDynClient(t *testing.T) {
	t.Parallel()

	kubeClient := kubefake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}})
	snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, nil)
	if err != nil {
		t.Fatalf("LoadSnapshot with nil dynClient failed: %v", err)
	}
	if len(snap.Nodes) != 1 || len(snap.NodePools) != 0 || len(snap.NodeClaims) != 0 || len(snap.NodeClasses) != 0 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestLoadSnapshot_MissingProviderCRDsAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("nil kubeClient returns ErrNilClient", func(t *testing.T) {
		t.Parallel()
		if _, err := k8s.LoadSnapshot(context.Background(), nil, nil); !errors.Is(err, k8s.ErrNilClient) {
			t.Fatalf("expected ErrNilClient when kubeClient is nil, got %v", err)
		}
	})

	t.Run("missing or forbidden CRDs are gracefully skipped", func(t *testing.T) {
		t.Parallel()
		kubeClient := kubefake.NewSimpleClientset()
		dynClient := newTestDynamicClient()
		dynClient.PrependReactor("list", "nodepools", func(_ ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "karpenter.sh", Resource: "nodepools"}, "")
		})
		dynClient.PrependReactor("list", "nodeclaims", func(_ ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "karpenter.sh", Resource: "nodeclaims"}, "", errors.New("rbac"))
		})
		dynClient.PrependReactor("list", "ec2nodeclasses", func(_ ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "karpenter.k8s.aws", Kind: "EC2NodeClass"}}
		})
		dynClient.PrependReactor("list", "aksnodeclasses", func(_ ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "karpenter.azure.com", Resource: "aksnodeclasses"}, "")
		})

		snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
		if err != nil {
			t.Fatalf("expected graceful skip for missing/forbidden CRDs, got error: %v", err)
		}
		if len(snap.NodePools) != 0 || len(snap.NodeClaims) != 0 || len(snap.NodeClasses) != 0 {
			t.Fatalf("expected empty CRD slices, got %+v", snap)
		}
	})

	coreErrCases := []struct {
		name     string
		resource string
		wantMsg  string
	}{
		{name: "nodes list error", resource: "nodes", wantMsg: "list nodes"},
		{name: "pods list error", resource: "pods", wantMsg: "list pods"},
		{name: "pdbs list error", resource: "poddisruptionbudgets", wantMsg: "list poddisruptionbudgets"},
		{name: "events list error", resource: "events", wantMsg: "list events"},
	}
	for _, tc := range coreErrCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kubeClient := kubefake.NewSimpleClientset()
			boom := apierrors.NewInternalError(errors.New("apiserver down"))
			kubeClient.PrependReactor("list", tc.resource, func(_ ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, boom
			})

			_, err := k8s.LoadSnapshot(context.Background(), kubeClient, newTestDynamicClient())
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.resource)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) || !errors.Is(err, boom) {
				t.Fatalf("expected wrapped %q error, got: %v", tc.wantMsg, err)
			}
		})
	}

	dynErrCases := []struct {
		name     string
		resource string
		wantMsg  string
	}{
		{name: "nodepools API error", resource: "nodepools", wantMsg: "list karpenter nodepools"},
		{name: "nodeclaims API error", resource: "nodeclaims", wantMsg: "list karpenter nodeclaims"},
		{name: "ec2nodeclasses API error", resource: "ec2nodeclasses", wantMsg: "list ec2nodeclasses"},
	}
	for _, tc := range dynErrCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kubeClient := kubefake.NewSimpleClientset()
			dynClient := newTestDynamicClient()
			boom := apierrors.NewInternalError(errors.New("etcd timeout"))
			dynClient.PrependReactor("list", tc.resource, func(_ ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, boom
			})

			_, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.resource)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) || !errors.Is(err, boom) {
				t.Fatalf("expected wrapped %q error, got: %v", tc.wantMsg, err)
			}
		})
	}
}

func TestLoadSnapshot_MetricsAndGracefulSkip(t *testing.T) {
	t.Parallel()

	t.Run("extracts NodeMetrics and multi-container PodMetrics", func(t *testing.T) {
		t.Parallel()

		kubeClient := kubefake.NewSimpleClientset(
			&corev1.Node{
				ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
				Status: corev1.NodeStatus{
					Allocatable: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("4"),
						corev1.ResourceMemory: resource.MustParse("16Gi"),
					},
				},
			},
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "prod"},
				Spec: corev1.PodSpec{
					NodeName: "node-1",
					Containers: []corev1.Container{
						{
							Name: "app",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("500m"),
									corev1.ResourceMemory: resource.MustParse("1Gi"),
								},
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("1500m"),
									corev1.ResourceMemory: resource.MustParse("2Gi"),
								},
							},
						},
						{
							Name: "sidecar",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("100m"),
									corev1.ResourceMemory: resource.MustParse("256Mi"),
								},
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("500m"),
									corev1.ResourceMemory: resource.MustParse("512Mi"),
								},
							},
						},
					},
				},
				Status: corev1.PodStatus{Phase: corev1.PodRunning},
			},
		)

		nm := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "metrics.k8s.io/v1beta1",
				"kind":       "NodeMetrics",
				"metadata":   map[string]any{"name": "node-1"},
				"usage": map[string]any{
					"cpu":    "720m",
					"memory": "2Gi",
				},
			},
		}
		pm := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "metrics.k8s.io/v1beta1",
				"kind":       "PodMetrics",
				"metadata":   map[string]any{"name": "api-0", "namespace": "prod"},
				"containers": []any{
					"malformed-container",
					map[string]any{
						"name": "app",
						"usage": map[string]any{
							"cpu":    "250000000n", // 250m
							"memory": "512Mi",
						},
					},
					map[string]any{
						"name": "sidecar",
						"usage": map[string]any{
							"cpu":    "50m",
							"memory": "128Mi",
						},
					},
				},
			},
		}

		dynClient := newTestDynamicClient()
		dynClient.PrependReactor("list", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
			if action.GetResource() == k8s.NodeMetricsGVR {
				return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*nm}}, nil
			}
			return false, nil, nil
		})
		dynClient.PrependReactor("list", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
			if action.GetResource() == k8s.PodMetricsGVR {
				return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*pm}}, nil
			}
			return false, nil, nil
		})
		snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
		if err != nil {
			t.Fatalf("LoadSnapshot failed: %v", err)
		}

		if len(snap.Nodes) != 1 || !snap.Nodes[0].HasUsage {
			t.Fatalf("expected node HasUsage=true, got %+v", snap.Nodes)
		}
		if snap.Nodes[0].Usage.CPUMillis != 720 || snap.Nodes[0].Usage.MemoryBytes != 2*1024*1024*1024 {
			t.Fatalf("unexpected node usage: %+v", snap.Nodes[0].Usage)
		}

		if len(snap.Pods) != 1 || !snap.Pods[0].HasUsage {
			t.Fatalf("expected pod HasUsage=true, got %+v", snap.Pods)
		}
		gotPod := snap.Pods[0]
		if gotPod.Limits.CPUMillis != 2000 || gotPod.Limits.MemoryBytes != 2*1024*1024*1024+512*1024*1024 {
			t.Fatalf("unexpected pod limits: %+v", gotPod.Limits)
		}
		if gotPod.Usage.CPUMillis != 300 || gotPod.Usage.MemoryBytes != (512+128)*1024*1024 {
			t.Fatalf("unexpected pod usage: %+v", gotPod.Usage)
		}
	})

	t.Run("gracefully skips when metrics.k8s.io is absent or forbidden", func(t *testing.T) {
		t.Parallel()

		kubeClient := kubefake.NewSimpleClientset(
			&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}},
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "prod"}},
		)
		dynClient := newTestDynamicClient()
		dynClient.PrependReactor("list", "nodes", func(_ ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "metrics.k8s.io", Resource: "nodes"}, "")
		})
		dynClient.PrependReactor("list", "pods", func(_ ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "metrics.k8s.io", Kind: "PodMetrics"}}
		})

		snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
		if err != nil {
			t.Fatalf("expected graceful skip when metrics-server absent, got error: %v", err)
		}
		if snap.Nodes[0].HasUsage || snap.Pods[0].HasUsage {
			t.Fatalf("expected HasUsage=false when metrics absent, got node=%+v pod=%+v", snap.Nodes[0], snap.Pods[0])
		}
	})

	t.Run("degrades gracefully on metrics timeout or 503 ServiceUnavailable", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name    string
			nodeErr error
			podErr  error
		}{
			{
				name:    "context deadline exceeded",
				nodeErr: context.DeadlineExceeded,
				podErr:  context.DeadlineExceeded,
			},
			{
				name:    "503 ServiceUnavailable",
				nodeErr: apierrors.NewServiceUnavailable("metrics-server unavailable"),
				podErr:  apierrors.NewServiceUnavailable("metrics-server unavailable"),
			},
			{
				name:    "mixed timeout and 503",
				nodeErr: context.DeadlineExceeded,
				podErr:  apierrors.NewServiceUnavailable("metrics-server unavailable"),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				kubeClient := kubefake.NewSimpleClientset(
					&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}},
					&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "prod"}},
				)
				dynClient := newTestDynamicClient()
				dynClient.PrependReactor("list", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
					if action.GetResource() == k8s.NodeMetricsGVR {
						return true, nil, tc.nodeErr
					}
					return false, nil, nil
				})
				dynClient.PrependReactor("list", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
					if action.GetResource() == k8s.PodMetricsGVR {
						return true, nil, tc.podErr
					}
					return false, nil, nil
				})

				snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
				if err != nil {
					t.Fatalf("expected graceful degradation on %s, got error: %v", tc.name, err)
				}
				if len(snap.Nodes) != 1 || len(snap.Pods) != 1 {
					t.Fatalf("expected core resources intact, got %d nodes, %d pods", len(snap.Nodes), len(snap.Pods))
				}
				if snap.Nodes[0].HasUsage || snap.Pods[0].HasUsage {
					t.Fatalf("expected HasUsage=false on metrics error, got node=%+v pod=%+v", snap.Nodes[0], snap.Pods[0])
				}
			})
		}
	})
}

func TestLoadSnapshot_ConcurrentDeterministic(t *testing.T) {
	t.Parallel()

	kubeClient := kubefake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-b"}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-b", Namespace: "ns-a"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "ns-a"}},
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "pdb-b", Namespace: "ns-a"}},
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "pdb-a", Namespace: "ns-a"}},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "ev-a", Namespace: "ns-a"}, InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-a"}, Reason: "Ready"},
	)

	nm := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "metrics.k8s.io/v1beta1",
			"kind":       "NodeMetrics",
			"metadata":   map[string]any{"name": "node-a"},
			"usage":      map[string]any{"cpu": "500m", "memory": "1Gi"},
		},
	}
	pm := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "metrics.k8s.io/v1beta1",
			"kind":       "PodMetrics",
			"metadata":   map[string]any{"name": "pod-a", "namespace": "ns-a"},
			"containers": []any{
				map[string]any{
					"name":  "app",
					"usage": map[string]any{"cpu": "100m", "memory": "128Mi"},
				},
			},
		},
	}

	dynClient := newTestDynamicClient(
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodePool", "metadata": map[string]any{"name": "np-b"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodePool", "metadata": map[string]any{"name": "np-a"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodeClaim", "metadata": map[string]any{"name": "nc-b"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.sh/v1", "kind": "NodeClaim", "metadata": map[string]any{"name": "nc-a"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.k8s.aws/v1", "kind": "EC2NodeClass", "metadata": map[string]any{"name": "ec2-a"}}},
		&unstructured.Unstructured{Object: map[string]any{"apiVersion": "karpenter.azure.com/v1beta1", "kind": "AKSNodeClass", "metadata": map[string]any{"name": "aks-a"}}},
	)
	dynClient.PrependReactor("list", "nodes", func(action ktesting.Action) (bool, runtime.Object, error) {
		if action.GetResource() == k8s.NodeMetricsGVR {
			return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*nm}}, nil
		}
		return false, nil, nil
	})
	dynClient.PrependReactor("list", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
		if action.GetResource() == k8s.PodMetricsGVR {
			return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*pm}}, nil
		}
		return false, nil, nil
	})

	const workers = 8
	snaps := make([]*model.ClusterSnapshot, workers)
	errs := make([]error, workers)

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			snaps[i], errs[i] = k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
		}()
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d LoadSnapshot failed: %v", i, errs[i])
		}
		if snaps[i] == nil {
			t.Fatalf("worker %d returned nil snapshot", i)
		}
		// Normalize CapturedAt for structural equality comparison.
		snaps[i].CapturedAt = time.Time{}
	}

	baseline := snaps[0]
	if len(baseline.Nodes) != 2 || baseline.Nodes[0].Name != "node-a" || !baseline.Nodes[0].HasUsage || baseline.Nodes[1].HasUsage {
		t.Fatalf("unexpected baseline nodes: %+v", baseline.Nodes)
	}
	if len(baseline.Pods) != 2 || baseline.Pods[0].Name != "pod-a" || !baseline.Pods[0].HasUsage || baseline.Pods[1].HasUsage {
		t.Fatalf("unexpected baseline pods: %+v", baseline.Pods)
	}
	for i := 1; i < workers; i++ {
		if !reflect.DeepEqual(baseline, snaps[i]) {
			t.Fatalf("worker %d snapshot diverged from baseline:\ngot:  %+v\nwant: %+v", i, snaps[i], baseline)
		}
	}
}

func TestLoadSnapshot_EKSAutoModeAndProvisioningLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("loads EKS Auto Mode NodeClass, NodePool NodeRegistrationHealthy, and deleting NodeClaim", func(t *testing.T) {
		t.Parallel()

		kubeClient := kubefake.NewSimpleClientset()
		delTS := "2026-06-15T14:20:00Z"

		eksNodeClass := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "eks.amazonaws.com/v1",
				"kind":       "NodeClass",
				"metadata": map[string]any{
					"name": "auto-default",
					"annotations": map[string]any{
						"eks.amazonaws.com/nodeclass-hash": "eks-hash-v2",
					},
				},
				"status": map[string]any{
					"conditions": []any{
						map[string]any{
							"type":    "Ready",
							"status":  "False",
							"reason":  "NodeRoleNotReady",
							"message": "IAM role eks-auto-node not found",
						},
						map[string]any{
							"type":   "NodeRoleReady",
							"status": "False",
							"reason": "RoleMissing",
						},
						map[string]any{
							"type":   "SubnetReady",
							"status": "True",
						},
					},
				},
			},
		}

		np := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "karpenter.sh/v1",
				"kind":       "NodePool",
				"metadata":   map[string]any{"name": "auto-pool"},
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"nodeClassRef": map[string]any{
								"group": "eks.amazonaws.com",
								"kind":  "NodeClass",
								"name":  "auto-default",
							},
						},
					},
				},
				"status": map[string]any{
					"conditions": []any{
						map[string]any{
							"type":    "NodeRegistrationHealthy",
							"status":  "False",
							"reason":  "RegistrationFailure",
							"message": "nodes failed to register within 15m",
						},
					},
				},
			},
		}

		nc := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "karpenter.sh/v1",
				"kind":       "NodeClaim",
				"metadata": map[string]any{
					"name":              "auto-claim-1",
					"deletionTimestamp": delTS,
					"labels": map[string]any{
						"karpenter.sh/nodepool": "auto-pool",
					},
					"annotations": map[string]any{
						"eks.amazonaws.com/nodeclass-hash": "eks-hash-v1",
					},
				},
				"status": map[string]any{
					"conditions": []any{
						map[string]any{
							"type":    "Launched",
							"status":  "False",
							"reason":  "InsufficientCapacityError",
							"message": "insufficient capacity for m6i.xlarge in us-east-1a",
						},
						map[string]any{
							"type":   "Registered",
							"status": "False",
							"reason": "NodeNotRegistered",
						},
					},
				},
			},
		}

		dynClient := newTestDynamicClient(eksNodeClass, np, nc)
		snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
		if err != nil {
			t.Fatalf("LoadSnapshot failed: %v", err)
		}

		if len(snap.NodeClasses) != 1 {
			t.Fatalf("expected 1 NodeClass, got %d: %+v", len(snap.NodeClasses), snap.NodeClasses)
		}
		gotNC := snap.NodeClasses[0]
		if gotNC.Group != "eks.amazonaws.com" || gotNC.Kind != "NodeClass" || gotNC.Name != "auto-default" {
			t.Fatalf("unexpected EKS NodeClass identity: %+v", gotNC)
		}
		if gotNC.Annotations["eks.amazonaws.com/nodeclass-hash"] != "eks-hash-v2" {
			t.Fatalf("expected eks nodeclass hash annotation, got %+v", gotNC.Annotations)
		}
		if c := model.FindCondition(gotNC.Conditions, "NodeRoleReady"); c == nil || c.Status != "False" || c.Reason != "RoleMissing" {
			t.Fatalf("expected NodeRoleReady=False condition, got %+v", gotNC.Conditions)
		}

		if len(snap.NodePools) != 1 {
			t.Fatalf("expected 1 NodePool, got %d", len(snap.NodePools))
		}
		regCond := model.FindCondition(snap.NodePools[0].Conditions, "NodeRegistrationHealthy")
		if regCond == nil || regCond.Status != "False" || regCond.Reason != "RegistrationFailure" || !strings.Contains(regCond.Message, "15m") {
			t.Fatalf("expected NodeRegistrationHealthy=False condition, got %+v", snap.NodePools[0].Conditions)
		}

		if len(snap.NodeClaims) != 1 {
			t.Fatalf("expected 1 NodeClaim, got %d", len(snap.NodeClaims))
		}
		gotClaim := snap.NodeClaims[0]
		if !gotClaim.Deleting || gotClaim.DeletionTimestamp == nil {
			t.Fatalf("expected Deleting=true and non-nil DeletionTimestamp, got %+v", gotClaim)
		}
		if launched := model.FindCondition(gotClaim.Conditions, "Launched"); launched == nil || launched.Status != "False" || launched.Reason != "InsufficientCapacityError" {
			t.Fatalf("expected Launched=False condition, got %+v", gotClaim.Conditions)
		}
	})

	t.Run("gracefully skips missing EKS Auto Mode NodeClass CRD", func(t *testing.T) {
		t.Parallel()

		kubeClient := kubefake.NewSimpleClientset()
		dynClient := newTestDynamicClient()
		dynClient.PrependReactor("list", "nodeclasses", func(action ktesting.Action) (bool, runtime.Object, error) {
			if action.GetResource() == k8s.EKSNodeClassGVR {
				return true, nil, &meta.NoResourceMatchError{PartialResource: k8s.EKSNodeClassGVR}
			}
			return false, nil, nil
		})

		snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
		if err != nil {
			t.Fatalf("expected graceful skip for missing EKS NodeClass CRD, got error: %v", err)
		}
		if len(snap.NodeClasses) != 0 {
			t.Fatalf("expected 0 NodeClasses, got %d", len(snap.NodeClasses))
		}
	})
}

func TestLoadSnapshot_ExpireAfterAndTerminationGracePeriod(t *testing.T) {
	t.Parallel()

	createdTS := "2026-06-10T12:00:00Z"
	createdParsed, err := time.Parse(time.RFC3339, createdTS)
	if err != nil {
		t.Fatalf("parse timestamp: %v", err)
	}

	kubeClient := kubefake.NewSimpleClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "node-exp-1",
			CreationTimestamp: metav1.NewTime(createdParsed),
		},
	})

	npDefault := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata":   map[string]any{"name": "np-default-expiry"},
			"spec":       map[string]any{"template": map[string]any{"spec": map[string]any{}}},
		},
	}
	npExplicit := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata":   map[string]any{"name": "np-explicit-expiry"},
			"spec": map[string]any{
				"template": map[string]any{
					"spec": map[string]any{
						"expireAfter":            "336h",
						"terminationGracePeriod": "30m",
					},
				},
			},
		},
	}
	npNever := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata":   map[string]any{"name": "np-never-expiry"},
			"spec": map[string]any{
				"template": map[string]any{
					"spec": map[string]any{
						"expireAfter": "Never",
					},
				},
			},
		},
	}
	nc := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodeClaim",
			"metadata": map[string]any{
				"name":              "claim-exp-1",
				"creationTimestamp": createdTS,
			},
		},
	}

	dynClient := newTestDynamicClient(npDefault, npExplicit, npNever, nc)
	snap, err := k8s.LoadSnapshot(context.Background(), kubeClient, dynClient)
	if err != nil {
		t.Fatalf("LoadSnapshot failed: %v", err)
	}

	byName := make(map[string]model.NodePoolInfo, len(snap.NodePools))
	for _, np := range snap.NodePools {
		byName[np.Name] = np
	}
	if byName["np-default-expiry"].ExpireAfter != "720h" {
		t.Fatalf("expected default expireAfter=720h, got %q", byName["np-default-expiry"].ExpireAfter)
	}
	if byName["np-explicit-expiry"].ExpireAfter != "336h" || byName["np-explicit-expiry"].TerminationGracePeriod != "30m" {
		t.Fatalf("unexpected explicit expiry pool: %+v", byName["np-explicit-expiry"])
	}
	if byName["np-never-expiry"].ExpireAfter != "Never" {
		t.Fatalf("expected expireAfter=Never, got %q", byName["np-never-expiry"].ExpireAfter)
	}
	if len(snap.NodeClaims) != 1 || !snap.NodeClaims[0].CreationTimestamp.Equal(createdParsed) {
		t.Fatalf("expected NodeClaim CreationTimestamp=%v, got %+v", createdParsed, snap.NodeClaims)
	}
	if len(snap.Nodes) != 1 || !snap.Nodes[0].CreationTimestamp.Equal(createdParsed) {
		t.Fatalf("expected Node CreationTimestamp=%v, got %+v", createdParsed, snap.Nodes)
	}
}
