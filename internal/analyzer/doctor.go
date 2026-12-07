package analyzer

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/model"
)

// CheckSeverity represents the outcome severity of a doctor diagnostic check.
type CheckSeverity string

const (
	// SeverityPass indicates the check passed with no issues detected.
	SeverityPass CheckSeverity = "PASS"
	// SeverityWarn indicates a non-fatal configuration or operational warning.
	SeverityWarn CheckSeverity = "WARN"
	// SeverityFail indicates a critical issue actively degrading Karpenter operations.
	SeverityFail CheckSeverity = "FAIL"
)

// DoctorCheck represents the result of a single Karpenter cluster health check.
type DoctorCheck struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Severity CheckSeverity `json:"severity"`
	Count    int           `json:"count"`
	Message  string        `json:"message"`
	Hint     string        `json:"hint,omitempty"`
	Targets  []string      `json:"targets,omitempty"`
}

// DoctorReport aggregates all Karpenter cluster health checks and summary counts.
type DoctorReport struct {
	Checks    []DoctorCheck `json:"checks"`
	PassCount int           `json:"passCount"`
	WarnCount int           `json:"warnCount"`
	FailCount int           `json:"failCount"`
}

// HasFailures reports whether any check in the report finished with SeverityFail.
func (r *DoctorReport) HasFailures() bool {
	if r == nil {
		return false
	}
	return r.FailCount > 0
}

// RunDoctor executes the full suite of read-only Karpenter v1 health checks
// (KARP001–KARP011) against snap and returns a deterministic DoctorReport.
func RunDoctor(snap *model.ClusterSnapshot, now time.Time) (*DoctorReport, error) {
	if snap == nil {
		return nil, ErrNilSnapshot
	}
	if now.IsZero() {
		if !snap.CapturedAt.IsZero() {
			now = snap.CapturedAt
		} else {
			now = time.Now().UTC()
		}
	}

	karpenterNodes := karpenterNodeSet(snap)

	driftCheck, err := checkDriftedBlocked(snap, now)
	if err != nil {
		return nil, fmt.Errorf("evaluate drift check KARP007: %w", err)
	}

	checks := make([]DoctorCheck, 0, 11)
	checks = append(checks,
		checkNodeClassReadiness(snap),
		checkBudgetStarvation(snap, now),
		checkDeadlockedPDBs(snap, karpenterNodes),
		checkPinnedUnderutilizedNodes(snap, karpenterNodes, now),
		checkMissingPodRequests(snap, karpenterNodes),
		checkUnschedulablePendingPods(snap),
		driftCheck,
		checkNodePoolRegistrationHealth(snap),
		checkStuckNodeClaims(snap, now),
		checkNodePoolLimitSaturation(snap),
		checkExpirationCliffs(snap, now),
	)

	report := &DoctorReport{
		Checks: checks,
	}
	for i := range checks {
		switch checks[i].Severity {
		case SeverityPass:
			report.PassCount++
		case SeverityWarn:
			report.WarnCount++
		case SeverityFail:
			report.FailCount++
		}
	}

	return report, nil
}

