// Package tui implements the interactive Bubble Tea terminal dashboard and
// non-TTY static FinOps/diagnostics renderer for karplens.
package tui

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
)

// Warm Violet / Emerald / Amber / Rose Cloud-FinOps Palette.
var (
	colorViolet    = lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#A78BFA"}
	colorEmerald   = lipgloss.AdaptiveColor{Light: "#059669", Dark: "#10B981"}
	colorAmber     = lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#F59E0B"}
	colorRose      = lipgloss.AdaptiveColor{Light: "#E11D48", Dark: "#F43F5E"}
	colorSky       = lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"}
	colorMuted     = lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"}
	colorTextLight = lipgloss.AdaptiveColor{Light: "#1E293B", Dark: "#E2E8F0"}

	colorBorderMuted  = lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#475569"}
	colorBorderActive = lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#A78BFA"}

	colorSelectBg = lipgloss.AdaptiveColor{Light: "#EDE9FE", Dark: "#2E1065"}
	colorSelectFg = lipgloss.AdaptiveColor{Light: "#1E1B4B", Dark: "#F5F3FF"}
	colorBadgeFg  = lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#0F172A"}
	colorKeycap   = lipgloss.AdaptiveColor{Light: "#4C1D95", Dark: "#DDD6FE"}

	styleTitle   = lipgloss.NewStyle().Bold(true).Foreground(colorViolet)
	styleMuted   = lipgloss.NewStyle().Foreground(colorMuted)
	styleContext = lipgloss.NewStyle().Foreground(colorTextLight)
	styleBold    = lipgloss.NewStyle().Bold(true)
	styleViolet  = lipgloss.NewStyle().Bold(true).Foreground(colorViolet)

	styleGood   = lipgloss.NewStyle().Bold(true).Foreground(colorEmerald)
	styleWarn   = lipgloss.NewStyle().Bold(true).Foreground(colorAmber)
	styleDanger = lipgloss.NewStyle().Bold(true).Foreground(colorRose)
	styleInfo   = lipgloss.NewStyle().Bold(true).Foreground(colorSky)

	styleTabActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorBadgeFg).
			Background(colorViolet).
			Padding(0, 1)

	styleTabInactive = lipgloss.NewStyle().
				Foreground(colorMuted).
				Padding(0, 1)

	styleSelectedRow = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorSelectFg).
				Background(colorSelectBg)

	styleHeaderRow = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorViolet)

	styleSectionTitle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorViolet)

	styleCardSection = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorMuted)

	styleRibbonBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorViolet).
			Padding(0, 1)

	stylePaneFocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorBorderActive).
				Padding(0, 1)

	stylePaneUnfocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorBorderMuted).
				Padding(0, 1)

	styleDossierPaneFocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorBorderActive).
				Padding(1, 2)

	styleDossierPaneUnfocused = lipgloss.NewStyle().
					Border(lipgloss.RoundedBorder()).
					BorderForeground(colorBorderMuted).
					Padding(1, 2)

	styleSimulatorBox = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorBorderActive).
				Padding(1, 2)

	styleHelpBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorderActive).
			Padding(1, 2)

	styleFooter = lipgloss.NewStyle().
			Foreground(colorMuted)

	styleFooterKey = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorKeycap)

	styleHairline = lipgloss.NewStyle().
			Foreground(colorBorderMuted)

	styleEmptyCard = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorEmerald).
			Padding(0, 2)

	styleToast = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorEmerald)

	styleSpotBadge = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorEmerald)

	styleODBadge = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAmber)
)

const maxDossierCardWidth = 88

// dossierCardWidth caps key-value/card dossier layout width to at most 88 cols
// so right-aligned badges, percentages, section hairlines, and prose lines stay
// within a comfortable reading measure on wide 27"-32" monitors and zoomed views.
func dossierCardWidth(innerW int) int {
	return min(innerW, maxDossierCardWidth)
}

const spaciousPaneWidth = 135

// panePadding returns the uniform total vertical and horizontal padding
// (vPad, hPad) shared across ALL panes (Left Sidebar, Center Table, Right
// Dossier, and both Zoomed views) so pane headers sit on the exact same
// horizontal baseline:
//   - w >= spaciousPaneWidth (135): Padding(1, 2) -> vPad=2 (1 top + 1 bottom), hPad=4 (2 left + 2 right)
//   - w < spaciousPaneWidth:        Padding(0, 1) -> vPad=0, hPad=2 (1 left + 1 right)
func panePadding(w int) (vPad, hPad int) {
	if w <= 0 {
		w = 140
	}
	if w >= spaciousPaneWidth {
		return 2, 4
	}
	return 0, 2
}

