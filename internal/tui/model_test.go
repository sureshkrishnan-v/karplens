package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/demo"
	"github.com/sureshkrishnan-v/karplens/internal/model"
	"github.com/sureshkrishnan-v/karplens/internal/pricing"
)

func demoBundle(t *testing.T) *SnapshotBundle {
	t.Helper()
	snap := demo.Snapshot()
	b, err := BuildBundle(snap, pricing.NewEmbeddedCatalog(), snap.CapturedAt)
	if err != nil {
		t.Fatalf("BuildBundle(demo): %v", err)
	}
	return b
}

func sendKey(m Model, s string) (Model, tea.Cmd) {
	var msg tea.KeyMsg
	switch s {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		msg = tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		msg = tea.KeyMsg{Type: tea.KeyShiftTab}
	case "backspace":
		msg = tea.KeyMsg{Type: tea.KeyBackspace}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		msg = tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		msg = tea.KeyMsg{Type: tea.KeyRight}
	case "pgup":
		msg = tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		msg = tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		msg = tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		msg = tea.KeyMsg{Type: tea.KeyEnd}
	case "ctrl+d":
		msg = tea.KeyMsg{Type: tea.KeyCtrlD}
	case "ctrl+u":
		msg = tea.KeyMsg{Type: tea.KeyCtrlU}
	case "ctrl+c":
		msg = tea.KeyMsg{Type: tea.KeyCtrlC}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	updated, cmd := m.Update(msg)
	return updated.(Model), cmd
}

func TestBuildBundleAndWhatIfInvariant(t *testing.T) {
	t.Parallel()

	t.Run("nil snapshot returns ErrNilSnapshot", func(t *testing.T) {
		t.Parallel()
		_, err := BuildBundle(nil, nil, time.Time{})
		if !errors.Is(err, analyzer.ErrNilSnapshot) {
			t.Fatalf("expected ErrNilSnapshot, got %v", err)
		}
	})

	t.Run("demo bundle populates cluster packing, node pods, and exact What-If sum", func(t *testing.T) {
		t.Parallel()
		b := demoBundle(t)

		if b.Cost == nil || b.Cost.TotalNodes != 6 {
			t.Fatalf("expected 6 Karpenter nodes in demo bundle, got %+v", b.Cost)
		}
		if b.ClusterCPUPct <= 0 || b.ClusterMemPct <= 0 {
			t.Fatalf("expected positive cluster packing pct, got CPU=%.1f%% Mem=%.1f%%", b.ClusterCPUPct, b.ClusterMemPct)
		}
		if len(b.NodePods) == 0 {
			t.Fatalf("expected populated NodePods packing map")
		}
		if b.Drift == nil || b.Drift.TotalDrifted < 1 {
			t.Fatalf("expected drifted claims in demo bundle, got %+v", b.Drift)
		}
		if b.Doctor == nil || len(b.Doctor.Checks) != 11 {
			t.Fatalf("expected 11 doctor checks (KARP001-KARP011), got %+v", b.Doctor)
		}
		if len(b.Pending) != 2 {
			t.Fatalf("expected 2 pending pods, got %d", len(b.Pending))
		}
		if len(b.NodePools) != 2 {
			t.Fatalf("expected 2 nodepools, got %d", len(b.NodePools))
		}
		if b.StarvedBudgets != 1 {
			t.Fatalf("expected 1 starved budget in demo bundle, got %d", b.StarvedBudgets)
		}
		if len(b.WhatIf) == 0 {
			t.Fatalf("expected non-empty WhatIf buckets")
		}

		var sum float64
		for _, bucket := range b.WhatIf {
			sum += bucket.MonthlyUSD
		}
		if math.Abs(round2(sum)-b.Cost.BlockedMonthlyUSD) > 1e-9 {
			t.Fatalf("WhatIf sum %.2f != BlockedMonthlyUSD %.2f (buckets=%+v)",
				sum, b.Cost.BlockedMonthlyUSD, b.WhatIf)
		}
	})

	t.Run("WhatIf covers every exclusive bucket and reconciles rounding", func(t *testing.T) {
		t.Parallel()
		bundle := &SnapshotBundle{
			Cost: &analyzer.CostReport{
				BlockedMonthlyUSD: 600.01,
				Nodes: []analyzer.NodeCost{
					{NodeName: "n-budget", Verdict: "BUDGET_STARVED", BlockedSavingsUSD: 100.00},
					{NodeName: "n-locked", Verdict: "BUDGET_LOCKED", BlockedSavingsUSD: 100.00},
					{NodeName: "n-pdb", Verdict: "BLOCKED", BlockedSavingsUSD: 100.00},
					{NodeName: "n-dnd", Verdict: "BLOCKED", BlockedSavingsUSD: 100.00},
					{NodeName: "n-hostpath", Verdict: "BLOCKED", BlockedSavingsUSD: 100.00},
					{NodeName: "n-multi", Verdict: "BLOCKED", BlockedSavingsUSD: 100.00},
					{NodeName: "n-healthy", Verdict: "HEALTHY", BlockedSavingsUSD: 0},
				},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{
				"n-budget":   {Budget: &analyzer.BudgetEvaluation{Starved: true}},
				"n-locked":   {Budget: &analyzer.BudgetEvaluation{Locked: true}},
				"n-pdb":      {PodBlockers: []analyzer.PodBlocker{{Reasons: []string{"PDB default/db blocks eviction"}}}},
				"n-dnd":      {NodeBlockers: []string{"node has karpenter.sh/do-not-disrupt=true"}},
				"n-hostpath": {PodBlockers: []analyzer.PodBlocker{{Reasons: []string{"local storage (hostPath)"}}}},
				"n-multi": {
					PodBlockers: []analyzer.PodBlocker{
						{Reasons: []string{"PDB default/db blocks eviction", "annotation karpenter.sh/do-not-disrupt=true"}},
					},
				},
			},
		}

		buckets := ComputeWhatIfSavings(bundle)
		if len(buckets) != 6 {
			t.Fatalf("expected 6 exclusive buckets, got %d: %+v", len(buckets), buckets)
		}
		var sum float64
		for _, bk := range buckets {
			sum += bk.MonthlyUSD
		}
		if math.Abs(round2(sum)-bundle.Cost.BlockedMonthlyUSD) > 1e-9 {
			t.Fatalf("reconciled sum %.2f != BlockedMonthlyUSD %.2f", sum, bundle.Cost.BlockedMonthlyUSD)
		}
	})
}

func TestModel_ResponsiveLayoutsAndTabs(t *testing.T) {
	t.Parallel()

	sizes := []struct {
		name        string
		w, h        int
		wantTiny    bool
		wantSidebar bool
		wantDossier bool
	}{
		{name: "3-pane wide 140x40", w: 140, h: 40, wantSidebar: true, wantDossier: true},
		{name: "2-pane medium 100x30", w: 100, h: 30, wantSidebar: false, wantDossier: true},
		{name: "1-pane narrow 72x24", w: 72, h: 24, wantSidebar: false, wantDossier: false},
		{name: "tiny clamp 72x16", w: 72, h: 16, wantTiny: true},
	}

	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			t.Parallel()
			m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			if sz.wantTiny {
				out := m.View()
				if !strings.Contains(out, "terminal too small") || !strings.Contains(out, "--no-tui") {
					t.Fatalf("expected tiny clamp message, got:\n%s", out)
				}
				return
			}

			view := m.View()
			if !strings.Contains(view, "CPU") || !strings.Contains(view, "Mem") || !strings.Contains(view, "Trapped") {
				t.Fatalf("expected btop capacity ribbon at %dx%d:\n%s", sz.w, sz.h, view)
			}
			if sz.wantSidebar {
				if !strings.Contains(view, "All Pools (6)") || !strings.Contains(view, "STARVED") {
					t.Fatalf("expected 3-pane sidebar with All Pools & STARVED pill at %dx%d:\n%s", sz.w, sz.h, view)
				}
			} else if strings.Contains(view, "All Pools (6)") {
				t.Fatalf("did not expect sidebar at %dx%d", sz.w, sz.h)
			}
			if sz.wantDossier {
				if !strings.Contains(view, "[Overview]") || !strings.Contains(view, "[z:zoom]") {
					t.Fatalf("expected [Overview] sub-tab header with [z:zoom] at %dx%d:\n%s", sz.w, sz.h, view)
				}
				if sz.h >= 40 && !strings.Contains(view, "POD PACKING") {
					t.Fatalf("expected Visual POD PACKING bar in inspector at %dx%d:\n%s", sz.w, sz.h, view)
				}
			}

			tabChecks := []struct {
				key  string
				want string
			}{
				{key: "1", want: "1:Nodes(6)"},
				{key: "2", want: "gpu-trainer-0"},
				{key: "3", want: "AMIDrift"},
				{key: "4", want: "KARP001"},
			}
			for _, tc := range tabChecks {
				m, _ = sendKey(m, tc.key)
				v := m.View()
				if !strings.Contains(v, tc.want) {
					t.Fatalf("tab %s at %dx%d missing %q:\n%s", tc.key, sz.w, sz.h, tc.want, v)
				}
			}
		})
	}
}

func TestModel_SidebarPoolSelectionAndPodPacking(t *testing.T) {
	t.Parallel()

	t.Run("h/l focuses sidebar and filters center pane live", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		m = updated.(Model)

		m, _ = sendKey(m, "h")
		if m.focus != FocusSidebar {
			t.Fatalf("expected FocusSidebar after h, got %v", m.focus)
		}

		// Move to pool 1 ("default") then pool 2 ("gpu-pool").
		m, _ = sendKey(m, "j")
		if m.selectedPool != "default" {
			t.Fatalf("expected selectedPool=default, got %q", m.selectedPool)
		}
		gpRows, _ := m.filteredNodes()
		if len(gpRows) != 5 {
			t.Fatalf("expected 5 default pool nodes, got %d", len(gpRows))
		}
		// Inspector shows NodePool dossier while sidebar is focused on a pool.
		if !strings.Contains(m.View(), "Pool: default") {
			t.Fatalf("expected Pool dossier when sidebar focused on default")
		}

		m, _ = sendKey(m, "j")
		if m.selectedPool != "gpu-pool" {
			t.Fatalf("expected selectedPool=gpu-pool, got %q", m.selectedPool)
		}
		gpuRows, _ := m.filteredNodes()
		if len(gpuRows) != 1 || gpuRows[0].NodePoolName != "gpu-pool" {
			t.Fatalf("expected 1 gpu-pool node, got %+v", gpuRows)
		}

		// Return focus to main pane with l; pool filter remains active.
		m, _ = sendKey(m, "l")
		if m.focus != FocusMain {
			t.Fatalf("expected FocusMain after l")
		}
		if !strings.Contains(m.View(), "[Pool:gpu-pool]") {
			t.Fatalf("expected [Pool:gpu-pool] badge in tab bar")
		}

		// Esc resets selectedPool back to All Pools.
		m, _ = sendKey(m, "esc")
		if m.selectedPool != "" || m.sidebarCursor != 0 {
			t.Fatalf("expected Esc to reset pool filter, got pool=%q cursor=%d", m.selectedPool, m.sidebarCursor)
		}
	})

	t.Run("renderPodPackingBar renders proportional segments and blocking legend", func(t *testing.T) {
		t.Parallel()
		pods := []PodPackingInfo{
			{Name: "ledger-db-0", Namespace: "payments", CPUPct: 20, MemPct: 22, Blocking: true, BlockReason: "PDB payments/ledger-pdb"},
			{Name: "worker-1", Namespace: "apps", CPUPct: 10, MemPct: 8, Blocking: false},
			{Name: "aws-node", Namespace: "kube-system", CPUPct: 2, MemPct: 2, IsDaemonSet: true},
		}
		bar, legend := renderPodPackingBar(pods, 24)
		if !strings.Contains(bar, "66% unused") {
			t.Fatalf("expected 66%% unused in bar, got: %s", bar)
		}
		if len(legend) != 3 {
			t.Fatalf("expected 3 legend entries, got %d", len(legend))
		}
		if !strings.Contains(legend[0], "BLOCKING: PDB payments/ledger-pdb") {
			t.Fatalf("expected blocking pod reason in legend[0], got: %s", legend[0])
		}
		if !strings.Contains(legend[2], "[DaemonSet]") {
			t.Fatalf("expected DaemonSet tag in legend[2], got: %s", legend[2])
		}
	})
}

func TestModel_InteractiveWhatIfSimulator(t *testing.T) {
	t.Parallel()

	b := demoBundle(t)
	m := NewModel(ModelOptions{Bundle: b, Demo: true})
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = updated.(Model)

	// Open simulator with 'w'.
	m, _ = sendKey(m, "w")
	if !m.showSimulator {
		t.Fatalf("expected showSimulator=true after w")
	}

	cur, saved, proj, pct := m.simProjectedSavings()
	if math.Abs(cur-round2(b.Cost.TotalMonthlyUSD)) > 1e-9 {
		t.Fatalf("current spend %.2f != %.2f", cur, b.Cost.TotalMonthlyUSD)
	}
	if math.Abs(saved-round2(b.Cost.BlockedMonthlyUSD)) > 1e-9 {
		t.Fatalf("initial all-checked saved %.2f != BlockedMonthlyUSD %.2f", saved, b.Cost.BlockedMonthlyUSD)
	}
	if math.Abs(proj-round2(cur-saved)) > 1e-9 || pct <= 0 {
		t.Fatalf("unexpected projected=%.2f pct=%.1f", proj, pct)
	}

	view := m.View()
	for _, want := range []string{
		"What-If Consolidation Savings Simulator",
		"Before → After Monthly Spend",
		"Current:",
		"Projected:",
		"[x]",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("simulator view missing %q:\n%s", want, view)
		}
	}

	// Uncheck first bucket with Space -> saved drops by exact bucket amount.
	firstBucket := b.WhatIf[0]
	m, _ = sendKey(m, " ")
	_, savedAfterToggle, projAfterToggle, _ := m.simProjectedSavings()
	wantSaved := round2(saved - firstBucket.MonthlyUSD)
	if math.Abs(savedAfterToggle-wantSaved) > 1e-9 {
		t.Fatalf("after toggling %q off: saved=%.2f want=%.2f", firstBucket.Label, savedAfterToggle, wantSaved)
	}
	if math.Abs(projAfterToggle-round2(cur-wantSaved)) > 1e-9 {
		t.Fatalf("after toggling %q off: proj=%.2f want=%.2f", firstBucket.Label, projAfterToggle, round2(cur-wantSaved))
	}
	if !strings.Contains(m.View(), "[ ]") {
		t.Fatalf("expected unchecked [ ] box in simulator view")
	}

	// Press 'a' -> selects all (since not all were selected), press 'a' again -> deselects all ($0 saved).
	m, _ = sendKey(m, "a")
	_, savedAll, _, _ := m.simProjectedSavings()
	if math.Abs(savedAll-saved) > 1e-9 {
		t.Fatalf("expected all selected saved=%.2f, got %.2f", saved, savedAll)
	}
	m, _ = sendKey(m, "a")
	_, savedNone, projNone, pctNone := m.simProjectedSavings()
	if savedNone != 0 || math.Abs(projNone-cur) > 1e-9 || pctNone != 0 {
		t.Fatalf("expected zero savings when all unchecked, got saved=%.2f proj=%.2f pct=%.1f", savedNone, projNone, pctNone)
	}

	// Close simulator with Esc.
	m, _ = sendKey(m, "esc")
	if m.showSimulator {
		t.Fatalf("expected Esc to close simulator")
	}
}

func TestModel_SortingFilteringAndInspector(t *testing.T) {
	t.Parallel()

	t.Run("s and S cycle sort column and direction", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		if m.sortCol != SortBlocked || !m.sortDesc {
			t.Fatalf("expected default sort Blocked DESC, got %v desc=%t", m.sortCol, m.sortDesc)
		}

		rows, _ := m.filteredNodes()
		if len(rows) == 0 || rows[0].BlockedSavingsUSD <= 0 {
			t.Fatalf("expected top node to have blocked savings, got %+v", rows)
		}

		for i := 0; i < sortColumnCount; i++ {
			m, _ = sendKey(m, "s")
		}
		if m.sortCol != SortBlocked {
			t.Fatalf("expected wrap back to SortBlocked, got %v", m.sortCol)
		}

		m, _ = sendKey(m, "S")
		if m.sortDesc {
			t.Fatalf("expected sortDesc=false after S")
		}
		ascRows, _ := m.filteredNodes()
		if ascRows[0].BlockedSavingsUSD > ascRows[len(ascRows)-1].BlockedSavingsUSD {
			t.Fatalf("expected ascending blocked savings order, got %+v", ascRows)
		}
	})

	t.Run("live filter shows (N/M) match count and Esc clears", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		m, _ = sendKey(m, "/")
		for _, r := range "spot" {
			m, _ = sendKey(m, string(r))
		}
		m, _ = sendKey(m, "enter")

		rows, total := m.filteredNodes()
		if len(rows) != 2 || total != 6 {
			t.Fatalf("expected 2/6 spot nodes, got %d/%d", len(rows), total)
		}
		view := m.View()
		if !strings.Contains(view, "(2/6)") {
			t.Fatalf("expected (2/6) match count in view:\n%s", view)
		}

		m, _ = sendKey(m, "esc")
		if m.filterText != "" {
			t.Fatalf("expected filter cleared on Esc, got %q", m.filterText)
		}
	})

	t.Run("J toggles JSON inspector and FocusDossier scrolls", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		m, _ = sendKey(m, "J")
		if !m.showJSON {
			t.Fatalf("expected showJSON=true")
		}
		view := m.View()
		if !strings.Contains(view, "[JSON]") || !strings.Contains(view, `"nodeName"`) {
			t.Fatalf("expected JSON inspector view, got:\n%s", view)
		}

		m, _ = sendKey(m, "l")
		m, _ = sendKey(m, "ctrl+d")
		if m.inspectorScroll <= 0 {
			t.Fatalf("expected inspectorScroll > 0 after ctrl+d in JSON dossier, got %d", m.inspectorScroll)
		}
		m, _ = sendKey(m, "g")
		if m.inspectorScroll != 0 {
			t.Fatalf("expected inspectorScroll=0 after g, got %d", m.inspectorScroll)
		}
	})
}

