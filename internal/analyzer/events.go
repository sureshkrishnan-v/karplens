package analyzer

import (
	"fmt"
	"sort"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/model"
)

// EventCategory classifies Karpenter-relevant Kubernetes cluster events.
type EventCategory string

const (
	// EventCategorySpot groups cloud Spot interruption and maintenance notices.
	EventCategorySpot EventCategory = "SPOT"
	// EventCategoryCapacity groups cloud capacity and scheduling failure events.
	EventCategoryCapacity EventCategory = "CAPACITY"
	// EventCategoryDisruption groups Karpenter consolidation, drain, and eviction events.
	EventCategoryDisruption EventCategory = "DISRUPTION"
)

// CategorizedEvent represents a deduplicated Karpenter-relevant Kubernetes event.
type CategorizedEvent struct {
	Category       EventCategory `json:"category"`
	Reason         string        `json:"reason"`
	InvolvedKind   string        `json:"involvedKind"`
	InvolvedObject string        `json:"involvedObject"`
	Message        string        `json:"message"`
	Type           string        `json:"type,omitempty"`
	Count          int32         `json:"count"`
	LastTimestamp  time.Time     `json:"lastTimestamp,omitempty"`
}

// MidDrainNode describes a node currently tainted with karpenter.sh/disrupted:NoSchedule.
type MidDrainNode struct {
	NodeName      string   `json:"nodeName"`
	NodePoolName  string   `json:"nodePoolName,omitempty"`
	InstanceType  string   `json:"instanceType,omitempty"`
	CapacityType  string   `json:"capacityType,omitempty"`
	RemainingPods []string `json:"remainingPods,omitempty"`
}

// EventsReport aggregates categorized Karpenter disruption events and mid-drain nodes.
type EventsReport struct {
	Events        []CategorizedEvent `json:"events"`
	MidDrainNodes []MidDrainNode     `json:"midDrainNodes,omitempty"`
	SpotCount     int                `json:"spotCount"`
	CapacityCount int                `json:"capacityCount"`
	DisruptCount  int                `json:"disruptCount"`
	TotalEvents   int                `json:"totalEvents"`
}

// AnalyzeEvents categorizes and deduplicates Karpenter-relevant cluster events
// and identifies any nodes currently mid-drain with the karpenter.sh/disrupted:NoSchedule taint.
func AnalyzeEvents(snap *model.ClusterSnapshot) EventsReport {
	report := EventsReport{
		Events: []CategorizedEvent{},
	}
	if snap == nil {
		return report
	}

	type dedupKey struct {
		category       EventCategory
		reason         string
		involvedObject string
		message        string
	}

	merged := make(map[dedupKey]*CategorizedEvent, len(snap.Events))
	for i := range snap.Events {
		ev := &snap.Events[i]
		cat, ok := classifyEventReason(ev.Reason)
		if !ok {
			continue
		}

		obj := ev.InvolvedName
		if ev.Namespace != "" {
			obj = fmt.Sprintf("%s/%s", ev.Namespace, ev.InvolvedName)
		}
		evCount := ev.Count
		if evCount <= 0 {
			evCount = 1
		}

		key := dedupKey{
			category:       cat,
			reason:         ev.Reason,
			involvedObject: obj,
			message:        ev.Message,
		}
		if existing, exists := merged[key]; exists {
			existing.Count += evCount
			if ev.LastTimestamp.After(existing.LastTimestamp) {
				existing.LastTimestamp = ev.LastTimestamp
			}
			if existing.InvolvedKind == "" && ev.InvolvedKind != "" {
				existing.InvolvedKind = ev.InvolvedKind
			}
			if existing.Type == "" && ev.Type != "" {
				existing.Type = ev.Type
			}
			continue
		}

		merged[key] = &CategorizedEvent{
			Category:       cat,
			Reason:         ev.Reason,
			InvolvedKind:   ev.InvolvedKind,
			InvolvedObject: obj,
			Message:        ev.Message,
			Type:           ev.Type,
			Count:          evCount,
			LastTimestamp:  ev.LastTimestamp,
		}
	}

	events := make([]CategorizedEvent, 0, len(merged))
	for _, ev := range merged {
		events = append(events, *ev)
		switch ev.Category {
		case EventCategorySpot:
			report.SpotCount++
		case EventCategoryCapacity:
			report.CapacityCount++
		case EventCategoryDisruption:
			report.DisruptCount++
		}
	}

	sort.Slice(events, func(i, j int) bool {
		if !events[i].LastTimestamp.Equal(events[j].LastTimestamp) {
			return events[i].LastTimestamp.After(events[j].LastTimestamp)
		}
		if events[i].Category != events[j].Category {
			return events[i].Category < events[j].Category
		}
		if events[i].Reason != events[j].Reason {
			return events[i].Reason < events[j].Reason
		}
		if events[i].InvolvedObject != events[j].InvolvedObject {
			return events[i].InvolvedObject < events[j].InvolvedObject
		}
		return events[i].Message < events[j].Message
	})
	report.Events = events
	report.TotalEvents = len(events)

	// Detect mid-drain nodes carrying taint karpenter.sh/disrupted:NoSchedule.
	midDrain := make([]MidDrainNode, 0)
	for i := range snap.Nodes {
		n := &snap.Nodes[i]
		if !hasTaintWithEffect(n.Taints, taintDisrupted, "NoSchedule") {
			continue
		}
		nc := findNodeClaimForNode(snap, n)
		npName := n.Labels[labelNodePool]
		if npName == "" && nc != nil {
			npName = nc.NodePoolName
		}
		instType := firstNonEmpty(labelOrEmpty(nc, labelInstanceType), n.Labels[labelInstanceType])
		capType := firstNonEmpty(labelOrEmpty(nc, labelCapacityType), n.Labels[labelCapacityType])
		if nc != nil {
			if nc.InstanceType != "" {
				instType = nc.InstanceType
			}
			if nc.CapacityType != "" {
				capType = nc.CapacityType
			}
		}

		nodePods := podsOnNode(snap, n.Name)
		remaining := make([]string, 0, len(nodePods))
		for j := range nodePods {
			p := &nodePods[j]
			if p.OwnerKind == "DaemonSet" {
				continue
			}
			remaining = append(remaining, fmt.Sprintf("%s/%s", p.Namespace, p.Name))
		}
		sort.Strings(remaining)

		midDrain = append(midDrain, MidDrainNode{
			NodeName:      n.Name,
			NodePoolName:  npName,
			InstanceType:  instType,
			CapacityType:  capType,
			RemainingPods: remaining,
		})
	}
	sort.Slice(midDrain, func(i, j int) bool {
		return midDrain[i].NodeName < midDrain[j].NodeName
	})
	report.MidDrainNodes = midDrain

	return report
}

func classifyEventReason(reason string) (EventCategory, bool) {
	switch reason {
	case "SpotInterrupted", "SpotRebalanceRecommendation", "InstanceTerminating", "ScheduledChange":
		return EventCategorySpot, true
	case "InsufficientCapacity", "InsufficientInstanceCapacity", "FailedScheduling", "UnfulfillableCapacity", "NodeClaimFailed":
		return EventCategoryCapacity, true
	case "DisruptionBlocked", "Unconsolidatable", "FailedDraining", "Disrupted", "Evicting", "Nominated":
		return EventCategoryDisruption, true
	default:
		return "", false
	}
}

func hasTaintWithEffect(taints []model.Taint, key, effect string) bool {
	for _, t := range taints {
		if t.Key == key && t.Effect == effect {
			return true
		}
	}
	return false
}
