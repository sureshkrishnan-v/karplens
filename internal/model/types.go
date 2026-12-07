// Package model defines immutable, read-only domain types representing
// Kubernetes and Karpenter v1 cluster state.
package model

import "time"

// ClusterSnapshot is an immutable, point-in-time read-only view of Kubernetes
// and Karpenter v1 state used by the diagnostic engine.
type ClusterSnapshot struct {
	CapturedAt  time.Time       `json:"capturedAt"`
	Context     string          `json:"context,omitempty"`
	Nodes       []NodeInfo      `json:"nodes"`
	NodePools   []NodePoolInfo  `json:"nodePools"`
	NodeClaims  []NodeClaimInfo `json:"nodeClaims"`
	NodeClasses []NodeClassInfo `json:"nodeClasses"`
	Pods        []PodInfo       `json:"pods"`
	PDBs        []PDBInfo       `json:"pdbs"`
	Events      []EventInfo     `json:"events"`
}

// ResourceList represents compute resources in canonical integer units.
type ResourceList struct {
	CPUMillis   int64            `json:"cpuMillis"`
	MemoryBytes int64            `json:"memoryBytes"`
	Extra       map[string]int64 `json:"extra,omitempty"`
}

// Condition represents a standard Kubernetes / Karpenter status condition.
type Condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason,omitempty"`
	Message            string    `json:"message,omitempty"`
	LastTransitionTime time.Time `json:"lastTransitionTime,omitempty"`
}

// Requirement represents a Karpenter NodePool scheduling requirement.
type Requirement struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}

// Taint represents a Kubernetes node taint.
type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

// Toleration represents a Kubernetes pod toleration.
type Toleration struct {
	Key      string `json:"key,omitempty"`
	Operator string `json:"operator,omitempty"`
	Value    string `json:"value,omitempty"`
	Effect   string `json:"effect,omitempty"`
}

// DisruptionBudget models an entry in NodePool.spec.disruption.budgets.
type DisruptionBudget struct {
	Nodes    string   `json:"nodes"`
	Schedule string   `json:"schedule,omitempty"`
	Duration string   `json:"duration,omitempty"`
	Reasons  []string `json:"reasons,omitempty"`
}

// NodeClassRef identifies the cloud-provider NodeClass referenced by a NodePool.
type NodeClassRef struct {
	Group string `json:"group"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// NodeInfo captures core Kubernetes Node fields needed for Karpenter analysis.
type NodeInfo struct {
	Name              string            `json:"name"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
	Taints            []Taint           `json:"taints,omitempty"`
	Unschedulable     bool              `json:"unschedulable,omitempty"`
	Ready             bool              `json:"ready"`
	CreationTimestamp time.Time         `json:"creationTimestamp,omitempty"`
	DeletionTimestamp *time.Time        `json:"deletionTimestamp,omitempty"`
	Allocatable       ResourceList      `json:"allocatable"`
	Capacity          ResourceList      `json:"capacity"`
	Usage             ResourceList      `json:"usage"`
	HasUsage          bool              `json:"hasUsage,omitempty"`
	Conditions        []Condition       `json:"conditions,omitempty"`
}

// NodePoolInfo captures Karpenter karpenter.sh/v1 NodePool fields.
type NodePoolInfo struct {
	Name                   string             `json:"name"`
	Labels                 map[string]string  `json:"labels,omitempty"`
	Annotations            map[string]string  `json:"annotations,omitempty"`
	NodeClassRef           NodeClassRef       `json:"nodeClassRef"`
	TemplateLabels         map[string]string  `json:"templateLabels,omitempty"`
	Requirements           []Requirement      `json:"requirements,omitempty"`
	Taints                 []Taint            `json:"taints,omitempty"`
	ConsolidationPolicy    string             `json:"consolidationPolicy,omitempty"`
	ConsolidateAfter       string             `json:"consolidateAfter,omitempty"`
	ExpireAfter            string             `json:"expireAfter,omitempty"`
	TerminationGracePeriod string             `json:"terminationGracePeriod,omitempty"`
	Budgets                []DisruptionBudget `json:"budgets,omitempty"`
	Limits                 ResourceList       `json:"limits"`
	Resources              ResourceList       `json:"resources"`
	Weight                 *int64             `json:"weight,omitempty"`
	Conditions             []Condition        `json:"conditions,omitempty"`
}