// checkNodeClassReadiness implements KARP001.
func checkNodeClassReadiness(snap *model.ClusterSnapshot) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP001",
		Title:    "NodeClass readiness",
		Severity: SeverityPass,
	}

	classes := make([]model.NodeClassInfo, len(snap.NodeClasses))
	copy(classes, snap.NodeClasses)
	sort.Slice(classes, func(i, j int) bool {
		if classes[i].Kind != classes[j].Kind {
			return classes[i].Kind < classes[j].Kind
		}
		if classes[i].Name != classes[j].Name {
			return classes[i].Name < classes[j].Name
		}
		return classes[i].Group < classes[j].Group
	})

	targets := make([]string, 0, len(classes))
	for i := range classes {
		nc := &classes[i]
		conds := make([]model.Condition, len(nc.Conditions))
		copy(conds, nc.Conditions)
		sort.Slice(conds, func(a, b int) bool { return conds[a].Type < conds[b].Type })

		var failed []string
		for j := range conds {
			c := &conds[j]
			if c.Type == "" {
				continue
			}
			if c.Status == "False" || c.Status == "Unknown" {
				failed = append(failed, formatConditionFailure(c.Type, c))
			}
		}
		if len(failed) > 0 {
			kind := firstNonEmpty(nc.Kind, "NodeClass")
			targets = append(targets, fmt.Sprintf("%s/%s: %s", kind, nc.Name, strings.Join(failed, ", ")))
		}
	}

	if len(targets) == 0 {
		if len(classes) == 0 {
			check.Message = "no NodeClasses found in snapshot"
		} else {
			check.Message = fmt.Sprintf("all %d NodeClass(es) report healthy readiness conditions", len(classes))
		}
		return check
	}

	check.Severity = SeverityFail
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d NodeClass(es) have failing or unknown readiness conditions", len(targets))
	check.Hint = "inspect NodeClass status conditions (subnets, security groups, IAM/node role, AMI/image, or cloud provider readiness)"
	return check
}

// checkBudgetStarvation implements KARP002.
func checkBudgetStarvation(snap *model.ClusterSnapshot, now time.Time) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP002",
		Title:    "NodePool disruption budget starvation",
		Severity: SeverityPass,
	}

	pools := make([]model.NodePoolInfo, len(snap.NodePools))
	copy(pools, snap.NodePools)
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })

	reasons := []string{"Drifted", "Empty", "Underutilized"}
	targets := make([]string, 0, len(pools))
	for i := range pools {
		np := &pools[i]
		var starvedReasons []string
		var sampleSummary string
		for _, r := range reasons {
			eval := evaluateBudget(snap, np, r, now)
			if eval != nil && eval.Starved && !eval.Locked && (eval.NotReadyNodes > 0 || eval.DeletingNodes > 0) {
				starvedReasons = append(starvedReasons, r)
				if sampleSummary == "" {
					sampleSummary = eval.Summary
				}
			}
		}
		if len(starvedReasons) > 0 {
			targets = append(targets, fmt.Sprintf("%s (%s: %s)", np.Name, strings.Join(starvedReasons, "/"), sampleSummary))
		}
	}

	if len(targets) == 0 {
		check.Message = fmt.Sprintf("no NodePool disruption budgets starved by NotReady or Deleting nodes (%d NodePool(s) checked)", len(pools))
		return check
	}

	check.Severity = SeverityFail
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d NodePool(s) have effective disruption budget reduced to 0 by NotReady/Deleting nodes", len(targets))
	check.Hint = "investigate or remove stuck NotReady/Deleting nodes, or widen NodePool spec.disruption.budgets"
	return check
}

// checkDeadlockedPDBs implements KARP003.
func checkDeadlockedPDBs(snap *model.ClusterSnapshot, karpenterNodes map[string]bool) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP003",
		Title:    "PDB evictions deadlocked",
		Severity: SeverityPass,
	}

	seen := make(map[string]model.PDBInfo)
	for i := range snap.Pods {
		p := &snap.Pods[i]
		if p.Phase == "Succeeded" || p.Phase == "Failed" || !karpenterNodes[p.NodeName] {
			continue
		}
		for _, pdb := range matchingBlockingPDBs(snap, p) {
			key := fmt.Sprintf("%s/%s", pdb.Namespace, pdb.Name)
			seen[key] = pdb
		}
	}

	if len(seen) == 0 {
		check.Message = "no PodDisruptionBudgets with disruptionsAllowed=0 matching pods on Karpenter nodes"
		return check
	}

	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	targets := make([]string, 0, len(keys))
	for _, k := range keys {
		pdb := seen[k]
		targets = append(targets, fmt.Sprintf("%s (healthy=%d/%d, disruptionsAllowed=%d)",
			k, pdb.CurrentHealthy, pdb.DesiredHealthy, pdb.DisruptionsAllowed))
	}

	check.Severity = SeverityWarn
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d PodDisruptionBudget(s) have disruptionsAllowed=0 matching pods on Karpenter nodes", len(targets))
	check.Hint = "review PDB minAvailable/maxUnavailable settings or increase replica count above desiredHealthy to unblock evictions"
	return check
}

