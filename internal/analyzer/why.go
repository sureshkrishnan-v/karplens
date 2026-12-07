// Package analyzer implements read-only Karpenter v1 disruption, drift,
// budget, and Pending pod scheduling diagnostics.
package analyzer

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/model"
)

var (
	// ErrNilSnapshot is returned when an analysis function receives a nil ClusterSnapshot.
	ErrNilSnapshot = errors.New("cluster snapshot is nil")
	// ErrNotFound is returned when a requested node or pod does not exist in the snapshot.
	ErrNotFound = errors.New("resource not found in snapshot")
)

const (
	annotationDoNotDisrupt     = "karpenter.sh/do-not-disrupt"
	annotationDoNotConsolidate = "karpenter.sh/do-not-consolidate"
	labelNodePool              = "karpenter.sh/nodepool"
	labelCapacityType          = "karpenter.sh/capacity-type"
	labelInstanceType          = "node.kubernetes.io/instance-type"
	labelZone                  = "topology.kubernetes.io/zone"
	taintDisrupted             = "karpenter.sh/disrupted"
)

// NodeDiagnosis is the complete read-only diagnostic report for a single node.
type NodeDiagnosis struct {
	NodeName                string            `json:"nodeName"`
	NodeClaimName           string            `json:"nodeClaimName,omitempty"`
	NodePoolName            string            `json:"nodePoolName,omitempty"`
	ManagedByKarpenter      bool              `json:"managedByKarpenter"`
	Ready                   bool              `json:"ready"`
	InstanceType            string            `json:"instanceType,omitempty"`
	CapacityType            string            `json:"capacityType,omitempty"`
	Zone                    string            `json:"zone,omitempty"`
	Verdict                 string            `json:"verdict"`
	State                   string            `json:"state"`
	Empty                   bool              `json:"empty"`
	Underutilized           bool              `json:"underutilized"`
	Drifted                 bool              `json:"drifted"`
	DriftReason             string            `json:"driftReason,omitempty"`
	ConsolidationPolicy     string            `json:"consolidationPolicy,omitempty"`
	ConsolidateAfter        string            `json:"consolidateAfter,omitempty"`
	ConsolidateAfterElapsed bool              `json:"consolidateAfterElapsed"`
	CPURequestedMillis      int64             `json:"cpuRequestedMillis"`
	CPUAllocatableMillis    int64             `json:"cpuAllocatableMillis"`
	CPUUtilizationPct       float64           `json:"cpuUtilizationPct"`
	CPUUsedMillis           int64             `json:"cpuUsedMillis"`
	CPUUsedPct              float64           `json:"cpuUsedPct"`
	CPULimitMillis          int64             `json:"cpuLimitMillis"`
	CPULimitPct             float64           `json:"cpuLimitPct"`
	MemRequestedBytes       int64             `json:"memRequestedBytes"`
	MemAllocatableBytes     int64             `json:"memAllocatableBytes"`
	MemUtilizationPct       float64           `json:"memUtilizationPct"`
	MemUsedBytes            int64             `json:"memUsedBytes"`
	MemUsedPct              float64           `json:"memUsedPct"`
	MemLimitBytes           int64             `json:"memLimitBytes"`
	MemLimitPct             float64           `json:"memLimitPct"`
	HasUsage                bool              `json:"hasUsage"`
	PhantomUtilization      bool              `json:"phantomUtilization,omitempty"`
	PhantomSummary          string            `json:"phantomSummary,omitempty"`
	ExpiresAt               time.Time         `json:"expiresAt,omitempty"`
	ExpiresIn               time.Duration     `json:"expiresIn,omitempty"`
	HasExpiry               bool              `json:"hasExpiry,omitempty"`
	Budget                  *BudgetEvaluation `json:"budget,omitempty"`
	NodeBlockers            []string          `json:"nodeBlockers,omitempty"`
	PodBlockers             []PodBlocker      `json:"podBlockers,omitempty"`
	DaemonSetPods           []string          `json:"daemonSetPods,omitempty"`
	Events                  []model.EventInfo `json:"events,omitempty"`
	Reasons                 []string          `json:"reasons,omitempty"`
}

// BudgetEvaluation captures NodePool disruption budget slot accounting.
type BudgetEvaluation struct {
	NodePoolName     string `json:"nodePoolName"`
	Reason           string `json:"reason"`
	TotalNodes       int    `json:"totalNodes"`
	Allowed          int    `json:"allowed"`
	DeletingNodes    int    `json:"deletingNodes"`
	NotReadyNodes    int    `json:"notReadyNodes"`
	ConsumedSlots    int    `json:"consumedSlots"`
	EffectiveAllowed int    `json:"effectiveAllowed"`
	Locked           bool   `json:"locked"`
	Starved          bool   `json:"starved"`
	Summary          string `json:"summary"`
}

// PodBlocker explains why a specific pod on a node blocks disruption.
type PodBlocker struct {
	Namespace string   `json:"namespace"`
	PodName   string   `json:"podName"`
	Reasons   []string `json:"reasons"`
}

// PendingPodDiagnosis is the complete diagnostic report for a Pending pod.
type PendingPodDiagnosis struct {
	Namespace    string                `json:"namespace"`
	PodName      string                `json:"podName"`
	Requests     model.ResourceList    `json:"requests"`
	NodeSelector map[string]string     `json:"nodeSelector,omitempty"`
	PoolResults  []NodePoolMatchResult `json:"poolResults"`
	Events       []model.EventInfo     `json:"events,omitempty"`
	Summary      string                `json:"summary"`
}

// NodePoolMatchResult records whether a NodePool can schedule a Pending pod.
type NodePoolMatchResult struct {
	NodePoolName string   `json:"nodePoolName"`
	Verdict      string   `json:"verdict"` // "MATCH" or "REJECTED"
	Reasons      []string `json:"reasons,omitempty"`
}