// paneStyle returns the uniform bordered pane style for terminal width w and
// focus state, using Padding(1, 2) on >= 135 cols and Padding(0, 1) on < 135 cols.
func paneStyle(w int, focused bool) lipgloss.Style {
	if w <= 0 {
		w = 140
	}
	if w >= spaciousPaneWidth {
		if focused {
			return styleDossierPaneFocused
		}
		return styleDossierPaneUnfocused
	}
	if focused {
		return stylePaneFocused
	}
	return stylePaneUnfocused
}

// stylePctValue returns the semantic Cloud-FinOps foreground style for a
// utilization percentage: <60% emerald, 60–84% amber, >=85% rose.
func stylePctValue(pct float64) lipgloss.Style {
	pct = clampPct(pct)
	switch {
	case pct >= 85:
		return styleDanger
	case pct >= 60:
		return styleWarn
	default:
		return styleGood
	}
}

// formatContextLabel cleans a kubeconfig context name for executive header
// display. AWS EKS ARNs (arn:<partition>:eks:<region>:<acct>:cluster/<name>)
// are formatted as "<name> (<region>)". When maxLen > 0, the label is
// gracefully truncated to at most maxLen runes.
func formatContextLabel(ctx string, maxLen int) string {
	ctx = strings.TrimSpace(ctx)
	if ctx == "" {
		ctx = "cluster"
	}
	if strings.HasPrefix(ctx, "arn:") {
		parts := strings.Split(ctx, ":")
		if len(parts) == 6 && parts[2] == "eks" && parts[3] != "" && strings.HasPrefix(parts[5], "cluster/") {
			clusterName := strings.TrimPrefix(parts[5], "cluster/")
			if clusterName != "" {
				ctx = fmt.Sprintf("%s (%s)", clusterName, parts[3])
			}
		}
	}
	if maxLen > 0 {
		return truncateText(ctx, maxLen)
	}
	return ctx
}

// clampPct sanitizes a percentage into [0, 100].
func clampPct(pct float64) float64 {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// renderGauge renders a sleek foreground-only horizontal line gauge using
// filled (━) and empty (─) cells with semantic Cloud-FinOps thresholds:
// <60% emerald, 60–84% amber, >=85% rose.
func renderGauge(pct float64, width int) string {
	if width <= 0 {
		return ""
	}
	pct = clampPct(pct)
	filled := int(math.Round(pct / 100.0 * float64(width)))
	if filled < 0 {
		filled = 0
	}
	if filled > width {
		filled = width
	}
	empty := width - filled

	var fillColor lipgloss.TerminalColor
	switch {
	case pct >= 85:
		fillColor = colorRose
	case pct >= 60:
		fillColor = colorAmber
	default:
		fillColor = colorEmerald
	}

	var b strings.Builder
	if filled > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(fillColor).Render(strings.Repeat("━", filled)))
	}
	if empty > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(colorBorderMuted).Render(strings.Repeat("─", empty)))
	}
	return b.String()
}

// renderBar renders an inline sleek utilization gauge for table cells.
func renderBar(pct float64, width int) string {
	return renderGauge(pct, width)
}

// renderSplitBar renders a two-segment foreground-only horizontal ratio bar
// (e.g. Spot vs On-Demand or Projected vs Saved spend).
func renderSplitBar(leftPct float64, width int, leftGlyph, rightGlyph string, leftColor, rightColor lipgloss.TerminalColor) string {
	if width <= 0 {
		return ""
	}
	if leftGlyph == "" {
		leftGlyph = "━"
	}
	if rightGlyph == "" {
		rightGlyph = "─"
	}
	leftPct = clampPct(leftPct)
	leftCells := int(math.Round(leftPct / 100.0 * float64(width)))
	if leftCells < 0 {
		leftCells = 0
	}
	if leftCells > width {
		leftCells = width
	}
	rightCells := width - leftCells

	var b strings.Builder
	if leftCells > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(leftColor).Render(strings.Repeat(leftGlyph, leftCells)))
	}
	if rightCells > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(rightColor).Render(strings.Repeat(rightGlyph, rightCells)))
	}
	return b.String()
}