// checkPinnedUnderutilizedNodes implements KARP004.
func checkPinnedUnderutilizedNodes(snap *model.ClusterSnapshot, karpenterNodes map[string]bool, now time.Time) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP004",
		Title:    "do-not-disrupt pinning underutilized nodes",
		Severity: SeverityPass,
	}

	nodeNames := make([]string, 0, len(karpenterNodes))
	for name := range karpenterNodes {
		nodeNames = append(nodeNames, name)
	}
	sort.Strings(nodeNames)

	targets := make([]string, 0)
	for _, name := range nodeNames {
		node := findNode(snap, name)
		if node == nil || !node.Ready {
			continue
		}
		diag, err := AnalyzeNode(snap, name, now)
		if err != nil || diag == nil || (!diag.Underutilized && !diag.Empty) {
			continue
		}

		var pinners []string
		if hasDoNotDisrupt(node.Annotations) {
			pinners = append(pinners, "node")
		}
		if nc := findNodeClaimForNode(snap, node); nc != nil && hasDoNotDisrupt(nc.Annotations) {
			pinners = append(pinners, "nodeclaim")
		}
		nodePods := podsOnNode(snap, name)
		for i := range nodePods {
			p := &nodePods[i]
			if p.OwnerKind == "DaemonSet" {
				continue
			}
			if hasDoNotDisrupt(p.Annotations) {
				pinners = append(pinners, fmt.Sprintf("pod %s/%s", p.Namespace, p.Name))
			}
		}

		if len(pinners) > 0 {
			sort.Strings(pinners)
			targets = append(targets, fmt.Sprintf("%s (cpu=%.1f%%, mem=%.1f%%, pinned by %s)",
				name, diag.CPUUtilizationPct, diag.MemUtilizationPct, strings.Join(pinners, ", ")))
		}
	}

	if len(targets) == 0 {
		check.Message = "no underutilized Karpenter nodes pinned by karpenter.sh/do-not-disrupt=true"
		return check
	}

	check.Severity = SeverityWarn
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d underutilized Karpenter node(s) pinned by karpenter.sh/do-not-disrupt=true", len(targets))
	check.Hint = "remove karpenter.sh/do-not-disrupt=true where safe or rely on NodePool disruption budgets instead"
	return check
}

// checkMissingPodRequests implements KARP005.
func checkMissingPodRequests(snap *model.ClusterSnapshot, karpenterNodes map[string]bool) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP005",
		Title:    "Pods missing CPU or memory requests",
		Severity: SeverityPass,
	}

	type missingPod struct {
		namespace string
		name      string
		target    string
	}

	var found []missingPod
	for i := range snap.Pods {
		p := &snap.Pods[i]
		if p.Phase == "Succeeded" || p.Phase == "Failed" || p.OwnerKind == "DaemonSet" || !karpenterNodes[p.NodeName] {
			continue
		}
		missingCPU := p.Requests.CPUMillis <= 0
		missingMem := p.Requests.MemoryBytes <= 0
		if !missingCPU && !missingMem {
			continue
		}
		var what string
		switch {
		case missingCPU && missingMem:
			what = "cpu, memory"
		case missingCPU:
			what = "cpu"
		default:
			what = "memory"
		}
		found = append(found, missingPod{
			namespace: p.Namespace,
			name:      p.Name,
			target:    fmt.Sprintf("%s/%s on %s (missing %s)", p.Namespace, p.Name, p.NodeName, what),
		})
	}

	if len(found) == 0 {
		check.Message = "all non-DaemonSet pods on Karpenter nodes specify CPU and memory requests"
		return check
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].namespace != found[j].namespace {
			return found[i].namespace < found[j].namespace
		}
		return found[i].name < found[j].name
	})

	targets := make([]string, 0, len(found))
	for i := range found {
		targets = append(targets, found[i].target)
	}

	check.Severity = SeverityWarn
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d non-DaemonSet pod(s) on Karpenter nodes are missing CPU or memory requests", len(targets))
	check.Hint = "define explicit CPU and memory requests on workload containers so Karpenter bin-packing works accurately"
	return check
}