// AnalyzeNode diagnoses why a node is or is not being consolidated/disrupted by Karpenter.
func AnalyzeNode(snap *model.ClusterSnapshot, nodeName string, now time.Time) (*NodeDiagnosis, error) {
	if snap == nil {
		return nil, ErrNilSnapshot
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	node := findNode(snap, nodeName)
	if node == nil {
		return nil, fmt.Errorf("node %q: %w", nodeName, ErrNotFound)
	}

	nc := findNodeClaimForNode(snap, node)
	npName := node.Labels[labelNodePool]
	if npName == "" && nc != nil {
		npName = nc.NodePoolName
	}
	np := findNodePool(snap, npName)

	diag := &NodeDiagnosis{
		NodeName:                node.Name,
		NodePoolName:            npName,
		ManagedByKarpenter:      npName != "" || nc != nil,
		Ready:                   node.Ready,
		InstanceType:            firstNonEmpty(labelOrEmpty(nc, labelInstanceType), node.Labels[labelInstanceType]),
		CapacityType:            firstNonEmpty(labelOrEmpty(nc, labelCapacityType), node.Labels[labelCapacityType]),
		Zone:                    firstNonEmpty(labelOrEmpty(nc, labelZone), node.Labels[labelZone]),
		ConsolidateAfterElapsed: true,
		CPUAllocatableMillis:    node.Allocatable.CPUMillis,
		MemAllocatableBytes:     node.Allocatable.MemoryBytes,
	}
	if nc != nil {
		diag.NodeClaimName = nc.Name
		if nc.InstanceType != "" {
			diag.InstanceType = nc.InstanceType
		}
		if nc.CapacityType != "" {
			diag.CapacityType = nc.CapacityType
		}
		if nc.Zone != "" {
			diag.Zone = nc.Zone
		}
		if diag.CPUAllocatableMillis == 0 {
			diag.CPUAllocatableMillis = nc.Allocatable.CPUMillis
		}
		if diag.MemAllocatableBytes == 0 {
			diag.MemAllocatableBytes = nc.Allocatable.MemoryBytes
		}
	}

	// Collect pods running on this node and compute resource requests, limits, and usage.
	nodePods := podsOnNode(snap, node.Name)
	nonDaemonCount := 0
	var (
		podCPUUsed  int64
		podMemUsed  int64
		anyPodUsage bool
	)
	for i := range nodePods {
		p := &nodePods[i]
		diag.CPURequestedMillis += p.Requests.CPUMillis
		diag.MemRequestedBytes += p.Requests.MemoryBytes
		diag.CPULimitMillis += p.Limits.CPUMillis
		diag.MemLimitBytes += p.Limits.MemoryBytes
		if p.HasUsage {
			anyPodUsage = true
			podCPUUsed += p.Usage.CPUMillis
			podMemUsed += p.Usage.MemoryBytes
		}
		if p.OwnerKind == "DaemonSet" {
			diag.DaemonSetPods = append(diag.DaemonSetPods, fmt.Sprintf("%s/%s", p.Namespace, p.Name))
			continue
		}
		nonDaemonCount++
	}
	sort.Strings(diag.DaemonSetPods)

	if node.HasUsage {
		diag.HasUsage = true
		diag.CPUUsedMillis = node.Usage.CPUMillis
		diag.MemUsedBytes = node.Usage.MemoryBytes
	} else if anyPodUsage {
		diag.HasUsage = true
		diag.CPUUsedMillis = podCPUUsed
		diag.MemUsedBytes = podMemUsed
	}

	if diag.CPUAllocatableMillis > 0 {
		diag.CPUUtilizationPct = round1(float64(diag.CPURequestedMillis) * 100.0 / float64(diag.CPUAllocatableMillis))
		diag.CPULimitPct = round1(float64(diag.CPULimitMillis) * 100.0 / float64(diag.CPUAllocatableMillis))
		if diag.HasUsage {
			diag.CPUUsedPct = round1(float64(diag.CPUUsedMillis) * 100.0 / float64(diag.CPUAllocatableMillis))
		}
	}
	if diag.MemAllocatableBytes > 0 {
		diag.MemUtilizationPct = round1(float64(diag.MemRequestedBytes) * 100.0 / float64(diag.MemAllocatableBytes))
		diag.MemLimitPct = round1(float64(diag.MemLimitBytes) * 100.0 / float64(diag.MemAllocatableBytes))
		if diag.HasUsage {
			diag.MemUsedPct = round1(float64(diag.MemUsedBytes) * 100.0 / float64(diag.MemAllocatableBytes))
		}
	}

	// Phantom utilization: high pod requests (>=50%) but low actual usage (<20%).
	if diag.HasUsage &&
		(diag.CPUUtilizationPct >= 50.0 || diag.MemUtilizationPct >= 50.0) &&
		diag.CPUUsedPct < 20.0 && diag.MemUsedPct < 20.0 {
		diag.PhantomUtilization = true
		diag.PhantomSummary = buildPhantomSummary(diag, nodePods)
	}

	// Node expiration countdown from NodePool expireAfter.
	if expAt, expIn, ok := computeNodeExpiry(np, nc, node, now); ok {
		diag.ExpiresAt = expAt
		diag.ExpiresIn = expIn
		diag.HasExpiry = true
	}

	// Empty / Underutilized / Drifted state.
	diag.Empty = nonDaemonCount == 0
	if !diag.Empty && (diag.CPUUtilizationPct < 50.0 || diag.MemUtilizationPct < 50.0) {
		diag.Underutilized = true
	}
	if nc != nil {
		if c := model.FindCondition(nc.Conditions, "Consolidatable"); c != nil && c.Status == "True" {
			if !diag.Empty {
				diag.Underutilized = true
			}
		}
		drifted, driftReason := detectDrift(snap, nc, np)
		diag.Drifted = drifted
		diag.DriftReason = driftReason
	}

	switch {
	case !diag.Ready:
		diag.State = "NotReady"
	case diag.Drifted:
		diag.State = "Drifted"
	case diag.Empty:
		diag.State = "Empty"
	case diag.Underutilized:
		diag.State = "Underutilized"
	default:
		diag.State = "Utilized"
	}

	// Node-level and NodeClaim-level disruption blockers.
	if hasDoNotDisrupt(node.Annotations) {
		diag.NodeBlockers = append(diag.NodeBlockers, "node has karpenter.sh/do-not-disrupt=true")
	}
	if nc != nil && hasDoNotDisrupt(nc.Annotations) {
		diag.NodeBlockers = append(diag.NodeBlockers, "nodeclaim has karpenter.sh/do-not-disrupt=true")
	}

	// Pod-level blockers.
	for i := range nodePods {
		p := &nodePods[i]
		if p.OwnerKind == "DaemonSet" {
			continue
		}
		var reasons []string
		if hasDoNotDisrupt(p.Annotations) {
			reasons = append(reasons, "annotation karpenter.sh/do-not-disrupt=true")
		}
		for _, pdb := range matchingBlockingPDBs(snap, p) {
			reasons = append(reasons, fmt.Sprintf("PDB %s/%s blocks eviction (disruptionsAllowed=0, healthy=%d/%d)",
				pdb.Namespace, pdb.Name, pdb.CurrentHealthy, pdb.DesiredHealthy))
		}
		if p.OwnerKind == "" {
			reasons = append(reasons, "standalone pod (no controller ownerReference)")
		}
		if p.HasHostPath {
			reasons = append(reasons, "local storage (hostPath)")
		}
		if len(reasons) > 0 {
			diag.PodBlockers = append(diag.PodBlockers, PodBlocker{
				Namespace: p.Namespace,
				PodName:   p.Name,
				Reasons:   reasons,
			})
		}
	}
	sort.Slice(diag.PodBlockers, func(i, j int) bool {
		if diag.PodBlockers[i].Namespace != diag.PodBlockers[j].Namespace {
			return diag.PodBlockers[i].Namespace < diag.PodBlockers[j].Namespace
		}
		return diag.PodBlockers[i].PodName < diag.PodBlockers[j].PodName
	})

	// NodePool consolidation policy, consolidateAfter, and disruption budget evaluation.
	if np != nil {
		diag.ConsolidationPolicy = np.ConsolidationPolicy
		diag.ConsolidateAfter = np.ConsolidateAfter
		if np.ConsolidateAfter != "" && np.ConsolidateAfter != "Never" {
			if dur, err := time.ParseDuration(np.ConsolidateAfter); err == nil && dur > 0 {
				refTime := node.CreationTimestamp
				if nc != nil && !nc.CreationTimestamp.IsZero() {
					refTime = nc.CreationTimestamp
				}
				if !refTime.IsZero() && now.Sub(refTime) < dur {
					diag.ConsolidateAfterElapsed = false
				}
			}
		} else if np.ConsolidateAfter == "Never" {
			diag.ConsolidateAfterElapsed = false
		}

		disruptionReason := "Underutilized"
		if diag.Drifted {
			disruptionReason = "Drifted"
		} else if diag.Empty {
			disruptionReason = "Empty"
		}
		diag.Budget = evaluateBudget(snap, np, disruptionReason, now)
	}

	// Collect relevant Karpenter events on this node or its NodeClaim.
	diag.Events = relevantNodeEvents(snap, node.Name, diag.NodeClaimName)

	// Synthesize verdict and summary reasons.
	if !diag.ManagedByKarpenter {
		diag.Verdict = "UNMANAGED"
		diag.Reasons = append(diag.Reasons, "node is not managed by a Karpenter NodePool")
		return diag, nil
	}

	if !diag.Ready {
		diag.Verdict = "NOT_READY"
		diag.Reasons = append(diag.Reasons, "node is NotReady (consumes NodePool disruption budget slot)")
		return diag, nil
	}

	hasBlockers := len(diag.NodeBlockers) > 0 || len(diag.PodBlockers) > 0
	budgetStarved := diag.Budget != nil && diag.Budget.Starved
	budgetLocked := diag.Budget != nil && diag.Budget.Locked

	for _, b := range diag.NodeBlockers {
		diag.Reasons = append(diag.Reasons, b)
	}
	for _, pb := range diag.PodBlockers {
		diag.Reasons = append(diag.Reasons, fmt.Sprintf("pod %s/%s: %s", pb.Namespace, pb.PodName, strings.Join(pb.Reasons, "; ")))
	}
	if budgetStarved {
		diag.Reasons = append(diag.Reasons, fmt.Sprintf("BUDGET_STARVED: %s", diag.Budget.Summary))
	} else if budgetLocked {
		diag.Reasons = append(diag.Reasons, fmt.Sprintf("BUDGET_LOCKED: %s", diag.Budget.Summary))
	}

	switch {
	case hasBlockers:
		diag.Verdict = "BLOCKED"
	case budgetStarved:
		diag.Verdict = "BUDGET_STARVED"
	case budgetLocked:
		diag.Verdict = "BUDGET_LOCKED"
	case diag.ConsolidationPolicy == "WhenEmpty" && !diag.Empty && !diag.Drifted:
		diag.Verdict = "POLICY_WHEN_EMPTY"
		diag.Reasons = append(diag.Reasons, "NodePool consolidationPolicy is WhenEmpty and node still hosts workload pods")
	case !diag.ConsolidateAfterElapsed:
		diag.Verdict = "WAITING_CONSOLIDATE_AFTER"
		diag.Reasons = append(diag.Reasons, fmt.Sprintf("consolidateAfter (%s) has not elapsed", diag.ConsolidateAfter))
	case diag.Drifted:
		diag.Verdict = "DRIFTED_ELIGIBLE"
		diag.Reasons = append(diag.Reasons, "node is drifted and eligible for replacement")
	default:
		if unconsolMsg := unconsolidatableEventReason(diag.Events); unconsolMsg != "" {
			diag.Verdict = "UNCONSOLIDATABLE"
			diag.Reasons = append(diag.Reasons, fmt.Sprintf("Karpenter Unconsolidatable event: %s", unconsolMsg))
		} else {
			diag.Verdict = "CONSOLIDATABLE"
			diag.Reasons = append(diag.Reasons, "no disruption blockers detected; node is eligible for consolidation")
		}
	}

	return diag, nil
}

// AnalyzePendingPod evaluates why a specific Pending pod cannot be scheduled across all NodePools.
func AnalyzePendingPod(snap *model.ClusterSnapshot, namespace, podName string) (*PendingPodDiagnosis, error) {
	if snap == nil {
		return nil, ErrNilSnapshot
	}

	pod := findPod(snap, namespace, podName)
	if pod == nil {
		if namespace != "" {
			return nil, fmt.Errorf("pod %s/%s: %w", namespace, podName, ErrNotFound)
		}
		return nil, fmt.Errorf("pod %q: %w", podName, ErrNotFound)
	}

	pools := make([]model.NodePoolInfo, len(snap.NodePools))
	copy(pools, snap.NodePools)
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })

	diag := &PendingPodDiagnosis{
		Namespace:    pod.Namespace,
		PodName:      pod.Name,
		Requests:     pod.Requests,
		NodeSelector: pod.NodeSelector,
		PoolResults:  make([]NodePoolMatchResult, 0, len(pools)),
		Events:       relevantPodEvents(snap, pod.Namespace, pod.Name),
	}

	matched := 0
	var provIssues []string
	for i := range pools {
		res := evaluatePodAgainstNodePool(snap, pod, &pools[i])
		if res.Verdict == "MATCH" {
			matched++
			if issues := poolProvisioningFailures(snap, &pools[i]); len(issues) > 0 {
				res.Reasons = append(res.Reasons, issues...)
				for _, issue := range issues {
					provIssues = append(provIssues, fmt.Sprintf("%s: %s", pools[i].Name, issue))
				}
			}
		}
		diag.PoolResults = append(diag.PoolResults, res)
	}

	if len(pools) == 0 {
		diag.Summary = "no Karpenter NodePools found in cluster"
	} else if matched == 0 {
		diag.Summary = fmt.Sprintf("rejected by all %d NodePool(s)", len(pools))
	} else if len(provIssues) > 0 {
		diag.Summary = fmt.Sprintf("matched %d/%d NodePool(s), but provisioning is failing: %s",
			matched, len(pools), strings.Join(provIssues, "; "))
	} else {
		diag.Summary = fmt.Sprintf("matched %d/%d NodePool(s); check cloud capacity or NodeClaim launch events", matched, len(pools))
	}

	return diag, nil
}