// NodeClaimInfo captures Karpenter karpenter.sh/v1 NodeClaim fields.
type NodeClaimInfo struct {
	Name              string            `json:"name"`
	NodeName          string            `json:"nodeName,omitempty"`
	NodePoolName      string            `json:"nodePoolName,omitempty"`
	InstanceType      string            `json:"instanceType,omitempty"`
	CapacityType      string            `json:"capacityType,omitempty"`
	Zone              string            `json:"zone,omitempty"`
	ImageID           string            `json:"imageID,omitempty"`
	ProviderID        string            `json:"providerID,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
	CreationTimestamp time.Time         `json:"creationTimestamp,omitempty"`
	DeletionTimestamp *time.Time        `json:"deletionTimestamp,omitempty"`
	Deleting          bool              `json:"deleting,omitempty"`
	Allocatable       ResourceList      `json:"allocatable"`
	Capacity          ResourceList      `json:"capacity"`
	Conditions        []Condition       `json:"conditions,omitempty"`
}

// NodeClassInfo is a provider-agnostic representation of EC2NodeClass, AKSNodeClass, etc.
type NodeClassInfo struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Group       string            `json:"group"`
	Annotations map[string]string `json:"annotations,omitempty"`
	AMIIDs      []string          `json:"amiIDs,omitempty"`
	Conditions  []Condition       `json:"conditions,omitempty"`
}

// PodInfo captures core Kubernetes Pod fields needed for disruption and scheduling diagnostics.
type PodInfo struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	NodeName          string            `json:"nodeName,omitempty"`
	Phase             string            `json:"phase"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
	OwnerKind         string            `json:"ownerKind,omitempty"`
	OwnerName         string            `json:"ownerName,omitempty"`
	NodeSelector      map[string]string `json:"nodeSelector,omitempty"`
	Tolerations       []Toleration      `json:"tolerations,omitempty"`
	Requests          ResourceList      `json:"requests"`
	Limits            ResourceList      `json:"limits"`
	Usage             ResourceList      `json:"usage"`
	HasUsage          bool              `json:"hasUsage,omitempty"`
	HasEmptyDir       bool              `json:"hasEmptyDir,omitempty"`
	HasHostPath       bool              `json:"hasHostPath,omitempty"`
	Conditions        []Condition       `json:"conditions,omitempty"`
	CreationTimestamp time.Time         `json:"creationTimestamp,omitempty"`
}

// PDBInfo captures policy/v1 PodDisruptionBudget status and selector.
type PDBInfo struct {
	Name               string            `json:"name"`
	Namespace          string            `json:"namespace"`
	MatchLabels        map[string]string `json:"matchLabels,omitempty"`
	CurrentHealthy     int32             `json:"currentHealthy"`
	DesiredHealthy     int32             `json:"desiredHealthy"`
	DisruptionsAllowed int32             `json:"disruptionsAllowed"`
}

// EventInfo captures relevant Kubernetes Event fields.
type EventInfo struct {
	Namespace     string    `json:"namespace,omitempty"`
	InvolvedKind  string    `json:"involvedKind"`
	InvolvedName  string    `json:"involvedName"`
	Reason        string    `json:"reason"`
	Message       string    `json:"message"`
	Type          string    `json:"type,omitempty"`
	LastTimestamp time.Time `json:"lastTimestamp,omitempty"`
	Count         int32     `json:"count,omitempty"`
}

// FindCondition returns the condition with matching type, or nil if absent.
func FindCondition(conds []Condition, condType string) *Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}

// IsConditionTrue reports whether the named condition exists and has Status == "True".
func IsConditionTrue(conds []Condition, condType string) bool {
	c := FindCondition(conds, condType)
	return c != nil && c.Status == "True"
}