// checkUnschedulablePendingPods implements KARP006.
func checkUnschedulablePendingPods(snap *model.ClusterSnapshot) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP006",
		Title:    "Unschedulable Pending pods",
		Severity: SeverityPass,
	}

	pending := AnalyzeAllPending(snap)
	targets := make([]string, 0, len(pending))
	for i := range pending {
		d := &pending[i]
		allRejected := true
		for j := range d.PoolResults {
			if d.PoolResults[j].Verdict == "MATCH" {
				allRejected = false
				break
			}
		}
		if allRejected {
			targets = append(targets, fmt.Sprintf("%s/%s (%s)", d.Namespace, d.PodName, d.Summary))
		}
	}

	if len(targets) == 0 {
		check.Message = "no Pending pods rejected by all NodePools"
		return check
	}

	check.Severity = SeverityFail
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d Pending pod(s) rejected by all NodePools", len(targets))
	check.Hint = "run 'karplens pending' to inspect NodePool taint, requirement, and limit rejections"
	return check
}

// checkDriftedBlocked implements KARP007.
func checkDriftedBlocked(snap *model.ClusterSnapshot, now time.Time) (DoctorCheck, error) {
	check := DoctorCheck{
		ID:       "KARP007",
		Title:    "Drifted NodeClaims stuck behind blockers",
		Severity: SeverityPass,
	}

	report, err := AnalyzeDrift(snap, now)
	if err != nil {
		return check, err
	}

	targets := make([]string, 0, report.BlockedCount)
	for i := range report.Entries {
		e := &report.Entries[i]
		if e.RotationStatus == RotationStatusReady {
			continue
		}
		name := firstNonEmpty(e.NodeName, e.NodeClaimName)
		if e.NodePoolName != "" {
			name = fmt.Sprintf("%s/%s", e.NodePoolName, name)
		}
		if e.BlockerSummary != "" {
			targets = append(targets, fmt.Sprintf("%s (%s: %s)", name, e.DriftReason, e.BlockerSummary))
		} else {
			targets = append(targets, fmt.Sprintf("%s (%s: %s)", name, e.DriftReason, e.RotationStatus))
		}
	}

	if len(targets) == 0 {
		check.Message = "no drifted NodeClaims blocked from rotating"
		return check, nil
	}

	check.Severity = SeverityWarn
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d drifted NodeClaim(s) are blocked from rotating", len(targets))
	check.Hint = "run 'karplens drift' or 'karplens why <node>' to inspect and clear rotation blockers"
	return check, nil
}

// checkNodePoolRegistrationHealth implements KARP008.
func checkNodePoolRegistrationHealth(snap *model.ClusterSnapshot) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP008",
		Title:    "NodePool registration health",
		Severity: SeverityPass,
	}

	pools := make([]model.NodePoolInfo, len(snap.NodePools))
	copy(pools, snap.NodePools)
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })

	targets := make([]string, 0, len(pools))
	for i := range pools {
		np := &pools[i]
		c := model.FindCondition(np.Conditions, "NodeRegistrationHealthy")
		if c != nil && c.Status == "False" {
			targets = append(targets, fmt.Sprintf("%s: %s", np.Name, formatConditionFailure("NodeRegistrationHealthy", c)))
		}
	}

	if len(targets) == 0 {
		if len(pools) == 0 {
			check.Message = "no NodePools found in snapshot"
		} else {
			check.Message = fmt.Sprintf("all %d NodePool(s) report healthy node registration", len(pools))
		}
		return check
	}

	check.Severity = SeverityFail
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d NodePool(s) have NodeRegistrationHealthy=False (provisioning degraded/paused)", len(targets))
	check.Hint = "inspect kubelet bootstrap, userData, VPC endpoints, and security groups; run 'karplens pending' to view affected pods"
	return check
}