func TestModel_PauseExportHelpAndMouse(t *testing.T) {
	t.Parallel()

	t.Run("Space toggles pause badge", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{
			Bundle:    demoBundle(t),
			Demo:      false,
			Interval:  10 * time.Second,
			RefreshFn: func(context.Context) (*SnapshotBundle, error) { return demoBundle(t), nil },
		})
		if !strings.Contains(m.View(), "● LIVE 10s") {
			t.Fatalf("expected ● LIVE 10s badge")
		}
		m, _ = sendKey(m, " ")
		if !m.paused || !strings.Contains(m.View(), "● PAUSED") {
			t.Fatalf("expected ● PAUSED badge after Space")
		}
	})

	t.Run("Space in demo mode shows disabled toast", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{
			Bundle: demoBundle(t),
			Demo:   true,
		})
		var cmd tea.Cmd
		m, cmd = sendKey(m, " ")
		if m.paused {
			t.Fatalf("expected paused to remain false in demo mode")
		}
		if m.toast != "Live refresh disabled in --demo mode" {
			t.Fatalf("expected demo Space toast, got %q", m.toast)
		}
		if cmd == nil {
			t.Fatalf("expected clearToastCmd for Space toast in demo mode")
		}
		if !strings.Contains(m.View(), "Live refresh disabled in --demo mode") {
			t.Fatalf("expected Space toast in View()")
		}
	})

	t.Run("e exports atomic 0600 JSON into TempDir with toast", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		m := NewModel(ModelOptions{
			Bundle:    demoBundle(t),
			Demo:      true,
			ExportDir: dir,
		})
		var cmd tea.Cmd
		m, cmd = sendKey(m, "e")
		if cmd == nil {
			t.Fatalf("expected export tea.Cmd")
		}
		msg := cmd()
		res, ok := msg.(exportResultMsg)
		if !ok {
			t.Fatalf("expected exportResultMsg, got %T", msg)
		}
		if res.err != nil {
			t.Fatalf("export failed: %v", res.err)
		}

		info, err := os.Stat(res.path)
		if err != nil {
			t.Fatalf("stat exported file: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 perms, got %o", info.Mode().Perm())
		}
		if filepath.Dir(res.path) != dir {
			t.Fatalf("expected file inside %s, got %s", dir, res.path)
		}

		raw, err := os.ReadFile(res.path)
		if err != nil {
			t.Fatalf("read exported file: %v", err)
		}
		var parsed SnapshotBundle
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("invalid exported JSON: %v", err)
		}
		if parsed.Cost == nil || parsed.Cost.TotalNodes != 6 {
			t.Fatalf("unexpected exported bundle: %+v", parsed.Cost)
		}

		updated, clearCmd := m.Update(res)
		m = updated.(Model)
		if clearCmd == nil {
			t.Fatalf("expected clearToastCmd")
		}
		if !strings.Contains(m.View(), "Exported ") {
			t.Fatalf("expected toast in view:\n%s", m.View())
		}
	})

	t.Run("question mark toggles help overlay", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		m, _ = sendKey(m, "?")
		if !m.showHelp || !strings.Contains(m.View(), "Keybindings & Navigation") {
			t.Fatalf("expected help overlay")
		}
		m, _ = sendKey(m, "esc")
		if m.showHelp {
			t.Fatalf("expected Esc to close help overlay")
		}
	})

	t.Run("mouse wheel and click-to-select work across 3 panes", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		m = updated.(Model)

		// Wheel down on center Main pane moves cursor on Nodes table.
		updated, _ = m.Update(tea.MouseMsg{X: 40, Y: 10, Button: tea.MouseButtonWheelDown})
		m = updated.(Model)
		if m.cursors[TabNodes] != 1 {
			t.Fatalf("expected cursor 1 after wheel down on main pane, got %d", m.cursors[TabNodes])
		}

		// Wheel down on right Inspector scrolls inspector when content overflows (JSON mode).
		m, _ = sendKey(m, "J")
		updated, _ = m.Update(tea.MouseMsg{X: 120, Y: 10, Button: tea.MouseButtonWheelDown})
		m = updated.(Model)
		if m.inspectorScroll <= 0 {
			t.Fatalf("expected inspectorScroll > 0 after wheel down, got %d", m.inspectorScroll)
		}
		m, _ = sendKey(m, "J")

		// Click on right Inspector focuses FocusDossier.
		updated, _ = m.Update(tea.MouseMsg{X: 120, Y: 10, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m = updated.(Model)
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier after clicking right pane, got %v", m.focus)
		}

		// Click on row 3 in Main pane: ribbon(3) + tab(1) + border(1) + topPad(1) + header(1) + hairline(1) = Y=8 -> Y=10 selects index 2.
		updated, _ = m.Update(tea.MouseMsg{X: 40, Y: 10, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m = updated.(Model)
		if m.cursors[TabNodes] != 2 {
			t.Fatalf("expected cursor 2 after click, got %d", m.cursors[TabNodes])
		}

		// Click on first NodePool in spacious Sidebar (X=5, Y=10 -> border(1)+topPad(1)+hdr(1)=7, relY=0 All Pools, relY=1 divider, relY=2 blank gap, relY=3 -> pool index 1).
		updated, _ = m.Update(tea.MouseMsg{X: 5, Y: 10, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m = updated.(Model)
		if m.focus != FocusSidebar || m.selectedPool != "default" {
			t.Fatalf("expected sidebar click to select default, got focus=%v pool=%q", m.focus, m.selectedPool)
		}
		// Clicking the blank gap line between pool 1 and pool 2 (relY=5 -> Y=12) leaves selection unchanged.
		updated, _ = m.Update(tea.MouseMsg{X: 5, Y: 12, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m = updated.(Model)
		if m.selectedPool != "default" {
			t.Fatalf("expected blank gap click to preserve selection, got pool=%q", m.selectedPool)
		}
		// Clicking pool 2 at poolStride=3 (relY=6 -> Y=13) selects the second NodePool.
		if len(m.bundle.NodePools) >= 2 {
			wantPool2 := m.bundle.NodePools[1].Name
			updated, _ = m.Update(tea.MouseMsg{X: 5, Y: 13, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			m = updated.(Model)
			if m.selectedPool != wantPool2 {
				t.Fatalf("expected spacious sidebar click at Y=13 to select %q, got %q", wantPool2, m.selectedPool)
			}
		}
	})
}

func TestRunStaticAndNoTUI(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	err := Run(context.Background(), RunOptions{
		Demo:    true,
		NoTUI:   true,
		Initial: demoBundle(t),
		Stdout:  &buf,
	})
	if err != nil {
		t.Fatalf("Run(--no-tui): %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Cluster KPIs",
		"Monthly Spend:",
		"Spot Mix:",
		"Blocked Consolidation Savings:",
		"What-If Consolidation Savings:",
		"Nodes (sorted by Blocked $/mo DESC):",
		"Doctor Summary:",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("static output missing %q:\n%s", want, out)
		}
	}
}

func TestVisualPolish_BarsColumnsSidebarAndDossier(t *testing.T) {
	t.Parallel()

	t.Run("foreground-only sleek bars use crisp line glyphs with exact width", func(t *testing.T) {
		t.Parallel()
		for _, pct := range []float64{0, 25, 65, 92, 100} {
			g := renderGauge(pct, 10)
			if lipgloss.Width(g) != 10 {
				t.Fatalf("renderGauge(%.0f, 10) width=%d, want 10", pct, lipgloss.Width(g))
			}
			for _, chunky := range []string{"█", "▓", "░"} {
				if strings.Contains(g, chunky) {
					t.Fatalf("renderGauge(%.0f) should not contain chunky block %q: %q", pct, chunky, g)
				}
			}
		}

		sb := renderSplitBar(70, 10, "━", "━", colorEmerald, colorAmber)
		if lipgloss.Width(sb) != 10 {
			t.Fatalf("renderSplitBar width=%d, want 10", lipgloss.Width(sb))
		}
		if strings.Contains(sb, "█") || strings.Contains(sb, "▓") || strings.Contains(sb, "░") {
			t.Fatalf("renderSplitBar should use sleek line glyphs: %q", sb)
		}

		bar, _ := renderPodPackingBar([]PodPackingInfo{
			{Name: "db-0", Namespace: "prod", CPUPct: 40, Blocking: true},
			{Name: "web-1", Namespace: "prod", CPUPct: 20},
		}, 20)
		if strings.Contains(bar, "█") || strings.Contains(bar, "▓") || strings.Contains(bar, "░") {
			t.Fatalf("renderPodPackingBar should use sleek line glyphs: %q", bar)
		}
		if !strings.Contains(bar, "━") || !strings.Contains(bar, "─") {
			t.Fatalf("expected ━ and ─ in pod packing bar: %q", bar)
		}
	})

	t.Run("Nodes table dynamically expands NODE and INSTANCE on wide terminal with pixel-locked columns", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			Cost: &analyzer.CostReport{
				TotalNodes: 2,
				Nodes: []analyzer.NodeCost{
					{
						NodeName:          "ip-10-10-131-223.ec2.internal",
						InstanceType:      "m8gd.2xlarge",
						CapacityType:      "spot",
						CPUUtilizationPct: 41.2,
						MemUtilizationPct: 65.4,
						MonthlyUSD:        245.50,
						BlockedSavingsUSD: 245.50,
						Verdict:           "BLOCKED",
					},
					{
						NodeName:          "ip-10-10-140-019.ec2.internal",
						InstanceType:      "g6.4xlarge",
						CapacityType:      "on-demand",
						CPUUtilizationPct: 88.0,
						MemUtilizationPct: 91.0,
						MonthlyUSD:        1120.00,
						BlockedSavingsUSD: 0,
						Verdict:           "HEALTHY",
					},
				},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{},
			NodePods:  map[string][]PodPackingInfo{},
		}

		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		header, rows := m.buildNodesTable(115, 0)
		if len(rows) != 2 {
			t.Fatalf("expected 2 rows, got %d", len(rows))
		}
		if !strings.Contains(rows[0], "ip-10-10-131-223.ec2.internal") || !strings.Contains(rows[0], "m8gd.2xlarge") {
			t.Fatalf("expected untruncated node and instance on wide pane, got: %q", rows[0])
		}
		if !strings.Contains(rows[0], "▸ ") {
			t.Fatalf("expected clean ▸ selection marker on selected row, got: %q", rows[0])
		}
		if !strings.Contains(rows[1], "g6.4xlarge") {
			t.Fatalf("expected untruncated g6.4xlarge on row 1, got: %q", rows[1])
		}

		hdrW := lipgloss.Width(header)
		for i, r := range rows {
			if rw := lipgloss.Width(r); rw != hdrW {
				t.Fatalf("row %d visual width=%d != header width=%d\nhdr: %q\nrow: %q", i, rw, hdrW, header, r)
			}
		}
	})

	t.Run("sidebar shows muted $0 [idle] for 0-node pools and status pills for active pools", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			Cost: &analyzer.CostReport{TotalNodes: 3},
			NodePools: []NodePoolSummary{
				{
					Name:       "empty-pool",
					NodeCount:  0,
					MonthlyUSD: 0,
					Budget:     &analyzer.BudgetEvaluation{Allowed: 0, EffectiveAllowed: 0, Starved: true, Locked: true},
				},
				{
					Name:       "starved-pool",
					NodeCount:  1,
					MonthlyUSD: 120,
					Budget:     &analyzer.BudgetEvaluation{Allowed: 1, EffectiveAllowed: 0, Starved: true},
				},
				{
					Name:       "locked-pool",
					NodeCount:  1,
					MonthlyUSD: 150,
					Budget:     &analyzer.BudgetEvaluation{Allowed: 0, EffectiveAllowed: 0, Locked: true},
				},
				{
					Name:       "healthy-pool",
					NodeCount:  1,
					MonthlyUSD: 90,
					Budget:     &analyzer.BudgetEvaluation{Allowed: 1, EffectiveAllowed: 1},
				},
			},
		}
		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		sb := m.renderSidebarPane(26, 20)
		if !strings.Contains(sb, "$0 [idle]") {
			t.Fatalf("expected $0 [idle] for 0-node pool in sidebar:\n%s", sb)
		}
		if strings.Contains(sb, "[0/0 STARVED]") {
			t.Fatalf("0-node pool must never render [0/0 STARVED]:\n%s", sb)
		}
		if !strings.Contains(sb, "[0/1 STARVED]") || !strings.Contains(sb, "[0/0 LOCKED]") || !strings.Contains(sb, "[1/1 OK]") {
			t.Fatalf("expected STARVED, LOCKED, and OK pills for >0 node pools:\n%s", sb)
		}
		if !strings.Contains(sb, "────────") {
			t.Fatalf("expected subtle ─ divider under All Pools:\n%s", sb)
		}
	})

	t.Run("wrapWords never splits words mid-word and inspector aligns CPU/Memory tightly", func(t *testing.T) {
		t.Parallel()
		wrapped := wrapWords("  • payments/ledger-db-0: PDB payments/ledger-pdb blocks eviction", 34)
		for _, line := range wrapped {
			if len([]rune(line)) > 34 {
				t.Fatalf("wrapped line exceeds width 34 (%d): %q", len([]rune(line)), line)
			}
		}
		joined := strings.Join(wrapped, "\n")
		if !strings.Contains(joined, "blocks") || !strings.Contains(joined, "eviction") {
			t.Fatalf("wrapWords split a word mid-word:\n%s", joined)
		}

		nc := analyzer.NodeCost{
			NodeName:          "ip-10-10-131-223.ec2.internal",
			InstanceType:      "m8gd.2xlarge",
			CapacityType:      "spot",
			Zone:              "us-east-1a",
			CPUUtilizationPct: 41.2,
			MemUtilizationPct: 65.4,
			Verdict:           "BLOCKED",
		}
		pods := []PodPackingInfo{
			{
				Name:        "very-long-workload-pod-name-with-lots-of-characters-0",
				Namespace:   "payments-production",
				CPUPct:      30,
				Blocking:    true,
				BlockReason: "PDB payments-production/ledger-db-strict-pdb blocks eviction",
			},
		}
		dossier := stripANSI(formatNodeInspector(nc, nil, pods, 44))
		if !strings.Contains(dossier, "CPU ") || !strings.Contains(dossier, "MEM ") || !strings.Contains(dossier, "RESOURCES") {
			t.Fatalf("expected tightly aligned RESOURCES CPU/MEM gauges:\n%s", dossier)
		}
		for _, line := range strings.Split(dossier, "\n") {
			if strings.Contains(line, "●") && lipgloss.Width(line) > 44 {
				t.Fatalf("pod legend line exceeds innerW 44 (%d): %q", lipgloss.Width(line), line)
			}
		}
	})

	t.Run("ribbon, dossier, and pod-packing legend display Used, Req, and Lim", func(t *testing.T) {
		t.Parallel()
		b := demoBundle(t)
		if !b.HasClusterUsage || b.ClusterCPUUsedPct <= 0 || b.ClusterMemUsedPct <= 0 {
			t.Fatalf("expected demo bundle cluster usage metrics, got has=%v cpu=%.1f%% mem=%.1f%%",
				b.HasClusterUsage, b.ClusterCPUUsedPct, b.ClusterMemUsedPct)
		}

		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)
		view := m.View()
		if !strings.Contains(view, "used") || !strings.Contains(view, "req)") {
			t.Fatalf("expected top ribbon to show used and req%%:\n%s", view)
		}

		diag := b.NodeDiags["ip-10-0-1-101.ec2.internal"]
		nc := b.Cost.Nodes[0]
		dossier := stripANSI(formatNodeInspector(nc, diag, b.NodePods["ip-10-0-1-101.ec2.internal"], 72))
		for _, want := range []string{"RESOURCES", "CPU  ", "MEM  ", "used (", "req", "lim"} {
			if !strings.Contains(dossier, want) {
				t.Fatalf("expected %q in wide dossier:\n%s", want, dossier)
			}
		}

		// Narrow dossier (3-pane width) stays compact with Used, Req, and Lim.
		narrow := stripANSI(formatNodeInspector(nc, diag, b.NodePods["ip-10-0-1-101.ec2.internal"], 50))
		for _, want := range []string{"RESOURCES", "CPU  ", "MEM  ", "req", "lim"} {
			if !strings.Contains(narrow, want) {
				t.Fatalf("expected %q in narrow dossier:\n%s", want, narrow)
			}
		}

		// Graceful Used N/A when metrics are absent.
		noUsageDiag := *diag
		noUsageDiag.HasUsage = false
		noUsageDossier := stripANSI(formatNodeInspector(nc, &noUsageDiag, nil, 72))
		if !strings.Contains(noUsageDossier, "Used N/A") || !strings.Contains(noUsageDossier, "lim") {
			t.Fatalf("expected Used N/A and lim when HasUsage=false:\n%s", noUsageDossier)
		}

		// Pod-Packing Map legend includes Req and Used when available.
		_, legend := renderPodPackingBar([]PodPackingInfo{
			{
				Name:          "ledger-db-0",
				Namespace:     "payments",
				CPUMillis:     250,
				MemoryBytes:   1024 * 1024 * 1024,
				CPUUsedMillis: 110,
				MemUsedBytes:  640 * 1024 * 1024,
				HasUsage:      true,
				CPUPct:        6.4,
				MemPct:        6.7,
				Blocking:      true,
				BlockReason:   "PDB payments/ledger-db-pdb",
			},
		}, 24)
		if len(legend) != 1 || !strings.Contains(legend[0], "Req 250m/1.0Gi") || !strings.Contains(legend[0], "Used 110m/640Mi") {
			t.Fatalf("expected pod Req and Used in legend, got: %v", legend)
		}
	})
}

func TestModel_LazygitThreePaneVimNavigationAndZoom(t *testing.T) {
	t.Parallel()

	t.Run("h/l cycles across all 3 panes and highlights active Dossier", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 24})
		m = updated.(Model)

		if m.focus != FocusMain {
			t.Fatalf("expected initial FocusMain, got %v", m.focus)
		}

		// l moves FocusMain -> FocusDossier.
		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier after l, got %v", m.focus)
		}
		if !strings.Contains(m.View(), "▸ ") || !strings.Contains(m.View(), "[Overview]") {
			t.Fatalf("expected active ▸ [Overview] header when focused:\n%s", m.View())
		}

		// l at rightmost pane stays FocusDossier.
		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier to stay at rightmost pane, got %v", m.focus)
		}

		// h moves FocusDossier -> FocusMain -> FocusSidebar.
		m, _ = sendKey(m, "h")
		if m.focus != FocusMain {
			t.Fatalf("expected FocusMain after h from Dossier, got %v", m.focus)
		}
		m, _ = sendKey(m, "h")
		if m.focus != FocusSidebar {
			t.Fatalf("expected FocusSidebar after h from Main, got %v", m.focus)
		}
		if !strings.Contains(m.View(), "▸ NodePools") {
			t.Fatalf("expected active ▸ NodePools header when sidebar focused")
		}
	})

	t.Run("j/k/g/G/ctrl+d/ctrl+u scroll inside FocusDossier", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		// Short height + JSON mode guarantees plenty of scrollable lines in Dossier.
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 22})
		m = updated.(Model)
		m, _ = sendKey(m, "J")

		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier, got %v", m.focus)
		}
		maxScroll := m.dossierMaxScroll()
		if maxScroll < 8 {
			t.Fatalf("expected scrollable dossier (maxScroll >= 8), got %d", maxScroll)
		}

		m, _ = sendKey(m, "j")
		if m.inspectorScroll != 1 {
			t.Fatalf("expected scroll 1 after j, got %d", m.inspectorScroll)
		}
		m, _ = sendKey(m, "k")
		if m.inspectorScroll != 0 {
			t.Fatalf("expected scroll 0 after k, got %d", m.inspectorScroll)
		}

		m, _ = sendKey(m, "ctrl+d")
		if m.inspectorScroll <= 1 {
			t.Fatalf("expected half-page scroll down after ctrl+d, got %d", m.inspectorScroll)
		}
		afterHalf := m.inspectorScroll

		m, _ = sendKey(m, "ctrl+u")
		if m.inspectorScroll >= afterHalf {
			t.Fatalf("expected half-page scroll up after ctrl+u, got %d (was %d)", m.inspectorScroll, afterHalf)
		}

		m, _ = sendKey(m, "G")
		if m.inspectorScroll != maxScroll {
			t.Fatalf("expected scroll=%d after G, got %d", maxScroll, m.inspectorScroll)
		}

		m, _ = sendKey(m, "g")
		if m.inspectorScroll != 0 {
			t.Fatalf("expected scroll=0 after g, got %d", m.inspectorScroll)
		}
	})

	t.Run("z and Enter zoom Dossier fullscreen and Esc unzooms", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		// Switch to Pods sub-tab, focus Dossier, and zoom to verify k9s-grade wide table.
		m, _ = sendKey(m, "]")
		m, _ = sendKey(m, "l")
		m, _ = sendKey(m, "z")
		if !m.dossierZoom || m.focus != FocusDossier {
			t.Fatalf("expected dossierZoom=true and FocusDossier after z, got zoom=%v focus=%v", m.dossierZoom, m.focus)
		}
		zoomedView := m.View()
		for _, want := range []string{"[←/→:tab  z/Esc:back]", "1:Overview", "[2:Pods(", "3:Events(", "POD", "CPU (U/R/L)", "MEM (U/R/L)", "SHARE", "STATUS"} {
			if !strings.Contains(zoomedView, want) {
				t.Fatalf("zoomed Dossier missing %q:\n%s", want, zoomedView)
			}
		}
		if strings.Contains(zoomedView, "All Pools (6)") {
			t.Fatalf("zoomed Dossier should hide left NodePools sidebar")
		}

		// Esc exits zoom back to 3-pane layout.
		m, _ = sendKey(m, "esc")
		if m.dossierZoom {
			t.Fatalf("expected Esc to exit dossierZoom")
		}
		if !strings.Contains(m.View(), "All Pools (6)") {
			t.Fatalf("expected 3-pane sidebar restored after Esc unzoom")
		}

		// Enter while focused on Dossier toggles zoom as well.
		m.focus = FocusDossier
		m, _ = sendKey(m, "enter")
		if !m.dossierZoom {
			t.Fatalf("expected Enter in FocusDossier to enable dossierZoom")
		}
		m, _ = sendKey(m, "z")
		if m.dossierZoom {
			t.Fatalf("expected z to disable dossierZoom")
		}
	})

	t.Run("rebalanced 3-pane widths prioritize Center table while keeping Sidebar and Right Dossier clean", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		for _, totalW := range []int{120, 140, 145, 150, 160, 180, 200, 260, 320} {
			sbW, mainW, inspW := m.threePaneWidths(totalW)
			if sbW < 22 || sbW > 28 {
				t.Fatalf("width %d: sbW=%d out of [22,28]", totalW, sbW)
			}
			if sbW+mainW+inspW+2 != totalW {
				t.Fatalf("width %d: panes (%d+%d+%d+2) != %d", totalW, sbW, mainW, inspW, totalW)
			}
			switch {
			case totalW >= 200:
				if inspW < 72 || inspW > 98 {
					t.Fatalf("ultrawide %d: inspW=%d out of [72,98]", totalW, inspW)
				}
				if mainW < 100 {
					t.Fatalf("ultrawide %d: mainW=%d < 100", totalW, mainW)
				}
			case totalW >= 150:
				if inspW < 45 || inspW > 68 {
					t.Fatalf("balanced %d: inspW=%d out of [45,68]", totalW, inspW)
				}
				if mainW < 78 {
					t.Fatalf("balanced %d: mainW=%d < 78", totalW, mainW)
				}
			default:
				if inspW < 36 || inspW > 52 {
					t.Fatalf("compact %d: inspW=%d out of [36,52]", totalW, inspW)
				}
				if totalW >= 145 && mainW < 78 {
					t.Fatalf("width %d: expected Center mainW >= 78 so VERDICT fits, got %d", totalW, mainW)
				}
			}
		}

		// Verify 140..160 col terminals render full [0/1 STARVED] & [1/1 OK] in sidebar AND full VERDICT in Center.
		for _, sz := range []struct{ w, h int }{{140, 40}, {150, 42}, {160, 45}} {
			m.width = sz.w
			m.height = sz.h
			view := stripANSI(m.View())
			for _, want := range []string{"[0/1 STARVED]", "[1/1 OK]", "VERDICT", "BUDGET_STARVED"} {
				if !strings.Contains(view, want) {
					t.Fatalf("%dx%d view missing %q:\n%s", sz.w, sz.h, want, view)
				}
			}
		}
	})
}