// renderPodPackingStripParts builds the proportional foreground-only
// pod-packing bar segments, unused percentage, and per-pod swatch colors.
func renderPodPackingStripParts(pods []PodPackingInfo, barWidth int) (string, float64, []lipgloss.TerminalColor) {
	if barWidth < 10 {
		barWidth = 10
	}
	nonBlockPalette := []lipgloss.TerminalColor{
		colorEmerald,
		colorViolet,
		colorSky,
		colorAmber,
	}

	var (
		strip      strings.Builder
		usedCells  int
		usedPctSum float64
		colorIdx   int
	)
	colors := make([]lipgloss.TerminalColor, len(pods))

	for i, p := range pods {
		share := podSharePct(p)
		usedPctSum += share

		var segColor lipgloss.TerminalColor
		switch {
		case p.Blocking:
			segColor = colorRose
		case p.IsDaemonSet:
			segColor = colorMuted
		default:
			segColor = nonBlockPalette[colorIdx%len(nonBlockPalette)]
			colorIdx++
		}
		colors[i] = segColor

		cells := int(math.Round(share / 100.0 * float64(barWidth)))
		if cells < 1 && share > 0 {
			cells = 1
		}
		if usedCells+cells > barWidth {
			cells = barWidth - usedCells
		}
		if cells > 0 {
			strip.WriteString(lipgloss.NewStyle().Foreground(segColor).Render(strings.Repeat("━", cells)))
			usedCells += cells
		}
	}

	unusedCells := barWidth - usedCells
	if unusedCells < 0 {
		unusedCells = 0
	}
	unusedPct := 100.0 - usedPctSum
	if unusedPct < 0 {
		unusedPct = 0
	}
	if unusedCells > 0 {
		strip.WriteString(lipgloss.NewStyle().Foreground(colorBorderMuted).Render(strings.Repeat("─", unusedCells)))
	}

	return strip.String(), unusedPct, colors
}

// renderPodPackingStrip builds the proportional foreground-only pod-packing bar
// and returns the assigned swatch color for each pod in order.
func renderPodPackingStrip(pods []PodPackingInfo, barWidth int) (string, []lipgloss.TerminalColor) {
	strip, unusedPct, colors := renderPodPackingStripParts(pods, barWidth)
	barLine := fmt.Sprintf("%s%s%s %s",
		styleMuted.Render("["),
		strip,
		styleMuted.Render("]"),
		styleMuted.Render(fmt.Sprintf("%.0f%% unused", unusedPct)),
	)
	return barLine, colors
}

func podSharePct(p PodPackingInfo) float64 {
	if p.MemPct > p.CPUPct {
		return p.MemPct
	}
	return p.CPUPct
}

func formatPodCPUTriplet(p PodPackingInfo) string {
	used := "-"
	if p.HasUsage {
		used = formatCPUCompact(p.CPUUsedMillis)
	}
	req := "-"
	if p.CPUMillis > 0 {
		req = formatCPUCompact(p.CPUMillis)
	}
	lim := "-"
	if p.CPULimitMillis > 0 {
		lim = formatCPUCompact(p.CPULimitMillis)
	}
	return fmt.Sprintf("%s/%s/%s", used, req, lim)
}

func formatPodMemTriplet(p PodPackingInfo) string {
	used := "-"
	if p.HasUsage {
		used = formatBytes(p.MemUsedBytes)
	}
	req := "-"
	if p.MemoryBytes > 0 {
		req = formatBytes(p.MemoryBytes)
	}
	lim := "-"
	if p.MemLimitBytes > 0 {
		lim = formatBytes(p.MemLimitBytes)
	}
	return fmt.Sprintf("%s/%s/%s", used, req, lim)
}