const (
	stuckDeletionThreshold = 5 * time.Minute
	limitWarnThresholdPct  = 85.0
	limitFailThresholdPct  = 95.0
)

// checkStuckNodeClaims implements KARP009.
func checkStuckNodeClaims(snap *model.ClusterSnapshot, now time.Time) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP009",
		Title:    "Stuck or failed NodeClaims",
		Severity: SeverityPass,
	}

	claims := make([]model.NodeClaimInfo, len(snap.NodeClaims))
	copy(claims, snap.NodeClaims)
	sort.Slice(claims, func(i, j int) bool { return claims[i].Name < claims[j].Name })

	targets := make([]string, 0, len(claims))
	hasFail := false

	for i := range claims {
		nc := &claims[i]
		var issues []string

		if c := model.FindCondition(nc.Conditions, "Launched"); c != nil && c.Status == "False" {
			issues = append(issues, formatConditionFailure("Launched", c))
			hasFail = true
		}
		if c := model.FindCondition(nc.Conditions, "Registered"); c != nil && c.Status == "False" {
			issues = append(issues, formatConditionFailure("Registered", c))
			hasFail = true
		}
		if c := model.FindCondition(nc.Conditions, "Initialized"); c != nil && c.Status == "False" {
			issues = append(issues, formatConditionFailure("Initialized", c))
		}
		if nc.DeletionTimestamp != nil {
			elapsed := now.Sub(*nc.DeletionTimestamp)
			if elapsed > stuckDeletionThreshold {
				issues = append(issues, fmt.Sprintf("stuck terminating for %s", elapsed.Truncate(time.Minute)))
			}
		}

		if len(issues) > 0 {
			poolName := nc.NodePoolName
			if poolName == "" && nc.Labels != nil {
				poolName = nc.Labels[labelNodePool]
			}
			label := nc.Name
			if poolName != "" {
				label = fmt.Sprintf("%s/%s", poolName, nc.Name)
			}
			targets = append(targets, fmt.Sprintf("%s (%s)", label, strings.Join(issues, "; ")))
		}
	}

	if len(targets) == 0 {
		if len(claims) == 0 {
			check.Message = "no NodeClaims found in snapshot"
		} else {
			check.Message = fmt.Sprintf("all %d NodeClaim(s) are healthy and not stuck in launch, registration, initialization, or deletion", len(claims))
		}
		return check
	}

	if hasFail {
		check.Severity = SeverityFail
	} else {
		check.Severity = SeverityWarn
	}
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d NodeClaim(s) are failed or stuck in lifecycle transitions", len(targets))
	check.Hint = "inspect failed NodeClaims with 'kubectl describe nodeclaim <name>' and run 'karplens pending' to correlate blocked pods"
	return check
}