func TestDossier_ZeroTruncationAndDeduplicatedEvents(t *testing.T) {
	t.Parallel()

	t.Run("deduplicates identical Karpenter events with (xN) suffix", func(t *testing.T) {
		t.Parallel()
		ts := time.Date(2026, 12, 6, 10, 15, 30, 0, time.UTC)
		events := []model.EventInfo{
			{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "Cannot disrupt node: PDB payments/ledger-pdb has 0 disruptions allowed"},
			{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "Cannot disrupt node: PDB payments/ledger-pdb has 0 disruptions allowed"},
			{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "Cannot disrupt node: PDB payments/ledger-pdb has 0 disruptions allowed"},
			{LastTimestamp: ts.Add(10 * time.Second), Reason: "Nominated", Message: "Pod nominated for scheduling"},
		}
		deduped := deduplicateEvents(events)
		if len(deduped) != 2 {
			t.Fatalf("expected 2 deduplicated events, got %d: %+v", len(deduped), deduped)
		}
		if deduped[0].count != 3 || deduped[1].count != 1 {
			t.Fatalf("unexpected dedup counts: %+v", deduped)
		}
	})

	t.Run("zero truncation on long budget, blocking pods, 2-line pod-packing, and deduped events", func(t *testing.T) {
		t.Parallel()
		ts := time.Date(2026, 12, 6, 10, 15, 30, 0, time.UTC)
		nc := analyzer.NodeCost{
			NodeName:          "ip-10-10-131-223.ec2.internal",
			NodePoolName:      "logs-pool",
			InstanceType:      "m8gd.2xlarge",
			CapacityType:      "spot",
			Zone:              "us-east-1a",
			HourlyUSD:         0.1540,
			MonthlyUSD:        112.42,
			BlockedSavingsUSD: 112.42,
			Verdict:           "BUDGET_LOCKED",
		}
		diag := &analyzer.NodeDiagnosis{
			NodeName:             nc.NodeName,
			NodeClaimName:        "logs-pool-abcde",
			State:                "Underutilized",
			ConsolidationPolicy:  "WhenEmptyOrUnderutilized",
			ConsolidateAfter:     "30s",
			HasUsage:             true,
			CPUUsedMillis:        950,
			CPURequestedMillis:   3300,
			CPULimitMillis:       6500,
			CPUAllocatableMillis: 8000,
			CPUUsedPct:           12,
			CPUUtilizationPct:    41,
			CPULimitPct:          81,
			MemUsedBytes:         12 * 1024 * 1024 * 1024,
			MemRequestedBytes:    20 * 1024 * 1024 * 1024,
			MemLimitBytes:        28 * 1024 * 1024 * 1024,
			MemAllocatableBytes:  32 * 1024 * 1024 * 1024,
			MemUsedPct:           38,
			MemUtilizationPct:    63,
			MemLimitPct:          88,
			Budget: &analyzer.BudgetEvaluation{
				Summary: "0/0 configured",
				Reason:  "disruption disabled by budget",
				Locked:  true,
			},
			PodBlockers: []analyzer.PodBlocker{
				{
					Namespace: "ingest",
					PodName:   "logs-consumer-748b58d8c9-2lkhk",
					Reasons:   []string{"PDB ingest/logs-consumer-pdb allows 0 disruptions"},
				},
			},
			Events: []model.EventInfo{
				{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "disruption disabled by budget"},
				{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "disruption disabled by budget"},
			},
		}
		pods := []PodPackingInfo{
			{
				Namespace:      "ingest",
				Name:           "logs-consumer-748b58d8c9-2lkhk",
				CPUMillis:      500,
				MemoryBytes:    1024 * 1024 * 1024,
				CPUUsedMillis:  120,
				MemUsedBytes:   512 * 1024 * 1024,
				HasUsage:       true,
				CPULimitMillis: 1000,
				MemLimitBytes:  2 * 1024 * 1024 * 1024,
				CPUPct:         10,
				MemPct:         8,
				Blocking:       true,
				BlockReason:    "PDB ingest/logs-consumer-pdb",
			},
		}

		overviewRaw := formatNodeInspectorView(nc, diag, pods, dossierTabOverview, false, 58, false)
		overviewWrapped := wrapLines(overviewRaw, 58)
		overviewFull := stripANSI(strings.Join(overviewWrapped, "\n"))

		for _, want := range []string{
			"disruption disabled",
			"by budget",
			"[LOCKED]",
			"ingest/logs-consumer-748b58d8c9-2lkhk",
			"[BLOCKING]",
			"(x2)",
			"karplens why ip-10-10-131-223.ec2.internal",
		} {
			if !strings.Contains(overviewFull, want) {
				t.Fatalf("overview missing %q:\n%s", want, overviewFull)
			}
		}

		// BLOCKERS must appear ABOVE POD PACKING bar.
		blockerIdx := strings.Index(overviewFull, "BLOCKERS")
		packIdx := strings.Index(overviewFull, "POD PACKING")
		if blockerIdx < 0 || packIdx < 0 || blockerIdx > packIdx {
			t.Fatalf("expected BLOCKERS above POD PACKING (blocker=%d pack=%d):\n%s", blockerIdx, packIdx, overviewFull)
		}

		for _, line := range overviewWrapped {
			if w := lipgloss.Width(line); w > 58 {
				t.Fatalf("wrapped overview line exceeds innerW 58 (%d): %q", w, stripANSI(line))
			}
		}

		// Pods sub-tab shows full 2-line CPU/MEM triplets with zero truncation and millicores.
		podsRaw := formatNodeInspectorView(nc, diag, pods, dossierTabPods, false, 58, false)
		podsWrapped := wrapLines(podsRaw, 58)
		podsFull := stripANSI(strings.Join(podsWrapped, "\n"))
		if strings.Contains(podsFull, "…") {
			t.Fatalf("pods sub-tab must not truncate with ellipsis:\n%s", podsFull)
		}
		for _, want := range []string{
			"ingest/logs-consumer-748b58d8c9-2lkhk",
			"[BLOCKING]",
			"CPU 120m/500m/1000m · MEM 512Mi/1.0Gi/2.0Gi",
		} {
			if !strings.Contains(podsFull, want) {
				t.Fatalf("pods tab missing %q:\n%s", want, podsFull)
			}
		}

		// Events sub-tab shows deduplicated events and karplens fix hints.
		eventsRaw := formatNodeInspectorView(nc, diag, pods, dossierTabEvents, false, 58, false)
		eventsFull := stripANSI(eventsRaw)
		for _, want := range []string{
			"Recent Karpenter Events:",
			"(x2)",
			"Read-only Fix Hints:",
			"kubectl describe node ip-10-10-131-223.ec2.internal",
			"karplens why ip-10-10-131-223.ec2.internal",
		} {
			if !strings.Contains(eventsFull, want) {
				t.Fatalf("events tab missing %q:\n%s", want, eventsFull)
			}
		}
	})

	t.Run("Drift and Doctor tables dynamically widen REASON and TITLE columns", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			Drift: &analyzer.DriftReport{
				TotalDrifted: 1,
				Entries: []analyzer.DriftEntry{
					{
						NodeName:       "ip-10-10-131-223.ec2.internal",
						NodePoolName:   "default",
						DriftReason:    "AMIDrift+SecurityGroupDrift",
						RotationStatus: "READY_TO_ROTATE",
					},
				},
			},
			Doctor: &analyzer.DoctorReport{
				Checks: []analyzer.DoctorCheck{
					{
						ID:       "KARP003",
						Severity: analyzer.SeverityWarn,
						Title:    "Zero-Disruption PodDisruptionBudget",
						Message:  "2 PDBs block consolidation across default pool",
					},
				},
			},
		}
		m := NewModel(ModelOptions{Bundle: b, Demo: true})

		_, driftRows := m.buildDriftTable(96, 0)
		if len(driftRows) != 1 || !strings.Contains(driftRows[0], "AMIDrift+SecurityGroupDrift") {
			t.Fatalf("expected untruncated drift REASON at wide innerW, got: %v", driftRows)
		}

		// At tighter innerW (e.g. 74 cols on a 150-col terminal), AWS .ec2.internal suffix is stripped cleanly.
		_, tightDriftRows := m.buildDriftTable(74, 0)
		if len(tightDriftRows) != 1 || !strings.Contains(tightDriftRows[0], "ip-10-10-131-223") || strings.Contains(tightDriftRows[0], ".ec2.int") {
			t.Fatalf("expected clean shortened node name in drift table at innerW=74, got: %v", tightDriftRows)
		}

		_, doctorRows := m.buildDoctorTable(96, 0)
		if len(doctorRows) != 1 || !strings.Contains(doctorRows[0], "Zero-Disruption PodDisruptionBudget") {
			t.Fatalf("expected untruncated doctor TITLE at wide innerW, got: %v", doctorRows)
		}
	})
}

func optionCTestBundle() *SnapshotBundle {
	ts := time.Date(2026, 12, 6, 12, 10, 10, 0, time.UTC)
	nodeName := "ip-10-10-139-102.ec2.internal"
	return &SnapshotBundle{
		Context: "prod-eks",
		Cost: &analyzer.CostReport{
			TotalNodes:        1,
			SpotNodes:         1,
			SpotPct:           100,
			TotalMonthlyUSD:   108.55,
			BlockedMonthlyUSD: 108.55,
			Nodes: []analyzer.NodeCost{
				{
					NodeName:          nodeName,
					NodePoolName:      "spot",
					InstanceType:      "m8gd.2xlarge",
					CapacityType:      "spot",
					Zone:              "us-east-1b",
					HourlyUSD:         0.1487,
					MonthlyUSD:        108.55,
					BlockedSavingsUSD: 108.55,
					CPUUtilizationPct: 60,
					MemUtilizationPct: 40,
					Verdict:           "BLOCKED",
				},
			},
		},
		NodeDiags: map[string]*analyzer.NodeDiagnosis{
			nodeName: {
				NodeName:             nodeName,
				NodeClaimName:        "spot-xyz99",
				State:                "Underutilized",
				ConsolidationPolicy:  "WhenEmptyOrUnderutilized",
				ConsolidateAfter:     "5m",
				HasUsage:             true,
				CPUUsedMillis:        1000,
				CPURequestedMillis:   4800,
				CPULimitMillis:       8000,
				CPUAllocatableMillis: 8000,
				CPUUsedPct:           13,
				CPUUtilizationPct:    60,
				CPULimitPct:          100,
				MemUsedBytes:         8 * 1024 * 1024 * 1024,
				MemRequestedBytes:    12 * 1024 * 1024 * 1024,
				MemLimitBytes:        20 * 1024 * 1024 * 1024,
				MemAllocatableBytes:  32 * 1024 * 1024 * 1024,
				MemUsedPct:           25,
				MemUtilizationPct:    38,
				MemLimitPct:          63,
				Budget: &analyzer.BudgetEvaluation{
					Summary: "1/1 allowed",
					Reason:  "10% of 10 nodes",
				},
				PodBlockers: []analyzer.PodBlocker{
					{
						Namespace: "ingest",
						PodName:   "blocker-pod-0",
						Reasons:   []string{"PDB ingest/blocker-pdb allows 0 disruptions"},
					},
				},
				Events: []model.EventInfo{
					{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "PDB ingest/blocker-pdb has 0 disruptions allowed"},
					{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "PDB ingest/blocker-pdb has 0 disruptions allowed"},
					{LastTimestamp: ts.Add(30 * time.Second), Reason: "Unconsolidatable", Message: "SpotToSpotConsolidation is disabled"},
				},
			},
		},
		NodePods: map[string][]PodPackingInfo{
			nodeName: {
				// Deliberately unsorted to verify sortPodsForDossier:
				{Namespace: "kube-system", Name: "aws-node-1", CPUMillis: 100, MemoryBytes: 128 * 1024 * 1024, CPUPct: 2, MemPct: 1, IsDaemonSet: true},
				{Namespace: "kube-system", Name: "kube-proxy-1", CPUMillis: 100, MemoryBytes: 64 * 1024 * 1024, CPUPct: 1, MemPct: 1, IsDaemonSet: true},
				{Namespace: "ingest", Name: "light-worker-1", CPUMillis: 200, MemoryBytes: 256 * 1024 * 1024, CPUPct: 3, MemPct: 2},
				{Namespace: "ingest", Name: "heavy-consumer-1", CPUMillis: 1500, MemoryBytes: 4 * 1024 * 1024 * 1024, CPUUsedMillis: 900, MemUsedBytes: 3 * 1024 * 1024 * 1024, HasUsage: true, CPULimitMillis: 2000, MemLimitBytes: 6 * 1024 * 1024 * 1024, CPUPct: 19, MemPct: 13},
				{Namespace: "ingest", Name: "medium-consumer-2", CPUMillis: 800, MemoryBytes: 1024 * 1024 * 1024, CPUPct: 10, MemPct: 8},
				{Namespace: "ingest", Name: "blocker-pod-0", CPUMillis: 500, MemoryBytes: 512 * 1024 * 1024, CPUPct: 6, MemPct: 4, Blocking: true, BlockReason: "PDB ingest/blocker-pdb"},
			},
		},
	}
}

func TestDossier_OptionCSubTabsDaemonSetsAndUnwind(t *testing.T) {
	t.Parallel()

	t.Run("brackets cycle Overview <-> Pods <-> Events from both FocusMain and FocusDossier", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: optionCTestBundle(), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		if m.focus != FocusMain || m.dossierTab != dossierTabOverview {
			t.Fatalf("expected initial FocusMain + Overview, got focus=%v tab=%v", m.focus, m.dossierTab)
		}

		// From FocusMain: ] cycles Overview -> Pods -> Events -> Overview.
		m.inspectorScroll = 4
		m, _ = sendKey(m, "]")
		if m.dossierTab != dossierTabPods || m.inspectorScroll != 0 {
			t.Fatalf("expected dossierTabPods + scroll reset, got tab=%v scroll=%d", m.dossierTab, m.inspectorScroll)
		}
		if !strings.Contains(m.View(), "[Pods(6)]") {
			t.Fatalf("expected active [Pods(6)] sub-tab header:\n%s", m.View())
		}

		m, _ = sendKey(m, "]")
		if m.dossierTab != dossierTabEvents {
			t.Fatalf("expected dossierTabEvents, got %v", m.dossierTab)
		}
		if !strings.Contains(m.View(), "[Events(2)]") {
			t.Fatalf("expected active [Events(2)] sub-tab header:\n%s", m.View())
		}

		m, _ = sendKey(m, "]")
		if m.dossierTab != dossierTabOverview {
			t.Fatalf("expected wrap to dossierTabOverview, got %v", m.dossierTab)
		}

		// From FocusDossier: [ cycles backwards Overview -> Events -> Pods.
		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier, got %v", m.focus)
		}
		m, _ = sendKey(m, "[")
		if m.dossierTab != dossierTabEvents {
			t.Fatalf("expected dossierTabEvents after [, got %v", m.dossierTab)
		}
		m, _ = sendKey(m, "[")
		if m.dossierTab != dossierTabPods {
			t.Fatalf("expected dossierTabPods after second [, got %v", m.dossierTab)
		}
	})

	t.Run("Overview stays compact with Top 3 pods, +N more hint, latest event, and karplens hint", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: optionCTestBundle(), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 42})
		m = updated.(Model)

		view := stripANSI(m.View())
		for _, want := range []string{
			"[Overview]",
			"Pods(6)",
			"Events(2)",
			"[z:zoom]",
			"ip-10-10-139-102",
			"● BLOCKED",
			"RESOURCES",
			"CONSOLIDATION",
			"BLOCKERS",
			"POD PACKING",
			"blocker-pod-0",
			"heavy-consumer-1",
			"medium-consumer-2",
			"+1 more app",
			"2 DS hidden",
			"LATEST EVENT",
			"+1 more · ] Events",
			"Unconsolidatable:",
			"SpotToSpotConsolidation is disabled",
			"RUN",
			"$ karplens why ip-10-10-139-102.ec2.internal",
		} {
			if !strings.Contains(view, want) {
				t.Fatalf("Overview view missing %q:\n%s", want, view)
			}
		}
		if strings.Contains(view, "light-worker-1") || strings.Contains(view, "aws-node-1") {
			t.Fatalf("Overview should only show Top 3 pods, not 4th+ pods:\n%s", view)
		}
		if strings.Contains(view, "kubectl karpenter") {
			t.Fatalf("Overview must not contain legacy 'kubectl karpenter' string")
		}
		if m.dossierMaxScroll() != 0 {
			t.Fatalf("expected Overview to fit with zero scroll at 160x42, got maxScroll=%d", m.dossierMaxScroll())
		}
	})

	t.Run("Pods(N) sorts blockers first, collapses DaemonSets by default, and d toggles visibility", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: optionCTestBundle(), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		m, _ = sendKey(m, "]") // Pods(6)
		if m.showDaemonSets {
			t.Fatalf("expected showDaemonSets=false by default")
		}

		collapsedView := stripANSI(m.View())
		blockerIdx := strings.Index(collapsedView, "ingest/blocker-pod-0")
		heavyIdx := strings.Index(collapsedView, "ingest/heavy-consumer-1")
		lightIdx := strings.Index(collapsedView, "ingest/light-worker-1")
		if blockerIdx < 0 || heavyIdx < 0 || lightIdx < 0 || !(blockerIdx < heavyIdx && heavyIdx < lightIdx) {
			t.Fatalf("expected blocker < heavy < light ordering in Pods tab:\n%s", collapsedView)
		}
		if !strings.Contains(collapsedView, "▸ [2 DaemonSet pods collapsed — 'd' to show]") {
			t.Fatalf("expected collapsed DaemonSet banner:\n%s", collapsedView)
		}
		if strings.Contains(collapsedView, "kube-system/aws-node-1") {
			t.Fatalf("expected DaemonSet pods hidden while collapsed:\n%s", collapsedView)
		}

		// Press 'd' to expand DaemonSet pods.
		m, _ = sendKey(m, "d")
		if !m.showDaemonSets {
			t.Fatalf("expected showDaemonSets=true after 'd'")
		}
		expandedView := stripANSI(m.View())
		for _, want := range []string{
			"▾ [2 DaemonSet pods — 'd' to hide]",
			"kube-system/aws-node-1",
			"kube-system/kube-proxy-1",
			"[DS]",
		} {
			if !strings.Contains(expandedView, want) {
				t.Fatalf("expanded Pods tab missing %q:\n%s", want, expandedView)
			}
		}

		// Press 'd' again to collapse.
		m, _ = sendKey(m, "d")
		if m.showDaemonSets {
			t.Fatalf("expected showDaemonSets=false after second 'd'")
		}
	})

	t.Run("d on Overview switches to Pods with DaemonSets shown, then d toggles off", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: optionCTestBundle(), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		if m.activeTab != TabNodes || m.dossierTab != dossierTabOverview || m.showDaemonSets {
			t.Fatalf("expected initial TabNodes + Overview + showDaemonSets=false, got tab=%v dossierTab=%v ds=%t",
				m.activeTab, m.dossierTab, m.showDaemonSets)
		}

		// Pressing 'd' while on Overview switches immediately to Pods(N) with DaemonSets expanded and scroll reset.
		m.inspectorScroll = 3
		m, _ = sendKey(m, "d")
		if m.dossierTab != dossierTabPods || !m.showDaemonSets || m.inspectorScroll != 0 {
			t.Fatalf("expected d on Overview -> Pods + showDaemonSets=true + scroll=0, got tab=%v ds=%t scroll=%d",
				m.dossierTab, m.showDaemonSets, m.inspectorScroll)
		}
		expandedView := stripANSI(m.View())
		for _, want := range []string{
			"[Pods(6)]",
			"▾ [2 DaemonSet pods — 'd' to hide]",
			"kube-system/aws-node-1",
		} {
			if !strings.Contains(expandedView, want) {
				t.Fatalf("expected %q in view after pressing d on Overview:\n%s", want, expandedView)
			}
		}

		// Pressing 'd' again while on Pods toggles showDaemonSets back to false.
		m, _ = sendKey(m, "d")
		if m.dossierTab != dossierTabPods || m.showDaemonSets {
			t.Fatalf("expected second d on Pods -> stay on Pods + showDaemonSets=false, got tab=%v ds=%t",
				m.dossierTab, m.showDaemonSets)
		}

		// Guard: 'd' must NOT switch from Overview when showing JSON or Pool Dossier.
		m.dossierTab = dossierTabOverview
		m.showJSON = true
		m, _ = sendKey(m, "d")
		if m.dossierTab != dossierTabOverview {
			t.Fatalf("expected d in JSON view to stay on Overview, got %v", m.dossierTab)
		}

		poolModel := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updatedPool, _ := poolModel.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		poolModel = updatedPool.(Model)
		poolModel.focus = FocusSidebar
		poolModel.sidebarCursor = 1
		if !poolModel.showingPoolDossier() {
			t.Fatalf("expected showingPoolDossier()=true when FocusSidebar + sidebarCursor=1")
		}
		poolModel, _ = sendKey(poolModel, "d")
		if poolModel.dossierTab != dossierTabOverview || poolModel.showDaemonSets {
			t.Fatalf("expected d on Pool Dossier to stay on Overview + ds=false, got tab=%v ds=%t",
				poolModel.dossierTab, poolModel.showDaemonSets)
		}
	})

	t.Run("z zooms Pods(N) into wide k9s-grade table and Esc progressively unwinds", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: optionCTestBundle(), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		// Set an active filter first so we can verify full Esc progressive unwind.
		m.filterText = "spot"
		m, _ = sendKey(m, "]") // Pods(6)
		m, _ = sendKey(m, "l") // FocusDossier
		m, _ = sendKey(m, "z") // Zoom Dossier fullscreen

		if !m.dossierZoom || m.focus != FocusDossier {
			t.Fatalf("expected dossierZoom=true + FocusDossier, got zoom=%v focus=%v", m.dossierZoom, m.focus)
		}
		zoomedCollapsed := stripANSI(m.View())
		for _, want := range []string{
			"[2:Pods(6)]",
			"[←/→:tab  z/Esc:back]",
			"POD",
			"CPU (U/R/L)",
			"MEM (U/R/L)",
			"SHARE",
			"STATUS",
			"ingest/blocker-pod-0",
			"▸ [2 DaemonSet pods collapsed — 'd' to show]",
			"[/]:sub-tab",
			"d:ds",
		} {
			if !strings.Contains(zoomedCollapsed, want) {
				t.Fatalf("zoomed Pods view missing %q:\n%s", want, zoomedCollapsed)
			}
		}
		if strings.Contains(zoomedCollapsed, "kube-system/aws-node-1") {
			t.Fatalf("expected DaemonSet pods collapsed in zoomed table by default")
		}

		// Toggle 'd' inside zoomed Pods table to show DaemonSets.
		m, _ = sendKey(m, "d")
		zoomedExpanded := stripANSI(m.View())
		if !strings.Contains(zoomedExpanded, "▾ [2 DaemonSet pods — 'd' to hide]") ||
			!strings.Contains(zoomedExpanded, "kube-system/aws-node-1") {
			t.Fatalf("expected expanded DaemonSet rows in zoomed table:\n%s", zoomedExpanded)
		}

		// Progressive Esc unwind:
		// 1) zoomed -> unzoom (remains FocusDossier)
		m, _ = sendKey(m, "esc")
		if m.dossierZoom || m.focus != FocusDossier || m.filterText != "spot" {
			t.Fatalf("Esc #1 should unzoom only: zoom=%v focus=%v filter=%q", m.dossierZoom, m.focus, m.filterText)
		}
		// 2) FocusDossier -> FocusMain (filter still intact)
		m, _ = sendKey(m, "esc")
		if m.focus != FocusMain || m.filterText != "spot" {
			t.Fatalf("Esc #2 should return to FocusMain: focus=%v filter=%q", m.focus, m.filterText)
		}
		// 3) active filter -> clear filter
		m, _ = sendKey(m, "esc")
		if m.filterText != "" {
			t.Fatalf("Esc #3 should clear filterText, got %q", m.filterText)
		}
	})

	t.Run("help overlay and footer advertise sub-tabs, d:ds, z:zoom, and karplens", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: optionCTestBundle(), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		footerView := stripANSI(m.View())
		for _, want := range []string{"[/]:sub-tab", "d:ds", "z:zoom"} {
			if !strings.Contains(footerView, want) {
				t.Fatalf("footer missing %q:\n%s", want, footerView)
			}
		}

		m, _ = sendKey(m, "?")
		helpView := stripANSI(m.View())
		for _, want := range []string{
			"Cycle Dossier sub-tabs",
			"Toggle DaemonSet pods",
			"Unzoom → close JSON → unfocus Dossier",
		} {
			if !strings.Contains(helpView, want) {
				t.Fatalf("help overlay missing %q:\n%s", want, helpView)
			}
		}
		if strings.Contains(helpView, "kubectl karpenter") {
			t.Fatalf("help overlay must not contain 'kubectl karpenter'")
		}
	})
}