// renderPodPackingBar renders a sleek foreground-only proportional pod-packing
// strip for a node inspector plus a colored legend highlighting blocking pods.
func renderPodPackingBar(pods []PodPackingInfo, barWidth int) (string, []string) {
	barLine, colors := renderPodPackingStrip(pods, barWidth)
	legend := make([]string, 0, len(pods))

	for i, p := range pods {
		share := podSharePct(p)
		swatch := lipgloss.NewStyle().Foreground(colors[i]).Render("●")
		podLabel := p.Name
		if p.Namespace != "" {
			podLabel = p.Namespace + "/" + p.Name
		}
		meta := fmt.Sprintf("%.0f%%", share)
		if p.CPUMillis > 0 || p.MemoryBytes > 0 {
			reqPart := fmt.Sprintf("Req %s/%s", formatCPUCompact(p.CPUMillis), formatBytes(p.MemoryBytes))
			if p.HasUsage {
				meta = fmt.Sprintf("%.0f%% · %s · Used %s/%s",
					share, reqPart, formatCPUCompact(p.CPUUsedMillis), formatBytes(p.MemUsedBytes))
			} else {
				meta = fmt.Sprintf("%.0f%% · %s", share, reqPart)
			}
		}
		switch {
		case p.Blocking:
			reason := p.BlockReason
			if reason == "" {
				reason = "blocks consolidation"
			}
			legend = append(legend, fmt.Sprintf("  %s %s (%s) %s",
				swatch,
				styleDanger.Render(podLabel),
				meta,
				styleDanger.Render("[BLOCKING: "+reason+"]"),
			))
		case p.IsDaemonSet:
			legend = append(legend, fmt.Sprintf("  %s %s (%s) %s",
				swatch,
				styleMuted.Render(podLabel),
				meta,
				styleMuted.Render("[DaemonSet]"),
			))
		default:
			legend = append(legend, fmt.Sprintf("  %s %s (%s)",
				swatch,
				podLabel,
				meta,
			))
		}
	}

	return barLine, legend
}