// checkNodePoolLimitSaturation implements KARP010.
func checkNodePoolLimitSaturation(snap *model.ClusterSnapshot) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP010",
		Title:    "NodePool resource limit saturation",
		Severity: SeverityPass,
	}

	pools := make([]model.NodePoolInfo, len(snap.NodePools))
	copy(pools, snap.NodePools)
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })

	targets := make([]string, 0, len(pools))
	hasFail := false

	for i := range pools {
		np := &pools[i]
		var saturated []string

		if np.Limits.CPUMillis > 0 {
			pct := round1(float64(np.Resources.CPUMillis) * 100.0 / float64(np.Limits.CPUMillis))
			if pct >= limitWarnThresholdPct {
				if pct >= limitFailThresholdPct {
					hasFail = true
				}
				saturated = append(saturated, fmt.Sprintf("cpu=%.1f%% (%s/%s)",
					pct, formatCPU(np.Resources.CPUMillis), formatCPU(np.Limits.CPUMillis)))
			}
		}
		if np.Limits.MemoryBytes > 0 {
			pct := round1(float64(np.Resources.MemoryBytes) * 100.0 / float64(np.Limits.MemoryBytes))
			if pct >= limitWarnThresholdPct {
				if pct >= limitFailThresholdPct {
					hasFail = true
				}
				saturated = append(saturated, fmt.Sprintf("memory=%.1f%% (%s/%s)",
					pct, formatMem(np.Resources.MemoryBytes), formatMem(np.Limits.MemoryBytes)))
			}
		}
		if len(np.Limits.Extra) > 0 {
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
				pct := round1(float64(usedVal) * 100.0 / float64(limitVal))
				if pct >= limitWarnThresholdPct {
					if pct >= limitFailThresholdPct {
						hasFail = true
					}
					saturated = append(saturated, fmt.Sprintf("%s=%.1f%% (%d/%d)", k, pct, usedVal, limitVal))
				}
			}
		}

		if len(saturated) > 0 {
			targets = append(targets, fmt.Sprintf("%s (%s)", np.Name, strings.Join(saturated, ", ")))
		}
	}

	if len(targets) == 0 {
		if len(pools) == 0 {
			check.Message = "no NodePools found in snapshot"
		} else {
			check.Message = fmt.Sprintf("all %d NodePool(s) are below 85%% of configured resource limits", len(pools))
		}
		return check
	}

	if hasFail {
		check.Severity = SeverityFail
		check.Message = fmt.Sprintf("%d NodePool(s) are at or above 95%% of configured resource limits", len(targets))
	} else {
		check.Severity = SeverityWarn
		check.Message = fmt.Sprintf("%d NodePool(s) are at or above 85%% of configured resource limits", len(targets))
	}
	check.Count = len(targets)
	check.Targets = targets
	check.Hint = "raise NodePool spec.limits or rebalance workloads before provisioning hits a hard ceiling"
	return check
}

const (
	expirationCliffWindow    = 24 * time.Hour
	expirationCliffMinNodes  = 3
	expirationCliffMinPct    = 25.0
	expirationCliffMinPoolSz = 2
)