func TestLiveClusterBugfixes_VerdictWidthZoomSubTabsOverviewAndDebugLog(t *testing.T) {
	t.Parallel()

	t.Run("145-col and 160-col views show full VERDICT with no BL cutoff and exact height", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			Context: "us-east-1-prod",
			Cost: &analyzer.CostReport{
				TotalNodes:        3,
				SpotNodes:         1,
				SpotPct:           33.3,
				TotalMonthlyUSD:   950.00,
				BlockedMonthlyUSD: 320.00,
				Nodes: []analyzer.NodeCost{
					{
						NodeName:          "ip-10-10-131-223.ec2.internal",
						NodePoolName:      "clickhouse",
						InstanceType:      "r6i.2xlarge",
						CapacityType:      "on-demand",
						Zone:              "us-east-1a",
						MonthlyUSD:        450.00,
						BlockedSavingsUSD: 0,
						CPUUtilizationPct: 48,
						MemUtilizationPct: 62,
						Verdict:           "HEALTHY",
					},
					{
						NodeName:          "ip-10-10-131-224.ec2.internal",
						NodePoolName:      "default",
						InstanceType:      "c6i.2xlarge",
						CapacityType:      "spot",
						Zone:              "us-east-1b",
						MonthlyUSD:        180.00,
						BlockedSavingsUSD: 180.00,
						CPUUtilizationPct: 12,
						MemUtilizationPct: 18,
						Verdict:           "BLOCKED",
					},
					{
						NodeName:          "ip-10-10-131-225.ec2.internal",
						NodePoolName:      "default",
						InstanceType:      "m6i.2xlarge",
						CapacityType:      "on-demand",
						Zone:              "us-east-1c",
						MonthlyUSD:        320.00,
						BlockedSavingsUSD: 140.00,
						CPUUtilizationPct: 22,
						MemUtilizationPct: 25,
						Verdict:           "BUDGET_LOCKED",
					},
				},
			},
			NodePools: []NodePoolSummary{
				{Name: "clickhouse", NodeCount: 1, MonthlyUSD: 450, Ready: true},
				{Name: "default", NodeCount: 2, MonthlyUSD: 500, BlockedMonthlyUSD: 320, Ready: true},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{},
			NodePods:  map[string][]PodPackingInfo{},
		}

		for _, sz := range []struct{ w, h int }{
			{140, 40},
			{145, 38},
			{160, 40},
			{100, 22},
			{72, 24},
		} {
			m := NewModel(ModelOptions{Bundle: b, Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)
			view := stripANSI(m.View())

			if gotH := lipgloss.Height(view); gotH > sz.h {
				t.Fatalf("%dx%d: rendered height %d exceeds terminal height %d", sz.w, sz.h, gotH, sz.h)
			}
			if sz.w >= 140 {
				for _, want := range []string{"VERDICT", "HEALTHY", "BLOCKED", "BUDGET_LOCKED"} {
					if !strings.Contains(view, want) {
						t.Fatalf("%dx%d: Center pane missing %q:\n%s", sz.w, sz.h, want, view)
					}
				}
				if sz.w >= 145 && !strings.Contains(view, "ip-10-10-131-223") {
					t.Fatalf("%dx%d: expected full node IP without truncation:\n%s", sz.w, sz.h, view)
				}
				if strings.Contains(view, "BL…") {
					t.Fatalf("%dx%d: Center pane must not cut off BLOCKED as BL…:\n%s", sz.w, sz.h, view)
				}
			}
		}
	})

	t.Run("Overview Top Pods hides DaemonSets when app pods exist and falls back when 0 app pods", func(t *testing.T) {
		t.Parallel()
		// Matches live clickhouse node: 1 app pod + 4 DaemonSet pods.
		podsWithApp := []PodPackingInfo{
			{Namespace: "ingest", Name: "chi-ingest-shard-1-0-0", CPUMillis: 4000, MemoryBytes: 16 * 1024 * 1024 * 1024, CPUPct: 50, MemPct: 50},
			{Namespace: "kube-system", Name: "kube-proxy-abc", CPUMillis: 100, MemoryBytes: 64 * 1024 * 1024, CPUPct: 2, MemPct: 1, IsDaemonSet: true},
			{Namespace: "kube-system", Name: "aws-node-def", CPUMillis: 100, MemoryBytes: 128 * 1024 * 1024, CPUPct: 2, MemPct: 1, IsDaemonSet: true},
			{Namespace: "kube-system", Name: "ebs-csi-node-ghi", CPUMillis: 50, MemoryBytes: 64 * 1024 * 1024, CPUPct: 1, MemPct: 1, IsDaemonSet: true},
			{Namespace: "monitoring", Name: "node-exporter-jkl", CPUMillis: 50, MemoryBytes: 64 * 1024 * 1024, CPUPct: 1, MemPct: 1, IsDaemonSet: true},
		}
		out := stripANSI(renderOverviewPods(podsWithApp, 48))
		if !strings.Contains(out, "POD PACKING") || !strings.Contains(out, "4 DaemonSet pods hidden · press ] for Pods") {
			t.Fatalf("expected POD PACKING + 4 DS hidden footer, got:\n%s", out)
		}
		if !strings.Contains(out, "ingest/chi-ingest-shard-1-0-0") {
			t.Fatalf("expected app pod in Overview, got:\n%s", out)
		}
		for _, ds := range []string{"kube-proxy", "aws-node", "ebs-csi-node", "node-exporter"} {
			if strings.Contains(out, ds) {
				t.Fatalf("Overview must not show DaemonSet pod %q when app pods exist:\n%s", ds, out)
			}
		}

		// Node with 0 app pods + 2 DS pods falls back cleanly to DS pods.
		dsOnly := podsWithApp[1:3]
		outDS := stripANSI(renderOverviewPods(dsOnly, 48))
		if !strings.Contains(outDS, "POD PACKING") || !strings.Contains(outDS, "kube-proxy-abc") || !strings.Contains(outDS, "[DS]") {
			t.Fatalf("expected DS fallback when 0 app pods exist, got:\n%s", outDS)
		}
	})

	t.Run("Enter focus progression, z zoom round-trip, Pool zoom, and sub-tab view transitions", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		// Sidebar -> Enter -> Main -> Enter -> Dossier -> Enter -> Zoomed.
		m, _ = sendKey(m, "h")
		if m.focus != FocusSidebar {
			t.Fatalf("expected FocusSidebar, got %v", m.focus)
		}
		m, _ = sendKey(m, "enter")
		if m.focus != FocusMain {
			t.Fatalf("expected Enter in Sidebar -> FocusMain, got %v", m.focus)
		}
		m, _ = sendKey(m, "enter")
		if m.focus != FocusDossier || m.dossierZoom {
			t.Fatalf("expected Enter in Main -> FocusDossier (unzoomed), got focus=%v zoom=%t", m.focus, m.dossierZoom)
		}
		m, _ = sendKey(m, "enter")
		if !m.dossierZoom {
			t.Fatalf("expected Enter in Dossier -> zoomed")
		}
		// Unzoom via z returns to preZoomFocus (FocusDossier), then h returns to FocusMain.
		m, _ = sendKey(m, "z")
		if m.dossierZoom {
			t.Fatalf("expected z to unzoom")
		}
		m, _ = sendKey(m, "h")
		if m.focus != FocusMain {
			t.Fatalf("expected FocusMain, got %v", m.focus)
		}

		// z from FocusMain zooms Center table, and second z unzooms keeping FocusMain!
		m, _ = sendKey(m, "z")
		if !m.mainZoom || m.dossierZoom || m.focus != FocusMain {
			t.Fatalf("expected mainZoom + FocusMain, got mainZoom=%t dossierZoom=%t focus=%v", m.mainZoom, m.dossierZoom, m.focus)
		}
		m, _ = sendKey(m, "z")
		if m.mainZoom || m.dossierZoom || m.focus != FocusMain {
			t.Fatalf("expected second z to unzoom main keeping FocusMain, got mainZoom=%t dossierZoom=%t focus=%v", m.mainZoom, m.dossierZoom, m.focus)
		}

		// z from FocusSidebar on a specific pool zooms the Pool Dossier (not a Node Dossier!).
		m, _ = sendKey(m, "h")
		m, _ = sendKey(m, "j") // select pool "default"
		m, _ = sendKey(m, "z")
		if !m.dossierZoom || !m.zoomPool {
			t.Fatalf("expected zoomPool=true when zooming from Sidebar pool, got zoom=%t zoomPool=%t", m.dossierZoom, m.zoomPool)
		}
		poolZoomView := stripANSI(m.View())
		if !strings.Contains(poolZoomView, "Pool: default") || !strings.Contains(poolZoomView, "[z:unzoom]") {
			t.Fatalf("expected zoomed Pool Dossier for default:\n%s", poolZoomView)
		}
		m, _ = sendKey(m, "esc")
		if m.dossierZoom || m.focus != FocusSidebar {
			t.Fatalf("expected Esc from zoomed Pool Dossier to restore FocusSidebar, got zoom=%t focus=%v", m.dossierZoom, m.focus)
		}

		// Pressing ] from FocusSidebar switches to Node Dossier Pods and renders Pods content!
		m, _ = sendKey(m, "]")
		if m.dossierTab != dossierTabPods || m.focus != FocusMain {
			t.Fatalf("expected ] from pool sidebar to switch to Pods + FocusMain, got tab=%v focus=%v", m.dossierTab, m.focus)
		}
		podsView := stripANSI(m.View())
		if !strings.Contains(podsView, "[Pods(") || !strings.Contains(podsView, "CPU ") {
			t.Fatalf("expected Pods sub-tab view content:\n%s", podsView)
		}

		// Pressing ] again switches to Events and renders Recent Karpenter Events!
		m, _ = sendKey(m, "]")
		eventsView := stripANSI(m.View())
		if !strings.Contains(eventsView, "[Events(") || !strings.Contains(eventsView, "Recent Karpenter Events:") {
			t.Fatalf("expected Events sub-tab view content:\n%s", eventsView)
		}

		// Pressing J then [ exits JSON mode and shows Pods!
		m, _ = sendKey(m, "J")
		if !m.showJSON {
			t.Fatalf("expected showJSON=true after J")
		}
		m, _ = sendKey(m, "[")
		if m.showJSON || m.dossierTab != dossierTabPods {
			t.Fatalf("expected [ to exit JSON and select Pods, got showJSON=%t tab=%v", m.showJSON, m.dossierTab)
		}
	})

	t.Run("DebugLog hook receives structured resize, key, sub-tab, zoom, DS, and refresh events", func(t *testing.T) {
		t.Parallel()
		var logs []string
		m := NewModel(ModelOptions{
			Bundle: optionCTestBundle(),
			Demo:   true,
			DebugLog: func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			},
		})

		updated, _ := m.Update(tea.WindowSizeMsg{Width: 145, Height: 40})
		m = updated.(Model)
		m, _ = sendKey(m, "]")
		m, _ = sendKey(m, "d")
		m, _ = sendKey(m, "z") // zoom Center pane
		m, _ = sendKey(m, "z") // unzoom Center pane
		m, _ = sendKey(m, "l") // focus Dossier
		m, _ = sendKey(m, "z") // zoom Dossier
		updated, _ = m.Update(refreshResultMsg{bundle: optionCTestBundle(), duration: 42 * time.Millisecond})
		_ = updated.(Model)

		joined := strings.Join(logs, "\n")
		for _, want := range []string{
			"resize width=145 height=40 layout=3pane",
			"leftW=",
			"centerW=",
			"rightW=",
			`key="]"`,
			"dossierTab Overview -> Pods",
			"showDaemonSets false -> true",
			"zoom(main) false -> true tab=Nodes",
			"zoom(main) true -> false",
			"zoom false -> true",
			"refresh duration=42ms nodes=1 err=<nil>",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("DebugLog missing %q in:\n%s", want, joined)
			}
		}
	})
}

func assertFrameBounds(t *testing.T, label, view string, termW, termH int) string {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) > termH {
		t.Fatalf("[%s] vertical overflow at %dx%d: rendered %d lines > %d", label, termW, termH, len(lines), termH)
	}
	for i, ln := range lines {
		w := lipgloss.Width(ln)
		if w > termW {
			t.Fatalf("[%s] horizontal overflow at %dx%d on line %d: width %d > %d\nline=%q", label, termW, termH, i+1, w, termW, stripANSI(ln))
		}
	}
	return stripANSI(view)
}

func TestVisualAudit_AllTabsSubTabsModalsAcrossTerminalSizes(t *testing.T) {
	t.Parallel()

	sizes := []struct {
		name string
		w, h int
	}{
		{name: "120x35", w: 120, h: 35},
		{name: "145x42", w: 145, h: 42},
		{name: "190x50", w: 190, h: 50},
	}

	tabSpecs := []struct {
		key     string
		tab     Tab
		name    string
		headers []string
	}{
		{key: "1", tab: TabNodes, name: "1:Nodes", headers: []string{"NODE", "INSTANCE", "TYPE", "CPU%", "MEM%", "$/MO", "VERDICT"}},
		{key: "2", tab: TabPending, name: "2:Pending", headers: []string{"POD", "CPU", "MEM", "SUMMARY"}},
		{key: "3", tab: TabDrift, name: "3:Drift", headers: []string{"NODE", "POOL", "REASON", "ROTATION"}},
		{key: "4", tab: TabDoctor, name: "4:Doctor", headers: []string{"STATUS", "ID", "TITLE", "MESSAGE"}},
		{key: "5", tab: TabEvents, name: "5:Events", headers: []string{"CATEGORY", "REASON", "OBJECT", "COUNT", "AGE", "MESSAGE"}},
	}

	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			t.Parallel()
			b := demoBundle(t)
			m := NewModel(ModelOptions{Bundle: b, Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			// 1. Audit all 5 primary tabs.
			for _, ts := range tabSpecs {
				m, _ = sendKey(m, ts.key)
				if m.activeTab != ts.tab {
					t.Fatalf("key %q did not switch to %v (got %v)", ts.key, ts.tab, m.activeTab)
				}
				plain := assertFrameBounds(t, ts.name, m.View(), sz.w, sz.h)
				for _, hdr := range ts.headers {
					if !strings.Contains(plain, hdr) {
						t.Fatalf("[%s %s] missing header %q:\n%s", sz.name, ts.name, hdr, plain)
					}
				}
				if !strings.Contains(plain, "────────") {
					t.Fatalf("[%s %s] missing horizontal hairline beneath table header", sz.name, ts.name)
				}
				if !strings.Contains(plain, "5:Events(") {
					t.Fatalf("[%s %s] missing 5:Events tab in tab bar", sz.name, ts.name)
				}
				if ts.tab == TabNodes && strings.Contains(plain, "BL…") {
					t.Fatalf("[%s %s] VERDICT column cut off as 'BL…':\n%s", sz.name, ts.name, plain)
				}
			}

			// 2. Audit all 3 Dossier sub-tabs (Overview, Pods, Events) in normal and zoomed mode.
			m, _ = sendKey(m, "1")
			m, _ = sendKey(m, "l") // FocusDossier so 'z' zooms the Dossier
			for _, dTab := range []struct {
				name string
				want string
			}{
				{name: "Dossier:Overview", want: "[Overview]"},
				{name: "Dossier:Pods", want: "[Pods("},
				{name: "Dossier:Events", want: "[Events("},
			} {
				plain := assertFrameBounds(t, dTab.name, m.View(), sz.w, sz.h)
				if !strings.Contains(plain, dTab.want) {
					t.Fatalf("[%s %s] missing %q:\n%s", sz.name, dTab.name, dTab.want, plain)
				}

				// Zoomed mode ('z').
				m, _ = sendKey(m, "z")
				zoomPlain := assertFrameBounds(t, dTab.name+":Zoom", m.View(), sz.w, sz.h)
				if !strings.Contains(zoomPlain, "[←/→:tab  z/Esc:back]") {
					t.Fatalf("[%s %s:Zoom] missing [←/→:tab  z/Esc:back]", sz.name, dTab.name)
				}
				m, _ = sendKey(m, "z")

				// Advance to next Dossier sub-tab.
				m, _ = sendKey(m, "]")
			}

			// 3. Audit 'w' What-If Simulator modal.
			m, _ = sendKey(m, "w")
			simPlain := assertFrameBounds(t, "Modal:WhatIf", m.View(), sz.w, sz.h)
			if !strings.Contains(simPlain, "What-If Consolidation Savings Simulator") {
				t.Fatalf("[%s What-If] missing title", sz.name)
			}
			m, _ = sendKey(m, "esc")

			// 4. Audit '?' Help modal.
			m, _ = sendKey(m, "?")
			helpPlain := assertFrameBounds(t, "Modal:Help", m.View(), sz.w, sz.h)
			for _, want := range []string{"Navigation", "Dossier", "Views & Tools", "1-5 / Tab"} {
				if !strings.Contains(helpPlain, want) {
					t.Fatalf("[%s Help] missing %q:\n%s", sz.name, want, helpPlain)
				}
			}
			m, _ = sendKey(m, "esc")
		})
	}
}

