package analyzer

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/model"
)

const (
	annotationNodePoolHash     = "karpenter.sh/nodepool-hash"
	annotationEC2NodeClassHash = "karpenter.k8s.aws/ec2nodeclass-hash"
	annotationAKSNodeClassHash = "karpenter.azure.com/aksnodeclass-hash"
	annotationEKSNodeClassHash = "eks.amazonaws.com/nodeclass-hash"

	// RotationStatusReady indicates a drifted node has no blockers and is eligible for rotation.
	RotationStatusReady = "READY_TO_ROTATE"
	// RotationStatusBlocked indicates a drifted node is blocked by node- or pod-level disruption blockers.
	RotationStatusBlocked = "BLOCKED"
	// RotationStatusBudgetStarved indicates a drifted node cannot rotate because its NodePool disruption budget is exhausted.
	RotationStatusBudgetStarved = "BUDGET_STARVED"
	// RotationStatusBudgetLocked indicates a drifted node cannot rotate because its NodePool disruption budget is configured to 0.
	RotationStatusBudgetLocked = "BUDGET_LOCKED"
)

type nodeClassHashSpec struct {
	annotation string
	reason     string
	source     string
	label      string
}

var nodeClassHashSpecs = []nodeClassHashSpec{
	{
		annotation: annotationEC2NodeClassHash,
		reason:     "EC2NodeClassDrifted",
		source:     "EC2NodeClassHashMismatch",
		label:      "ec2nodeclass",
	},
	{
		annotation: annotationAKSNodeClassHash,
		reason:     "AKSNodeClassDrifted",
		source:     "AKSNodeClassHashMismatch",
		label:      "aksnodeclass",
	},
	{
		annotation: annotationEKSNodeClassHash,
		reason:     "NodeClassDrifted",
		source:     "EKSNodeClassHashMismatch",
		label:      "nodeclass",
	},
}

// DriftEntry describes a single drifted Karpenter NodeClaim and its rotation readiness.
type DriftEntry struct {
	NodeClaimName  string        `json:"nodeClaimName"`
	NodeName       string        `json:"nodeName,omitempty"`
	NodePoolName   string        `json:"nodePoolName,omitempty"`
	InstanceType   string        `json:"instanceType,omitempty"`
	CapacityType   string        `json:"capacityType,omitempty"`
	Zone           string        `json:"zone,omitempty"`
	ImageID        string        `json:"imageID,omitempty"`
	DriftReason    string        `json:"driftReason"`
	DriftMessage   string        `json:"driftMessage,omitempty"`
	DriftSources   []string      `json:"driftSources,omitempty"`
	RotationStatus string        `json:"rotationStatus"`
	BlockerSummary string        `json:"blockerSummary,omitempty"`
	ExpiresAt      time.Time     `json:"expiresAt,omitempty"`
	ExpiresIn      time.Duration `json:"expiresIn,omitempty"`
	HasExpiry      bool          `json:"hasExpiry,omitempty"`
}

// DriftReport summarizes all drifted Karpenter NodeClaims in a cluster snapshot.
type DriftReport struct {
	Entries      []DriftEntry `json:"entries"`
	TotalDrifted int          `json:"totalDrifted"`
	BlockedCount int          `json:"blockedCount"`
	ReadyCount   int          `json:"readyCount"`
}

