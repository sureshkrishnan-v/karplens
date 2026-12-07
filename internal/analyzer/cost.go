package analyzer

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/model"
	"github.com/sureshkrishnan-v/karplens/internal/pricing"
)

// HoursPerMonth is the standard FinOps monthly hours multiplier (365 * 24 / 12).
const HoursPerMonth = 730.0

const underutilizedWasteThresholdPct = 35.0

// NodeCost captures the estimated compute spend, utilization waste, and
// disruption verdict for a single Karpenter-managed node.
type NodeCost struct {
	NodeName           string  `json:"nodeName"`
	NodePoolName       string  `json:"nodePoolName,omitempty"`
	InstanceType       string  `json:"instanceType,omitempty"`
	CapacityType       string  `json:"capacityType,omitempty"`
	Zone               string  `json:"zone,omitempty"`
	HourlyUSD          float64 `json:"hourlyUSD"`
	MonthlyUSD         float64 `json:"monthlyUSD"`
	PriceKnown         bool    `json:"priceKnown"`
	CPUUtilizationPct  float64 `json:"cpuUtilizationPct"`
	CPUUsedPct         float64 `json:"cpuUsedPct"`
	CPULimitPct        float64 `json:"cpuLimitPct"`
	MemUtilizationPct  float64 `json:"memUtilizationPct"`
	MemUsedPct         float64 `json:"memUsedPct"`
	MemLimitPct        float64 `json:"memLimitPct"`
	HasUsage           bool    `json:"hasUsage"`
	PhantomUtilization bool    `json:"phantomUtilization,omitempty"`
	Empty              bool    `json:"empty"`
	UnderutilizedWaste bool    `json:"underutilizedWaste"`
	Verdict            string  `json:"verdict"`
	BlockedSavingsUSD  float64 `json:"blockedSavingsUSD"`
	BlockerSummary     string  `json:"blockerSummary,omitempty"`
}

// NodePoolCost aggregates estimated compute spend and blocked consolidation
// savings across all Karpenter nodes belonging to a single NodePool.
type NodePoolCost struct {
	NodePoolName      string  `json:"nodePoolName"`
	NodeCount         int     `json:"nodeCount"`
	SpotCount         int     `json:"spotCount"`
	OnDemandCount     int     `json:"onDemandCount"`
	HourlyUSD         float64 `json:"hourlyUSD"`
	MonthlyUSD        float64 `json:"monthlyUSD"`
	BlockedMonthlyUSD float64 `json:"blockedMonthlyUSD"`
}

// CostReport is the cluster-wide FinOps spend and consolidation waste report
// for all Karpenter-managed nodes in a ClusterSnapshot.
type CostReport struct {
	CapturedAt         time.Time      `json:"capturedAt"`
	TotalNodes         int            `json:"totalNodes"`
	SpotNodes          int            `json:"spotNodes"`
	OnDemandNodes      int            `json:"onDemandNodes"`
	UnpricedNodes      int            `json:"unpricedNodes"`
	PhantomNodes       int            `json:"phantomNodes,omitempty"`
	TotalHourlyUSD     float64        `json:"totalHourlyUSD"`
	TotalMonthlyUSD    float64        `json:"totalMonthlyUSD"`
	SpotMonthlyUSD     float64        `json:"spotMonthlyUSD"`
	OnDemandMonthlyUSD float64        `json:"onDemandMonthlyUSD"`
	BlockedMonthlyUSD  float64        `json:"blockedMonthlyUSD"`
	SpotPct            float64        `json:"spotPct"`
	NodePools          []NodePoolCost `json:"nodePools"`
	Nodes              []NodeCost     `json:"nodes"`
}