func TestVisualPolish_EventsTabMidDrainEmptyStatesExpiryPhantomAndScrollCounter(t *testing.T) {
	t.Parallel()

	t.Run("5:Events tab displays events, mid-drain nodes, dossier context, and JSON/filter", func(t *testing.T) {
		t.Parallel()
		b := demoBundle(t)
		// Add a mid-drain node matching the first event object to exercise both Center + Dossier mid-drain views.
		firstNode := ""
		if len(b.Cost.Nodes) > 0 {
			firstNode = b.Cost.Nodes[0].NodeName
		}
		b.Events.MidDrainNodes = []analyzer.MidDrainNode{
			{
				NodeName:      firstNode,
				NodePoolName:  "default",
				InstanceType:  "m6i.xlarge",
				CapacityType:  "on-demand",
				RemainingPods: []string{"prod/payments-0", "prod/payments-1"},
			},
		}

		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 145, Height: 42})
		m = updated.(Model)

		// Cycle Tab 4 times from TabNodes -> TabEvents.
		for i := 0; i < 4; i++ {
			m, _ = sendKey(m, "tab")
		}
		if m.activeTab != TabEvents {
			t.Fatalf("expected TabEvents after 4 Tab presses, got %v", m.activeTab)
		}

		plain := assertFrameBounds(t, "Events+MidDrain", m.View(), 145, 42)
		for _, want := range []string{
			"CATEGORY", "REASON", "OBJECT", "COUNT", "AGE", "MESSAGE",
			"Mid-Drain Nodes (1):", "2 pods remaining",
			"EVENT MESSAGE", "RUN",
		} {
			if !strings.Contains(plain, want) {
				t.Fatalf("Events tab missing %q:\n%s", want, plain)
			}
		}

		// Filter on Events tab.
		m, _ = sendKey(m, "/")
		for _, r := range "failed" {
			m, _ = sendKey(m, string(r))
		}
		m, _ = sendKey(m, "enter")
		if m.eventsRowCount() == 0 {
			t.Fatalf("expected filtered events matching 'failed'")
		}
		m, _ = sendKey(m, "esc")

		// JSON toggle on Events tab.
		m, _ = sendKey(m, "J")
		jsonView := assertFrameBounds(t, "Events:JSON", m.View(), 145, 42)
		if !strings.Contains(jsonView, `"involvedObject"`) {
			t.Fatalf("expected JSON event payload, got:\n%s", jsonView)
		}
	})

	t.Run("empty state cards render cleanly across Pending, Drift, Doctor, and Events", func(t *testing.T) {
		t.Parallel()
		emptyBundle := &SnapshotBundle{
			CapturedAt: time.Now().UTC(),
			Context:    "clean-cluster",
			Cost:       &analyzer.CostReport{},
			Drift:      &analyzer.DriftReport{},
			Doctor:     &analyzer.DoctorReport{},
			Events:     analyzer.EventsReport{},
			NodeDiags:  map[string]*analyzer.NodeDiagnosis{},
			NodePods:   map[string][]PodPackingInfo{},
		}
		m := NewModel(ModelOptions{Bundle: emptyBundle, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 145, Height: 42})
		m = updated.(Model)

		cases := []struct {
			key  string
			want string
		}{
			{key: "2", want: "✓ All pods scheduled"},
			{key: "3", want: "✓ Zero drifted NodeClaims"},
			{key: "4", want: "✓ All Karpenter health checks passing"},
			{key: "5", want: "✓ No active Karpenter disruption, Spot, or capacity events"},
		}
		for _, tc := range cases {
			m, _ = sendKey(m, tc.key)
			plain := assertFrameBounds(t, "Empty:"+tc.key, m.View(), 145, 42)
			if !strings.Contains(plain, tc.want) {
				t.Fatalf("tab %s missing empty-state card %q:\n%s", tc.key, tc.want, plain)
			}
		}
	})

	t.Run("Right Dossier Overview surfaces Expires, Phantom, and section hairlines", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			CapturedAt: time.Now().UTC(),
			Context:    "prod",
			Cost: &analyzer.CostReport{
				TotalNodes:      1,
				TotalMonthlyUSD: 140.16,
				Nodes: []analyzer.NodeCost{
					{
						NodeName:          "ip-10-0-1-99.ec2.internal",
						NodePoolName:      "default",
						InstanceType:      "m6i.xlarge",
						CapacityType:      "on-demand",
						Zone:              "us-east-1a",
						MonthlyUSD:        140.16,
						CPUUtilizationPct: 75.0,
						MemUtilizationPct: 68.0,
						Verdict:           "BLOCKED",
					},
				},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{
				"ip-10-0-1-99.ec2.internal": {
					NodeName:           "ip-10-0-1-99.ec2.internal",
					NodePoolName:       "default",
					InstanceType:       "m6i.xlarge",
					CapacityType:       "on-demand",
					Zone:               "us-east-1a",
					Verdict:            "BLOCKED",
					CPUUtilizationPct:  75.0,
					MemUtilizationPct:  68.0,
					HasUsage:           true,
					CPUUsedPct:         8.0,
					MemUsedPct:         11.0,
					HasExpiry:          true,
					ExpiresIn:          5*time.Hour + 30*time.Minute,
					PhantomUtilization: true,
					PhantomSummary:     "Req 75% CPU / 68% Mem vs Used 8% CPU / 11% Mem",
				},
			},
			NodePods: map[string][]PodPackingInfo{},
		}

		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 145, Height: 42})
		m = updated.(Model)

		plain := assertFrameBounds(t, "Overview:Expiry+Phantom", m.View(), 145, 42)
		for _, want := range []string{
			"CONSOLIDATION",
			"Expires", "in 5h 30m",
			"Phantom", "Req 75% CPU",
			"RUN", "$ karplens why",
		} {
			if !strings.Contains(plain, want) {
				t.Fatalf("Overview missing %q:\n%s", want, plain)
			}
		}

		// Verify formatExpiryCountdown edge cases.
		if !strings.Contains(stripANSI(formatExpiryCountdown(0)), "EXPIRED") {
			t.Fatalf("expected EXPIRED for 0 duration")
		}
		if !strings.Contains(stripANSI(formatExpiryCountdown(30*time.Minute)), "in 30m") {
			t.Fatalf("expected 'in 30m' for 30m duration")
		}
		if !strings.Contains(stripANSI(formatExpiryCountdown(50*time.Hour)), "in 2d 2h") {
			t.Fatalf("expected 'in 2d 2h' for 50h duration")
		}
	})

	t.Run("Center table header shows scroll counter when rows exceed visible height", func(t *testing.T) {
		t.Parallel()
		nodes := make([]analyzer.NodeCost, 25)
		diags := make(map[string]*analyzer.NodeDiagnosis, 25)
		for i := range nodes {
			name := fmt.Sprintf("ip-10-0-1-%02d.ec2.internal", i+1)
			nodes[i] = analyzer.NodeCost{
				NodeName:          name,
				NodePoolName:      "default",
				InstanceType:      "m6i.large",
				CapacityType:      "spot",
				MonthlyUSD:        40.0,
				CPUUtilizationPct: 45.0,
				MemUtilizationPct: 50.0,
				Verdict:           "HEALTHY",
			}
			diags[name] = &analyzer.NodeDiagnosis{NodeName: name, Verdict: "HEALTHY"}
		}
		b := &SnapshotBundle{
			CapturedAt: time.Now().UTC(),
			Context:    "big-cluster",
			Cost:       &analyzer.CostReport{TotalNodes: 25, Nodes: nodes},
			NodeDiags:  diags,
			NodePods:   map[string][]PodPackingInfo{},
		}
		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 145, Height: 24})
		m = updated.(Model)

		topPlain := assertFrameBounds(t, "Scroll:Top", m.View(), 145, 24)
		if !strings.Contains(topPlain, "▼ 1/25") {
			t.Fatalf("expected '▼ 1/25' scroll counter at top:\n%s", topPlain)
		}

		// Jump to bottom -> should show ▲ 25/25.
		m, _ = sendKey(m, "G")
		botPlain := assertFrameBounds(t, "Scroll:Bot", m.View(), 145, 24)
		if !strings.Contains(botPlain, "▲ 25/25") {
			t.Fatalf("expected '▲ 25/25' scroll counter at bottom:\n%s", botPlain)
		}
	})
}

func TestZoomedAndFocusedDossierSubTabNavigation(t *testing.T) {
	t.Parallel()

	t.Run("zoomed Dossier switches sub-tabs with arrows, h/l, Tab/Shift+Tab, and 1/2/3", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		// Focus Dossier and zoom into Node Dossier (starts on Overview).
		m, _ = sendKey(m, "l")
		m, _ = sendKey(m, "z")
		if !m.dossierZoom || m.dossierTab != dossierTabOverview {
			t.Fatalf("expected zoomed Overview, got zoom=%t tab=%v", m.dossierZoom, m.dossierTab)
		}

		// Verify self-discoverable zoomed header.
		zoomPlain := stripANSI(m.View())
		for _, want := range []string{"[1:Overview]", "2:Pods(", "3:Events(", "[←/→:tab  z/Esc:back]"} {
			if !strings.Contains(zoomPlain, want) {
				t.Fatalf("zoomed header missing %q:\n%s", want, zoomPlain)
			}
		}

		// right -> Pods, l -> Events, tab -> Overview (all reset inspectorScroll).
		m.inspectorScroll = 5
		m, _ = sendKey(m, "right")
		if m.dossierTab != dossierTabPods || m.inspectorScroll != 0 || !m.dossierZoom {
			t.Fatalf("right: got tab=%v scroll=%d zoom=%t", m.dossierTab, m.inspectorScroll, m.dossierZoom)
		}
		m.inspectorScroll = 4
		m, _ = sendKey(m, "l")
		if m.dossierTab != dossierTabEvents || m.inspectorScroll != 0 || !m.dossierZoom {
			t.Fatalf("l: got tab=%v scroll=%d zoom=%t", m.dossierTab, m.inspectorScroll, m.dossierZoom)
		}
		m.inspectorScroll = 3
		m, _ = sendKey(m, "tab")
		if m.dossierTab != dossierTabOverview || m.inspectorScroll != 0 || !m.dossierZoom || m.activeTab != TabNodes {
			t.Fatalf("tab: got tab=%v scroll=%d zoom=%t activeTab=%v", m.dossierTab, m.inspectorScroll, m.dossierZoom, m.activeTab)
		}

		// left -> Events, h -> Pods, shift+tab -> Overview (all reset inspectorScroll).
		m.inspectorScroll = 5
		m, _ = sendKey(m, "left")
		if m.dossierTab != dossierTabEvents || m.inspectorScroll != 0 || !m.dossierZoom {
			t.Fatalf("left: got tab=%v scroll=%d zoom=%t", m.dossierTab, m.inspectorScroll, m.dossierZoom)
		}
		m.inspectorScroll = 4
		m, _ = sendKey(m, "h")
		if m.dossierTab != dossierTabPods || m.inspectorScroll != 0 || !m.dossierZoom {
			t.Fatalf("h: got tab=%v scroll=%d zoom=%t", m.dossierTab, m.inspectorScroll, m.dossierZoom)
		}
		m.inspectorScroll = 3
		m, _ = sendKey(m, "shift+tab")
		if m.dossierTab != dossierTabOverview || m.inspectorScroll != 0 || !m.dossierZoom || m.activeTab != TabNodes {
			t.Fatalf("shift+tab: got tab=%v scroll=%d zoom=%t activeTab=%v", m.dossierTab, m.inspectorScroll, m.dossierZoom, m.activeTab)
		}

		// 3 -> Events, 2 -> Pods, 1 -> Overview directly without exiting zoom.
		m.inspectorScroll = 6
		m, _ = sendKey(m, "3")
		if m.dossierTab != dossierTabEvents || m.inspectorScroll != 0 || !m.dossierZoom || m.activeTab != TabNodes {
			t.Fatalf("3: got tab=%v scroll=%d zoom=%t activeTab=%v", m.dossierTab, m.inspectorScroll, m.dossierZoom, m.activeTab)
		}
		m.inspectorScroll = 5
		m, _ = sendKey(m, "2")
		if m.dossierTab != dossierTabPods || m.inspectorScroll != 0 || !m.dossierZoom || m.activeTab != TabNodes {
			t.Fatalf("2: got tab=%v scroll=%d zoom=%t activeTab=%v", m.dossierTab, m.inspectorScroll, m.dossierZoom, m.activeTab)
		}
		m.inspectorScroll = 4
		m, _ = sendKey(m, "1")
		if m.dossierTab != dossierTabOverview || m.inspectorScroll != 0 || !m.dossierZoom || m.activeTab != TabNodes {
			t.Fatalf("1: got tab=%v scroll=%d zoom=%t activeTab=%v", m.dossierTab, m.inspectorScroll, m.dossierZoom, m.activeTab)
		}

		// Compact zoomed header on narrow inner width.
		compact := stripANSI(m.renderDossierSubTabHeader(true, 6, 2, 0, 0, 58))
		if !strings.Contains(compact, "[←/→ z/Esc:back]") {
			t.Fatalf("expected compact zoomed header tag on narrow width, got %q", compact)
		}
	})

	t.Run("3-pane FocusDossier advances sub-tabs on right/l and returns to FocusMain on left/h", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		// Move focus from FocusMain -> FocusDossier.
		m, _ = sendKey(m, "right")
		if m.focus != FocusDossier || m.dossierZoom || m.dossierTab != dossierTabOverview {
			t.Fatalf("expected unzoomed FocusDossier Overview, got focus=%v zoom=%t tab=%v", m.focus, m.dossierZoom, m.dossierTab)
		}

		// right at rightmost pane advances Overview -> Pods.
		m.inspectorScroll = 4
		m, _ = sendKey(m, "right")
		if m.focus != FocusDossier || m.dossierTab != dossierTabPods || m.inspectorScroll != 0 {
			t.Fatalf("right in FocusDossier: got focus=%v tab=%v scroll=%d", m.focus, m.dossierTab, m.inspectorScroll)
		}

		// l advances Pods -> Events.
		m.inspectorScroll = 3
		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier || m.dossierTab != dossierTabEvents || m.inspectorScroll != 0 {
			t.Fatalf("l in FocusDossier: got focus=%v tab=%v scroll=%d", m.focus, m.dossierTab, m.inspectorScroll)
		}

		// right wraps Events -> Overview.
		m, _ = sendKey(m, "right")
		if m.focus != FocusDossier || m.dossierTab != dossierTabOverview {
			t.Fatalf("right wrap in FocusDossier: got focus=%v tab=%v", m.focus, m.dossierTab)
		}

		// left moves back to FocusMain.
		m, _ = sendKey(m, "left")
		if m.focus != FocusMain {
			t.Fatalf("expected FocusMain after left from FocusDossier, got %v", m.focus)
		}

		// Focus Dossier again and verify h also returns to FocusMain.
		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier after l from FocusMain, got %v", m.focus)
		}
		m, _ = sendKey(m, "h")
		if m.focus != FocusMain {
			t.Fatalf("expected FocusMain after h from FocusDossier, got %v", m.focus)
		}
	})
}

func TestTopRibbon_ExecutiveTelemetryAndWidths(t *testing.T) {
	t.Parallel()

	t.Run("formatContextLabel parses AWS EKS ARNs and preserves plain contexts", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name   string
			ctx    string
			maxLen int
			want   string
		}{
			{
				name:   "AWS EKS ARN formatted as name (region)",
				ctx:    "arn:aws:eks:us-east-1:123456789012:cluster/prod-eks",
				maxLen: 48,
				want:   "prod-eks (us-east-1)",
			},
			{
				name:   "plain cluster name untruncated",
				ctx:    "prod-eks-east-01",
				maxLen: 36,
				want:   "prod-eks-east-01",
			},
			{
				name:   "empty context falls back to cluster",
				ctx:    "   ",
				maxLen: 20,
				want:   "cluster",
			},
			{
				name:   "narrow maxLen truncates gracefully",
				ctx:    "prod-eks-east-01",
				maxLen: 12,
				want:   "prod-eks-ea…",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got := formatContextLabel(tc.ctx, tc.maxLen)
				if got != tc.want {
					t.Fatalf("formatContextLabel(%q, %d) = %q, want %q", tc.ctx, tc.maxLen, got, tc.want)
				}
			})
		}
	})

	t.Run("full prod-eks-east-01 context untruncated at 150 and 192 cols with right-aligned status pill", func(t *testing.T) {
		t.Parallel()

		b := demoBundle(t)
		b.Context = "prod-eks-east-01"
		b.HasClusterUsage = true
		b.ClusterCPUPct = 66
		b.ClusterCPUUsedPct = 18
		b.ClusterMemPct = 64
		b.ClusterMemUsedPct = 52
		b.Cost.SpotPct = 23
		b.Cost.TotalMonthlyUSD = 1294
		b.Cost.BlockedMonthlyUSD = 0

		for _, termW := range []int{120, 150, 192} {
			m := NewModel(ModelOptions{
				Bundle:    b,
				Demo:      false,
				Interval:  15 * time.Second,
				RefreshFn: func(context.Context) (*SnapshotBundle, error) { return b, nil },
			})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: termW, Height: 40})
			m = updated.(Model)

			ribbon := m.renderCapacityRibbon(termW)
			if w := lipgloss.Width(ribbon); w > termW {
				t.Fatalf("termW=%d: ribbon width %d exceeds termW\n%s", termW, w, ribbon)
			}
			for _, line := range strings.Split(ribbon, "\n") {
				if lw := lipgloss.Width(line); lw > termW {
					t.Fatalf("termW=%d: ribbon line width %d exceeds termW: %q", termW, lw, line)
				}
			}

			plain := stripANSI(ribbon)
			if termW >= 150 && !strings.Contains(plain, "prod-eks-east-01") {
				t.Fatalf("termW=%d: expected full untruncated context 'prod-eks-east-01':\n%s", termW, plain)
			}
			if !strings.Contains(plain, "● LIVE 15s") {
				t.Fatalf("termW=%d: expected right-aligned status pill '● LIVE 15s':\n%s", termW, plain)
			}
			if !strings.Contains(plain, "$0/mo") {
				t.Fatalf("termW=%d: expected Trapped '$0/mo':\n%s", termW, plain)
			}

			// Verify status pill is pinned flush to the right inner border.
			lines := strings.Split(plain, "\n")
			if len(lines) != 3 {
				t.Fatalf("termW=%d: expected 3-line single-row ribbon box, got %d lines:\n%s", termW, len(lines), plain)
			}
			if !strings.HasSuffix(lines[1], "● LIVE 15s │") {
				t.Fatalf("termW=%d: expected status pill pinned flush to right edge, got line:\n%q", termW, lines[1])
			}

			if termW >= 155 {
				for _, want := range []string{"18% used (66% req)", "52% used (64% req)", "23% Spot · 77% OD", "Spend $1,294/mo"} {
					if !strings.Contains(plain, want) {
						t.Fatalf("termW=%d: expected %q in wide ribbon:\n%s", termW, want, plain)
					}
				}
			} else {
				for _, want := range []string{"18%u·66%r", "52%u·64%r"} {
					if !strings.Contains(plain, want) {
						t.Fatalf("termW=%d: expected %q in medium ribbon:\n%s", termW, want, plain)
					}
				}
			}
		}
	})

	t.Run("AWS EKS ARN context, no-usage fallback, and all status pill states", func(t *testing.T) {
		t.Parallel()

		b := demoBundle(t)
		b.Context = "arn:aws:eks:us-east-1:123456789012:cluster/prod-eks"
		b.HasClusterUsage = false
		b.ClusterCPUPct = 66
		b.ClusterMemPct = 64

		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		ribbon := m.renderCapacityRibbon(192)
		plain := stripANSI(ribbon)
		if lipgloss.Width(ribbon) > 192 {
			t.Fatalf("ribbon width %d exceeds 192", lipgloss.Width(ribbon))
		}
		for _, want := range []string{"prod-eks (us-east-1)", "66% req", "64% req", "● DEMO"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("expected %q in ribbon:\n%s", want, plain)
			}
		}

		// PAUSED and ERR status pills.
		m.demo = false
		m.paused = true
		if !strings.Contains(stripANSI(m.renderCapacityRibbon(150)), "● PAUSED") {
			t.Fatalf("expected ● PAUSED pill")
		}
		m.lastErr = "timeout"
		if !strings.Contains(stripANSI(m.renderCapacityRibbon(150)), "● ERR") {
			t.Fatalf("expected ● ERR pill")
		}
	})
}