// checkExpirationCliffs implements KARP011.
func checkExpirationCliffs(snap *model.ClusterSnapshot, now time.Time) DoctorCheck {
	check := DoctorCheck{
		ID:       "KARP011",
		Title:    "Expiration cliffs & grace period conflicts",
		Severity: SeverityPass,
	}

	pools := make([]model.NodePoolInfo, len(snap.NodePools))
	copy(pools, snap.NodePools)
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })

	type expiryItem struct {
		name      string
		expiresAt time.Time
		expiresIn time.Duration
	}

	targets := make([]string, 0)
	for i := range pools {
		np := &pools[i]

		// 1. Collect unique nodes/claims belonging to this NodePool.
		seenNodes := make(map[string]bool)
		var expiries []expiryItem
		var expiredBlocked []string
		totalPoolNodes := 0

		for j := range snap.Nodes {
			n := &snap.Nodes[j]
			nc := findNodeClaimForNode(snap, n)
			poolName := n.Labels[labelNodePool]
			if poolName == "" && nc != nil {
				poolName = resolveNodePoolName(nc, n)
			}
			if poolName != np.Name {
				continue
			}
			seenNodes[n.Name] = true
			totalPoolNodes++

			expAt, expIn, ok := computeNodeExpiry(np, nc, n, now)
			if !ok {
				continue
			}
			expiries = append(expiries, expiryItem{
				name:      n.Name,
				expiresAt: expAt,
				expiresIn: expIn,
			})
			if expIn <= 0 {
				if diag, err := AnalyzeNode(snap, n.Name, now); err == nil && diag != nil {
					switch diag.Verdict {
					case "BLOCKED", "BUDGET_STARVED", "BUDGET_LOCKED", "NOT_READY":
						expiredBlocked = append(expiredBlocked, fmt.Sprintf("%s (%s)", n.Name, diag.Verdict))
					}
				}
			}
		}

		for j := range snap.NodeClaims {
			nc := &snap.NodeClaims[j]
			if nc.NodeName != "" && seenNodes[nc.NodeName] {
				continue
			}
			if resolveNodePoolName(nc, nil) != np.Name {
				continue
			}
			totalPoolNodes++
			expAt, expIn, ok := computeNodeExpiry(np, nc, nil, now)
			if !ok {
				continue
			}
			expiries = append(expiries, expiryItem{
				name:      nc.Name,
				expiresAt: expAt,
				expiresIn: expIn,
			})
			if expIn <= 0 && hasDoNotDisrupt(nc.Annotations) {
				expiredBlocked = append(expiredBlocked, fmt.Sprintf("%s (BLOCKED)", nc.Name))
			}
		}

		// Sliding 24-hour window to detect synchronized expiration cliffs.
		if len(expiries) > 0 {
			sort.Slice(expiries, func(a, b int) bool {
				if !expiries[a].expiresAt.Equal(expiries[b].expiresAt) {
					return expiries[a].expiresAt.Before(expiries[b].expiresAt)
				}
				return expiries[a].name < expiries[b].name
			})

			bestCount := 0
			bestStart := time.Time{}
			right := 0
			for left := range expiries {
				for right < len(expiries) && expiries[right].expiresAt.Sub(expiries[left].expiresAt) <= expirationCliffWindow {
					right++
				}
				windowCount := right - left
				if windowCount > bestCount {
					bestCount = windowCount
					bestStart = expiries[left].expiresAt
				}
			}

			pct := 0.0
			if totalPoolNodes > 0 {
				pct = round1(float64(bestCount) * 100.0 / float64(totalPoolNodes))
			}
			isCliff := bestCount >= expirationCliffMinNodes ||
				(totalPoolNodes >= expirationCliffMinPoolSz && bestCount >= expirationCliffMinPoolSz && pct >= expirationCliffMinPct)
			if isCliff {
				targets = append(targets, fmt.Sprintf("%s: expiration cliff — %d/%d nodes (%.1f%%) expire within 24h starting %s",
					np.Name, bestCount, totalPoolNodes, pct, bestStart.UTC().Format(time.RFC3339)))
			}
		}

		if len(expiredBlocked) > 0 {
			sort.Strings(expiredBlocked)
			targets = append(targets, fmt.Sprintf("%s: %d expired node(s) stuck behind blockers (%s)",
				np.Name, len(expiredBlocked), strings.Join(expiredBlocked, ", ")))
		}

		// 2. Cross-check terminationGracePeriod against scheduled disruption budget durations.
		if tgpRaw := strings.TrimSpace(np.TerminationGracePeriod); tgpRaw != "" {
			if tgp, err := time.ParseDuration(tgpRaw); err == nil && tgp > 0 {
				for _, b := range np.Budgets {
					if strings.TrimSpace(b.Schedule) == "" || strings.TrimSpace(b.Duration) == "" {
						continue
					}
					bDur, err := time.ParseDuration(b.Duration)
					if err != nil || bDur <= 0 {
						continue
					}
					if tgp > bDur {
						targets = append(targets, fmt.Sprintf("%s: terminationGracePeriod (%s) exceeds scheduled disruption budget duration (%s, schedule %q)",
							np.Name, tgpRaw, b.Duration, b.Schedule))
					}
				}
			}
		}
	}

	if len(targets) == 0 {
		if len(pools) == 0 {
			check.Message = "no NodePools found in snapshot"
		} else {
			check.Message = fmt.Sprintf("no expiration cliffs or terminationGracePeriod budget conflicts detected across %d NodePool(s)", len(pools))
		}
		return check
	}

	check.Severity = SeverityWarn
	check.Count = len(targets)
	check.Targets = targets
	check.Message = fmt.Sprintf("%d expiration cliff or grace period conflict warning(s) detected", len(targets))
	check.Hint = "stagger node replacements or tune expireAfter/terminationGracePeriod and scheduled disruption budget durations"
	return check
}

func karpenterNodeSet(snap *model.ClusterSnapshot) map[string]bool {
	set := make(map[string]bool, len(snap.Nodes))
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if n.Labels[labelNodePool] != "" {
			set[n.Name] = true
		}
	}
	for i := range snap.NodeClaims {
		nc := &snap.NodeClaims[i]
		if nc.NodeName != "" {
			set[nc.NodeName] = true
		}
	}
	return set
}