// AnalyzeDrift inspects every Karpenter NodeClaim in snap for drift conditions,
// hash mismatches, and AMI drift, correlating each drifted claim with AnalyzeNode
// to determine rotation readiness and blockers.
func AnalyzeDrift(snap *model.ClusterSnapshot, now time.Time) (*DriftReport, error) {
	if snap == nil {
		return nil, ErrNilSnapshot
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	entries := make([]DriftEntry, 0, len(snap.NodeClaims))
	for i := range snap.NodeClaims {
		nc := &snap.NodeClaims[i]
		node := findNodeForClaim(snap, nc)
		npName := resolveNodePoolName(nc, node)
		np := findNodePool(snap, npName)

		drifted, reason, message, sources := inspectClaimDrift(snap, nc, np)
		if !drifted {
			continue
		}

		status, blockerSummary := evaluateDriftRotation(snap, nc, np, now)
		expAt, expIn, hasExpiry := computeNodeExpiry(np, nc, node, now)
		entry := DriftEntry{
			NodeClaimName:  nc.Name,
			NodeName:       nc.NodeName,
			NodePoolName:   npName,
			InstanceType:   resolveClaimMeta(nc.InstanceType, nc, node, labelInstanceType),
			CapacityType:   resolveClaimMeta(nc.CapacityType, nc, node, labelCapacityType),
			Zone:           resolveClaimMeta(nc.Zone, nc, node, labelZone),
			ImageID:        nc.ImageID,
			DriftReason:    reason,
			DriftMessage:   message,
			DriftSources:   sources,
			RotationStatus: status,
			BlockerSummary: blockerSummary,
			ExpiresAt:      expAt,
			ExpiresIn:      expIn,
			HasExpiry:      hasExpiry,
		}
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].NodePoolName != entries[j].NodePoolName {
			return entries[i].NodePoolName < entries[j].NodePoolName
		}
		if entries[i].NodeName != entries[j].NodeName {
			return entries[i].NodeName < entries[j].NodeName
		}
		return entries[i].NodeClaimName < entries[j].NodeClaimName
	})

	report := &DriftReport{
		Entries:      entries,
		TotalDrifted: len(entries),
	}
	for i := range entries {
		if entries[i].RotationStatus == RotationStatusReady {
			report.ReadyCount++
		} else {
			report.BlockedCount++
		}
	}

	return report, nil
}

func inspectClaimDrift(snap *model.ClusterSnapshot, nc *model.NodeClaimInfo, np *model.NodePoolInfo) (bool, string, string, []string) {
	var (
		primaryReason  string
		primaryMessage string
		sources        []string
		details        []string
	)

	addSource := func(src string) {
		if src != "" && !containsString(sources, src) {
			sources = append(sources, src)
		}
	}

	if c := model.FindCondition(nc.Conditions, "Drifted"); c != nil && c.Status == "True" {
		primaryReason = firstNonEmpty(c.Reason, "Drifted")
		primaryMessage = c.Message
		addSource(primaryReason)
	}

	if np != nil {
		npHash := np.Annotations[annotationNodePoolHash]
		ncHash := nc.Annotations[annotationNodePoolHash]
		if npHash != "" && ncHash != "" && ncHash != npHash {
			if primaryReason == "" {
				primaryReason = "NodePoolDrifted"
			}
			addSource("NodePoolHashMismatch")
			details = append(details, fmt.Sprintf("nodepool hash %s != %s", ncHash, npHash))
		}

		if nodeClass := findNodeClassByRef(snap, np.NodeClassRef); nodeClass != nil {
			if nc.ImageID != "" && len(nodeClass.AMIIDs) > 0 && !containsString(nodeClass.AMIIDs, nc.ImageID) {
				if primaryReason == "" {
					primaryReason = "AMIDrift"
				}
				addSource("AMIDrift")
				details = append(details, fmt.Sprintf("AMI %s not in %s %q status.amis",
					nc.ImageID, firstNonEmpty(nodeClass.Kind, "NodeClass"), nodeClass.Name))
			}

			for _, spec := range nodeClassHashSpecs {
				classHash := nodeClass.Annotations[spec.annotation]
				claimHash := nc.Annotations[spec.annotation]
				if classHash != "" && claimHash != "" && claimHash != classHash {
					if primaryReason == "" {
						primaryReason = spec.reason
					}
					addSource(spec.source)
					details = append(details, fmt.Sprintf("%s hash %s != %s", spec.label, claimHash, classHash))
				}
			}
		}
	}

	if len(sources) == 0 {
		return false, "", "", nil
	}

	if primaryMessage == "" && len(details) > 0 {
		primaryMessage = strings.Join(details, "; ")
	}
	return true, primaryReason, primaryMessage, sources
}