func TestMultiMonitor_GeometryAndSpacingAcrossAllSizes(t *testing.T) {
	t.Parallel()

	sizes := []struct {
		name string
		w    int
		h    int
	}{
		{"Mac13Split_80x24", 80, 24},
		{"Compact_100x30", 100, 30},
		{"Mac13Full_120x35", 120, 35},
		{"Mac13HiDPI_145x42", 145, 42},
		{"Mac16_192x51", 192, 51},
		{"Monitor27QHD_260x65", 260, 65},
		{"Monitor32_4K_320x80", 320, 80},
	}

	for _, sz := range sizes {
		sz := sz
		t.Run(sz.name, func(t *testing.T) {
			t.Parallel()
			m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			// Check all 5 center tabs for zero vertical/horizontal overflow.
			for tabIdx := 0; tabIdx < tabCount; tabIdx++ {
				m, _ = sendKey(m, fmt.Sprintf("%d", tabIdx+1))
				label := fmt.Sprintf("%s:Tab%d", sz.name, tabIdx+1)
				assertFrameBounds(t, label, m.View(), sz.w, sz.h)
			}

			// Return to Nodes tab and test zoomed Center table + zoomed Dossier across Overview, Pods, Events.
			m, _ = sendKey(m, "1")
			m, _ = sendKey(m, "z")
			if !m.mainZoom {
				t.Fatalf("%s: expected mainZoom=true after z in FocusMain", sz.name)
			}
			assertFrameBounds(t, sz.name+":MainZoom", m.View(), sz.w, sz.h)
			m, _ = sendKey(m, "esc")
			if m.mainZoom {
				t.Fatalf("%s: expected mainZoom=false after esc", sz.name)
			}

			// Focus Dossier and test zoomed Dossier across Overview, Pods, Events.
			m, _ = sendKey(m, "l")
			m, _ = sendKey(m, "z")
			if !m.dossierZoom {
				t.Fatalf("%s: expected dossierZoom=true after z in FocusDossier", sz.name)
			}
			for _, subKey := range []string{"1", "2", "3"} {
				m, _ = sendKey(m, subKey)
				assertFrameBounds(t, fmt.Sprintf("%s:ZoomSub%s", sz.name, subKey), m.View(), sz.w, sz.h)
			}
			m, _ = sendKey(m, "esc")
			if m.dossierZoom {
				t.Fatalf("%s: expected dossierZoom=false after esc", sz.name)
			}

			// On 3-pane sizes, verify Pool dossier renders without overflow.
			if sz.w >= wide3PaneWidth {
				m, _ = sendKey(m, "h")
				m, _ = sendKey(m, "j")
				assertFrameBounds(t, sz.name+":PoolDossier", m.View(), sz.w, sz.h)
			}
		})
	}
}

func TestNodesTable_UniformAWSSuffixStripping(t *testing.T) {
	t.Parallel()

	b := &SnapshotBundle{
		Context: "prod",
		Cost: &analyzer.CostReport{
			TotalNodes: 2,
			Nodes: []analyzer.NodeCost{
				{
					NodeName:          "ip-10-10-131-223.ec2.internal",
					NodePoolName:      "default",
					InstanceType:      "m8g.xlarge",
					CapacityType:      "on-demand",
					MonthlyUSD:        131.05,
					CPUUtilizationPct: 50,
					MemUtilizationPct: 60,
					Verdict:           "HEALTHY",
				},
				{
					NodeName:          "ip-10-10-151-6.ec2.internal",
					NodePoolName:      "default",
					InstanceType:      "m8g.xlarge",
					CapacityType:      "on-demand",
					MonthlyUSD:        131.05,
					CPUUtilizationPct: 45,
					MemUtilizationPct: 55,
					Verdict:           "HEALTHY",
				},
			},
		},
	}
	m := NewModel(ModelOptions{Bundle: b, Demo: true})

	// Test across narrow, medium, and wide center widths where nodeW < 28 or any row overflows.
	for _, innerW := range []int{72, 82, 92, 100} {
		_, rows := m.buildNodesTable(innerW, 0)
		if len(rows) != 2 {
			t.Fatalf("innerW=%d: expected 2 rows, got %d", innerW, len(rows))
		}
		for i, r := range rows {
			plain := stripANSI(r)
			if strings.Contains(plain, ".ec2.internal") {
				t.Fatalf("innerW=%d row %d still contains .ec2.internal (non-uniform stripping): %q", innerW, i, plain)
			}
		}
		if innerW >= 82 {
			if !strings.Contains(stripANSI(rows[0]), "ip-10-10-131-223") || !strings.Contains(stripANSI(rows[1]), "ip-10-10-151-6") {
				t.Fatalf("innerW=%d: expected clean short IP node names, got: %q / %q", innerW, stripANSI(rows[0]), stripANSI(rows[1]))
			}
		}
	}
}

func TestCPUFormat_KubernetesMillicores(t *testing.T) {
	t.Parallel()

	cases := []struct {
		millis int64
		want   string
	}{
		{0, "0m"},
		{250, "250m"},
		{698, "698m"},
		{1000, "1000m"},
		{1300, "1300m"},
		{3920, "3920m"},
	}
	for _, tc := range cases {
		got := formatCPUCompact(tc.millis)
		if got != tc.want {
			t.Fatalf("formatCPUCompact(%d) = %q, want %q", tc.millis, got, tc.want)
		}
		if strings.Contains(got, "v") {
			t.Fatalf("formatCPUCompact(%d) must not use confusing 'v' unit: %q", tc.millis, got)
		}
	}
}

func TestMainPaneFullWidthZoom(t *testing.T) {
	t.Parallel()

	t.Run("z in FocusMain zooms 5:Events and 1:Nodes full width with untruncated MESSAGE and bounds", func(t *testing.T) {
		t.Parallel()
		const (
			termW = 160
			termH = 40
		)
		longMsg := "Spot interruption 2-minute warning received; Karpenter cordoning node now"
		b := demoBundle(t)
		b.Events.Events = []analyzer.CategorizedEvent{
			{
				Category:       analyzer.EventCategorySpot,
				Reason:         "SpotInterrupted",
				InvolvedObject: "ip-10-0-1-42.ec2.internal",
				Count:          1,
				Message:        longMsg,
				LastTimestamp:  b.CapturedAt.Add(-2 * time.Minute),
			},
			{
				Category:       analyzer.EventCategoryDisruption,
				Reason:         "Disrupting",
				InvolvedObject: "ip-10-0-1-99.ec2.internal",
				Count:          3,
				Message:        "Consolidating underutilized node via single-node replacement",
				LastTimestamp:  b.CapturedAt.Add(-5 * time.Minute),
			},
		}
		b.Events.TotalEvents = len(b.Events.Events)

		var logs []string
		m := NewModel(ModelOptions{
			Bundle: b,
			Demo:   true,
			DebugLog: func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			},
		})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: termW, Height: termH})
		m = updated.(Model)

		// Switch to 5:Events while FocusMain and press 'z'.
		m, _ = sendKey(m, "5")
		m, _ = sendKey(m, "z")
		if !m.mainZoom || m.dossierZoom || m.focus != FocusMain {
			t.Fatalf("expected mainZoom=true dossierZoom=false focus=Main, got mainZoom=%t dossierZoom=%t focus=%v", m.mainZoom, m.dossierZoom, m.focus)
		}

		eventsZoomPlain := assertFrameBounds(t, "MainZoom:Events", m.View(), termW, termH)
		for _, want := range []string{"[z:unzoom]", "[ZOOMED TABLE]", longMsg} {
			if !strings.Contains(eventsZoomPlain, want) {
				t.Fatalf("zoomed 5:Events missing %q:\n%s", want, eventsZoomPlain)
			}
		}
		if strings.Contains(eventsZoomPlain, "All Pools (") {
			t.Fatalf("zoomed 5:Events should hide Left Sidebar:\n%s", eventsZoomPlain)
		}
		if strings.Contains(eventsZoomPlain, "[Overview]") {
			t.Fatalf("zoomed 5:Events should hide Right Dossier:\n%s", eventsZoomPlain)
		}

		// Mouse wheel scrolls Center rows cleanly while mainZoom is active.
		updated, _ = m.Update(tea.MouseMsg{X: 10, Y: 10, Button: tea.MouseButtonWheelDown})
		m = updated.(Model)
		if m.cursors[TabEvents] != 1 {
			t.Fatalf("expected mouse wheel down in mainZoom to move cursor to 1, got %d", m.cursors[TabEvents])
		}
		updated, _ = m.Update(tea.MouseMsg{X: 10, Y: 10, Button: tea.MouseButtonWheelUp})
		m = updated.(Model)
		if m.cursors[TabEvents] != 0 {
			t.Fatalf("expected mouse wheel up in mainZoom to move cursor back to 0, got %d", m.cursors[TabEvents])
		}

		// h/l must not move focus to hidden Sidebar/Dossier while mainZoom is active.
		m, _ = sendKey(m, "h")
		m, _ = sendKey(m, "l")
		if m.focus != FocusMain || !m.mainZoom {
			t.Fatalf("h/l during mainZoom should keep FocusMain + mainZoom, got focus=%v mainZoom=%t", m.focus, m.mainZoom)
		}

		// Switching to 1:Nodes keeps mainZoom active and renders full-width Nodes table cleanly.
		m, _ = sendKey(m, "1")
		if !m.mainZoom || m.activeTab != TabNodes || m.focus != FocusMain {
			t.Fatalf("expected mainZoom preserved on tab switch to 1:Nodes, got mainZoom=%t tab=%v focus=%v", m.mainZoom, m.activeTab, m.focus)
		}
		nodesZoomPlain := assertFrameBounds(t, "MainZoom:Nodes", m.View(), termW, termH)
		for _, want := range []string{"NODE", "INSTANCE", "BLOCKED", "VERDICT", "[z:unzoom]", "[ZOOMED TABLE]"} {
			if !strings.Contains(nodesZoomPlain, want) {
				t.Fatalf("zoomed 1:Nodes missing %q:\n%s", want, nodesZoomPlain)
			}
		}
		if strings.Contains(nodesZoomPlain, "All Pools (") || strings.Contains(nodesZoomPlain, "[Overview]") {
			t.Fatalf("zoomed 1:Nodes should hide Sidebar and Dossier:\n%s", nodesZoomPlain)
		}

		// Enter from zoomed Center switches straight into zoomed Dossier for the selected row.
		m, _ = sendKey(m, "enter")
		if m.mainZoom || !m.dossierZoom || m.focus != FocusDossier {
			t.Fatalf("Enter in mainZoom should open zoomed Dossier, got mainZoom=%t dossierZoom=%t focus=%v", m.mainZoom, m.dossierZoom, m.focus)
		}
		// Unzoom Dossier restores FocusMain.
		m, _ = sendKey(m, "z")
		if m.dossierZoom || m.mainZoom || m.focus != FocusMain {
			t.Fatalf("z in zoomed Dossier opened from mainZoom should restore FocusMain, got mainZoom=%t dossierZoom=%t focus=%v", m.mainZoom, m.dossierZoom, m.focus)
		}

		joinedLogs := strings.Join(logs, "\n")
		if !strings.Contains(joinedLogs, "zoom(main) false -> true tab=Events") {
			t.Fatalf("expected debug log for mainZoom enter, got:\n%s", joinedLogs)
		}
	})

	t.Run("z again and Esc unzoom Center back to 3-pane FocusMain", func(t *testing.T) {
		t.Parallel()
		var logs []string
		m := NewModel(ModelOptions{
			Bundle: demoBundle(t),
			Demo:   true,
			DebugLog: func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			},
		})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		// Toggle via z -> z.
		m, _ = sendKey(m, "z")
		if !m.mainZoom || m.focus != FocusMain {
			t.Fatalf("expected mainZoom=true FocusMain, got mainZoom=%t focus=%v", m.mainZoom, m.focus)
		}
		m, _ = sendKey(m, "z")
		if m.mainZoom || m.focus != FocusMain {
			t.Fatalf("expected second z to unzoom to FocusMain, got mainZoom=%t focus=%v", m.mainZoom, m.focus)
		}
		restored := stripANSI(m.View())
		if !strings.Contains(restored, "All Pools (") || !strings.Contains(restored, "[Overview]") {
			t.Fatalf("expected 3-pane layout restored after z unzoom:\n%s", restored)
		}

		// Toggle via z -> Esc.
		m, _ = sendKey(m, "z")
		if !m.mainZoom {
			t.Fatalf("expected mainZoom=true")
		}
		m, _ = sendKey(m, "esc")
		if m.mainZoom || m.focus != FocusMain {
			t.Fatalf("expected Esc to unzoom Center keeping FocusMain, got mainZoom=%t focus=%v", m.mainZoom, m.focus)
		}
		restoredEsc := stripANSI(m.View())
		if !strings.Contains(restoredEsc, "All Pools (") || !strings.Contains(restoredEsc, "[Overview]") {
			t.Fatalf("expected 3-pane layout restored after Esc unzoom:\n%s", restoredEsc)
		}

		joined := strings.Join(logs, "\n")
		for _, want := range []string{"zoom(main) true -> false", "zoom(main,esc) true -> false"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected debug log %q in:\n%s", want, joined)
			}
		}
	})

	t.Run("z in FocusDossier still zooms Dossier with zero regression", func(t *testing.T) {
		t.Parallel()
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		m = updated.(Model)

		m, _ = sendKey(m, "l")
		if m.focus != FocusDossier {
			t.Fatalf("expected FocusDossier after l, got %v", m.focus)
		}
		m, _ = sendKey(m, "z")
		if !m.dossierZoom || m.mainZoom || m.focus != FocusDossier {
			t.Fatalf("expected dossierZoom=true mainZoom=false focus=Dossier, got dossierZoom=%t mainZoom=%t focus=%v", m.dossierZoom, m.mainZoom, m.focus)
		}
		plain := assertFrameBounds(t, "DossierZoom", m.View(), 160, 40)
		if !strings.Contains(plain, "[ZOOMED DOSSIER]") || !strings.Contains(plain, "[1:Overview]") {
			t.Fatalf("expected zoomed Dossier markers:\n%s", plain)
		}
		m, _ = sendKey(m, "z")
		if m.dossierZoom || m.mainZoom || m.focus != FocusDossier {
			t.Fatalf("expected z to unzoom Dossier restoring FocusDossier, got dossierZoom=%t mainZoom=%t focus=%v", m.dossierZoom, m.mainZoom, m.focus)
		}
	})
}

func TestUnifiedPanePadding_ExactBaselineAlignment(t *testing.T) {
	t.Parallel()

	t.Run("NodePools, NODE, and [Overview] sit on the exact same vertical line at 145x42 and 192x51", func(t *testing.T) {
		t.Parallel()
		for _, sz := range []struct{ w, h int }{{145, 42}, {192, 51}} {
			m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			plain := assertFrameBounds(t, fmt.Sprintf("BaselineNodes_%dx%d", sz.w, sz.h), m.View(), sz.w, sz.h)
			lines := strings.Split(plain, "\n")

			sbLine, mainLine, dossierLine := -1, -1, -1
			for i, ln := range lines {
				if sbLine == -1 && strings.Contains(ln, "NodePools") {
					sbLine = i
				}
				if mainLine == -1 && strings.Contains(ln, "NODE") && strings.Contains(ln, "VERDICT") {
					mainLine = i
				}
				if dossierLine == -1 && strings.Contains(ln, "[Overview]") {
					dossierLine = i
				}
			}
			if sbLine < 0 || mainLine < 0 || dossierLine < 0 {
				t.Fatalf("%dx%d: missing pane headers (sb=%d main=%d dossier=%d):\n%s", sz.w, sz.h, sbLine, mainLine, dossierLine, plain)
			}
			if sbLine != mainLine || mainLine != dossierLine {
				t.Fatalf("%dx%d: pane headers misaligned: NodePools@L%d NODE@L%d [Overview]@L%d:\n%s",
					sz.w, sz.h, sbLine, mainLine, dossierLine, plain)
			}
			// Line directly above headers must be the 1-line top padding inside all 3 borders.
			if sbLine == 0 || !strings.Contains(lines[sbLine-1], "│") || strings.Contains(lines[sbLine-1], "╭") {
				t.Fatalf("%dx%d: expected 1-line top padding above baseline L%d, got L%d=%q", sz.w, sz.h, sbLine, sbLine-1, lines[sbLine-1])
			}

			// Verify 5:Events tab also aligns NodePools, CATEGORY, and [DOSSIER] on the exact same line.
			m, _ = sendKey(m, "5")
			evPlain := assertFrameBounds(t, fmt.Sprintf("BaselineEvents_%dx%d", sz.w, sz.h), m.View(), sz.w, sz.h)
			evLines := strings.Split(evPlain, "\n")
			evSB, evMain, evDossier := -1, -1, -1
			for i, ln := range evLines {
				if evSB == -1 && strings.Contains(ln, "NodePools") {
					evSB = i
				}
				if evMain == -1 && strings.Contains(ln, "CATEGORY") && strings.Contains(ln, "REASON") {
					evMain = i
				}
				if evDossier == -1 && strings.Contains(ln, "[DOSSIER]") {
					evDossier = i
				}
			}
			if evSB < 0 || evSB != evMain || evMain != evDossier {
				t.Fatalf("%dx%d Events tab headers misaligned: NodePools@L%d CATEGORY@L%d [DOSSIER]@L%d:\n%s",
					sz.w, sz.h, evSB, evMain, evDossier, evPlain)
			}
		}
	})

	t.Run("all 7 multi-monitor sizes have zero overflow, unclipped STARVED/LOCKED pills, and full VERDICT", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			Context: "prod-us-east-1",
			Cost: &analyzer.CostReport{
				TotalNodes:        3,
				TotalMonthlyUSD:   1040,
				BlockedMonthlyUSD: 860,
				Nodes: []analyzer.NodeCost{
					{
						NodeName:          "ip-10-10-131-101.ec2.internal",
						NodePoolName:      "clickhouse",
						InstanceType:      "c6i.2xlarge",
						CapacityType:      "on-demand",
						MonthlyUSD:        509,
						BlockedSavingsUSD: 509,
						CPUUtilizationPct: 14,
						MemUtilizationPct: 18,
						Verdict:           "BUDGET_STARVED",
					},
					{
						NodeName:          "ip-10-10-131-102.ec2.internal",
						NodePoolName:      "payments",
						InstanceType:      "m6i.2xlarge",
						CapacityType:      "on-demand",
						MonthlyUSD:        351,
						BlockedSavingsUSD: 351,
						CPUUtilizationPct: 12,
						MemUtilizationPct: 15,
						Verdict:           "BUDGET_LOCKED",
					},
					{
						NodeName:          "ip-10-10-131-103.ec2.internal",
						NodePoolName:      "general",
						InstanceType:      "c6i.xlarge",
						CapacityType:      "spot",
						MonthlyUSD:        180,
						CPUUtilizationPct: 42,
						MemUtilizationPct: 38,
						Verdict:           "BLOCKED",
					},
				},
			},
			NodePools: []NodePoolSummary{
				{
					Name:       "clickhouse",
					NodeCount:  1,
					MonthlyUSD: 509,
					Budget:     &analyzer.BudgetEvaluation{EffectiveAllowed: 0, Allowed: 1, Starved: true},
				},
				{
					Name:       "payments",
					NodeCount:  1,
					MonthlyUSD: 351,
					Budget:     &analyzer.BudgetEvaluation{EffectiveAllowed: 0, Allowed: 0, Locked: true},
				},
				{
					Name:       "general",
					NodeCount:  1,
					MonthlyUSD: 180,
					Budget:     &analyzer.BudgetEvaluation{EffectiveAllowed: 1, Allowed: 1},
				},
			},
		}

		sizes := []struct{ w, h int }{
			{80, 24},
			{100, 30},
			{120, 35},
			{145, 42},
			{192, 51},
			{260, 65},
			{320, 80},
		}

		for _, sz := range sizes {
			m := NewModel(ModelOptions{Bundle: b, Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			plain := assertFrameBounds(t, fmt.Sprintf("MultiMon_%dx%d", sz.w, sz.h), m.View(), sz.w, sz.h)
			if strings.Contains(plain, "BL…") {
				t.Fatalf("%dx%d: VERDICT cut off as BL…:\n%s", sz.w, sz.h, plain)
			}
			for _, want := range []string{"VERDICT", "BUDGET_STARVED", "BUDGET_LOCKED", "BLOCKED"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("%dx%d: missing %q:\n%s", sz.w, sz.h, want, plain)
				}
			}
			if sz.w >= wide3PaneWidth {
				for _, pill := range []string{"$509 [0/1 STARVED]", "$351 [0/0 LOCKED]", "$180 [1/1 OK]"} {
					if !strings.Contains(plain, pill) {
						t.Fatalf("%dx%d: sidebar pill %q clipped or missing:\n%s", sz.w, sz.h, pill, plain)
					}
				}
			}
		}
	})
}