// AnalyzeAllPending analyzes every unscheduled Pending pod in the snapshot.
func AnalyzeAllPending(snap *model.ClusterSnapshot) []PendingPodDiagnosis {
	if snap == nil {
		return nil
	}
	var pending []model.PodInfo
	for i := range snap.Pods {
		p := snap.Pods[i]
		if p.Phase == "Pending" && p.NodeName == "" {
			pending = append(pending, p)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].Namespace != pending[j].Namespace {
			return pending[i].Namespace < pending[j].Namespace
		}
		return pending[i].Name < pending[j].Name
	})

	results := make([]PendingPodDiagnosis, 0, len(pending))
	for i := range pending {
		d, err := AnalyzePendingPod(snap, pending[i].Namespace, pending[i].Name)
		if err == nil && d != nil {
			results = append(results, *d)
		}
	}
	return results
}

func evaluatePodAgainstNodePool(snap *model.ClusterSnapshot, pod *model.PodInfo, np *model.NodePoolInfo) NodePoolMatchResult {
	res := NodePoolMatchResult{
		NodePoolName: np.Name,
		Verdict:      "MATCH",
	}

	// 1. NodePool & NodeClass readiness.
	if c := model.FindCondition(np.Conditions, "Ready"); c != nil && c.Status == "False" {
		res.Reasons = append(res.Reasons, fmt.Sprintf("NodePool Ready=False (%s: %s)", c.Reason, c.Message))
	}
	if c := model.FindCondition(np.Conditions, "NodeClassReady"); c != nil && c.Status == "False" {
		res.Reasons = append(res.Reasons, fmt.Sprintf("NodeClassReady=False (%s: %s)", c.Reason, c.Message))
	}
	if nc := findNodeClassByRef(snap, np.NodeClassRef); nc != nil {
		if c := model.FindCondition(nc.Conditions, "Ready"); c != nil && c.Status == "False" {
			res.Reasons = append(res.Reasons, fmt.Sprintf("%s %q Ready=False (%s)", firstNonEmpty(nc.Kind, "NodeClass"), nc.Name, c.Reason))
		}
	}

	// 2. NodePool resource limits (CPU, Memory, extended resources).
	if np.Limits.CPUMillis > 0 && np.Resources.CPUMillis+pod.Requests.CPUMillis > np.Limits.CPUMillis {
		res.Reasons = append(res.Reasons, fmt.Sprintf("CPU limit reached (%s used + %s requested > %s limit)",
			formatCPU(np.Resources.CPUMillis), formatCPU(pod.Requests.CPUMillis), formatCPU(np.Limits.CPUMillis)))
	}
	if np.Limits.MemoryBytes > 0 && np.Resources.MemoryBytes+pod.Requests.MemoryBytes > np.Limits.MemoryBytes {
		res.Reasons = append(res.Reasons, fmt.Sprintf("memory limit reached (%s used + %s requested > %s limit)",
			formatMem(np.Resources.MemoryBytes), formatMem(pod.Requests.MemoryBytes), formatMem(np.Limits.MemoryBytes)))
	}
	extraKeys := make([]string, 0, len(np.Limits.Extra))
	for k := range np.Limits.Extra {
		extraKeys = append(extraKeys, k)
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		limitVal := np.Limits.Extra[k]
		if limitVal <= 0 {
			continue
		}
		usedVal := np.Resources.Extra[k]
		reqVal := pod.Requests.Extra[k]
		if reqVal > 0 && usedVal+reqVal > limitVal {
			res.Reasons = append(res.Reasons, fmt.Sprintf("%s limit reached (%d used + %d requested > %d limit)",
				k, usedVal, reqVal, limitVal))
		}
	}

	// 3. Taints vs Pod Tolerations.
	for _, taint := range np.Taints {
		if taint.Effect == "PreferNoSchedule" {
			continue
		}
		if !podToleratesTaint(pod.Tolerations, taint) {
			res.Reasons = append(res.Reasons, fmt.Sprintf("missing toleration for taint %s=%s:%s",
				taint.Key, taint.Value, taint.Effect))
		}
	}

	// 4. Pod nodeSelector vs NodePool template labels and requirements.
	selectorKeys := make([]string, 0, len(pod.NodeSelector))
	for k := range pod.NodeSelector {
		selectorKeys = append(selectorKeys, k)
	}
	sort.Strings(selectorKeys)

	for _, key := range selectorKeys {
		wantVal := pod.NodeSelector[key]
		if key == labelNodePool {
			if wantVal != np.Name {
				res.Reasons = append(res.Reasons, fmt.Sprintf("nodeSelector %s=%s does not match NodePool %q", key, wantVal, np.Name))
			}
			continue
		}

		if tplVal, ok := np.TemplateLabels[key]; ok {
			if tplVal != wantVal {
				res.Reasons = append(res.Reasons, fmt.Sprintf("nodeSelector %s=%s conflicts with NodePool template label %s=%s", key, wantVal, key, tplVal))
			}
			continue
		}

		matchedReq, reqReason := matchSelectorAgainstRequirements(key, wantVal, np.Requirements)
		if !matchedReq {
			res.Reasons = append(res.Reasons, reqReason)
		}
	}

	if len(res.Reasons) > 0 {
		res.Verdict = "REJECTED"
	}
	return res
}