func evaluateDriftRotation(snap *model.ClusterSnapshot, nc *model.NodeClaimInfo, np *model.NodePoolInfo, now time.Time) (string, string) {
	if nc.NodeName != "" {
		diag, err := AnalyzeNode(snap, nc.NodeName, now)
		if err == nil && diag != nil {
			switch diag.Verdict {
			case "BLOCKED":
				return RotationStatusBlocked, summarizeNodeBlockers(diag)
			case "BUDGET_STARVED":
				if diag.Budget != nil {
					return RotationStatusBudgetStarved, fmt.Sprintf("budget starved: %s", diag.Budget.Summary)
				}
				return RotationStatusBudgetStarved, "NodePool disruption budget exhausted"
			case "BUDGET_LOCKED":
				if diag.Budget != nil {
					return RotationStatusBudgetLocked, fmt.Sprintf("budget locked: %s", diag.Budget.Summary)
				}
				return RotationStatusBudgetLocked, "NodePool disruption disabled by budget"
			case "NOT_READY":
				return RotationStatusBlocked, "node is NotReady"
			default:
				return RotationStatusReady, ""
			}
		}
	}

	if hasDoNotDisrupt(nc.Annotations) {
		return RotationStatusBlocked, "nodeclaim has karpenter.sh/do-not-disrupt=true"
	}
	if np != nil {
		if b := evaluateBudget(snap, np, "Drifted", now); b != nil {
			if b.Starved {
				return RotationStatusBudgetStarved, fmt.Sprintf("budget starved: %s", b.Summary)
			}
			if b.Locked {
				return RotationStatusBudgetLocked, fmt.Sprintf("budget locked: %s", b.Summary)
			}
		}
	}
	return RotationStatusReady, ""
}

func summarizeNodeBlockers(diag *NodeDiagnosis) string {
	parts := make([]string, 0, len(diag.NodeBlockers)+len(diag.PodBlockers)+1)
	parts = append(parts, diag.NodeBlockers...)
	for i := range diag.PodBlockers {
		pb := &diag.PodBlockers[i]
		parts = append(parts, fmt.Sprintf("pod %s/%s (%s)", pb.Namespace, pb.PodName, strings.Join(pb.Reasons, ", ")))
	}
	if diag.Budget != nil {
		if diag.Budget.Starved {
			parts = append(parts, fmt.Sprintf("budget starved: %s", diag.Budget.Summary))
		} else if diag.Budget.Locked {
			parts = append(parts, fmt.Sprintf("budget locked: %s", diag.Budget.Summary))
		}
	}
	return strings.Join(parts, "; ")
}

func findNodeForClaim(snap *model.ClusterSnapshot, nc *model.NodeClaimInfo) *model.NodeInfo {
	if nc == nil || nc.NodeName == "" {
		return nil
	}
	return findNode(snap, nc.NodeName)
}

func resolveNodePoolName(nc *model.NodeClaimInfo, node *model.NodeInfo) string {
	if nc != nil {
		if nc.NodePoolName != "" {
			return nc.NodePoolName
		}
		if v := nc.Labels[labelNodePool]; v != "" {
			return v
		}
	}
	if node != nil {
		return node.Labels[labelNodePool]
	}
	return ""
}

func resolveClaimMeta(direct string, nc *model.NodeClaimInfo, node *model.NodeInfo, labelKey string) string {
	if direct != "" {
		return direct
	}
	if v := labelOrEmpty(nc, labelKey); v != "" {
		return v
	}
	if node != nil && node.Labels != nil {
		return node.Labels[labelKey]
	}
	return ""
}