func TestVimYank_CopyToClipboardAcrossAllContexts(t *testing.T) {
	t.Parallel()

	t.Run("y copies exact RUN command across Pool Dossier and all 5 tabs with toast and debug log", func(t *testing.T) {
		t.Parallel()
		var copied []string
		var logs []string
		m := NewModel(ModelOptions{
			Bundle: demoBundle(t),
			Demo:   true,
			CopyFn: func(s string) error {
				copied = append(copied, s)
				return nil
			},
			DebugLog: func(format string, args ...any) {
				logs = append(logs, fmt.Sprintf(format, args...))
			},
		})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 42})
		m = updated.(Model)

		// Verify footer advertises y:copy.
		if !strings.Contains(stripANSI(m.View()), "y:copy") {
			t.Fatalf("expected footer to advertise y:copy")
		}

		// 1. TabNodes + Node selected -> karplens why <node>
		m, cmd := sendKey(m, "y")
		if cmd == nil {
			t.Fatalf("expected clearToastCmd on yank")
		}
		if len(copied) != 1 || !strings.HasPrefix(copied[0], "karplens why ") {
			t.Fatalf("TabNodes yank = %v, want karplens why <node>", copied)
		}
		if !strings.Contains(m.toast, "Copied: "+copied[0]) {
			t.Fatalf("expected toast %q, got %q", "Copied: "+copied[0], m.toast)
		}

		// 2. TabNodes + Pool Dossier focused -> kubectl describe nodepool <pool>
		m, _ = sendKey(m, "h")
		m, _ = sendKey(m, "j")
		m, _ = sendKey(m, "y")
		if len(copied) != 2 || !strings.HasPrefix(copied[1], "kubectl describe nodepool ") {
			t.Fatalf("Pool Dossier yank = %v, want kubectl describe nodepool <pool>", copied)
		}
		// Reset sidebar back to All Pools and return to Main.
		m, _ = sendKey(m, "k")
		m, _ = sendKey(m, "l")

		// 3. TabPending -> kubectl describe pod <name> -n <ns>
		m, _ = sendKey(m, "2")
		m, _ = sendKey(m, "y")
		if len(copied) != 3 || !strings.HasPrefix(copied[2], "kubectl describe pod ") || !strings.Contains(copied[2], " -n ") {
			t.Fatalf("TabPending yank = %v, want kubectl describe pod <name> -n <ns>", copied)
		}

		// 4. TabDrift -> kubectl describe nodeclaim <nodeclaim>
		m, _ = sendKey(m, "3")
		m, _ = sendKey(m, "y")
		if len(copied) != 4 || !strings.HasPrefix(copied[3], "kubectl describe nodeclaim ") {
			t.Fatalf("TabDrift yank = %v, want kubectl describe nodeclaim <nodeclaim>", copied)
		}

		// 5. TabDoctor -> check hint command (karplens/kubectl) or karplens doctor
		m, _ = sendKey(m, "4")
		m, _ = sendKey(m, "y")
		if len(copied) != 5 || (!strings.HasPrefix(copied[4], "karplens ") && !strings.HasPrefix(copied[4], "kubectl ")) {
			t.Fatalf("TabDoctor yank = %v, want karplens/kubectl command", copied)
		}

		// 6. TabEvents -> kubectl describe <kind> <obj> or karplens events
		m, _ = sendKey(m, "5")
		m, _ = sendKey(m, "y")
		if len(copied) != 6 || (!strings.HasPrefix(copied[5], "kubectl describe ") && copied[5] != "karplens events") {
			t.Fatalf("TabEvents yank = %v, want kubectl describe or karplens events", copied)
		}

		// Verify debug log recorded yank events.
		joinedLogs := strings.Join(logs, "\n")
		if !strings.Contains(joinedLogs, "yank cmd=") {
			t.Fatalf("expected yank debug log entry, got:\n%s", joinedLogs)
		}

		// Verify ? Help overlay documents y and plain mouse drag-to-copy.
		m, _ = sendKey(m, "?")
		helpPlain := stripANSI(m.View())
		for _, want := range []string{"Copy RUN command to clipboard", "Drag mouse", "Select & copy text (--mouse enables clicks)"} {
			if !strings.Contains(helpPlain, want) {
				t.Fatalf("help overlay missing %q:\n%s", want, helpPlain)
			}
		}
	})

	t.Run("TabDoctor falls back to karplens doctor when hint is prose and CopyFn error shows toast", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			Context: "test",
			Doctor: &analyzer.DoctorReport{
				Checks: []analyzer.DoctorCheck{
					{ID: "CHK-1", Title: "Advisory", Severity: "WARN", Hint: "Review your PDB minAvailable settings."},
					{ID: "CHK-2", Title: "Inspect", Severity: "FAIL", Hint: "kubectl get nodepools -A"},
				},
			},
		}
		var copied string
		m := NewModel(ModelOptions{
			Bundle: b,
			CopyFn: func(s string) error {
				copied = s
				return nil
			},
		})
		m, _ = sendKey(m, "4")
		m, _ = sendKey(m, "y")
		if copied != "karplens doctor" {
			t.Fatalf("expected fallback 'karplens doctor', got %q", copied)
		}
		m, _ = sendKey(m, "j")
		_, _ = sendKey(m, "y")
		if copied != "kubectl get nodepools -A" {
			t.Fatalf("expected hint command 'kubectl get nodepools -A', got %q", copied)
		}

		// Error path from CopyFn.
		mErr := NewModel(ModelOptions{
			Bundle: b,
			CopyFn: func(string) error { return errors.New("clipboard unavailable") },
		})
		mErr, _ = sendKey(mErr, "4")
		mErr, cmd := sendKey(mErr, "y")
		if cmd == nil || !strings.Contains(mErr.toast, "Copy failed:") {
			t.Fatalf("expected Copy failed toast and clearToastCmd, got toast=%q cmd=%v", mErr.toast, cmd)
		}
	})
}

func TestDossierCardMaxWidth_ZoomedOverviewVsWidePodsTable(t *testing.T) {
	t.Parallel()

	t.Run("dossierCardWidth caps widths above 88 and preserves narrower widths", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			in, want int
		}{
			{0, 0},
			{48, 48},
			{88, 88},
			{92, 88},
			{186, 88},
		} {
			if got := dossierCardWidth(tc.in); got != tc.want {
				t.Fatalf("dossierCardWidth(%d) = %d, want %d", tc.in, got, tc.want)
			}
		}
	})

	t.Run("192x51 zoomed Overview keeps badges and card lines <= 92 cols while zoomed 2:Pods spans wide", func(t *testing.T) {
		t.Parallel()

		const (
			termW = 192
			termH = 51
		)
		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		nodeName := "ip-10-10-131-10.ec2.internal"
		b := &SnapshotBundle{
			CapturedAt: now,
			Context:    "prod-us-east-1",
			Cost: &analyzer.CostReport{
				TotalNodes:      1,
				TotalMonthlyUSD: 140.16,
				Nodes: []analyzer.NodeCost{
					{
						NodeName:          nodeName,
						NodePoolName:      "general",
						InstanceType:      "m6i.xlarge",
						CapacityType:      "on-demand",
						Zone:              "us-east-1a",
						HourlyUSD:         0.192,
						MonthlyUSD:        140.16,
						CPUUtilizationPct: 62,
						MemUtilizationPct: 76,
						Verdict:           "HEALTHY",
					},
				},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{
				nodeName: {
					NodeName:            nodeName,
					NodeClaimName:       "general-9xk2p",
					NodePoolName:        "general",
					InstanceType:        "m6i.xlarge",
					CapacityType:        "on-demand",
					Zone:                "us-east-1a",
					Verdict:             "HEALTHY",
					CPUUtilizationPct:   62,
					MemUtilizationPct:   76,
					CPULimitPct:         85,
					MemLimitPct:         88,
					HasUsage:            true,
					CPUUsedPct:          34,
					MemUsedPct:          58,
					CPUUsedMillis:       1360,
					MemUsedBytes:        9 * 1024 * 1024 * 1024,
					ConsolidationPolicy: "WhenEmptyOrUnderutilized",
					ConsolidateAfter:    "30s",
					Events: []model.EventInfo{
						{LastTimestamp: now.Add(-5 * time.Minute), Reason: "Launched", Message: "Launched NodeClaim general-9xk2p on m6i.xlarge in us-east-1a"},
						{LastTimestamp: now.Add(-1 * time.Minute), Reason: "Registered", Message: "Node registered cleanly with kubelet and passed all readiness probes across networking and storage plugins"},
					},
				},
			},
			NodePods: map[string][]PodPackingInfo{
				nodeName: {
					{
						Namespace:      "analytics",
						Name:           "clickhouse-shard-worker-statefulset-0",
						CPUMillis:      2400,
						CPULimitMillis: 3600,
						CPUUsedMillis:  1200,
						MemoryBytes:    10 * 1024 * 1024 * 1024,
						MemLimitBytes:  12 * 1024 * 1024 * 1024,
						MemUsedBytes:   8 * 1024 * 1024 * 1024,
						HasUsage:       true,
						CPUPct:         60,
						MemPct:         76,
						Blocking:       true,
						BlockReason:    "PodDisruptionBudget analytics/clickhouse-pdb (disruptionsAllowed=0)",
					},
					{
						Namespace:      "kube-system",
						Name:           "aws-node-daemonset-abcde",
						CPUMillis:      200,
						CPULimitMillis: 400,
						CPUUsedMillis:  80,
						MemoryBytes:    512 * 1024 * 1024,
						MemLimitBytes:  1024 * 1024 * 1024,
						MemUsedBytes:   256 * 1024 * 1024,
						HasUsage:       true,
						CPUPct:         5,
						MemPct:         5,
						IsDaemonSet:    true,
					},
				},
			},
			NodePools: []NodePoolSummary{
				{Name: "general", Ready: true, NodeCount: 1, MonthlyUSD: 140.16},
			},
		}

		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: termW, Height: termH})
		m = updated.(Model)

		// Focus Dossier and zoom into 1:Overview.
		m, _ = sendKey(m, "l")
		m, _ = sendKey(m, "z")
		if !m.dossierZoom || m.dossierTab != dossierTabOverview {
			t.Fatalf("expected zoomed Overview, got zoom=%t tab=%v", m.dossierZoom, m.dossierTab)
		}

		overviewPlain := assertFrameBounds(t, "ZoomOverview192", m.View(), termW, termH)
		lines := strings.Split(overviewPlain, "\n")

		// Find the full-width top hairline inside the zoomed dossier pane.
		hairlineIdx := -1
		for i, ln := range lines {
			if strings.Contains(ln, strings.Repeat("─", 150)) && strings.HasPrefix(ln, "│") {
				hairlineIdx = i
				break
			}
		}
		if hairlineIdx < 0 {
			t.Fatalf("expected full-width dossier top hairline (>=150 cols) on 192x51:\n%s", overviewPlain)
		}

		// Inspect card body lines below the top hairline and before the bottom border.
		sawHealthy := false
		sawUnused := false
		sawMoreEvents := false
		for i := hairlineIdx + 1; i < len(lines); i++ {
			ln := lines[i]
			if strings.HasPrefix(ln, "╰") {
				break
			}
			if !strings.HasPrefix(ln, "│") || !strings.HasSuffix(ln, "│") {
				continue
			}
			// Strip left/right border and outer Padding(1, 2) (2 spaces each side).
			inner := strings.TrimPrefix(ln, "│")
			inner = strings.TrimSuffix(inner, "│")
			trimmedRight := strings.TrimRight(inner, " ")
			if trimmedRight == "" {
				continue
			}
			// Trimmed line starts with the 2-space left pane padding.
			contentWidth := lipgloss.Width(trimmedRight)
			if contentWidth > 92 {
				t.Fatalf("zoomed Overview card line %d exceeds 92 cols (width=%d): %q", i+1, contentWidth, trimmedRight)
			}

			for _, marker := range []struct {
				text string
				seen *bool
			}{
				{"● HEALTHY", &sawHealthy},
				{"19% unused", &sawUnused},
				{"+1 more · ] Events", &sawMoreEvents},
			} {
				if idx := strings.Index(ln, marker.text); idx >= 0 {
					*marker.seen = true
					endCol := lipgloss.Width(ln[:idx+len(marker.text)])
					if endCol > 95 {
						t.Fatalf("marker %q floated to col %d (> 95) on line %q", marker.text, endCol, trimmedRight)
					}
				}
			}
		}
		if !sawHealthy || !sawUnused || !sawMoreEvents {
			t.Fatalf("expected ● HEALTHY (%t), 19%% unused (%t), and +1 more · ] Events (%t) in zoomed Overview:\n%s",
				sawHealthy, sawUnused, sawMoreEvents, overviewPlain)
		}

		// Switch to zoomed 2:Pods(N) and confirm the wide table spans well past 95 cols!
		m, _ = sendKey(m, "2")
		if !m.dossierZoom || m.dossierTab != dossierTabPods {
			t.Fatalf("expected zoomed Pods tab, got zoom=%t tab=%v", m.dossierZoom, m.dossierTab)
		}
		podsPlain := assertFrameBounds(t, "ZoomPods192", m.View(), termW, termH)
		maxPodRowW := 0
		for _, ln := range strings.Split(podsPlain, "\n") {
			if strings.Contains(ln, "clickhouse-shard-worker-statefulset-0") && strings.Contains(ln, "BLOCKING:") {
				inner := strings.TrimSuffix(strings.TrimPrefix(ln, "│"), "│")
				w := lipgloss.Width(strings.TrimRight(inner, " "))
				if w > maxPodRowW {
					maxPodRowW = w
				}
			}
		}
		if maxPodRowW <= 95 {
			t.Fatalf("expected zoomed 2:Pods table row to span wide (> 95 cols), got %d:\n%s", maxPodRowW, podsPlain)
		}
	})
}

func TestMouseOptInAndMacBook13CompactPolish(t *testing.T) {
	t.Parallel()

	t.Run("programOptions disables mouse capture by default and appends it only when EnableMouse is true", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		in := strings.NewReader("")

		defaultOpts := programOptions(context.Background(), RunOptions{}, &out, in)
		mouseOpts := programOptions(context.Background(), RunOptions{EnableMouse: true}, &out, in)
		if len(mouseOpts) != len(defaultOpts)+1 {
			t.Fatalf("expected EnableMouse=true to append 1 option (tea.WithMouseCellMotion), got default=%d mouse=%d",
				len(defaultOpts), len(mouseOpts))
		}
	})

	t.Run("panePadding uses Padding(0,1) below 135 cols and Padding(1,2) at 135+ cols", func(t *testing.T) {
		t.Parallel()
		if v, h := panePadding(120); v != 0 || h != 2 {
			t.Fatalf("panePadding(120) = (%d, %d), want (0, 2)", v, h)
		}
		if v, h := panePadding(134); v != 0 || h != 2 {
			t.Fatalf("panePadding(134) = (%d, %d), want (0, 2)", v, h)
		}
		if v, h := panePadding(135); v != 2 || h != 4 {
			t.Fatalf("panePadding(135) = (%d, %d), want (2, 4)", v, h)
		}
	})

	t.Run("120x35 MacBook 13 layout keeps footer unclipped, node names readable, dossier header intact, and 3 pane headers aligned", func(t *testing.T) {
		t.Parallel()

		const (
			termW = 120
			termH = 35
		)
		m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: termW, Height: termH})
		m = updated.(Model)

		plain := assertFrameBounds(t, "Mac13_120x35", m.View(), termW, termH)
		lines := strings.Split(plain, "\n")

		// 1. Footer fits cleanly with [/]:tab and ?:help q:quit (zero ?:he… clipping).
		footerLine := lines[len(lines)-1]
		for _, want := range []string{"[/]:tab", "?:help", "q:quit"} {
			if !strings.Contains(footerLine, want) {
				t.Fatalf("120x35 footer missing %q:\n%q", want, footerLine)
			}
		}
		if strings.Contains(footerLine, "…") {
			t.Fatalf("120x35 footer must not clip with ellipsis:\n%q", footerLine)
		}

		// Also verify zoomed table and zoomed dossier footers do not clip q:quit at 120x35.
		mMainZoom, _ := sendKey(m, "z")
		mainZoomLines := strings.Split(assertFrameBounds(t, "Mac13_MainZoom", mMainZoom.View(), termW, termH), "\n")
		if !strings.Contains(mainZoomLines[len(mainZoomLines)-1], "q:quit") {
			t.Fatalf("120x35 zoomed table footer clipped q:quit:\n%q", mainZoomLines[len(mainZoomLines)-1])
		}
		mDossier, _ := sendKey(m, "l")
		mDossierZoom, _ := sendKey(mDossier, "z")
		dossierZoomLines := strings.Split(assertFrameBounds(t, "Mac13_DossierZoom", mDossierZoom.View(), termW, termH), "\n")
		if !strings.Contains(dossierZoomLines[len(dossierZoomLines)-1], "q:quit") {
			t.Fatalf("120x35 zoomed dossier footer clipped q:quit:\n%q", dossierZoomLines[len(dossierZoomLines)-1])
		}

		// 2. All 3 pane headers sit on the exact same horizontal row, and Dossier header does not clip.
		headerRowIdx := -1
		for i, ln := range lines {
			if strings.Contains(ln, "NodePools") &&
				strings.Contains(ln, "NODE") &&
				strings.Contains(ln, "[Overview] Pods(3) Events(1)") {
				headerRowIdx = i
				break
			}
		}
		if headerRowIdx < 0 {
			t.Fatalf("120x35: expected NodePools, NODE, and unclipped [Overview] Pods(3) Events(1) on the exact same row:\n%s", plain)
		}
		if strings.Contains(lines[headerRowIdx], "Events(1) …") || strings.Contains(lines[headerRowIdx], "Events(…") {
			t.Fatalf("120x35: dossier header clipped on row %d: %q", headerRowIdx, lines[headerRowIdx])
		}

		// 3. Selected node ip-10-0-1-101 is visible in view AND Center NODE column displays >= 11 cols (no ip-1… stub).
		if !strings.Contains(plain, "ip-10-0-1-101") {
			t.Fatalf("120x35: expected ip-10-0-1-101 visible:\n%s", plain)
		}
		_, mainW, _ := m.threePaneWidths(termW)
		_, hPad := panePadding(termW)
		_, tableRows := m.buildNodesTable(mainW-2-hPad, 0)
		if len(tableRows) == 0 {
			t.Fatalf("120x35: expected non-empty Nodes table rows")
		}
		row0 := stripANSI(tableRows[0])
		if strings.Contains(row0, "ip-1…") || !strings.Contains(row0, "ip-10-0-1-") {
			t.Fatalf("120x35: expected Center NODE column to show at least 11 cols (ip-10-0-1-…), got: %q", row0)
		}
	})
}