func matchSelectorAgainstRequirements(key, wantVal string, reqs []model.Requirement) (bool, string) {
	foundKey := false
	for _, r := range reqs {
		if r.Key != key {
			continue
		}
		foundKey = true
		switch r.Operator {
		case "In":
			if !containsString(r.Values, wantVal) {
				return false, fmt.Sprintf("nodeSelector %s=%s not in NodePool requirement %s In [%s]",
					key, wantVal, key, strings.Join(r.Values, ","))
			}
		case "NotIn":
			if containsString(r.Values, wantVal) {
				return false, fmt.Sprintf("nodeSelector %s=%s excluded by NodePool requirement %s NotIn [%s]",
					key, wantVal, key, strings.Join(r.Values, ","))
			}
		case "DoesNotExist":
			return false, fmt.Sprintf("nodeSelector %s=%s conflicts with NodePool requirement %s DoesNotExist", key, wantVal, key)
		case "Exists":
			// Satisfies any value for this key.
		}
	}
	if !foundKey {
		return false, fmt.Sprintf("nodeSelector %s=%s not provided by NodePool labels or requirements", key, wantVal)
	}
	return true, ""
}

func podToleratesTaint(tolerations []model.Toleration, taint model.Taint) bool {
	for _, tol := range tolerations {
		if tol.Effect != "" && tol.Effect != taint.Effect {
			continue
		}
		if tol.Key == "" && tol.Operator == "Exists" {
			return true
		}
		if tol.Key != taint.Key {
			continue
		}
		if tol.Operator == "Exists" {
			return true
		}
		// Default operator is Equal.
		if tol.Value == taint.Value {
			return true
		}
	}
	return false
}