// sortPodsForDossier returns a sorted copy of pods: Blockers first, then
// non-DaemonSet pods by heaviest CPU/Memory share descending, then DaemonSets.
func sortPodsForDossier(pods []PodPackingInfo) []PodPackingInfo {
	if len(pods) == 0 {
		return nil
	}
	sorted := make([]PodPackingInfo, len(pods))
	copy(sorted, pods)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Blocking != b.Blocking {
			return a.Blocking
		}
		if a.IsDaemonSet != b.IsDaemonSet {
			return !a.IsDaemonSet
		}
		sa, sb := podSharePct(a), podSharePct(b)
		if sa != sb {
			return sa > sb
		}
		if a.CPUMillis != b.CPUMillis {
			return a.CPUMillis > b.CPUMillis
		}
		if a.MemoryBytes != b.MemoryBytes {
			return a.MemoryBytes > b.MemoryBytes
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	return sorted
}

func podDisplayLabel(p PodPackingInfo) string {
	if p.Namespace != "" {
		return p.Namespace + "/" + p.Name
	}
	return p.Name
}

func daemonSetToggleBanner(dsCount int, expanded bool) string {
	noun := "pods"
	if dsCount == 1 {
		noun = "pod"
	}
	if expanded {
		return styleMuted.Render(fmt.Sprintf("  ▾ [%d DaemonSet %s — 'd' to hide]", dsCount, noun))
	}
	return styleMuted.Render(fmt.Sprintf("  ▸ [%d DaemonSet %s collapsed — 'd' to show]", dsCount, noun))
}

// renderOverviewPods renders the hero-card POD PACKING section with right-aligned
// unused percentage, proportional bar, Top 3 app/blocking pods, and a muted
// DaemonSet/overflow summary footer.
func renderOverviewPods(pods []PodPackingInfo, innerW int) string {
	cardW := dossierCardWidth(innerW)
	sorted := sortPodsForDossier(pods)

	barW := cardW - 3
	if barW > 44 {
		barW = 44
	}
	if barW < 10 {
		barW = 10
	}
	strip, unusedPct, colors := renderPodPackingStripParts(sorted, barW)

	var b strings.Builder
	hdrLeft := styleCardSection.Render("POD PACKING")
	hdrRight := styleMuted.Render(fmt.Sprintf("%.0f%% unused", unusedPct))
	if cardW > 0 {
		b.WriteString(alignRibbonLine(hdrLeft, hdrRight, cardW) + "\n")
	} else {
		b.WriteString(hdrLeft + "  " + hdrRight + "\n")
	}
	b.WriteString(" " + strip + "\n")

	if len(sorted) == 0 {
		b.WriteString(" " + styleMuted.Render("No workload pods scheduled (empty node)") + "\n")
		return b.String()
	}

	primary := make([]PodPackingInfo, 0, len(sorted))
	primaryColors := make([]lipgloss.TerminalColor, 0, len(sorted))
	dsPods := make([]PodPackingInfo, 0, len(sorted))
	dsColors := make([]lipgloss.TerminalColor, 0, len(sorted))
	for i, p := range sorted {
		if p.IsDaemonSet && !p.Blocking {
			dsPods = append(dsPods, p)
			dsColors = append(dsColors, colors[i])
		} else {
			primary = append(primary, p)
			primaryColors = append(primaryColors, colors[i])
		}
	}

	displayPods := primary
	displayColors := primaryColors
	showingDSFallback := false
	if len(primary) == 0 {
		showingDSFallback = true
		displayPods = dsPods
		displayColors = dsColors
	}

	const maxOverviewPods = 3
	limit := len(displayPods)
	if limit > maxOverviewPods {
		limit = maxOverviewPods
	}

	for i := 0; i < limit; i++ {
		p := displayPods[i]
		share := podSharePct(p)
		swatch := lipgloss.NewStyle().Foreground(displayColors[i]).Render("●")
		lbl := podDisplayLabel(p)

		sizeStr := ""
		switch {
		case p.MemoryBytes > 0:
			sizeStr = formatBytes(p.MemoryBytes)
		case p.CPUMillis > 0:
			sizeStr = formatCPUCompact(p.CPUMillis)
		}

		tagPlain := ""
		tagStyled := ""
		switch {
		case p.Blocking:
			tagPlain = " [BLOCKING]"
			tagStyled = " " + styleDanger.Render("[BLOCKING]")
		case p.IsDaemonSet:
			tagPlain = " [DS]"
			tagStyled = " " + styleMuted.Render("[DS]")
		}

		metaPlain := fmt.Sprintf("  %2.0f%%", share)
		if sizeStr != "" {
			metaPlain = fmt.Sprintf("  %2.0f%%  %6s", share, sizeStr)
		}
		// Keep each Overview pod row compact (1 line) so Overview never scrolls.
		maxLabelW := cardW - 3 - len([]rune(metaPlain)) - len([]rune(tagPlain))
		if maxLabelW < 10 {
			maxLabelW = 10
		}
		shortLbl := truncateText(lbl, maxLabelW)
		paddedLbl := padRight(shortLbl, maxLabelW)
		var styledLbl string
		switch {
		case p.Blocking:
			styledLbl = styleDanger.Render(paddedLbl)
		case p.IsDaemonSet:
			styledLbl = styleMuted.Render(paddedLbl)
		default:
			styledLbl = paddedLbl
		}
		fmt.Fprintf(&b, " %s %s%s%s\n", swatch, styledLbl, styleMuted.Render(metaPlain), tagStyled)
	}

	remaining := len(displayPods) - limit
	var footer string
	switch {
	case remaining > 0 && !showingDSFallback && len(dsPods) > 0:
		kind := "app"
		if showingDSFallback {
			kind = "DS"
		}
		footer = fmt.Sprintf("+%d more %s · %d DS hidden · ] Pods", remaining, kind, len(dsPods))
	case remaining > 0:
		kind := "app"
		if showingDSFallback {
			kind = "DS"
		}
		noun := "pods"
		if remaining == 1 {
			noun = "pod"
		}
		footer = fmt.Sprintf("+%d more %s %s · press ] for Pods", remaining, kind, noun)
	case !showingDSFallback && len(dsPods) > 0:
		dsNoun := "pods"
		if len(dsPods) == 1 {
			dsNoun = "pod"
		}
		footer = fmt.Sprintf("%d DaemonSet %s hidden · press ] for Pods", len(dsPods), dsNoun)
	}
	if footer != "" {
		b.WriteString(" " + styleMuted.Render(footer) + "\n")
	}
	return b.String()
}

// renderDossierPodsTab renders the dedicated Pods(N) sub-tab for the Right
// Dossier:
// - Sorted Blockers first, then heaviest non-DaemonSet pods.
// - DaemonSet pods collapsed by default (toggled with 'd').
// - 3-pane mode: clean 2-line per-pod layout with zero truncation.
// - Zoomed mode: crisp full-width k9s-grade table (POD | CPU | MEM | SHARE | STATUS).
func renderDossierPodsTab(pods []PodPackingInfo, showDaemonSets bool, innerW int, zoomed bool) string {
	sorted := sortPodsForDossier(pods)

	maxBarW := 36
	if zoomed {
		maxBarW = 48
	}
	barW := innerW - 15
	if barW > maxBarW {
		barW = maxBarW
	}
	if barW < 10 {
		barW = 10
	}

	barLine, colors := renderPodPackingStrip(sorted, barW)

	var b strings.Builder
	b.WriteString(barLine)
	b.WriteString("\n")
	if len(sorted) == 0 {
		b.WriteString("\n " + styleMuted.Render("(no workload pods scheduled — empty node)") + "\n")
		return b.String()
	}

	primary := make([]PodPackingInfo, 0, len(sorted))
	primaryColors := make([]lipgloss.TerminalColor, 0, len(sorted))
	dsPods := make([]PodPackingInfo, 0, len(sorted))
	dsColors := make([]lipgloss.TerminalColor, 0, len(sorted))

	for i, p := range sorted {
		if p.IsDaemonSet && !p.Blocking {
			dsPods = append(dsPods, p)
			dsColors = append(dsColors, colors[i])
		} else {
			primary = append(primary, p)
			primaryColors = append(primaryColors, colors[i])
		}
	}

	if zoomed && innerW >= 76 {
		b.WriteString(renderZoomedPodTable(primary, primaryColors, dsPods, dsColors, showDaemonSets, innerW))
		return b.String()
	}

	if len(primary) > 0 {
		b.WriteString("\n")
	}
	for i, p := range primary {
		if i > 0 {
			b.WriteString("\n")
		}
		writeTwoLinePodItem(&b, p, primaryColors[i], innerW)
	}

	if len(dsPods) > 0 {
		b.WriteString("\n")
		b.WriteString(daemonSetToggleBanner(len(dsPods), showDaemonSets) + "\n")
		if showDaemonSets {
			b.WriteString("\n")
			for i, p := range dsPods {
				if i > 0 {
					b.WriteString("\n")
				}
				writeTwoLinePodItem(&b, p, dsColors[i], innerW)
			}
		}
	}
	return b.String()
}

func writeTwoLinePodItem(b *strings.Builder, p PodPackingInfo, swatchColor lipgloss.TerminalColor, innerW int) {
	share := podSharePct(p)
	swatch := lipgloss.NewStyle().Foreground(swatchColor).Render("●")
	podLabel := podDisplayLabel(p)

	var line1 string
	switch {
	case p.Blocking:
		line1 = fmt.Sprintf("  %s %s %s %s",
			swatch,
			styleDanger.Render(podLabel),
			styleMuted.Render(fmt.Sprintf("(%.0f%%)", share)),
			styleDanger.Render("[BLOCKING]"),
		)
	case p.IsDaemonSet:
		line1 = fmt.Sprintf("  %s %s %s %s",
			swatch,
			styleMuted.Render(podLabel),
			styleMuted.Render(fmt.Sprintf("(%.0f%%)", share)),
			styleMuted.Render("[DS]"),
		)
	default:
		line1 = fmt.Sprintf("  %s %s %s",
			swatch,
			podLabel,
			styleMuted.Render(fmt.Sprintf("(%.0f%%)", share)),
		)
	}
	for _, wl := range wrapANSIWords(line1, innerW) {
		b.WriteString(wl + "\n")
	}

	resLine := fmt.Sprintf("    CPU %s · MEM %s", formatPodCPUTriplet(p), formatPodMemTriplet(p))
	for _, wl := range wrapWords(resLine, innerW) {
		b.WriteString(styleMuted.Render(wl) + "\n")
	}
}

func renderZoomedPodTable(
	primary []PodPackingInfo,
	primaryColors []lipgloss.TerminalColor,
	dsPods []PodPackingInfo,
	dsColors []lipgloss.TerminalColor,
	showDaemonSets bool,
	innerW int,
) string {
	visible := make([]PodPackingInfo, 0, len(primary)+len(dsPods))
	visible = append(visible, primary...)
	if showDaemonSets {
		visible = append(visible, dsPods...)
	}

	podW := len("POD")
	cpuW := len("CPU (U/R/L)")
	memW := len("MEM (U/R/L)")
	const shareW = 5 // "100%"
	statusPlainW := len("STATUS")

	measure := func(p PodPackingInfo) (lbl, cpu, mem, status string) {
		lbl = podDisplayLabel(p)
		cpu = formatPodCPUTriplet(p)
		mem = formatPodMemTriplet(p)
		switch {
		case p.Blocking:
			if p.BlockReason != "" {
				status = "BLOCKING: " + p.BlockReason
			} else {
				status = "BLOCKING"
			}
		case p.IsDaemonSet:
			status = "DaemonSet"
		default:
			status = "OK"
		}
		return lbl, cpu, mem, status
	}

	for _, p := range visible {
		lbl, cpu, mem, status := measure(p)
		if len([]rune(lbl))+2 > podW { // +2 for "● "
			podW = len([]rune(lbl)) + 2
		}
		if len(cpu) > cpuW {
			cpuW = len(cpu)
		}
		if len(mem) > memW {
			memW = len(mem)
		}
		if len([]rune(status)) > statusPlainW {
			statusPlainW = len([]rune(status))
		}
	}

	// Fixed separators: "  " + 4 * " | " (12 chars) = 14 chars.
	fixed := 14 + cpuW + memW + shareW
	availForPodAndStatus := innerW - fixed
	if availForPodAndStatus > 0 && podW+statusPlainW > availForPodAndStatus {
		// Prefer keeping full POD name; wrap/cap only if extremely narrow.
		if podW > availForPodAndStatus*65/100 {
			podW = availForPodAndStatus * 65 / 100
			if podW < 20 {
				podW = 20
			}
		}
	}

	var b strings.Builder
	b.WriteString("\n")
	hdr := fmt.Sprintf("  %s | %s | %s | %s | %s",
		padRight("POD", podW),
		padRight("CPU (U/R/L)", cpuW),
		padRight("MEM (U/R/L)", memW),
		padLeft("SHARE", shareW),
		"STATUS",
	)
	b.WriteString(styleHeaderRow.Render(hdr) + "\n")
	sepW := lipgloss.Width(hdr)
	if sepW > innerW {
		sepW = innerW
	}
	b.WriteString("  " + renderHairline(max(sepW-2, 10)) + "\n")

	writeRow := func(p PodPackingInfo, swatchColor lipgloss.TerminalColor) {
		lbl, cpu, mem, status := measure(p)
		swatch := lipgloss.NewStyle().Foreground(swatchColor).Render("●")
		var styledPod string
		switch {
		case p.Blocking:
			styledPod = swatch + " " + styleDanger.Render(lbl)
		case p.IsDaemonSet:
			styledPod = swatch + " " + styleMuted.Render(lbl)
		default:
			styledPod = swatch + " " + lbl
		}
		podCell := padRightVisualNoTrunc(styledPod, podW)

		var styledStatus string
		switch {
		case p.Blocking:
			styledStatus = styleDanger.Render(status)
		case p.IsDaemonSet:
			styledStatus = styleMuted.Render(status)
		default:
			styledStatus = styleGood.Render(status)
		}

		shareStr := fmt.Sprintf("%3.0f%%", podSharePct(p))
		row := fmt.Sprintf("  %s | %s | %s | %s | %s",
			podCell,
			padRight(cpu, cpuW),
			padRight(mem, memW),
			padLeft(shareStr, shareW),
			styledStatus,
		)
		for _, wl := range wrapANSIWords(row, innerW) {
			b.WriteString(wl + "\n")
		}
	}

	for i, p := range primary {
		writeRow(p, primaryColors[i])
	}

	if len(dsPods) > 0 {
		b.WriteString("\n" + daemonSetToggleBanner(len(dsPods), showDaemonSets) + "\n")
		if showDaemonSets {
			for i, p := range dsPods {
				writeRow(p, dsColors[i])
			}
		}
	}
	return b.String()
}

func padRightVisualNoTrunc(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// renderHairline renders a subtle muted horizontal rule of exact width cells.
func renderHairline(width int) string {
	if width <= 0 {
		return ""
	}
	return styleHairline.Render(strings.Repeat("─", width))
}

// renderKeyHint renders a single keycap-contrasted footer hint ("key:desc").
func renderKeyHint(key, desc string) string {
	if desc == "" {
		return styleFooterKey.Render(key)
	}
	return styleFooterKey.Render(key) + styleFooter.Render(":"+desc)
}

// renderEventCategoryBadge renders a color-coded, left-aligned event category cell.
func renderEventCategoryBadge(cat analyzer.EventCategory, width int) string {
	txt := padRight(string(cat), width)
	switch cat {
	case analyzer.EventCategorySpot:
		return styleDanger.Render(txt)
	case analyzer.EventCategoryCapacity:
		return styleWarn.Render(txt)
	case analyzer.EventCategoryDisruption:
		return styleInfo.Render(txt)
	default:
		return styleMuted.Render(txt)
	}
}

// renderEmptyStateCard renders a crisp indented emerald status card for empty
// diagnostic tables, fitting safely within innerW.
func renderEmptyStateCard(title, subtitle string, innerW int) []string {
	if innerW < 28 {
		return []string{
			"",
			truncateANSILine("  "+styleGood.Render("✓ ")+title, innerW),
		}
	}
	maxContentW := innerW - 8 // 2 indent + 2 border + 4 horizontal padding
	if maxContentW < 16 {
		maxContentW = 16
	}
	bodyLines := []string{styleGood.Render("✓ ") + styleBold.Render(truncateText(title, maxContentW-2))}
	if subtitle != "" {
		bodyLines = append(bodyLines, styleMuted.Render(truncateText(subtitle, maxContentW)))
	}
	box := styleEmptyCard.Render(strings.Join(bodyLines, "\n"))
	raw := strings.Split(box, "\n")
	out := make([]string, 0, len(raw)+1)
	out = append(out, "")
	for _, ln := range raw {
		out = append(out, truncateANSILine("  "+ln, innerW))
	}
	return out
}

// renderCapacityBadge renders a crisp Spot (emerald) or OD (amber) badge.
func renderCapacityBadge(capType string) string {
	switch strings.ToLower(strings.TrimSpace(capType)) {
	case "spot":
		return styleSpotBadge.Render("SPOT")
	case "on-demand", "ondemand":
		return styleODBadge.Render("OD  ")
	default:
		return styleMuted.Render("-   ")
	}
}

// verdictStyle returns the semantic style for a verdict/severity token.
func verdictStyle(v string) lipgloss.Style {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "BLOCKED", "BUDGET_STARVED", "NOT_READY", "FAIL", "REJECTED", "STARVED":
		return styleDanger
	case "WARN", "BUDGET_LOCKED", "LOCKED", "DRIFTED_ELIGIBLE", "POLICY_WHEN_EMPTY", "WAITING_CONSOLIDATE_AFTER", "PAUSED":
		return styleWarn
	case "CONSOLIDATABLE", "READY_TO_ROTATE":
		return styleInfo
	case "HEALTHY", "PASS", "MATCH", "OK":
		return styleGood
	default:
		return styleMuted
	}
}

// renderVerdict colors a diagnostic verdict, severity, or status token.
func renderVerdict(v string) string {
	return verdictStyle(v).Render(v)
}

// renderVerdictPill renders a colored "● VERDICT" status pill for Hero headers.
func renderVerdictPill(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		trimmed = "UNKNOWN"
	}
	return verdictStyle(trimmed).Render("● " + trimmed)
}