// AnalyzeCost computes estimated hourly and monthly compute spend, Spot mix,
// underutilized waste, and blocked consolidation savings across all
// Karpenter-managed nodes in snap using the offline pricing catalog cat.
func AnalyzeCost(snap *model.ClusterSnapshot, cat *pricing.Catalog, now time.Time) (*CostReport, error) {
	if snap == nil {
		return nil, ErrNilSnapshot
	}
	if cat == nil {
		cat = pricing.NewEmbeddedCatalog()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	capturedAt := snap.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = now
	}

	report := &CostReport{
		CapturedAt: capturedAt,
		Nodes:      make([]NodeCost, 0, len(snap.Nodes)),
	}

	type poolAcc struct {
		nodeCount         int
		spotCount         int
		onDemandCount     int
		hourlyUSD         float64
		monthlyUSD        float64
		blockedMonthlyUSD float64
	}
	pools := make(map[string]*poolAcc, len(snap.NodePools))

	var (
		totalHourlyRaw  float64
		totalMonthlyRaw float64
		spotMonthlyRaw  float64
		odMonthlyRaw    float64
		blockedRaw      float64
	)

	for i := range snap.Nodes {
		nodeName := snap.Nodes[i].Name
		diag, err := AnalyzeNode(snap, nodeName, now)
		if err != nil {
			return nil, fmt.Errorf("analyze node %q for cost: %w", nodeName, err)
		}
		if !diag.ManagedByKarpenter {
			continue
		}

		hourly, known := cat.HourlyRate(diag.InstanceType, diag.CapacityType)
		monthly := hourly * HoursPerMonth

		capType := strings.TrimSpace(diag.CapacityType)
		isSpot := strings.EqualFold(capType, "spot")
		if capType == "" {
			capType = "on-demand"
		}

		underutilizedWaste := diag.CPUUtilizationPct < underutilizedWasteThresholdPct &&
			diag.MemUtilizationPct < underutilizedWasteThresholdPct

		verdict := classifyCostVerdict(diag, underutilizedWaste)

		var blockedSavings float64
		if (verdict == "BLOCKED" || verdict == "BUDGET_STARVED" || verdict == "BUDGET_LOCKED") && (diag.Empty || underutilizedWaste) {
			blockedSavings = monthly
		}

		var blockerSummary string
		if (verdict == "BLOCKED" || verdict == "BUDGET_STARVED" || verdict == "BUDGET_LOCKED") && len(diag.Reasons) > 0 {
			blockerSummary = strings.Join(diag.Reasons, "; ")
		}

		nc := NodeCost{
			NodeName:           diag.NodeName,
			NodePoolName:       diag.NodePoolName,
			InstanceType:       diag.InstanceType,
			CapacityType:       capType,
			Zone:               diag.Zone,
			HourlyUSD:          round4(hourly),
			MonthlyUSD:         round2(monthly),
			PriceKnown:         known,
			CPUUtilizationPct:  diag.CPUUtilizationPct,
			CPUUsedPct:         diag.CPUUsedPct,
			CPULimitPct:        diag.CPULimitPct,
			MemUtilizationPct:  diag.MemUtilizationPct,
			MemUsedPct:         diag.MemUsedPct,
			MemLimitPct:        diag.MemLimitPct,
			HasUsage:           diag.HasUsage,
			PhantomUtilization: diag.PhantomUtilization,
			Empty:              diag.Empty,
			UnderutilizedWaste: underutilizedWaste,
			Verdict:            verdict,
			BlockedSavingsUSD:  round2(blockedSavings),
			BlockerSummary:     blockerSummary,
		}
		report.Nodes = append(report.Nodes, nc)

		report.TotalNodes++
		if !known {
			report.UnpricedNodes++
		}
		if diag.PhantomUtilization {
			report.PhantomNodes++
		}
		if isSpot {
			report.SpotNodes++
			spotMonthlyRaw += monthly
		} else {
			report.OnDemandNodes++
			odMonthlyRaw += monthly
		}
		totalHourlyRaw += hourly
		totalMonthlyRaw += monthly
		blockedRaw += blockedSavings

		poolName := diag.NodePoolName
		if poolName == "" {
			poolName = "<unknown>"
		}
		acc, ok := pools[poolName]
		if !ok {
			acc = &poolAcc{}
			pools[poolName] = acc
		}
		acc.nodeCount++
		if isSpot {
			acc.spotCount++
		} else {
			acc.onDemandCount++
		}
		acc.hourlyUSD += hourly
		acc.monthlyUSD += monthly
		acc.blockedMonthlyUSD += blockedSavings
	}

	report.TotalHourlyUSD = round4(totalHourlyRaw)
	report.TotalMonthlyUSD = round2(totalMonthlyRaw)
	report.SpotMonthlyUSD = round2(spotMonthlyRaw)
	report.OnDemandMonthlyUSD = round2(odMonthlyRaw)
	report.BlockedMonthlyUSD = round2(blockedRaw)
	if report.TotalNodes > 0 {
		report.SpotPct = round1(float64(report.SpotNodes) * 100.0 / float64(report.TotalNodes))
	}

	report.NodePools = make([]NodePoolCost, 0, len(pools))
	for name, acc := range pools {
		report.NodePools = append(report.NodePools, NodePoolCost{
			NodePoolName:      name,
			NodeCount:         acc.nodeCount,
			SpotCount:         acc.spotCount,
			OnDemandCount:     acc.onDemandCount,
			HourlyUSD:         round4(acc.hourlyUSD),
			MonthlyUSD:        round2(acc.monthlyUSD),
			BlockedMonthlyUSD: round2(acc.blockedMonthlyUSD),
		})
	}

	sort.Slice(report.Nodes, func(i, j int) bool {
		if report.Nodes[i].MonthlyUSD != report.Nodes[j].MonthlyUSD {
			return report.Nodes[i].MonthlyUSD > report.Nodes[j].MonthlyUSD
		}
		return report.Nodes[i].NodeName < report.Nodes[j].NodeName
	})

	sort.Slice(report.NodePools, func(i, j int) bool {
		if report.NodePools[i].MonthlyUSD != report.NodePools[j].MonthlyUSD {
			return report.NodePools[i].MonthlyUSD > report.NodePools[j].MonthlyUSD
		}
		return report.NodePools[i].NodePoolName < report.NodePools[j].NodePoolName
	})

	return report, nil
}

func classifyCostVerdict(diag *NodeDiagnosis, underutilizedWaste bool) string {
	switch diag.Verdict {
	case "BLOCKED":
		return "BLOCKED"
	case "BUDGET_STARVED":
		return "BUDGET_STARVED"
	case "BUDGET_LOCKED":
		return "BUDGET_LOCKED"
	case "CONSOLIDATABLE", "DRIFTED_ELIGIBLE":
		if diag.Empty || diag.Underutilized || underutilizedWaste || diag.Drifted {
			return "CONSOLIDATABLE"
		}
		return "HEALTHY"
	default:
		return "HEALTHY"
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