// EvaluateNodePoolBudget evaluates disruption budget slot accounting for a
// single NodePool and disruption reason at timestamp now.
func EvaluateNodePoolBudget(snap *model.ClusterSnapshot, np *model.NodePoolInfo, reason string, now time.Time) *BudgetEvaluation {
	if snap == nil || np == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return evaluateBudget(snap, np, reason, now)
}

func evaluateBudget(snap *model.ClusterSnapshot, np *model.NodePoolInfo, reason string, now time.Time) *BudgetEvaluation {
	totalNodes := 0
	deleting := 0
	notReady := 0
	consumed := 0

	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if n.Labels[labelNodePool] != np.Name {
			continue
		}
		totalNodes++
		isDeleting := n.DeletionTimestamp != nil || hasTaint(n.Taints, taintDisrupted)
		isNotReady := !n.Ready
		if isDeleting {
			deleting++
		}
		if isNotReady {
			notReady++
		}
		if isDeleting || isNotReady {
			consumed++
		}
	}

	budgets := np.Budgets
	if len(budgets) == 0 {
		// Karpenter v1 default disruption budget is 10%.
		budgets = []model.DisruptionBudget{{Nodes: "10%"}}
	}

	allowed := math.MaxInt
	matchedAny := false
	for _, b := range budgets {
		if !budgetAppliesToReason(b.Reasons, reason) {
			continue
		}
		if !budgetActiveAt(b, now.UTC()) {
			continue
		}
		capVal := parseBudgetNodes(b.Nodes, totalNodes)
		if capVal < allowed {
			allowed = capVal
		}
		matchedAny = true
	}
	if !matchedAny {
		allowed = totalNodes
	}

	effective := allowed - consumed
	locked := allowed == 0
	starved := allowed > 0 && effective <= 0
	displayEffective := effective
	if displayEffective < 0 {
		displayEffective = 0
	}

	var summary string
	if locked {
		summary = "0/0 configured (disruption disabled by budget)"
	} else {
		var parts []string
		if notReady > 0 {
			parts = append(parts, fmt.Sprintf("%d NotReady", notReady))
		}
		if deleting > 0 {
			parts = append(parts, fmt.Sprintf("%d Deleting", deleting))
		}
		summary = fmt.Sprintf("%d/%d allowed", displayEffective, allowed)
		if len(parts) > 0 {
			summary += fmt.Sprintf(" (%s)", strings.Join(parts, ", "))
		}
	}

	return &BudgetEvaluation{
		NodePoolName:     np.Name,
		Reason:           reason,
		TotalNodes:       totalNodes,
		Allowed:          allowed,
		DeletingNodes:    deleting,
		NotReadyNodes:    notReady,
		ConsumedSlots:    consumed,
		EffectiveAllowed: displayEffective,
		Locked:           locked,
		Starved:          starved,
		Summary:          summary,
	}
}