func TestBreathingRoomAndMicroTypographyPolish(t *testing.T) {
	t.Parallel()

	t.Run("spacious sidebar at 192x51 inserts blank lines between pools with zero overflow and accurate hit-testing", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			CapturedAt: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
			Context:    "prod-eks",
			Cost:       &analyzer.CostReport{TotalNodes: 6},
			NodePools: []NodePoolSummary{
				{Name: "clickhouse", Ready: true, NodeCount: 2, MonthlyUSD: 262.10},
				{Name: "general-od", Ready: true, NodeCount: 2, MonthlyUSD: 180.00},
				{Name: "lake-od", Ready: true, NodeCount: 2, MonthlyUSD: 320.00},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{},
			NodePods:  map[string][]PodPackingInfo{},
		}
		m := NewModel(ModelOptions{Bundle: b, Demo: true})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 192, Height: 51})
		m = updated.(Model)

		plain := assertFrameBounds(t, "SpaciousSidebar192x51", m.View(), 192, 51)
		sbW, _, _ := m.threePaneWidths(192)
		sbPlain := stripANSI(m.renderSidebarPane(sbW, m.bodyHeight()))
		sbLines := strings.Split(sbPlain, "\n")

		// Locate divider, clickhouse, general-od, and lake-od inside the sidebar.
		findIdx := func(needle string) int {
			for i, ln := range sbLines {
				if strings.Contains(ln, needle) {
					return i
				}
			}
			return -1
		}
		divIdx := findIdx("  ────────")
		chIdx := findIdx("clickhouse (2)")
		genIdx := findIdx("general-od (2)")
		lakeIdx := findIdx("lake-od (2)")
		if divIdx < 0 || chIdx < 0 || genIdx < 0 || lakeIdx < 0 {
			t.Fatalf("missing expected sidebar rows (div=%d ch=%d gen=%d lake=%d):\n%s", divIdx, chIdx, genIdx, lakeIdx, sbPlain)
		}
		// Blank line below divider (chIdx == divIdx + 2) and between every pool card (stride == 3).
		if chIdx != divIdx+2 {
			t.Fatalf("expected 1 blank line below All Pools divider (div=%d, clickhouse=%d):\n%s", divIdx, chIdx, sbPlain)
		}
		if genIdx-chIdx != 3 || lakeIdx-genIdx != 3 {
			t.Fatalf("expected 1 blank line between pool cards (stride 3), got ch=%d gen=%d lake=%d:\n%s", chIdx, genIdx, lakeIdx, sbPlain)
		}
		if strings.TrimSpace(strings.Trim(sbLines[divIdx+1], "│")) != "" ||
			strings.TrimSpace(strings.Trim(sbLines[chIdx+2], "│")) != "" ||
			strings.TrimSpace(strings.Trim(sbLines[genIdx+2], "│")) != "" {
			t.Fatalf("expected clean empty lines between sidebar pool cards:\n%s", sbPlain)
		}

		// Verify spacious sidebarItemAtY hit-testing (poolStride = 3) vs compact (poolStride = 2).
		if got := m.sidebarItemAtY(0); got != 0 {
			t.Fatalf("spacious relY=0 = %d, want 0 (All Pools)", got)
		}
		if got := m.sidebarItemAtY(2); got != -1 {
			t.Fatalf("spacious relY=2 (blank below divider) = %d, want -1", got)
		}
		if got := m.sidebarItemAtY(3); got != 1 {
			t.Fatalf("spacious relY=3 (pool 1 name) = %d, want 1", got)
		}
		if got := m.sidebarItemAtY(4); got != 1 {
			t.Fatalf("spacious relY=4 (pool 1 meta) = %d, want 1", got)
		}
		if got := m.sidebarItemAtY(5); got != -1 {
			t.Fatalf("spacious relY=5 (blank gap) = %d, want -1", got)
		}
		if got := m.sidebarItemAtY(6); got != 2 {
			t.Fatalf("spacious relY=6 (pool 2 name) = %d, want 2", got)
		}
		if got := m.sidebarItemAtY(9); got != 3 {
			t.Fatalf("spacious relY=9 (pool 3 name) = %d, want 3", got)
		}

		// Compact height (innerH < len(pools)*3+4) falls back to poolStride = 2 without blank gaps.
		updated, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 18})
		mCompact := updated.(Model)
		if got := mCompact.sidebarItemAtY(2); got != 1 {
			t.Fatalf("compact relY=2 = %d, want 1", got)
		}
		if got := mCompact.sidebarItemAtY(4); got != 2 {
			t.Fatalf("compact relY=4 = %d, want 2", got)
		}
		_ = plain
	})

	t.Run("Center 1:Nodes at 150x42 and 192x51 and all 5 tabs use 2-space column gutters", func(t *testing.T) {
		t.Parallel()
		b := &SnapshotBundle{
			CapturedAt: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
			Context:    "prod-eks",
			Cost: &analyzer.CostReport{
				TotalNodes:      1,
				TotalMonthlyUSD: 131.05,
				Nodes: []analyzer.NodeCost{
					{
						NodeName:          "ip-10-10-131-223.ec2.internal",
						NodePoolName:      "clickhouse",
						InstanceType:      "m8g.xlarge",
						CapacityType:      "on-demand",
						Zone:              "us-east-1b",
						HourlyUSD:         0.1795,
						MonthlyUSD:        131.05,
						CPUUtilizationPct: 48,
						MemUtilizationPct: 76,
						Verdict:           "HEALTHY",
					},
				},
			},
			NodePools: []NodePoolSummary{
				{Name: "clickhouse", Ready: true, NodeCount: 1, MonthlyUSD: 131.05},
			},
			NodeDiags: map[string]*analyzer.NodeDiagnosis{},
			NodePods:  map[string][]PodPackingInfo{},
		}

		for _, sz := range []struct {
			name     string
			w, h     int
			wantPair string
		}{
			{"150x42", 150, 42, "$131  HEALTHY"},
			{"192x51", 192, 51, "$131.05  HEALTHY"},
		} {
			m := NewModel(ModelOptions{Bundle: b, Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			plain := assertFrameBounds(t, "NodesGutter_"+sz.name, m.View(), sz.w, sz.h)
			if !strings.Contains(plain, "$/MO  VERDICT") {
				t.Fatalf("%s: expected 2-space header gutter '$/MO  VERDICT':\n%s", sz.name, plain)
			}
			if !strings.Contains(plain, sz.wantPair) {
				t.Fatalf("%s: expected 2-space row gutter %q:\n%s", sz.name, sz.wantPair, plain)
			}
		}

		// Verify 2-space gutters on tabs 2..5 at innerW=72 (150x42) and 1-space fallback at innerW=56 (120x35).
		mDemo := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
		pHdr, _ := mDemo.buildPendingTable(72, 0)
		dHdr, _ := mDemo.buildDriftTable(72, 0)
		docHdr, _ := mDemo.buildDoctorTable(72, 0)
		evHdr, _ := mDemo.buildEventsTable(72, 0)
		for name, got := range map[string]struct {
			hdr  string
			want string
		}{
			"Pending": {pHdr, "CPU  "},
			"Drift":   {dHdr, "  ROTATION"},
			"Doctor":  {docHdr, "STATUS  ID"},
			"Events":  {evHdr, "COUNT   AGE  MESSAGE"},
		} {
			if !strings.Contains(got.hdr, got.want) {
				t.Fatalf("%s table at innerW=72 missing 2-space gutter %q: %q", name, got.want, got.hdr)
			}
		}
		if sep, gapW := tableGutter(56); sep != " " || gapW != 1 {
			t.Fatalf("tableGutter(56) = (%q, %d), want (\" \", 1)", sep, gapW)
		}
		if sep, gapW := tableGutter(64); sep != "  " || gapW != 2 {
			t.Fatalf("tableGutter(64) = (%q, %d), want (\"  \", 2)", sep, gapW)
		}
	})

	t.Run("Dossier Overview has Hero blank line, uniform 1-space section indent, and hanging wrap on LATEST EVENT", func(t *testing.T) {
		t.Parallel()
		ts := time.Date(2026, 6, 1, 12, 10, 40, 0, time.UTC)
		nc := analyzer.NodeCost{
			NodeName:          "ip-10-10-131-223.ec2.internal",
			NodePoolName:      "clickhouse",
			InstanceType:      "m8g.xlarge",
			CapacityType:      "on-demand",
			Zone:              "us-east-1b",
			HourlyUSD:         0.1795,
			MonthlyUSD:        131.05,
			CPUUtilizationPct: 48,
			MemUtilizationPct: 76,
			Verdict:           "HEALTHY",
		}
		diag := &analyzer.NodeDiagnosis{
			NodeName:            nc.NodeName,
			NodeClaimName:       "clickhouse-abc12",
			ConsolidationPolicy: "WhenEmptyOrUnderutilized",
			ConsolidateAfter:    "30s",
			HasUsage:            true,
			CPUUsedPct:          22,
			CPUUtilizationPct:   48,
			CPULimitPct:         80,
			CPUUsedMillis:       880,
			MemUsedPct:          54,
			MemUtilizationPct:   76,
			MemLimitPct:         88,
			MemUsedBytes:        8 * 1024 * 1024 * 1024,
			NodeBlockers:        []string{"karpenter.sh/do-not-disrupt=true annotation prevents automated consolidation on this StatefulSet node"},
			Events: []model.EventInfo{
				{
					LastTimestamp: ts,
					Reason:        "Unconsolidatable",
					Message:       "SpotToSpotConsolidation is disabled and workload pod disruption budget blocks eviction across availability zones",
				},
			},
		}
		pods := []PodPackingInfo{
			{Namespace: "analytics", Name: "clickhouse-0", CPUMillis: 1500, MemoryBytes: 8 * 1024 * 1024 * 1024, CPUPct: 40, MemPct: 50},
			{Namespace: "kube-system", Name: "aws-node-1", CPUMillis: 100, MemoryBytes: 128 * 1024 * 1024, CPUPct: 3, MemPct: 1, IsDaemonSet: true},
		}

		overview := stripANSI(formatNodeOverview(nc, diag, pods, 52))
		lines := strings.Split(overview, "\n")

		// 1. Blank line between bold node Hero Title and pool metadata breadcrumb.
		if len(lines) < 4 {
			t.Fatalf("unexpected short overview:\n%s", overview)
		}
		if !strings.Contains(lines[0], "ip-10-10-131-223") || !strings.Contains(lines[0], "● HEALTHY") {
			t.Fatalf("line 0 should be Hero Title, got %q", lines[0])
		}
		if lines[1] != "" {
			t.Fatalf("expected blank line between Hero Title and breadcrumb, got line 1 = %q:\n%s", lines[1], overview)
		}
		if !strings.Contains(lines[2], "clickhouse · m8g.xlarge · on-demand · us-east-1b") {
			t.Fatalf("line 2 should be metadata breadcrumb, got %q", lines[2])
		}

		// 2. Uniform 1-space indent on every content line under section headers AND no wrapped continuation at col 0.
		sectionHeaders := map[string]bool{
			"RESOURCES":     true,
			"CONSOLIDATION": true,
			"BLOCKERS":      true,
			"POD PACKING":   true,
			"LATEST EVENT":  true,
			"RUN":           true,
		}
		inSection := ""
		sawWrappedLatestEvent := false
		sawLatestEventStart := false
		for i, ln := range lines {
			if ln == "" {
				continue
			}
			isHeader := false
			for hdr := range sectionHeaders {
				if strings.HasPrefix(ln, hdr) {
					inSection = hdr
					isHeader = true
					break
				}
			}
			if isHeader || inSection == "" {
				continue
			}
			if !strings.HasPrefix(ln, " ") {
				t.Fatalf("line %d inside section %q snapped to column 0 (missing 1-space indent): %q\nfull:\n%s", i, inSection, ln, overview)
			}
			if inSection == "LATEST EVENT" {
				if strings.Contains(ln, "12:10:40") {
					sawLatestEventStart = true
				} else if sawLatestEventStart {
					sawWrappedLatestEvent = true
					if !strings.HasPrefix(ln, "  ") {
						t.Fatalf("wrapped LATEST EVENT line %d must have hanging indent (>=2 spaces), got %q", i, ln)
					}
				}
			}
		}
		if !sawWrappedLatestEvent {
			t.Fatalf("expected LATEST EVENT to wrap across multiple lines at width 52:\n%s", overview)
		}
	})

	t.Run("2:Pods(N) split mode and 3:Events(N) insert 1-line blank gaps between entries", func(t *testing.T) {
		t.Parallel()
		ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		nc := analyzer.NodeCost{NodeName: "ip-10-0-1-101", InstanceType: "m6i.xlarge", CapacityType: "spot"}
		pods := []PodPackingInfo{
			{Namespace: "prod", Name: "api-0", CPUMillis: 1000, MemoryBytes: 2 * 1024 * 1024 * 1024, CPUPct: 25, MemPct: 25},
			{Namespace: "prod", Name: "worker-1", CPUMillis: 800, MemoryBytes: 1024 * 1024 * 1024, CPUPct: 20, MemPct: 12},
		}
		podsOut := stripANSI(renderDossierPodsTab(pods, false, 56, false))
		pLines := strings.Split(podsOut, "\n")
		apiIdx, workerIdx := -1, -1
		for i, ln := range pLines {
			if strings.Contains(ln, "prod/api-0") {
				apiIdx = i
			}
			if strings.Contains(ln, "prod/worker-1") {
				workerIdx = i
			}
		}
		if apiIdx < 0 || workerIdx < 0 || workerIdx <= apiIdx+2 || pLines[workerIdx-1] != "" {
			t.Fatalf("expected 1-line blank gap between 2-line pod entries (api=%d worker=%d):\n%s", apiIdx, workerIdx, podsOut)
		}

		diag := &analyzer.NodeDiagnosis{
			Events: []model.EventInfo{
				{LastTimestamp: ts, Reason: "DisruptionBlocked", Message: "PDB blocks eviction"},
				{LastTimestamp: ts.Add(30 * time.Second), Reason: "Unconsolidatable", Message: "SpotToSpotConsolidation disabled"},
			},
		}
		eventsOut := stripANSI(formatNodeEventsTab(nc, diag, 56))
		eLines := strings.Split(eventsOut, "\n")
		ev1Idx, ev2Idx := -1, -1
		for i, ln := range eLines {
			if strings.Contains(ln, "DisruptionBlocked") {
				ev1Idx = i
			}
			if strings.Contains(ln, "Unconsolidatable") {
				ev2Idx = i
			}
		}
		if ev1Idx < 0 || ev2Idx < 0 || ev2Idx <= ev1Idx+1 || eLines[ev2Idx-1] != "" {
			t.Fatalf("expected 1-line blank gap between Events sub-tab entries (ev1=%d ev2=%d):\n%s", ev1Idx, ev2Idx, eventsOut)
		}
	})

	t.Run("Pool, Drift, Pending, Doctor, and Event dossiers have Hero blank line, uniform 1-space indent, and hanging wraps", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

		cases := []struct {
			name    string
			out     string
			headers []string
		}{
			{
				name: "Pool",
				out: formatNodePoolInspector(NodePoolSummary{
					Name:                "clickhouse",
					Ready:               true,
					NodeClassRef:        "default",
					ConsolidationPolicy: "WhenEmptyOrUnderutilized",
					ConsolidateAfter:    "30s",
					NodeCount:           2,
					OnDemandCount:       2,
					MonthlyUSD:          262.10,
					Taints:              []model.Taint{{Key: "workload", Value: "clickhouse-high-memory-analytics", Effect: "NoSchedule"}},
				}, 52),
				headers: []string{"FLEET & RESOURCES", "BUDGETS", "TAINTS", "RUN"},
			},
			{
				name: "Drift",
				out: formatDriftInspector(analyzer.DriftEntry{
					NodeName:       "ip-10-10-131-223.ec2.internal",
					NodeClaimName:  "clickhouse-abc12",
					NodePoolName:   "clickhouse",
					InstanceType:   "m8g.xlarge",
					CapacityType:   "on-demand",
					Zone:           "us-east-1b",
					ImageID:        "ami-0123456789abcdef0",
					DriftReason:    "AMIDrift",
					RotationStatus: "BLOCKED",
					BlockerSummary: "PodDisruptionBudget analytics/clickhouse-strict-pdb allows 0 disruptions during rotation",
				}, nil, 52),
				headers: []string{"IDENTITY", "DRIFT", "BLOCKERS", "RUN"},
			},
			{
				name: "Pending",
				out: formatPendingInspector(analyzer.PendingPodDiagnosis{
					Namespace: "analytics",
					PodName:   "clickhouse-shard-2",
					Requests:  model.ResourceList{CPUMillis: 4000, MemoryBytes: 16 * 1024 * 1024 * 1024},
					Summary:   "No NodePool satisfied pod affinity and topology spread constraints across availability zones",
					PoolResults: []analyzer.NodePoolMatchResult{
						{NodePoolName: "clickhouse", Verdict: "REJECTED", Reasons: []string{"insufficient CPU limit remaining on pool"}},
					},
				}, 52),
				headers: []string{"IDENTITY", "NODEPOOL EVALUATION", "RECENT EVENTS", "RUN"},
			},
			{
				name: "Doctor",
				out: formatDoctorInspector(analyzer.DoctorCheck{
					ID:       "KARP003",
					Title:    "Zero-Disruption PodDisruptionBudget",
					Severity: analyzer.SeverityWarn,
					Count:    2,
					Message:  "Two PodDisruptionBudgets allow zero voluntary disruptions and prevent Karpenter from consolidating underutilized nodes",
					Targets:  []string{"analytics/clickhouse-pdb"},
					Hint:     "kubectl get pdb -A",
				}, 52),
				headers: []string{"FINDING", "AFFECTED TARGETS", "RUN"},
			},
			{
				name: "Event",
				out: formatEventInspector(analyzer.CategorizedEvent{
					Category:       analyzer.EventCategoryDisruption,
					Reason:         "DisruptionBlocked",
					InvolvedKind:   "Node",
					InvolvedObject: "ip-10-10-131-223.ec2.internal",
					Count:          3,
					LastTimestamp:  now.Add(-2 * time.Minute),
					Type:           "Warning",
					Message:        "Cannot disrupt node because PodDisruptionBudget analytics/clickhouse-pdb has disruptionsAllowed=0 across all replicas",
				}, now, nil, nil, 52),
				headers: []string{"IDENTITY", "EVENT MESSAGE", "OBJECT CONTEXT (NODE)", "MID-DRAIN STATUS", "RUN"},
			},
		}

		for _, tc := range cases {
			plain := stripANSI(tc.out)
			lines := strings.Split(plain, "\n")
			if len(lines) < 4 || lines[0] == "" || lines[1] != "" || lines[2] == "" {
				t.Fatalf("%s dossier missing Hero Title + blank line + breadcrumb:\n%s", tc.name, plain)
			}
			inSection := ""
			for i, ln := range lines {
				if ln == "" {
					continue
				}
				isHdr := false
				for _, h := range tc.headers {
					if strings.HasPrefix(ln, h) {
						inSection = h
						isHdr = true
						break
					}
				}
				if isHdr || inSection == "" {
					continue
				}
				if !strings.HasPrefix(ln, " ") {
					t.Fatalf("%s dossier line %d in section %q snapped to col 0: %q\nfull:\n%s", tc.name, i, inSection, ln, plain)
				}
			}
		}
	})

	t.Run("all 7 multi-monitor sizes pass assertFrameBounds with zero overflow across all tabs and sub-tabs", func(t *testing.T) {
		t.Parallel()
		sizes := []struct {
			name string
			w, h int
		}{
			{"80x24", 80, 24},
			{"100x30", 100, 30},
			{"120x35", 120, 35},
			{"145x42", 145, 42},
			{"192x51", 192, 51},
			{"260x65", 260, 65},
			{"320x80", 320, 80},
		}
		for _, sz := range sizes {
			m := NewModel(ModelOptions{Bundle: demoBundle(t), Demo: true})
			updated, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			m = updated.(Model)

			for _, tabKey := range []string{"1", "2", "3", "4", "5"} {
				m, _ = sendKey(m, tabKey)
				assertFrameBounds(t, sz.name+"_tab"+tabKey, m.View(), sz.w, sz.h)
			}
			// Check Node Dossier sub-tabs (Overview, Pods, Events) too.
			m, _ = sendKey(m, "1")
			for _, sub := range []string{"Overview", "Pods", "Events"} {
				assertFrameBounds(t, sz.name+"_"+sub, m.View(), sz.w, sz.h)
				m, _ = sendKey(m, "]")
			}
		}
	})
}
