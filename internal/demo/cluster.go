// Package demo provides a deterministic synthetic Karpenter v1 cluster
// snapshot for offline evaluation (--demo) and unit testing.
package demo

import (
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/model"
)

const (
	mi = 1024 * 1024
	gi = 1024 * mi
)

// Snapshot returns a deterministic 6-node, 2-NodePool, 14-pod synthetic Karpenter v1
// cluster snapshot for offline evaluation (--demo) and testing.
func Snapshot() *model.ClusterSnapshot {
	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	twoHoursAgo := now.Add(-2 * time.Hour)
	tenMinsAgo := now.Add(-10 * time.Minute)
	twoMinsAgo := now.Add(-2 * time.Minute)

	return &model.ClusterSnapshot{
		CapturedAt: now,
		Context:    "demo-eks-karpenter-v1",
		NodeClasses: []model.NodeClassInfo{
			{
				Name:   "default",
				Kind:   "EC2NodeClass",
				Group:  "karpenter.k8s.aws",
				AMIIDs: []string{"ami-0new202606150001"},
				Annotations: map[string]string{
					"karpenter.k8s.aws/ec2nodeclass-hash": "9988776655",
				},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "AMIsReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "SubnetsReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "SecurityGroupsReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "InstanceProfileReady", Status: "True", LastTransitionTime: twoHoursAgo},
				},
			},
			{
				Name:   "gpu",
				Kind:   "EC2NodeClass",
				Group:  "karpenter.k8s.aws",
				AMIIDs: []string{"ami-0gpu202606150001"},
				Annotations: map[string]string{
					"karpenter.k8s.aws/ec2nodeclass-hash": "4433221100",
				},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "AMIsReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "SubnetsReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "SecurityGroupsReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "InstanceProfileReady", Status: "True", LastTransitionTime: twoHoursAgo},
				},
			},
		},
		NodePools: []model.NodePoolInfo{
			{
				Name: "default",
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash": "1122334455",
				},
				NodeClassRef: model.NodeClassRef{
					Group: "karpenter.k8s.aws",
					Kind:  "EC2NodeClass",
					Name:  "default",
				},
				TemplateLabels: map[string]string{
					"workload": "general",
				},
				Requirements: []model.Requirement{
					{Key: "kubernetes.io/arch", Operator: "In", Values: []string{"amd64", "arm64"}},
					{Key: "karpenter.sh/capacity-type", Operator: "In", Values: []string{"spot", "on-demand"}},
					{Key: "karpenter.k8s.aws/instance-category", Operator: "In", Values: []string{"c", "m", "r"}},
				},
				ConsolidationPolicy: "WhenEmptyOrUnderutilized",
				ConsolidateAfter:    "30s",
				Budgets: []model.DisruptionBudget{
					{Nodes: "1", Reasons: []string{"Drifted"}},
					{Nodes: "2", Reasons: []string{"Empty", "Underutilized"}},
				},
				Limits: model.ResourceList{
					CPUMillis:   64000,
					MemoryBytes: 256 * gi,
				},
				Resources: model.ResourceList{
					CPUMillis:   20000,
					MemoryBytes: 80 * gi,
				},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "NodeClassReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "NodeRegistrationHealthy", Status: "True", LastTransitionTime: twoHoursAgo},
				},
			},
			{
				Name: "gpu-pool",
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash": "6677889900",
				},
				NodeClassRef: model.NodeClassRef{
					Group: "karpenter.k8s.aws",
					Kind:  "EC2NodeClass",
					Name:  "gpu",
				},
				TemplateLabels: map[string]string{
					"workload":    "gpu",
					"accelerator": "nvidia-l4",
				},
				Requirements: []model.Requirement{
					{Key: "kubernetes.io/arch", Operator: "In", Values: []string{"amd64"}},
					{Key: "karpenter.sh/capacity-type", Operator: "In", Values: []string{"on-demand"}},
					{Key: "karpenter.k8s.aws/instance-family", Operator: "In", Values: []string{"g6"}},
				},
				Taints: []model.Taint{
					{Key: "nvidia.com/gpu", Value: "true", Effect: "NoSchedule"},
				},
				ConsolidationPolicy: "WhenEmpty",
				ConsolidateAfter:    "5m",
				Budgets: []model.DisruptionBudget{
					{Nodes: "1"},
				},
				Limits: model.ResourceList{
					CPUMillis:   16000,
					MemoryBytes: 64 * gi,
					Extra:       map[string]int64{"nvidia.com/gpu": 2},
				},
				Resources: model.ResourceList{
					CPUMillis:   14000,
					MemoryBytes: 48 * gi,
					Extra:       map[string]int64{"nvidia.com/gpu": 1},
				},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "NodeClassReady", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "NodeRegistrationHealthy", Status: "True", LastTransitionTime: twoHoursAgo},
				},
			},
		},
		Nodes: []model.NodeInfo{
			{
				Name:  "ip-10-0-1-101.ec2.internal",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
					"workload":                         "general",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 15 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Usage:             model.ResourceList{CPUMillis: 240, MemoryBytes: 1200 * mi},
				HasUsage:          true,
				Conditions:        []model.Condition{{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo}},
			},
			{
				Name:  "ip-10-0-1-102.ec2.internal",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
					"workload":                         "general",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 15 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Usage:             model.ResourceList{CPUMillis: 150, MemoryBytes: 580 * mi},
				HasUsage:          true,
				Conditions:        []model.Condition{{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo}},
			},
			{
				Name:  "ip-10-0-1-103.ec2.internal",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "c6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1b",
					"workload":                         "general",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 7 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
				Usage:             model.ResourceList{CPUMillis: 170, MemoryBytes: 640 * mi},
				HasUsage:          true,
				Conditions:        []model.Condition{{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo}},
			},
			{
				Name:  "ip-10-0-1-104.ec2.internal",
				Ready: false,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1b",
					"workload":                         "general",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 15 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Usage:             model.ResourceList{CPUMillis: 40, MemoryBytes: 256 * mi},
				HasUsage:          true,
				Conditions:        []model.Condition{{Type: "Ready", Status: "Unknown", Reason: "NodeStatusUnknown", Message: "Kubelet stopped posting node status.", LastTransitionTime: tenMinsAgo}},
			},
			{
				Name:  "ip-10-0-2-201.ec2.internal",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "m6i.large",
					"topology.kubernetes.io/zone":      "us-east-1c",
					"workload":                         "general",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 1930, MemoryBytes: 7 * gi},
				Capacity:          model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi},
				Usage:             model.ResourceList{CPUMillis: 110, MemoryBytes: 384 * mi},
				HasUsage:          true,
				Conditions:        []model.Condition{{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo}},
			},
			{
				Name:  "ip-10-0-3-301.ec2.internal",
				Ready: true,
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "gpu-pool",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "g6.4xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
					"workload":                         "gpu",
					"accelerator":                      "nvidia-l4",
				},
				Taints: []model.Taint{
					{Key: "nvidia.com/gpu", Value: "true", Effect: "NoSchedule"},
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 15800, MemoryBytes: 60 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Capacity:          model.ResourceList{CPUMillis: 16000, MemoryBytes: 64 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Usage:             model.ResourceList{CPUMillis: 3350, MemoryBytes: 19 * gi},
				HasUsage:          true,
				Conditions:        []model.Condition{{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo}},
			},
		},
		NodeClaims: []model.NodeClaimInfo{
			{
				Name:         "default-101",
				NodeName:     "ip-10-0-1-101.ec2.internal",
				NodePoolName: "default",
				InstanceType: "m6i.xlarge",
				CapacityType: "on-demand",
				Zone:         "us-east-1a",
				ImageID:      "ami-0new202606150001",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
				},
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash":          "1122334455",
					"karpenter.k8s.aws/ec2nodeclass-hash": "9988776655",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 15 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "Consolidatable", Status: "False", Reason: "DisruptionBlocked", LastTransitionTime: tenMinsAgo},
				},
			},
			{
				Name:         "default-102",
				NodeName:     "ip-10-0-1-102.ec2.internal",
				NodePoolName: "default",
				InstanceType: "m6i.xlarge",
				CapacityType: "on-demand",
				Zone:         "us-east-1a",
				ImageID:      "ami-0old202605010001",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
				},
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash":          "1122334455",
					"karpenter.k8s.aws/ec2nodeclass-hash": "9988776655",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 15 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "Drifted", Status: "True", Reason: "AMIDrift", Message: "AMI ami-0old202605010001 is no longer in EC2NodeClass status.amis", LastTransitionTime: tenMinsAgo},
				},
			},
			{
				Name:         "default-103",
				NodeName:     "ip-10-0-1-103.ec2.internal",
				NodePoolName: "default",
				InstanceType: "c6i.xlarge",
				CapacityType: "spot",
				Zone:         "us-east-1b",
				ImageID:      "ami-0new202606150001",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "c6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1b",
				},
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash":          "1122334455",
					"karpenter.k8s.aws/ec2nodeclass-hash": "9988776655",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 7 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 8 * gi},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "Consolidatable", Status: "False", Reason: "DisruptionBlocked", LastTransitionTime: tenMinsAgo},
				},
			},
			{
				Name:         "default-104",
				NodeName:     "ip-10-0-1-104.ec2.internal",
				NodePoolName: "default",
				InstanceType: "m6i.xlarge",
				CapacityType: "on-demand",
				Zone:         "us-east-1b",
				ImageID:      "ami-0new202606150001",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "m6i.xlarge",
					"topology.kubernetes.io/zone":      "us-east-1b",
				},
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash":          "1122334455",
					"karpenter.k8s.aws/ec2nodeclass-hash": "9988776655",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 3920, MemoryBytes: 15 * gi},
				Capacity:          model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "False", Reason: "NodeNotReady", LastTransitionTime: tenMinsAgo},
				},
			},
			{
				Name:         "default-201",
				NodeName:     "ip-10-0-2-201.ec2.internal",
				NodePoolName: "default",
				InstanceType: "m6i.large",
				CapacityType: "spot",
				Zone:         "us-east-1c",
				ImageID:      "ami-0new202606150001",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "default",
					"karpenter.sh/capacity-type":       "spot",
					"node.kubernetes.io/instance-type": "m6i.large",
					"topology.kubernetes.io/zone":      "us-east-1c",
				},
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash":          "1122334455",
					"karpenter.k8s.aws/ec2nodeclass-hash": "9988776655",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 1930, MemoryBytes: 7 * gi},
				Capacity:          model.ResourceList{CPUMillis: 2000, MemoryBytes: 8 * gi},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
					{Type: "Consolidatable", Status: "True", LastTransitionTime: tenMinsAgo},
				},
			},
			{
				Name:         "gpu-pool-301",
				NodeName:     "ip-10-0-3-301.ec2.internal",
				NodePoolName: "gpu-pool",
				InstanceType: "g6.4xlarge",
				CapacityType: "on-demand",
				Zone:         "us-east-1a",
				ImageID:      "ami-0gpu202606150001",
				Labels: map[string]string{
					"karpenter.sh/nodepool":            "gpu-pool",
					"karpenter.sh/capacity-type":       "on-demand",
					"node.kubernetes.io/instance-type": "g6.4xlarge",
					"topology.kubernetes.io/zone":      "us-east-1a",
				},
				Annotations: map[string]string{
					"karpenter.sh/nodepool-hash":          "6677889900",
					"karpenter.k8s.aws/ec2nodeclass-hash": "4433221100",
				},
				CreationTimestamp: twoHoursAgo,
				Allocatable:       model.ResourceList{CPUMillis: 15800, MemoryBytes: 60 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Capacity:          model.ResourceList{CPUMillis: 16000, MemoryBytes: 64 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Conditions: []model.Condition{
					{Type: "Ready", Status: "True", LastTransitionTime: twoHoursAgo},
				},
			},
		},
		Pods: []model.PodInfo{
			// Node 101 (3 pods): DaemonSet + PDB-blocked pod + do-not-disrupt pod
			{
				Name: "aws-node-101", Namespace: "kube-system", NodeName: "ip-10-0-1-101.ec2.internal",
				Phase: "Running", OwnerKind: "DaemonSet", OwnerName: "aws-node",
				Requests: model.ResourceList{CPUMillis: 50, MemoryBytes: 128 * mi},
				Limits:   model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * mi},
				Usage:    model.ResourceList{CPUMillis: 25, MemoryBytes: 84 * mi},
				HasUsage: true,
			},
			{
				Name: "ledger-db-0", Namespace: "payments", NodeName: "ip-10-0-1-101.ec2.internal",
				Phase: "Running", OwnerKind: "StatefulSet", OwnerName: "ledger-db",
				Labels:   map[string]string{"app": "ledger-db"},
				Requests: model.ResourceList{CPUMillis: 250, MemoryBytes: 1 * gi},
				Limits:   model.ResourceList{CPUMillis: 1000, MemoryBytes: 2 * gi},
				Usage:    model.ResourceList{CPUMillis: 110, MemoryBytes: 640 * mi},
				HasUsage: true,
			},
			{
				Name: "settlement-worker-84c9", Namespace: "payments", NodeName: "ip-10-0-1-101.ec2.internal",
				Phase: "Running", OwnerKind: "ReplicaSet", OwnerName: "settlement-worker",
				Annotations: map[string]string{"karpenter.sh/do-not-disrupt": "true"},
				Requests:    model.ResourceList{CPUMillis: 200, MemoryBytes: 512 * mi},
				Limits:      model.ResourceList{CPUMillis: 800, MemoryBytes: 1 * gi},
				Usage:       model.ResourceList{CPUMillis: 65, MemoryBytes: 220 * mi},
				HasUsage:    true,
			},
			// Node 102 (2 pods): DaemonSet + regular pod (node is AMIDrift + budget starved)
			{
				Name: "aws-node-102", Namespace: "kube-system", NodeName: "ip-10-0-1-102.ec2.internal",
				Phase: "Running", OwnerKind: "DaemonSet", OwnerName: "aws-node",
				Requests: model.ResourceList{CPUMillis: 50, MemoryBytes: 128 * mi},
				Limits:   model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * mi},
				Usage:    model.ResourceList{CPUMillis: 22, MemoryBytes: 80 * mi},
				HasUsage: true,
			},
			{
				Name: "catalog-api-6d4f", Namespace: "prod", NodeName: "ip-10-0-1-102.ec2.internal",
				Phase: "Running", OwnerKind: "ReplicaSet", OwnerName: "catalog-api",
				Requests: model.ResourceList{CPUMillis: 300, MemoryBytes: 512 * mi},
				Limits:   model.ResourceList{CPUMillis: 1200, MemoryBytes: 1 * gi},
				Usage:    model.ResourceList{CPUMillis: 88, MemoryBytes: 240 * mi},
				HasUsage: true,
			},
			// Node 103 (3 pods): DaemonSet + standalone pod + emptyDir pod
			{
				Name: "aws-node-103", Namespace: "kube-system", NodeName: "ip-10-0-1-103.ec2.internal",
				Phase: "Running", OwnerKind: "DaemonSet", OwnerName: "aws-node",
				Requests: model.ResourceList{CPUMillis: 50, MemoryBytes: 128 * mi},
				Limits:   model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * mi},
				Usage:    model.ResourceList{CPUMillis: 20, MemoryBytes: 80 * mi},
				HasUsage: true,
			},
			{
				Name: "adhoc-debug-shell", Namespace: "ops", NodeName: "ip-10-0-1-103.ec2.internal",
				Phase:    "Running",
				Requests: model.ResourceList{CPUMillis: 100, MemoryBytes: 256 * mi},
				Limits:   model.ResourceList{CPUMillis: 500, MemoryBytes: 512 * mi},
				Usage:    model.ResourceList{CPUMillis: 15, MemoryBytes: 64 * mi},
				HasUsage: true,
			},
			{
				Name: "etl-scratch-5b2a", Namespace: "data", NodeName: "ip-10-0-1-103.ec2.internal",
				Phase: "Running", OwnerKind: "ReplicaSet", OwnerName: "etl-scratch",
				HasEmptyDir: true,
				Requests:    model.ResourceList{CPUMillis: 250, MemoryBytes: 512 * mi},
				Limits:      model.ResourceList{CPUMillis: 1000, MemoryBytes: 1 * gi},
				Usage:       model.ResourceList{CPUMillis: 95, MemoryBytes: 280 * mi},
				HasUsage:    true,
			},
			// Node 104 (1 pod): NotReady node starving default Drifted budget
			{
				Name: "aws-node-104", Namespace: "kube-system", NodeName: "ip-10-0-1-104.ec2.internal",
				Phase: "Running", OwnerKind: "DaemonSet", OwnerName: "aws-node",
				Requests: model.ResourceList{CPUMillis: 50, MemoryBytes: 128 * mi},
				Limits:   model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * mi},
				Usage:    model.ResourceList{CPUMillis: 10, MemoryBytes: 64 * mi},
				HasUsage: true,
			},
			// Node 201 (2 pods): Healthy consolidatable spot node
			{
				Name: "aws-node-201", Namespace: "kube-system", NodeName: "ip-10-0-2-201.ec2.internal",
				Phase: "Running", OwnerKind: "DaemonSet", OwnerName: "aws-node",
				Requests: model.ResourceList{CPUMillis: 50, MemoryBytes: 128 * mi},
				Limits:   model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * mi},
				Usage:    model.ResourceList{CPUMillis: 18, MemoryBytes: 76 * mi},
				HasUsage: true,
			},
			{
				Name: "frontend-web-9a1c", Namespace: "prod", NodeName: "ip-10-0-2-201.ec2.internal",
				Phase: "Running", OwnerKind: "ReplicaSet", OwnerName: "frontend-web",
				Requests: model.ResourceList{CPUMillis: 200, MemoryBytes: 256 * mi},
				Limits:   model.ResourceList{CPUMillis: 800, MemoryBytes: 512 * mi},
				Usage:    model.ResourceList{CPUMillis: 52, MemoryBytes: 128 * mi},
				HasUsage: true,
			},
			// Node 301 (1 pod): Over-provisioned GPU workload node (high Req, low Actual Used)
			{
				Name: "inference-server-0", Namespace: "ml", NodeName: "ip-10-0-3-301.ec2.internal",
				Phase: "Running", OwnerKind: "StatefulSet", OwnerName: "inference-server",
				Requests: model.ResourceList{CPUMillis: 14000, MemoryBytes: 48 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Limits:   model.ResourceList{CPUMillis: 15000, MemoryBytes: 56 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Usage:    model.ResourceList{CPUMillis: 3200, MemoryBytes: 18 * gi},
				HasUsage: true,
			},
			// Pending Pod 1: gpu-trainer-0 (rejected by default selector + gpu-pool CPU limit)
			{
				Name: "gpu-trainer-0", Namespace: "ml", Phase: "Pending",
				NodeSelector: map[string]string{"accelerator": "nvidia-l4"},
				Tolerations: []model.Toleration{
					{Key: "nvidia.com/gpu", Operator: "Equal", Value: "true", Effect: "NoSchedule"},
				},
				Requests: model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Limits:   model.ResourceList{CPUMillis: 8000, MemoryBytes: 32 * gi, Extra: map[string]int64{"nvidia.com/gpu": 1}},
				Conditions: []model.Condition{
					{Type: "PodScheduled", Status: "False", Reason: "Unschedulable", Message: "0/6 nodes are available: insufficient cpu/gpu.", LastTransitionTime: twoMinsAgo},
				},
			},
			// Pending Pod 2: checkout-api-7f9b (rejected by default label conflict + gpu-pool missing toleration)
			{
				Name: "checkout-api-7f9b", Namespace: "prod", Phase: "Pending",
				NodeSelector: map[string]string{"workload": "gpu"},
				Requests:     model.ResourceList{CPUMillis: 1000, MemoryBytes: 2 * gi},
				Limits:       model.ResourceList{CPUMillis: 2000, MemoryBytes: 4 * gi},
				Conditions: []model.Condition{
					{Type: "PodScheduled", Status: "False", Reason: "Unschedulable", Message: "0/6 nodes are available: 1 node(s) had untolerated taint {nvidia.com/gpu: true}.", LastTransitionTime: twoMinsAgo},
				},
			},
		},
		PDBs: []model.PDBInfo{
			{
				Name:               "ledger-db-pdb",
				Namespace:          "payments",
				MatchLabels:        map[string]string{"app": "ledger-db"},
				CurrentHealthy:     1,
				DesiredHealthy:     1,
				DisruptionsAllowed: 0,
			},
		},
		Events: []model.EventInfo{
			{
				InvolvedKind:  "Node",
				InvolvedName:  "ip-10-0-1-101.ec2.internal",
				Reason:        "DisruptionBlocked",
				Message:       `Cannot disrupt Node: Pod "payments/ledger-db-0" has blocking PDB "payments/ledger-db-pdb"; Pod "payments/settlement-worker-84c9" has "karpenter.sh/do-not-disrupt" annotation`,
				Type:          "Normal",
				LastTimestamp: twoMinsAgo,
				Count:         5,
			},
			{
				InvolvedKind:  "Node",
				InvolvedName:  "ip-10-0-1-102.ec2.internal",
				Reason:        "DisruptionBlocked",
				Message:       `Cannot disrupt Node: NodePool "default" disruption budget for Drifted allows 0 nodes (1/1 slot consumed by NotReady node)`,
				Type:          "Normal",
				LastTimestamp: twoMinsAgo,
				Count:         8,
			},
			{
				InvolvedKind:  "Node",
				InvolvedName:  "ip-10-0-1-103.ec2.internal",
				Reason:        "Unconsolidatable",
				Message:       `Cannot disrupt Node: Pod "ops/adhoc-debug-shell" is a standalone pod; Pod "data/etl-scratch-5b2a" uses emptyDir volume`,
				Type:          "Normal",
				LastTimestamp: tenMinsAgo,
				Count:         3,
			},
			{
				Namespace:     "ml",
				InvolvedKind:  "Pod",
				InvolvedName:  "gpu-trainer-0",
				Reason:        "FailedScheduling",
				Message:       `no nodes available to schedule pods; NodePool "gpu-pool" cpu limit (16) exceeded`,
				Type:          "Warning",
				LastTimestamp: twoMinsAgo,
				Count:         4,
			},
			{
				Namespace:     "prod",
				InvolvedKind:  "Pod",
				InvolvedName:  "checkout-api-7f9b",
				Reason:        "FailedScheduling",
				Message:       `0/6 nodes are available: 1 node(s) had untolerated taint {nvidia.com/gpu: true}`,
				Type:          "Warning",
				LastTimestamp: twoMinsAgo,
				Count:         6,
			},
		},
	}
}