func formatUSD(v float64) string {
	return "$" + formatCommaFloat(v, 2)
}

func formatUSDWhole(v float64) string {
	return "$" + formatCommaFloat(math.Round(v), 0)
}

func formatCommaFloat(v float64, decimals int) string {
	neg := v < 0
	if neg {
		v = -v
	}
	raw := fmt.Sprintf("%.*f", decimals, v)
	parts := strings.SplitN(raw, ".", 2)
	intPart := parts[0]

	n := len(intPart)
	if n > 3 {
		var b strings.Builder
		rem := n % 3
		if rem > 0 {
			b.WriteString(intPart[:rem])
		}
		for i := rem; i < n; i += 3 {
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			b.WriteString(intPart[i : i+3])
		}
		intPart = b.String()
	}

	prefix := ""
	if neg {
		prefix = "-"
	}
	if len(parts) == 2 {
		return prefix + intPart + "." + parts[1]
	}
	return prefix + intPart
}

func truncateText(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-1]) + "…"
}

func padRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	t := truncateText(s, width)
	rLen := lipgloss.Width(t)
	if rLen >= width {
		return t
	}
	return t + strings.Repeat(" ", width-rLen)
}

func padLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}
	t := truncateText(s, width)
	rLen := lipgloss.Width(t)
	if rLen >= width {
		return t
	}
	return strings.Repeat(" ", width-rLen) + t
}

func padRightVisual(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(s)
	if w > width {
		s = truncateANSILine(s, width)
		w = lipgloss.Width(s)
	}
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// truncateANSILine truncates a plain or ANSI-styled single line to at most
// maxWidth visible terminal cells, appending "…" and resetting ANSI attributes
// so colors never bleed into adjacent columns or borders.
func truncateANSILine(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		if strings.Contains(s, "\x1b[") {
			return "…\x1b[0m"
		}
		return "…"
	}

	var (
		b       strings.Builder
		visW    int
		hasANSI bool
		limit   = maxWidth - 1
	)
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			hasANSI = true
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			b.WriteString(s[i:j])
			i = j
			continue
		}
		r := []rune(s[i:])[0]
		rStr := string(r)
		rw := lipgloss.Width(rStr)
		if visW+rw > limit {
			break
		}
		b.WriteString(rStr)
		visW += rw
		i += len(rStr)
	}
	b.WriteString("…")
	if hasANSI {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}