func budgetAppliesToReason(reasons []string, target string) bool {
	if len(reasons) == 0 {
		return true
	}
	for _, r := range reasons {
		if strings.EqualFold(r, target) {
			return true
		}
	}
	return false
}

func parseBudgetNodes(spec string, totalNodes int) int {
	s := strings.TrimSpace(spec)
	if s == "" {
		return totalNodes
	}
	if strings.HasSuffix(s, "%") {
		pctStr := strings.TrimSuffix(s, "%")
		pct, err := strconv.ParseFloat(pctStr, 64)
		if err != nil || pct <= 0 || totalNodes <= 0 {
			return 0
		}
		return int(math.Ceil(float64(totalNodes) * pct / 100.0))
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// budgetActiveAt checks whether a cron schedule + duration window is active at t (UTC).
func budgetActiveAt(b model.DisruptionBudget, t time.Time) bool {
	if strings.TrimSpace(b.Schedule) == "" {
		return true
	}
	dur, err := time.ParseDuration(b.Duration)
	if err != nil || dur <= 0 {
		return false
	}
	fields := strings.Fields(b.Schedule)
	if len(fields) != 5 {
		return false
	}

	// Scan backwards minute-by-minute over the duration window (capped at 7 days)
	// to determine if a cron firing occurred within [t - dur, t].
	lookbackMinutes := int(math.Ceil(dur.Minutes()))
	if lookbackMinutes > 7*24*60 {
		lookbackMinutes = 7 * 24 * 60
	}
	base := t.Truncate(time.Minute)
	for offset := 0; offset <= lookbackMinutes; offset++ {
		candidate := base.Add(-time.Duration(offset) * time.Minute)
		if cronMatches(fields, candidate) {
			if !t.Before(candidate) && t.Before(candidate.Add(dur)) {
				return true
			}
		}
	}
	return false
}

func cronMatches(fields []string, t time.Time) bool {
	return matchCronField(fields[0], t.Minute(), 0, 59) &&
		matchCronField(fields[1], t.Hour(), 0, 23) &&
		matchCronField(fields[2], t.Day(), 1, 31) &&
		matchCronField(fields[3], int(t.Month()), 1, 12) &&
		matchCronField(fields[4], int(t.Weekday()), 0, 6)
}

func matchCronField(expr string, val, minVal, maxVal int) bool {
	if expr == "*" {
		return true
	}
	for _, part := range strings.Split(expr, ",") {
		part = strings.TrimSpace(part)
		step := 1
		if idx := strings.Index(part, "/"); idx != -1 {
			s, err := strconv.Atoi(part[idx+1:])
			if err != nil || s <= 0 {
				continue
			}
			step = s
			part = part[:idx]
		}
		if part == "*" {
			if (val-minVal)%step == 0 {
				return true
			}
			continue
		}
		if idx := strings.Index(part, "-"); idx != -1 {
			lo, err1 := strconv.Atoi(part[:idx])
			hi, err2 := strconv.Atoi(part[idx+1:])
			if err1 != nil || err2 != nil {
				continue
			}
			if lo < minVal {
				lo = minVal
			}
			if hi > maxVal {
				hi = maxVal
			}
			if val >= lo && val <= hi && (val-lo)%step == 0 {
				return true
			}
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			continue
		}
		// Cron allows 7 for Sunday as well as 0.
		if maxVal == 6 && n == 7 {
			n = 0
		}
		if val == n {
			return true
		}
	}
	return false
}

func detectDrift(snap *model.ClusterSnapshot, nc *model.NodeClaimInfo, np *model.NodePoolInfo) (bool, string) {
	if c := model.FindCondition(nc.Conditions, "Drifted"); c != nil && c.Status == "True" {
		reason := c.Reason
		if reason == "" {
			reason = "Drifted"
		}
		return true, reason
	}
	if np != nil {
		if npHash := np.Annotations["karpenter.sh/nodepool-hash"]; npHash != "" {
			if ncHash := nc.Annotations["karpenter.sh/nodepool-hash"]; ncHash != "" && ncHash != npHash {
				return true, "NodePoolDrifted"
			}
		}
		if nodeClass := findNodeClassByRef(snap, np.NodeClassRef); nodeClass != nil {
			if nc.ImageID != "" && len(nodeClass.AMIIDs) > 0 && !containsString(nodeClass.AMIIDs, nc.ImageID) {
				return true, "AMIDrift"
			}
			for _, spec := range nodeClassHashSpecs {
				if classHash := nodeClass.Annotations[spec.annotation]; classHash != "" {
					if claimHash := nc.Annotations[spec.annotation]; claimHash != "" && claimHash != classHash {
						return true, spec.reason
					}
				}
			}
		}
	}
	return false, ""
}

func matchingBlockingPDBs(snap *model.ClusterSnapshot, pod *model.PodInfo) []model.PDBInfo {
	var out []model.PDBInfo
	for i := range snap.PDBs {
		pdb := snap.PDBs[i]
		if pdb.Namespace != pod.Namespace || pdb.DisruptionsAllowed > 0 {
			continue
		}
		if len(pdb.MatchLabels) == 0 {
			continue
		}
		if labelsMatch(pdb.MatchLabels, pod.Labels) {
			out = append(out, pdb)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func labelsMatch(selector, labels map[string]string) bool {
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func relevantNodeEvents(snap *model.ClusterSnapshot, nodeName, nodeClaimName string) []model.EventInfo {
	var out []model.EventInfo
	for i := range snap.Events {
		ev := snap.Events[i]
		matchesObj := (ev.InvolvedName == nodeName) || (nodeClaimName != "" && ev.InvolvedName == nodeClaimName)
		if !matchesObj {
			continue
		}
		switch ev.Reason {
		case "DisruptionBlocked", "Unconsolidatable", "Nominated", "FailedDraining":
			out = append(out, ev)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastTimestamp.Equal(out[j].LastTimestamp) {
			return out[i].LastTimestamp.After(out[j].LastTimestamp)
		}
		if out[i].InvolvedName != out[j].InvolvedName {
			return out[i].InvolvedName < out[j].InvolvedName
		}
		if out[i].Reason != out[j].Reason {
			return out[i].Reason < out[j].Reason
		}
		return out[i].Message < out[j].Message
	})
	return out
}

func relevantPodEvents(snap *model.ClusterSnapshot, namespace, podName string) []model.EventInfo {
	var out []model.EventInfo
	for i := range snap.Events {
		ev := snap.Events[i]
		if ev.Namespace != namespace || ev.InvolvedName != podName {
			continue
		}
		switch ev.Reason {
		case "FailedScheduling", "Nominated":
			out = append(out, ev)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastTimestamp.Equal(out[j].LastTimestamp) {
			return out[i].LastTimestamp.After(out[j].LastTimestamp)
		}
		if out[i].Reason != out[j].Reason {
			return out[i].Reason < out[j].Reason
		}
		return out[i].Message < out[j].Message
	})
	return out
}

func podsOnNode(snap *model.ClusterSnapshot, nodeName string) []model.PodInfo {
	var out []model.PodInfo
	for i := range snap.Pods {
		p := snap.Pods[i]
		if p.NodeName != nodeName {
			continue
		}
		if p.Phase == "Succeeded" || p.Phase == "Failed" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func findNode(snap *model.ClusterSnapshot, name string) *model.NodeInfo {
	for i := range snap.Nodes {
		if snap.Nodes[i].Name == name {
			return &snap.Nodes[i]
		}
	}
	return nil
}

func findNodeClaimForNode(snap *model.ClusterSnapshot, node *model.NodeInfo) *model.NodeClaimInfo {
	for i := range snap.NodeClaims {
		if snap.NodeClaims[i].NodeName == node.Name {
			return &snap.NodeClaims[i]
		}
	}
	return nil
}

func findNodePool(snap *model.ClusterSnapshot, name string) *model.NodePoolInfo {
	if name == "" {
		return nil
	}
	for i := range snap.NodePools {
		if snap.NodePools[i].Name == name {
			return &snap.NodePools[i]
		}
	}
	return nil
}

func findNodeClassByRef(snap *model.ClusterSnapshot, ref model.NodeClassRef) *model.NodeClassInfo {
	if ref.Name == "" {
		return nil
	}
	var nameMatch *model.NodeClassInfo
	for i := range snap.NodeClasses {
		nc := &snap.NodeClasses[i]
		if nc.Name != ref.Name {
			continue
		}
		if (ref.Kind == "" || nc.Kind == ref.Kind) && (ref.Group == "" || nc.Group == ref.Group) {
			return nc
		}
		if nameMatch == nil {
			nameMatch = nc
		}
	}
	return nameMatch
}

func unconsolidatableEventReason(events []model.EventInfo) string {
	for i := range events {
		ev := &events[i]
		if ev.Reason != "Unconsolidatable" || strings.TrimSpace(ev.Message) == "" {
			continue
		}
		lower := strings.ToLower(ev.Message)
		if strings.Contains(lower, "spottospotconsolidation") ||
			strings.Contains(lower, "can't replace a spot node with a spot node") ||
			strings.Contains(lower, "cannot replace a spot node with a spot node") ||
			strings.Contains(lower, "can't replace with a cheaper node") ||
			strings.Contains(lower, "can't remove without creating pending pods") {
			return ev.Message
		}
	}
	return ""
}

func poolProvisioningFailures(snap *model.ClusterSnapshot, np *model.NodePoolInfo) []string {
	var issues []string
	if c := model.FindCondition(np.Conditions, "NodeRegistrationHealthy"); c != nil && c.Status == "False" {
		issues = append(issues, formatConditionFailure("NodeRegistrationHealthy", c))
	}

	claims := make([]model.NodeClaimInfo, 0)
	for i := range snap.NodeClaims {
		nc := snap.NodeClaims[i]
		poolName := nc.NodePoolName
		if poolName == "" && nc.Labels != nil {
			poolName = nc.Labels[labelNodePool]
		}
		if poolName != np.Name {
			continue
		}
		claims = append(claims, nc)
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].Name < claims[j].Name })

	for i := range claims {
		nc := &claims[i]
		for _, condType := range []string{"Launched", "Registered"} {
			if c := model.FindCondition(nc.Conditions, condType); c != nil && c.Status == "False" {
				issues = append(issues, fmt.Sprintf("NodeClaim %s %s", nc.Name, formatConditionFailure(condType, c)))
			}
		}
	}
	return issues
}

func formatConditionFailure(condType string, c *model.Condition) string {
	switch {
	case c.Reason != "" && c.Message != "":
		return fmt.Sprintf("%s=%s (%s: %s)", condType, c.Status, c.Reason, c.Message)
	case c.Reason != "":
		return fmt.Sprintf("%s=%s (%s)", condType, c.Status, c.Reason)
	case c.Message != "":
		return fmt.Sprintf("%s=%s (%s)", condType, c.Status, c.Message)
	default:
		return fmt.Sprintf("%s=%s", condType, c.Status)
	}
}

func findPod(snap *model.ClusterSnapshot, namespace, name string) *model.PodInfo {
	for i := range snap.Pods {
		p := &snap.Pods[i]
		if p.Name == name && (namespace == "" || p.Namespace == namespace) {
			return p
		}
	}
	return nil
}

func hasDoNotDisrupt(annotations map[string]string) bool {
	if annotations == nil {
		return false
	}
	return annotations[annotationDoNotDisrupt] == "true" || annotations[annotationDoNotConsolidate] == "true"
}

func hasTaint(taints []model.Taint, key string) bool {
	for _, t := range taints {
		if t.Key == key {
			return true
		}
	}
	return false
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func labelOrEmpty(nc *model.NodeClaimInfo, key string) string {
	if nc == nil || nc.Labels == nil {
		return ""
	}
	return nc.Labels[key]
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func formatCPU(millis int64) string {
	if millis%1000 == 0 {
		return fmt.Sprintf("%d", millis/1000)
	}
	return fmt.Sprintf("%dm", millis)
}

func formatMem(bytes int64) string {
	const gi = 1024 * 1024 * 1024
	const mi = 1024 * 1024
	if bytes >= gi && bytes%gi == 0 {
		return fmt.Sprintf("%dGi", bytes/gi)
	}
	if bytes >= mi {
		return fmt.Sprintf("%dMi", bytes/mi)
	}
	return fmt.Sprintf("%dB", bytes)
}

const defaultExpireAfter = 720 * time.Hour

func parseExpireAfter(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultExpireAfter, true
	}
	if strings.EqualFold(s, "Never") {
		return 0, false
	}
	dur, err := time.ParseDuration(s)
	if err != nil || dur <= 0 {
		return 0, false
	}
	return dur, true
}

func computeNodeExpiry(np *model.NodePoolInfo, nc *model.NodeClaimInfo, node *model.NodeInfo, now time.Time) (time.Time, time.Duration, bool) {
	if np == nil {
		return time.Time{}, 0, false
	}
	dur, ok := parseExpireAfter(np.ExpireAfter)
	if !ok {
		return time.Time{}, 0, false
	}
	var created time.Time
	if nc != nil && !nc.CreationTimestamp.IsZero() {
		created = nc.CreationTimestamp
	} else if node != nil && !node.CreationTimestamp.IsZero() {
		created = node.CreationTimestamp
	}
	if created.IsZero() {
		return time.Time{}, 0, false
	}
	expiresAt := created.Add(dur)
	return expiresAt, expiresAt.Sub(now), true
}

func buildPhantomSummary(diag *NodeDiagnosis, nodePods []model.PodInfo) string {
	type podGap struct {
		namespace string
		name      string
		score     float64
		detail    string
	}

	gaps := make([]podGap, 0, len(nodePods))
	for i := range nodePods {
		p := &nodePods[i]
		if p.OwnerKind == "DaemonSet" {
			continue
		}
		var cpuScore, memScore float64
		if diag.CPUAllocatableMillis > 0 && p.Requests.CPUMillis > 0 {
			diff := p.Requests.CPUMillis
			if p.HasUsage {
				diff = p.Requests.CPUMillis - p.Usage.CPUMillis
				if diff < 0 {
					diff = 0
				}
			}
			cpuScore = float64(diff) / float64(diag.CPUAllocatableMillis)
		}
		if diag.MemAllocatableBytes > 0 && p.Requests.MemoryBytes > 0 {
			diff := p.Requests.MemoryBytes
			if p.HasUsage {
				diff = p.Requests.MemoryBytes - p.Usage.MemoryBytes
				if diff < 0 {
					diff = 0
				}
			}
			memScore = float64(diff) / float64(diag.MemAllocatableBytes)
		}
		score := cpuScore + memScore
		if score <= 0 {
			continue
		}
		var detail string
		if p.HasUsage {
			detail = fmt.Sprintf("%s/%s (CPU req %s vs used %s, Mem req %s vs used %s)",
				p.Namespace, p.Name,
				formatCPU(p.Requests.CPUMillis), formatCPU(p.Usage.CPUMillis),
				formatMem(p.Requests.MemoryBytes), formatMem(p.Usage.MemoryBytes))
		} else {
			detail = fmt.Sprintf("%s/%s (CPU req %s, Mem req %s)",
				p.Namespace, p.Name,
				formatCPU(p.Requests.CPUMillis), formatMem(p.Requests.MemoryBytes))
		}
		gaps = append(gaps, podGap{
			namespace: p.Namespace,
			name:      p.Name,
			score:     score,
			detail:    detail,
		})
	}

	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].score != gaps[j].score {
			return gaps[i].score > gaps[j].score
		}
		if gaps[i].namespace != gaps[j].namespace {
			return gaps[i].namespace < gaps[j].namespace
		}
		return gaps[i].name < gaps[j].name
	})

	base := fmt.Sprintf("high requests (CPU %.1f%%, Mem %.1f%%) vs low actual usage (CPU %.1f%%, Mem %.1f%%); Karpenter consolidates on pod requests, not actual usage",
		diag.CPUUtilizationPct, diag.MemUtilizationPct, diag.CPUUsedPct, diag.MemUsedPct)
	if len(gaps) == 0 {
		return base
	}
	limit := 2
	if len(gaps) < limit {
		limit = len(gaps)
	}
	top := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		top = append(top, gaps[i].detail)
	}
	return fmt.Sprintf("%s — top over-requested: %s", base, strings.Join(top, "; "))
}
