package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
	"github.com/sureshkrishnan-v/karplens/internal/model"
)

// Tab identifies one of the five primary views in the center main pane.
type Tab int

const (
	// TabNodes shows Karpenter nodes with inline CPU/Mem gauges, cost, and disruption verdicts.
	TabNodes Tab = iota
	// TabPending shows unschedulable Pending pods and NodePool rejection analysis.
	TabPending
	// TabDrift shows drifted NodeClaims and rotation readiness.
	TabDrift
	// TabDoctor shows KARP001-KARP011 cluster health checks.
	TabDoctor
	// TabEvents shows categorized Karpenter Spot, capacity, and disruption events plus mid-drain nodes.
	TabEvents
)

const tabCount = 5

// String returns a readable label for Tab.
func (t Tab) String() string {
	switch t {
	case TabNodes:
		return "Nodes"
	case TabPending:
		return "Pending"
	case TabDrift:
		return "Drift"
	case TabDoctor:
		return "Doctor"
	case TabEvents:
		return "Events"
	default:
		return fmt.Sprintf("Tab(%d)", int(t))
	}
}

// FocusPane identifies which pane currently holds keyboard focus.
type FocusPane int

const (
	// FocusSidebar focuses the left NodePools sidebar pane.
	FocusSidebar FocusPane = iota
	// FocusMain focuses the center table pane.
	FocusMain
	// FocusDossier focuses the right Detail Dossier pane.
	FocusDossier
)

// String returns a readable label for FocusPane.
func (f FocusPane) String() string {
	switch f {
	case FocusSidebar:
		return "Sidebar"
	case FocusMain:
		return "Main"
	case FocusDossier:
		return "Dossier"
	default:
		return fmt.Sprintf("Focus(%d)", int(f))
	}
}

// dossierTab identifies the active sub-tab inside the Right Node Dossier pane.
type dossierTab int

const (
	dossierTabOverview dossierTab = iota
	dossierTabPods
	dossierTabEvents
)

const dossierTabCount = 3

func (d dossierTab) String() string {
	switch d {
	case dossierTabOverview:
		return "Overview"
	case dossierTabPods:
		return "Pods"
	case dossierTabEvents:
		return "Events"
	default:
		return fmt.Sprintf("DossierTab(%d)", int(d))
	}
}

// SortColumn identifies the active sort key for the Nodes table.
type SortColumn int

const (
	// SortBlocked sorts nodes by blocked monthly consolidation savings.
	SortBlocked SortColumn = iota
	// SortMonthly sorts nodes by total monthly spend.
	SortMonthly
	// SortCPU sorts nodes by CPU request utilization percentage.
	SortCPU
	// SortMem sorts nodes by memory request utilization percentage.
	SortMem
	// SortName sorts nodes lexicographically by node name.
	SortName
)

const sortColumnCount = 5

// String returns the human-readable column label for SortColumn.
func (s SortColumn) String() string {
	switch s {
	case SortBlocked:
		return "Blocked $/mo"
	case SortMonthly:
		return "Monthly $"
	case SortCPU:
		return "CPU%"
	case SortMem:
		return "Mem%"
	case SortName:
		return "Name"
	default:
		return "Blocked $/mo"
	}
}

// ModelOptions configures a new Bubble Tea dashboard Model.
type ModelOptions struct {
	Bundle    *SnapshotBundle
	RefreshFn func(ctx context.Context) (*SnapshotBundle, error)
	Interval  time.Duration
	Demo      bool
	ExportDir string
	DebugLog  func(format string, args ...any)
	CopyFn    func(string) error
}

// Model is the Elm-MVU Bubble Tea state machine for `karplens top`.
type Model struct {
	bundle    *SnapshotBundle
	refreshFn func(ctx context.Context) (*SnapshotBundle, error)
	interval  time.Duration
	demo      bool
	exportDir string
	debugLog  func(format string, args ...any)
	copyFn    func(string) error

	width  int
	height int

	focus         FocusPane
	preZoomFocus  FocusPane
	zoomPool      bool
	sidebarCursor int    // 0 = All Pools, 1..len(NodePools) = specific pool
	selectedPool  string // "" means All Pools

	activeTab       Tab
	cursors         [tabCount]int
	offsets         [tabCount]int
	inspectorScroll int
	dossierTab      dossierTab
	showDaemonSets  bool
	dossierZoom     bool
	mainZoom        bool
	showJSON        bool

	sortCol  SortColumn
	sortDesc bool

	filterActive bool
	filterText   string

	showSimulator bool
	simCursor     int
	simSelected   map[string]bool

	paused     bool
	showHelp   bool
	refreshing bool
	lastErr    string
	toast      string
	toastID    int
	quitting   bool
}

type tickMsg time.Time

type refreshResultMsg struct {
	bundle   *SnapshotBundle
	err      error
	duration time.Duration
}

type exportResultMsg struct {
	path string
	err  error
}

type clearToastMsg struct {
	id int
}

const (
	defaultRefreshInterval = 10 * time.Second
	toastDuration          = 4 * time.Second
	minWidth               = 50
	minHeight              = 18
	medium2PaneWidth       = 80
	wide3PaneWidth         = 120
)

// NewModel creates a ready-to-run Bubble Tea dashboard Model.
func NewModel(opts ModelOptions) Model {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultRefreshInterval
	}
	exportDir := strings.TrimSpace(opts.ExportDir)
	if exportDir == "" {
		exportDir = "."
	}
	copyFn := opts.CopyFn
	if copyFn == nil {
		copyFn = copyToClipboard
	}
	m := Model{
		bundle:      opts.Bundle,
		refreshFn:   opts.RefreshFn,
		interval:    interval,
		demo:        opts.Demo,
		exportDir:   exportDir,
		debugLog:    opts.DebugLog,
		copyFn:      copyFn,
		width:       140,
		height:      40,
		focus:       FocusMain,
		activeTab:   TabNodes,
		sortCol:     SortBlocked,
		sortDesc:    true,
		simSelected: make(map[string]bool),
	}
	m.initSimSelection()
	return m
}

func (m Model) debugf(format string, args ...any) {
	if m.debugLog != nil {
		m.debugLog(format, args...)
	}
}

func (m *Model) initSimSelection() {
	if m.simSelected == nil {
		m.simSelected = make(map[string]bool)
	}
	if m.bundle == nil {
		return
	}
	for _, b := range m.bundle.WhatIf {
		if _, exists := m.simSelected[b.Label]; !exists {
			m.simSelected[b.Label] = true
		}
	}
}

// Init schedules the initial live-refresh tick when running against a live cluster.
func (m Model) Init() tea.Cmd {
	if !m.demo && m.refreshFn != nil && m.interval > 0 {
		return tickCmd(m.interval)
	}
	return nil
}

// Update processes keyboard, mouse, resize, refresh, and export messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.width < wide3PaneWidth && m.focus == FocusSidebar {
			m.focus = FocusMain
		}
		if m.width < medium2PaneWidth && m.focus == FocusDossier && !m.dossierZoom {
			m.focus = FocusMain
		}
		if m.width >= wide3PaneWidth {
			leftW, centerW, rightW := m.threePaneWidths(m.width)
			m.debugf("resize width=%d height=%d layout=3pane leftW=%d centerW=%d rightW=%d", m.width, m.height, leftW, centerW, rightW)
		} else if m.width >= medium2PaneWidth {
			m.debugf("resize width=%d height=%d layout=2pane", m.width, m.height)
		} else {
			m.debugf("resize width=%d height=%d layout=1pane", m.width, m.height)
		}
		return m, nil

	case tickMsg:
		if m.demo || m.refreshFn == nil {
			return m, nil
		}
		if m.paused || m.refreshing {
			return m, tickCmd(m.interval)
		}
		m.refreshing = true
		return m, tea.Batch(tickCmd(m.interval), refreshCmd(m.refreshFn))

	case refreshResultMsg:
		m.refreshing = false
		nodeCount := 0
		if msg.bundle != nil && msg.bundle.Cost != nil {
			nodeCount = len(msg.bundle.Cost.Nodes)
		}
		m.debugf("refresh duration=%s nodes=%d err=%v", msg.duration.Round(time.Millisecond), nodeCount, msg.err)
		if msg.err != nil {
			m.lastErr = msg.err.Error()
			return m, nil
		}
		if msg.bundle != nil {
			m.bundle = msg.bundle
			m.lastErr = ""
			m.initSimSelection()
			m = m.clampCursors()
		}
		return m, nil

	case exportResultMsg:
		m.toastID++
		if msg.err != nil {
			m.toast = fmt.Sprintf("Export failed: %v", msg.err)
		} else {
			m.toast = fmt.Sprintf("Exported %s", filepath.Base(msg.path))
		}
		return m, clearToastCmd(m.toastID)

	case clearToastMsg:
		if msg.id == m.toastID {
			m.toast = ""
		}
		return m, nil

	case tea.MouseMsg:
		return m.handleMouse(msg), nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	m.debugf("key=%q focus=%s tab=%s dossierTab=%s zoom=%t mainZoom=%t pool=%q cursor=%d scroll=%d",
		key, m.focus, m.activeTab, m.dossierTab, m.dossierZoom, m.mainZoom, m.selectedPool, m.cursors[m.activeTab], m.inspectorScroll)
	if key == "ctrl+c" {
		m.quitting = true
		return m, tea.Quit
	}

	if m.showHelp {
		switch key {
		case "esc", "?", "q":
			m.showHelp = false
		}
		return m, nil
	}

	if m.showSimulator {
		return m.handleSimulatorKey(key), nil
	}

	if m.filterActive {
		switch key {
		case "enter":
			m.filterActive = false
			m = m.clampCursors()
		case "esc":
			m.filterActive = false
			m.filterText = ""
			m.cursors[m.activeTab] = 0
			m.offsets[m.activeTab] = 0
			m.inspectorScroll = 0
		case "backspace":
			runes := []rune(m.filterText)
			if len(runes) > 0 {
				m.filterText = string(runes[:len(runes)-1])
				m.cursors[m.activeTab] = 0
				m.offsets[m.activeTab] = 0
				m.inspectorScroll = 0
			}
		default:
			if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
				m.filterText += string(msg.Runes)
				m.cursors[m.activeTab] = 0
				m.offsets[m.activeTab] = 0
				m.inspectorScroll = 0
			}
		}
		return m, nil
	}

	switch key {
	case "q":
		m.quitting = true
		return m, tea.Quit

	case "?":
		m.showHelp = !m.showHelp
		return m, nil

	case "w":
		m.showSimulator = true
		m.initSimSelection()
		if m.bundle != nil && m.simCursor >= len(m.bundle.WhatIf) {
			m.simCursor = 0
		}
		return m, nil

	case "h", "left":
		if m.isZoomedNodeDossier() {
			m = m.cycleDossierTab(-1)
		} else if !m.dossierZoom && !m.mainZoom {
			switch m.focus {
			case FocusDossier:
				m.focus = FocusMain
			case FocusMain:
				if m.width >= wide3PaneWidth {
					m.focus = FocusSidebar
					m.inspectorScroll = 0
				}
			}
		}
	case "l", "right":
		if m.isZoomedNodeDossier() {
			m = m.cycleDossierTab(1)
		} else if !m.dossierZoom && !m.mainZoom {
			switch m.focus {
			case FocusSidebar:
				m.focus = FocusMain
				m.inspectorScroll = 0
			case FocusMain:
				if m.width >= medium2PaneWidth {
					m.focus = FocusDossier
				}
			case FocusDossier:
				if m.activeTab == TabNodes && !m.showJSON {
					m = m.cycleDossierTab(1)
				}
			}
		}

	case "z":
		switch {
		case m.mainZoom:
			m.mainZoom = false
			m.focus = FocusMain
			m.debugf("zoom(main) true -> false")
		case m.dossierZoom:
			prevFocus := m.focus
			m.dossierZoom = false
			restore := m.preZoomFocus
			wasPool := m.zoomPool
			m.zoomPool = false
			switch {
			case wasPool && m.width >= wide3PaneWidth:
				m.focus = FocusSidebar
			case restore == FocusMain:
				m.focus = FocusMain
			case restore == FocusSidebar && m.width >= wide3PaneWidth:
				m.focus = FocusSidebar
			case m.width < medium2PaneWidth && m.focus == FocusDossier:
				m.focus = FocusMain
			}
			if maxS := m.dossierMaxScroll(); m.inspectorScroll > maxS {
				m.inspectorScroll = maxS
			}
			m.debugf("zoom true -> false focus=%s -> %s zoomPool=%t", prevFocus, m.focus, m.zoomPool)
		case m.focus == FocusMain:
			m.mainZoom = true
			m.debugf("zoom(main) false -> true tab=%s", m.activeTab)
		default:
			prevFocus := m.focus
			m.dossierZoom = true
			m.preZoomFocus = m.focus
			m.zoomPool = m.focus == FocusSidebar && m.sidebarCursor > 0
			m.focus = FocusDossier
			if maxS := m.dossierMaxScroll(); m.inspectorScroll > maxS {
				m.inspectorScroll = maxS
			}
			m.debugf("zoom false -> true focus=%s -> %s zoomPool=%t", prevFocus, m.focus, m.zoomPool)
		}

	case "1":
		if m.isZoomedNodeDossier() {
			m = m.setDossierTab(dossierTabOverview)
		} else {
			m.dossierZoom = false
			m.zoomPool = false
			m.focus = FocusMain
			m = m.switchTab(TabNodes)
		}
	case "2":
		if m.isZoomedNodeDossier() {
			m = m.setDossierTab(dossierTabPods)
		} else {
			m.dossierZoom = false
			m.zoomPool = false
			m.focus = FocusMain
			m = m.switchTab(TabPending)
		}
	case "3":
		if m.isZoomedNodeDossier() {
			m = m.setDossierTab(dossierTabEvents)
		} else {
			m.dossierZoom = false
			m.zoomPool = false
			m.focus = FocusMain
			m = m.switchTab(TabDrift)
		}
	case "4":
		m.dossierZoom = false
		m.zoomPool = false
		m.focus = FocusMain
		m = m.switchTab(TabDoctor)
	case "5":
		m.dossierZoom = false
		m.zoomPool = false
		m.focus = FocusMain
		m = m.switchTab(TabEvents)
	case "tab":
		if m.isZoomedNodeDossier() {
			m = m.cycleDossierTab(1)
		} else {
			m.dossierZoom = false
			m.zoomPool = false
			m.focus = FocusMain
			m = m.switchTab(Tab((int(m.activeTab) + 1) % tabCount))
		}
	case "shift+tab":
		if m.isZoomedNodeDossier() {
			m = m.cycleDossierTab(-1)
		} else {
			m.dossierZoom = false
			m.zoomPool = false
			m.focus = FocusMain
			m = m.switchTab(Tab((int(m.activeTab) + tabCount - 1) % tabCount))
		}

	case "j", "down":
		switch m.focus {
		case FocusSidebar:
			m = m.moveSidebarCursor(1)
		case FocusDossier:
			m = m.scrollDossier(1)
		default:
			m = m.moveCursor(1)
		}
	case "k", "up":
		switch m.focus {
		case FocusSidebar:
			m = m.moveSidebarCursor(-1)
		case FocusDossier:
			m = m.scrollDossier(-1)
		default:
			m = m.moveCursor(-1)
		}
	case "g", "home":
		switch m.focus {
		case FocusSidebar:
			m = m.setSidebarCursor(0)
		case FocusDossier:
			m.inspectorScroll = 0
		default:
			m.cursors[m.activeTab] = 0
			m.offsets[m.activeTab] = 0
			m.inspectorScroll = 0
		}
	case "G", "end":
		switch m.focus {
		case FocusSidebar:
			m = m.setSidebarCursor(m.sidebarCount() - 1)
		case FocusDossier:
			m.inspectorScroll = m.dossierMaxScroll()
		default:
			n := m.activeRowCount()
			if n > 0 {
				m.cursors[m.activeTab] = n - 1
				m.inspectorScroll = 0
			}
		}
	case "ctrl+d", "pgdown":
		step := m.halfPageStep()
		switch m.focus {
		case FocusSidebar:
			m = m.moveSidebarCursor(step)
		case FocusDossier:
			m = m.scrollDossier(step)
		default:
			m = m.moveCursor(step)
		}
	case "ctrl+u", "pgup":
		step := m.halfPageStep()
		switch m.focus {
		case FocusSidebar:
			m = m.moveSidebarCursor(-step)
		case FocusDossier:
			m = m.scrollDossier(-step)
		default:
			m = m.moveCursor(-step)
		}

	case "enter":
		switch m.focus {
		case FocusSidebar:
			m.focus = FocusMain
			m.inspectorScroll = 0
		case FocusMain:
			if m.mainZoom {
				m.mainZoom = false
				m.preZoomFocus = FocusMain
				m.zoomPool = false
				m.dossierZoom = true
				m.focus = FocusDossier
				m.debugf("zoom(enter) main -> dossier tab=%s", m.activeTab)
			} else if m.width >= medium2PaneWidth {
				m.focus = FocusDossier
			} else {
				m.preZoomFocus = FocusMain
				m.zoomPool = false
				m.dossierZoom = true
				m.focus = FocusDossier
			}
		case FocusDossier:
			prevZoom := m.dossierZoom
			m.dossierZoom = !m.dossierZoom
			if m.dossierZoom {
				m.preZoomFocus = FocusDossier
				m.zoomPool = false
			} else {
				wasPool := m.zoomPool
				m.zoomPool = false
				if wasPool && m.width >= wide3PaneWidth {
					m.focus = FocusSidebar
				} else if m.width < medium2PaneWidth {
					m.focus = FocusMain
				}
			}
			m.debugf("zoom(enter) %t -> %t focus=%s", prevZoom, m.dossierZoom, m.focus)
		}

	case "s":
		m.sortCol = SortColumn((int(m.sortCol) + 1) % sortColumnCount)
		m.sortDesc = m.sortCol != SortName
		m.cursors[TabNodes] = 0
		m.offsets[TabNodes] = 0
		m.inspectorScroll = 0
	case "S":
		m.sortDesc = !m.sortDesc
		m.cursors[TabNodes] = 0
		m.offsets[TabNodes] = 0
		m.inspectorScroll = 0

	case "/":
		m.dossierZoom = false
		m.zoomPool = false
		m.filterActive = true
		m.focus = FocusMain

	case "esc":
		switch {
		case m.mainZoom:
			m.mainZoom = false
			m.debugf("zoom(main,esc) true -> false")
		case m.dossierZoom:
			wasPool := m.zoomPool
			m.dossierZoom = false
			m.zoomPool = false
			if wasPool && m.width >= wide3PaneWidth {
				m.focus = FocusSidebar
			} else if m.width < medium2PaneWidth && m.focus == FocusDossier {
				m.focus = FocusMain
			}
			m.debugf("zoom(esc) true -> false focus=%s", m.focus)
		case m.showJSON:
			m.showJSON = false
			m.inspectorScroll = 0
		case m.focus == FocusDossier:
			m.focus = FocusMain
		case m.filterText != "":
			m.filterText = ""
			m.cursors[m.activeTab] = 0
			m.offsets[m.activeTab] = 0
			m.inspectorScroll = 0
		case m.selectedPool != "":
			m = m.setSidebarCursor(0)
		case m.focus == FocusSidebar:
			m.focus = FocusMain
		case m.activeTab != TabNodes:
			m = m.switchTab(TabNodes)
		}

	case "J":
		m.showJSON = !m.showJSON
		m.inspectorScroll = 0

	case "[":
		prevTab := m.dossierTab
		m.dossierTab = dossierTab((int(m.dossierTab) + dossierTabCount - 1) % dossierTabCount)
		m.showJSON = false
		if m.focus == FocusSidebar && m.sidebarCursor > 0 && m.activeTab == TabNodes {
			m.focus = FocusMain
		}
		m.inspectorScroll = 0
		m.debugf("dossierTab %s -> %s", prevTab, m.dossierTab)
	case "]":
		prevTab := m.dossierTab
		m.dossierTab = dossierTab((int(m.dossierTab) + 1) % dossierTabCount)
		m.showJSON = false
		if m.focus == FocusSidebar && m.sidebarCursor > 0 && m.activeTab == TabNodes {
			m.focus = FocusMain
		}
		m.inspectorScroll = 0
		m.debugf("dossierTab %s -> %s", prevTab, m.dossierTab)

	case "d":
		if m.activeTab == TabNodes && !m.showJSON && !m.showingPoolDossier() && m.dossierTab == dossierTabOverview {
			prevDS := m.showDaemonSets
			m.dossierTab = dossierTabPods
			m.showDaemonSets = true
			m.inspectorScroll = 0
			m.debugf("dossierTab Overview -> Pods; showDaemonSets %t -> true", prevDS)
		} else if m.dossierTab == dossierTabPods || m.focus == FocusDossier || m.dossierZoom {
			prevDS := m.showDaemonSets
			m.showDaemonSets = !m.showDaemonSets
			if maxS := m.dossierMaxScroll(); m.inspectorScroll > maxS {
				m.inspectorScroll = maxS
			}
			m.debugf("showDaemonSets %t -> %t", prevDS, m.showDaemonSets)
		}

	case " ":
		if m.demo || m.refreshFn == nil {
			m.toastID++
			m.toast = "Live refresh disabled in --demo mode"
			return m, clearToastCmd(m.toastID)
		}
		m.paused = !m.paused

	case "r":
		if m.demo || m.refreshFn == nil {
			m.toastID++
			m.toast = "Demo snapshot (offline)"
			return m, clearToastCmd(m.toastID)
		}
		if !m.refreshing {
			m.refreshing = true
			return m, refreshCmd(m.refreshFn)
		}

	case "e":
		if m.bundle != nil {
			ts := time.Now().UTC().Format("20060102-150405")
			target := filepath.Join(m.exportDir, fmt.Sprintf("karplens-report-%s.json", ts))
			return m, exportCmd(m.bundle, target)
		}

	case "y":
		cmd := m.currentCopyCommand()
		if cmd == "" {
			m.toastID++
			m.toast = "Nothing to copy"
			return m, clearToastCmd(m.toastID)
		}
		copyFn := m.copyFn
		if copyFn == nil {
			copyFn = copyToClipboard
		}
		if err := copyFn(cmd); err != nil {
			m.toastID++
			m.toast = fmt.Sprintf("Copy failed: %v", err)
			m.debugf("yank cmd=%q err=%v", cmd, err)
			return m, clearToastCmd(m.toastID)
		}
		m.toastID++
		m.toast = fmt.Sprintf("Copied: %s", cmd)
		m.debugf("yank cmd=%q", cmd)
		return m, clearToastCmd(m.toastID)
	}

	return m, nil
}

func (m Model) handleSimulatorKey(key string) Model {
	n := 0
	if m.bundle != nil {
		n = len(m.bundle.WhatIf)
	}
	switch key {
	case "w", "esc", "q":
		m.showSimulator = false
	case "j", "down":
		if n > 0 && m.simCursor < n-1 {
			m.simCursor++
		}
	case "k", "up":
		if m.simCursor > 0 {
			m.simCursor--
		}
	case " ", "enter":
		if n > 0 && m.simCursor >= 0 && m.simCursor < n {
			lbl := m.bundle.WhatIf[m.simCursor].Label
			m.simSelected[lbl] = !m.simSelected[lbl]
		}
	case "a":
		if n > 0 {
			allSelected := true
			for _, b := range m.bundle.WhatIf {
				if !m.simSelected[b.Label] {
					allSelected = false
					break
				}
			}
			for _, b := range m.bundle.WhatIf {
				m.simSelected[b.Label] = !allSelected
			}
		}
	}
	return m
}

func (m Model) handleMouse(msg tea.MouseMsg) Model {
	if m.showHelp || m.showSimulator || m.width < minWidth || m.height < minHeight {
		return m
	}

	ribH := m.ribbonHeight(m.width)
	tabY := ribH
	bodyStartY := ribH + 1

	switch msg.Button {
	case tea.MouseButtonWheelUp:
		if m.dossierZoom {
			return m.scrollDossier(-3)
		}
		if m.mainZoom {
			return m.moveCursor(-1)
		}
		if m.width >= wide3PaneWidth {
			sbW, mainW, _ := m.threePaneWidths(m.width)
			switch {
			case msg.X < sbW:
				return m.moveSidebarCursor(-1)
			case msg.X >= sbW+1+mainW:
				return m.scrollDossier(-3)
			default:
				return m.moveCursor(-1)
			}
		}
		if m.width >= medium2PaneWidth {
			topH := m.twoPaneTopHeight(m.bodyHeight())
			if msg.Y >= bodyStartY+topH {
				return m.scrollDossier(-3)
			}
		}
		return m.moveCursor(-1)

	case tea.MouseButtonWheelDown:
		if m.dossierZoom {
			return m.scrollDossier(3)
		}
		if m.mainZoom {
			return m.moveCursor(1)
		}
		if m.width >= wide3PaneWidth {
			sbW, mainW, _ := m.threePaneWidths(m.width)
			switch {
			case msg.X < sbW:
				return m.moveSidebarCursor(1)
			case msg.X >= sbW+1+mainW:
				return m.scrollDossier(3)
			default:
				return m.moveCursor(1)
			}
		}
		if m.width >= medium2PaneWidth {
			topH := m.twoPaneTopHeight(m.bodyHeight())
			if msg.Y >= bodyStartY+topH {
				return m.scrollDossier(3)
			}
		}
		return m.moveCursor(1)

	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return m
		}
		if msg.Y == tabY {
			tabIdx := m.tabAtX(msg.X)
			if tabIdx >= 0 && tabIdx < tabCount {
				m.dossierZoom = false
				m.focus = FocusMain
				return m.switchTab(Tab(tabIdx))
			}
		}
		if m.dossierZoom {
			m.focus = FocusDossier
			return m
		}
		vPad, _ := panePadding(m.width)
		topPad := vPad / 2
		tableStartY := bodyStartY + 1 + topPad + 2 // border (1) + topPad + header (1) + hairline (1)
		sidebarStartY := bodyStartY + 1 + topPad + 1
		if m.mainZoom {
			m.focus = FocusMain
			if msg.Y >= tableStartY {
				rowIdx := m.offsets[m.activeTab] + (msg.Y - tableStartY)
				if rowIdx >= 0 && rowIdx < m.activeRowCount() {
					m.cursors[m.activeTab] = rowIdx
					m.inspectorScroll = 0
				}
			}
			return m
		}
		if m.width >= wide3PaneWidth {
			sbW, mainW, _ := m.threePaneWidths(m.width)
			switch {
			case msg.X < sbW:
				m.focus = FocusSidebar
				if msg.Y >= sidebarStartY {
					idx := m.sidebarItemAtY(msg.Y - sidebarStartY)
					if idx >= 0 && idx < m.sidebarCount() {
						return m.setSidebarCursor(idx)
					}
				}
				return m
			case msg.X >= sbW+1+mainW:
				m.focus = FocusDossier
				return m
			default:
				m.focus = FocusMain
			}
		} else if m.width >= medium2PaneWidth {
			topH := m.twoPaneTopHeight(m.bodyHeight())
			if msg.Y >= bodyStartY+topH {
				m.focus = FocusDossier
				return m
			}
			m.focus = FocusMain
		}
		if msg.Y >= tableStartY {
			rowIdx := m.offsets[m.activeTab] + (msg.Y - tableStartY)
			if rowIdx >= 0 && rowIdx < m.activeRowCount() {
				m.cursors[m.activeTab] = rowIdx
				m.inspectorScroll = 0
			}
		}
	}

	return m
}

func (m Model) sidebarSpacious(innerH int) bool {
	if m.bundle == nil || len(m.bundle.NodePools) == 0 {
		return false
	}
	return innerH >= len(m.bundle.NodePools)*3+4
}

func (m Model) sidebarItemAtY(relY int) int {
	if relY < 0 {
		return -1
	}
	if relY == 0 {
		return 0 // All Pools
	}
	vPad, _ := panePadding(m.width)
	innerH := m.bodyHeight() - 2 - vPad
	if innerH < 3 {
		innerH = 3
	}
	firstPoolRelY := 2 // immediately after the 1-line divider
	poolStride := 2
	if m.sidebarSpacious(innerH) {
		firstPoolRelY = 3 // 1-line divider + 1 blank line below it
		poolStride = 3    // 2 lines per pool + 1 blank line between pools
	}
	if relY < firstPoolRelY {
		return -1
	}
	offset := relY - firstPoolRelY
	if poolStride == 3 && offset%poolStride == 2 {
		return -1 // blank separator line between pool cards
	}
	idx := 1 + offset/poolStride
	if idx >= m.sidebarCount() {
		return -1
	}
	return idx
}

func (m Model) tabAtX(x int) int {
	labels := m.tabLabels()
	pos := 1 // leading 1-space left padding on tab bar
	for i, lbl := range labels {
		w := len([]rune(lbl)) + 2 // padding(0,1)
		if x >= pos && x < pos+w {
			return i
		}
		pos += w + 1
	}
	return -1
}

func (m Model) sidebarCount() int {
	if m.bundle == nil {
		return 1
	}
	return 1 + len(m.bundle.NodePools)
}

func (m Model) moveSidebarCursor(delta int) Model {
	return m.setSidebarCursor(m.sidebarCursor + delta)
}

func (m Model) setSidebarCursor(idx int) Model {
	n := m.sidebarCount()
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	m.sidebarCursor = idx
	if idx == 0 || m.bundle == nil || idx-1 >= len(m.bundle.NodePools) {
		m.selectedPool = ""
	} else {
		m.selectedPool = m.bundle.NodePools[idx-1].Name
	}
	m.cursors[m.activeTab] = 0
	m.offsets[m.activeTab] = 0
	m.inspectorScroll = 0
	return m.clampCursors()
}

func (m Model) isZoomedNodeDossier() bool {
	return m.dossierZoom && !m.zoomPool && m.activeTab == TabNodes && !m.showJSON
}

func (m Model) setDossierTab(next dossierTab) Model {
	prevTab := m.dossierTab
	m.dossierTab = next
	m.inspectorScroll = 0
	m.debugf("dossierTab %s -> %s", prevTab, m.dossierTab)
	return m
}

func (m Model) cycleDossierTab(delta int) Model {
	next := dossierTab((int(m.dossierTab) + delta%dossierTabCount + dossierTabCount) % dossierTabCount)
	return m.setDossierTab(next)
}

func (m Model) switchTab(t Tab) Model {
	m.activeTab = t
	m.inspectorScroll = 0
	return m.clampCursors()
}

func (m Model) moveCursor(delta int) Model {
	n := m.activeRowCount()
	if n == 0 {
		m.cursors[m.activeTab] = 0
		m.offsets[m.activeTab] = 0
		return m
	}
	cur := m.cursors[m.activeTab] + delta
	if cur < 0 {
		cur = 0
	}
	if cur >= n {
		cur = n - 1
	}
	m.cursors[m.activeTab] = cur
	m.inspectorScroll = 0
	return m
}

func (m Model) bodyHeight() int {
	w, h := m.width, m.height
	if w <= 0 {
		w = 140
	}
	if h <= 0 {
		h = 40
	}
	bh := h - m.ribbonHeight(w) - 2
	if bh < 8 {
		bh = 8
	}
	return bh
}

func (m Model) twoPaneTopHeight(bodyH int) int {
	topH := bodyH * 54 / 100
	if topH < 6 {
		topH = 6
	}
	return topH
}

func (m Model) halfPageStep() int {
	step := (m.bodyHeight() - 3) / 2
	if step < 3 {
		step = 3
	}
	return step
}

func (m Model) dossierPaneDimensions() (paneW, paneH int) {
	w := m.width
	if w <= 0 {
		w = 140
	}
	bodyH := m.bodyHeight()
	switch {
	case m.dossierZoom:
		return w, bodyH
	case w >= wide3PaneWidth:
		_, _, inspW := m.threePaneWidths(w)
		return inspW, bodyH
	case w >= medium2PaneWidth:
		topH := m.twoPaneTopHeight(bodyH)
		botH := bodyH - topH
		if botH < 6 {
			botH = 6
		}
		return w, botH
	default:
		return w, bodyH
	}
}

func (m Model) dossierViewportMetrics(paneW, paneH int) (innerW, innerH, chromeLines, bodyH int) {
	vPad, hPad := panePadding(m.width)
	innerW = paneW - 2 - hPad
	innerH = paneH - 2 - vPad
	if innerW < 20 {
		innerW = 20
	}
	if innerH < 3 {
		innerH = 3
	}
	switch {
	case innerH >= 5:
		chromeLines = 3 // header + hairline + blank line
	case innerH >= 4:
		chromeLines = 2 // header + hairline
	default:
		chromeLines = 1 // header only on tiny terminals
	}
	bodyH = innerH - chromeLines
	if bodyH < 1 {
		bodyH = 1
	}
	return innerW, innerH, chromeLines, bodyH
}

func (m Model) dossierMaxScroll() int {
	paneW, paneH := m.dossierPaneDimensions()
	innerW, _, _, bodyH := m.dossierViewportMetrics(paneW, paneH)
	_, body := m.buildInspectorContent(innerW)
	allLines := wrapLines(body, innerW)
	maxScroll := len(allLines) - bodyH
	if maxScroll < 0 {
		return 0
	}
	return maxScroll
}

func (m Model) scrollDossier(delta int) Model {
	next := m.inspectorScroll + delta
	if next < 0 {
		next = 0
	}
	if maxS := m.dossierMaxScroll(); next > maxS {
		next = maxS
	}
	m.inspectorScroll = next
	return m
}

func (m Model) clampCursors() Model {
	counts := [tabCount]int{
		m.nodeRowCount(),
		m.pendingRowCount(),
		m.driftRowCount(),
		m.doctorRowCount(),
		m.eventsRowCount(),
	}
	for i := 0; i < tabCount; i++ {
		if counts[i] == 0 {
			m.cursors[i] = 0
			m.offsets[i] = 0
		} else if m.cursors[i] >= counts[i] {
			m.cursors[i] = counts[i] - 1
		}
	}
	sbMax := m.sidebarCount() - 1
	if m.sidebarCursor > sbMax {
		m.sidebarCursor = sbMax
	}
	if m.sidebarCursor < 0 {
		m.sidebarCursor = 0
	}
	return m
}

func (m Model) activeRowCount() int {
	switch m.activeTab {
	case TabNodes:
		return m.nodeRowCount()
	case TabPending:
		return m.pendingRowCount()
	case TabDrift:
		return m.driftRowCount()
	case TabDoctor:
		return m.doctorRowCount()
	case TabEvents:
		return m.eventsRowCount()
	default:
		return 0
	}
}

func (m Model) nodeRowCount() int {
	rows, _ := m.filteredNodes()
	return len(rows)
}

func (m Model) pendingRowCount() int {
	rows, _ := m.filteredPending()
	return len(rows)
}

func (m Model) driftRowCount() int {
	rows, _ := m.filteredDrift()
	return len(rows)
}

func (m Model) doctorRowCount() int {
	rows, _ := m.filteredDoctor()
	return len(rows)
}

func (m Model) eventsRowCount() int {
	rows, _ := m.filteredEvents()
	return len(rows)
}

// View renders the complete terminal UI frame for the current state.
func (m Model) View() string {
	if m.quitting {
		return ""
	}

	w, h := m.width, m.height
	if w <= 0 {
		w = 140
	}
	if h <= 0 {
		h = 40
	}

	if w < minWidth || h < minHeight {
		return m.renderTinyClamp(w, h)
	}

	if m.showHelp {
		return m.renderHelpOverlay(w, h)
	}

	if m.showSimulator {
		return m.renderSimulatorOverlay(w, h)
	}

	ribbon := m.renderCapacityRibbon(w)
	tabBar := m.renderTabBar(w)
	bodyHeight := m.bodyHeight()

	var body string
	switch {
	case m.dossierZoom:
		body = m.renderInspectorPane(w, bodyHeight)

	case m.mainZoom:
		body = m.renderTablePane(w, bodyHeight)

	case w >= wide3PaneWidth:
		sbW, mainW, inspW := m.threePaneWidths(w)
		sbPane := m.renderSidebarPane(sbW, bodyHeight)
		mainPane := m.renderTablePane(mainW, bodyHeight)
		inspPane := m.renderInspectorPane(inspW, bodyHeight)
		body = lipgloss.JoinHorizontal(lipgloss.Top, sbPane, " ", mainPane, " ", inspPane)

	case w >= medium2PaneWidth:
		topH := m.twoPaneTopHeight(bodyHeight)
		botH := bodyHeight - topH
		if botH < 6 {
			botH = min(6, bodyHeight/2)
			topH = bodyHeight - botH
		}
		mainPane := m.renderTablePane(w, topH)
		inspPane := m.renderInspectorPane(w, botH)
		body = mainPane + "\n" + inspPane

	default:
		// 1-pane narrow layout (50..79 cols).
		body = m.renderTablePane(w, bodyHeight)
	}

	footer := m.renderFooter(w)
	return strings.Join([]string{ribbon, tabBar, body, footer}, "\n")
}

func (m Model) ribbonHeight(w int) int {
	if w >= wide3PaneWidth {
		return 3
	}
	return 4
}

func (m Model) threePaneWidths(totalW int) (sbW, mainW, inspW int) {
	switch {
	case totalW >= 200:
		// 27"-32" QHD/4K ultrawide (200..320+ cols): scale sidebar 26..28,
		// scale Dossier smoothly 72..98, keep Center balanced (100..192+).
		sbW = 26 + (totalW-200)/60
		if sbW > 28 {
			sbW = 28
		}
		rem := totalW - sbW - 2
		inspW = 72 + (totalW-200)*26/120
		if inspW < 72 {
			inspW = 72
		}
		if inspW > 98 {
			inspW = 98
		}
		mainW = rem - inspW
		return sbW, mainW, inspW

	case totalW >= 150:
		// MacBook 15"/16" & 24" 1080p (150..199 cols): balanced 3-pane with
		// Padding(1, 2) across all 3 panes (sbW 25..26 keeps STARVED/LOCKED unclipped).
		sbW = 25
		if totalW >= 170 {
			sbW = 26
		}
		rem := totalW - sbW - 2
		inspW = totalW * 35 / 100
		if inspW < 52 {
			inspW = 52
		}
		if inspW > 68 {
			inspW = 68
		}
		const desiredMain = 78
		mainW = rem - inspW
		if mainW < desiredMain {
			inspW = rem - desiredMain
			if inspW < 45 {
				inspW = 45
			}
			mainW = rem - inspW
		}
		return sbW, mainW, inspW

	default:
		// MacBook 13" fullscreen (120..149 cols): compact 3-pane.
		// Below spaciousPaneWidth (135), panes use Padding(0, 1) (hPad=2)
		// so sbW=22 preserves the full 18-col inner width while freeing +2 cols for Center.
		sbW = 24
		if totalW < spaciousPaneWidth {
			sbW = 22
		} else if totalW >= 140 {
			sbW = 25
		}
		rem := totalW - sbW - 2
		inspW = totalW * 34 / 100
		minInsp := 36
		if totalW >= 145 {
			minInsp = 40
		} else if totalW >= 140 {
			minInsp = 43
		} else if totalW >= 136 {
			minInsp = 39
		}
		if inspW < minInsp {
			inspW = minInsp
		}
		desiredMain := 60
		switch {
		case totalW >= 145:
			desiredMain = 78
		case totalW >= 140:
			desiredMain = 70
		case totalW >= 130:
			desiredMain = 66
		}
		mainW = rem - inspW
		if mainW < desiredMain {
			inspW = rem - desiredMain
			if inspW < minInsp {
				inspW = minInsp
			}
			mainW = rem - inspW
		}
		return sbW, mainW, inspW
	}
}

func (m Model) renderTinyClamp(w, h int) string {
	var b strings.Builder
	b.WriteString(styleWarn.Render(fmt.Sprintf("karplens: terminal too small (%dx%d)", w, h)))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render(fmt.Sprintf("Resize to at least %dx%d or run with --no-tui.", minWidth, minHeight)))
	if m.bundle != nil && m.bundle.Cost != nil {
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("Spend: %s/mo | Trapped: %s/mo | Spot: %.1f%%",
			formatUSD(m.bundle.Cost.TotalMonthlyUSD),
			formatUSD(m.bundle.Cost.BlockedMonthlyUSD),
			m.bundle.Cost.SpotPct))
	}
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("Press q to quit."))
	return b.String()
}

func (m Model) renderCapacityRibbon(w int) string {
	ctxName := "cluster"
	var (
		cpuPct     float64
		memPct     float64
		cpuUsedPct float64
		memUsedPct float64
		hasUsage   bool
		spotPct    float64
		odPct      float64
		monthlyUSD float64
		trappedUSD float64
	)
	if m.bundle != nil {
		if m.bundle.Context != "" {
			ctxName = m.bundle.Context
		}
		cpuPct = m.bundle.ClusterCPUPct
		memPct = m.bundle.ClusterMemPct
		cpuUsedPct = m.bundle.ClusterCPUUsedPct
		memUsedPct = m.bundle.ClusterMemUsedPct
		hasUsage = m.bundle.HasClusterUsage
		if m.bundle.Cost != nil {
			spotPct = m.bundle.Cost.SpotPct
			if m.bundle.Cost.TotalNodes > 0 {
				odPct = 100.0 - spotPct
			}
			monthlyUSD = m.bundle.Cost.TotalMonthlyUSD
			trappedUSD = m.bundle.Cost.BlockedMonthlyUSD
		}
	}

	brand := styleTitle.Render("karplens")
	statusPill := m.renderRibbonStatusPill()
	sep := " " + styleHairline.Render("│") + " "

	trappedVal := styleMuted.Render(formatUSDWhole(trappedUSD) + "/mo")
	if trappedUSD > 0 {
		trappedVal = styleDanger.Render(formatUSDWhole(trappedUSD) + "/mo")
	}
	trappedPart := styleMuted.Render("Trapped") + " " + trappedVal

	innerW := w - 4
	if innerW < 40 {
		innerW = 40
	}

	if w >= wide3PaneWidth {
		wideMetrics := w >= 155
		barW := 4
		switch {
		case w >= 176:
			barW = 6
		case w < 136:
			barW = 3
		}

		cpuGauge := renderRibbonMetric("CPU", cpuPct, cpuUsedPct, hasUsage, barW, wideMetrics)
		memGauge := renderRibbonMetric("Mem", memPct, memUsedPct, hasUsage, barW, wideMetrics)

		var spotGauge string
		switch {
		case w >= 176:
			spotBar := renderSplitBar(spotPct, barW, "━", "━", colorEmerald, colorAmber)
			spotGauge = fmt.Sprintf("%s %s %s %s",
				spotBar,
				styleGood.Render(fmt.Sprintf("%.0f%% Spot", spotPct)),
				styleMuted.Render("·"),
				styleWarn.Render(fmt.Sprintf("%.0f%% OD", odPct)),
			)
		case w >= 136:
			spotGauge = fmt.Sprintf("%s %s %s",
				styleGood.Render(fmt.Sprintf("%.0f%% Spot", spotPct)),
				styleMuted.Render("·"),
				styleWarn.Render(fmt.Sprintf("%.0f%% OD", odPct)),
			)
		default:
			spotGauge = fmt.Sprintf("%s%s%s",
				styleGood.Render(fmt.Sprintf("%.0f%%S", spotPct)),
				styleMuted.Render("·"),
				styleWarn.Render(fmt.Sprintf("%.0f%%OD", odPct)),
			)
		}

		spendPart := styleBold.Render(formatUSDWhole(monthlyUSD) + "/mo")
		if w >= 136 {
			spendPart = styleMuted.Render("Spend") + " " + spendPart
		}

		metrics := strings.Join([]string{cpuGauge, memGauge, spotGauge, spendPart, trappedPart}, sep)
		line := composeRibbonLine(brand, ctxName, metrics, statusPill, innerW)
		return styleRibbonBox.Width(w - 2).Render(line)
	}

	// Compact 2-line ribbon for <120 cols.
	barW := 5
	if w < 80 {
		barW = 3
	}
	spendPart := styleMuted.Render("Spend") + " " + styleBold.Render(formatUSDWhole(monthlyUSD)+"/mo")
	line1Metrics := spendPart + sep + trappedPart
	line1 := composeRibbonLine(brand, ctxName, line1Metrics, statusPill, innerW)

	cpuGauge := renderRibbonMetric("CPU", cpuPct, cpuUsedPct, hasUsage, barW, false)
	memGauge := renderRibbonMetric("Mem", memPct, memUsedPct, hasUsage, barW, false)
	spotGauge := fmt.Sprintf("%s %s %s",
		styleGood.Render(fmt.Sprintf("%.0f%% Spot", spotPct)),
		styleMuted.Render("·"),
		styleWarn.Render(fmt.Sprintf("%.0f%% OD", odPct)),
	)
	line2 := strings.Join([]string{cpuGauge, memGauge, spotGauge}, sep)
	if lipgloss.Width(line2) > innerW {
		line2 = truncateANSILine(line2, innerW)
	}
	content := line1 + "\n" + line2
	return styleRibbonBox.Width(w - 2).Render(content)
}

func (m Model) renderRibbonStatusPill() string {
	switch {
	case m.lastErr != "":
		return styleDanger.Render("● ERR")
	case m.demo:
		return styleInfo.Render("● DEMO")
	case m.paused:
		return styleWarn.Render("● PAUSED")
	default:
		return styleGood.Render(fmt.Sprintf("● LIVE %ds", int(m.interval.Seconds())))
	}
}

func renderRibbonMetric(label string, reqPct, usedPct float64, hasUsage bool, barW int, wide bool) string {
	if hasUsage {
		bar := renderGauge(usedPct, barW)
		usedStyle := stylePctValue(usedPct)
		if wide {
			return fmt.Sprintf("%s %s %s %s",
				styleMuted.Render(label),
				bar,
				usedStyle.Render(fmt.Sprintf("%.0f%% used", usedPct)),
				styleMuted.Render(fmt.Sprintf("(%.0f%% req)", reqPct)),
			)
		}
		return fmt.Sprintf("%s %s %s%s",
			styleMuted.Render(label),
			bar,
			usedStyle.Render(fmt.Sprintf("%.0f%%u", usedPct)),
			styleMuted.Render(fmt.Sprintf("·%.0f%%r", reqPct)),
		)
	}
	bar := renderGauge(reqPct, barW)
	return fmt.Sprintf("%s %s %s %s",
		styleMuted.Render(label),
		bar,
		stylePctValue(reqPct).Render(fmt.Sprintf("%.0f%%", reqPct)),
		styleMuted.Render("req"),
	)
}

func composeRibbonLine(brand, ctxName, metrics, statusPill string, innerW int) string {
	sep := " " + styleHairline.Render("│") + " "
	statusW := lipgloss.Width(statusPill)
	brandW := lipgloss.Width(brand)
	sepW := lipgloss.Width(sep)
	metricsW := lipgloss.Width(metrics)

	availCtxW := innerW - (brandW + 1 + sepW + metricsW + 1 + statusW)
	var left string
	if availCtxW >= 6 {
		maxCtx := min(availCtxW, 48)
		ctxStr := styleContext.Render(formatContextLabel(ctxName, maxCtx))
		left = brand + " " + ctxStr + sep + metrics
	} else {
		left = brand + sep + metrics
	}
	return alignRibbonLine(left, statusPill, innerW)
}

func alignRibbonLine(left, right string, innerW int) string {
	rightW := lipgloss.Width(right)
	maxLeft := innerW - rightW - 1
	if maxLeft < 1 {
		return truncateANSILine(left+" "+right, innerW)
	}
	if lipgloss.Width(left) > maxLeft {
		left = truncateANSILine(left, maxLeft)
	}
	gap := innerW - lipgloss.Width(left) - rightW
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m Model) tabLabels() [tabCount]string {
	var nodesN, pendingN, driftN, eventsN int
	doctorTag := "0"
	if m.bundle != nil {
		if m.bundle.Cost != nil {
			nodesN = len(m.bundle.Cost.Nodes)
		}
		pendingN = len(m.bundle.Pending)
		if m.bundle.Drift != nil {
			driftN = m.bundle.Drift.TotalDrifted
		}
		if m.bundle.Doctor != nil {
			doctorTag = fmt.Sprintf("%dF/%dW", m.bundle.Doctor.FailCount, m.bundle.Doctor.WarnCount)
		}
		eventsN = m.bundle.Events.TotalEvents
	}
	return [tabCount]string{
		fmt.Sprintf("1:Nodes(%d)", nodesN),
		fmt.Sprintf("2:Pending(%d)", pendingN),
		fmt.Sprintf("3:Drift(%d)", driftN),
		fmt.Sprintf("4:Doctor(%s)", doctorTag),
		fmt.Sprintf("5:Events(%d)", eventsN),
	}
}

func (m Model) renderTabBar(w int) string {
	labels := m.tabLabels()
	parts := make([]string, 0, tabCount+4)
	for i, lbl := range labels {
		if Tab(i) == m.activeTab {
			parts = append(parts, styleTabActive.Render(lbl))
		} else {
			parts = append(parts, styleTabInactive.Render(lbl))
		}
	}

	if m.selectedPool != "" {
		parts = append(parts, styleViolet.Render("[Pool:"+m.selectedPool+"]"))
	}

	if m.activeTab == TabNodes {
		arrow := "↓"
		if !m.sortDesc {
			arrow = "↑"
		}
		parts = append(parts, styleMuted.Render(fmt.Sprintf("Sort:%s%s", m.sortCol.String(), arrow)))
	}

	if m.filterActive || m.filterText != "" {
		matched, total := m.activeFilterCounts()
		cursor := ""
		if m.filterActive {
			cursor = "▌"
		}
		parts = append(parts, styleInfo.Render(fmt.Sprintf("/%s%s (%d/%d)", m.filterText, cursor, matched, total)))
	}

	if m.bundle != nil && len(m.bundle.WhatIf) > 0 {
		parts = append(parts, styleWarn.Render("[w] What-If"))
	}

	contentW := w - 2
	if contentW < 1 {
		contentW = 1
	}
	line := truncateANSILine(strings.Join(parts, " "), contentW)
	return lipgloss.NewStyle().Padding(0, 1).MaxWidth(w).Render(line)
}

func (m Model) activeFilterCounts() (int, int) {
	switch m.activeTab {
	case TabNodes:
		rows, total := m.filteredNodes()
		return len(rows), total
	case TabPending:
		rows, total := m.filteredPending()
		return len(rows), total
	case TabDrift:
		rows, total := m.filteredDrift()
		return len(rows), total
	case TabDoctor:
		rows, total := m.filteredDoctor()
		return len(rows), total
	case TabEvents:
		rows, total := m.filteredEvents()
		return len(rows), total
	default:
		return 0, 0
	}
}

func (m Model) renderSidebarPane(paneW, paneH int) string {
	vPad, hPad := panePadding(m.width)
	innerW := paneW - 2 - hPad
	innerH := paneH - 2 - vPad
	if innerW < 14 {
		innerW = 14
	}
	if innerH < 3 {
		innerH = 3
	}

	totalNodes := 0
	if m.bundle != nil && m.bundle.Cost != nil {
		totalNodes = m.bundle.Cost.TotalNodes
	}

	var lines []string
	if m.focus == FocusSidebar {
		lines = append(lines, styleSectionTitle.Render(truncateText("▸ NodePools", innerW)))
	} else {
		lines = append(lines, styleMuted.Render(truncateText("NodePools", innerW)))
	}

	allLabel := fmt.Sprintf("All Pools (%d)", totalNodes)
	if m.sidebarCursor == 0 {
		lines = append(lines, styleSelectedRow.Width(innerW).Render(truncateText("● "+allLabel, innerW)))
	} else {
		lines = append(lines, truncateText("  "+allLabel, innerW))
	}

	lines = append(lines, lipgloss.NewStyle().Foreground(colorBorderMuted).Render(strings.Repeat("─", innerW)))

	spacious := m.sidebarSpacious(innerH)
	if spacious {
		lines = append(lines, "")
	}

	if m.bundle != nil {
		for i, p := range m.bundle.NodePools {
			if spacious && i > 0 {
				lines = append(lines, "")
			}
			itemIdx := i + 1
			selected := m.sidebarCursor == itemIdx

			nameLine := fmt.Sprintf("%s (%d)", truncateText(p.Name, innerW-7), p.NodeCount)
			var metaLine string
			if p.NodeCount == 0 {
				metaLine = "  " + styleMuted.Render(fmt.Sprintf("%s [idle]", formatUSDWhole(p.MonthlyUSD)))
			} else {
				budgetPill := styleMuted.Render("[-]")
				if p.Budget != nil {
					switch {
					case p.Budget.Starved:
						budgetPill = styleDanger.Render(fmt.Sprintf("[%d/%d STARVED]", p.Budget.EffectiveAllowed, p.Budget.Allowed))
					case p.Budget.Locked:
						budgetPill = styleWarn.Render("[0/0 LOCKED]")
					default:
						budgetPill = styleGood.Render(fmt.Sprintf("[%d/%d OK]", p.Budget.EffectiveAllowed, p.Budget.Allowed))
					}
				}
				costStr := formatUSDWhole(p.MonthlyUSD)
				indent := "  "
				if lipgloss.Width(indent+costStr+" "+budgetPill) > innerW {
					indent = " "
				}
				if lipgloss.Width(indent+costStr+" "+budgetPill) > innerW {
					indent = ""
				}
				metaLine = fmt.Sprintf("%s%s %s", indent, costStr, budgetPill)
			}

			if selected {
				lines = append(lines, styleSelectedRow.Width(innerW).Render(truncateText("▸ "+nameLine, innerW)))
				lines = append(lines, truncateANSILine(metaLine, innerW))
			} else {
				lines = append(lines, styleBold.Render(truncateText("  "+nameLine, innerW)))
				lines = append(lines, truncateANSILine(metaLine, innerW))
			}
		}
	}

	if len(lines) > innerH {
		lines = lines[:innerH]
	}

	return paneStyle(m.width, m.focus == FocusSidebar).Width(paneW - 2).Height(paneH - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderTablePane(paneW, paneH int) string {
	vPad, hPad := panePadding(m.width)
	innerW := paneW - 2 - hPad
	innerH := paneH - 2 - vPad
	if innerW < 20 {
		innerW = 20
	}
	if innerH < 3 {
		innerH = 3
	}

	cur := m.cursors[m.activeTab]
	selIdx := cur
	focused := m.focus == FocusMain

	var header string
	var rows []string

	switch m.activeTab {
	case TabNodes:
		header, rows = m.buildNodesTable(innerW, selIdx)
	case TabPending:
		header, rows = m.buildPendingTable(innerW, selIdx)
	case TabDrift:
		header, rows = m.buildDriftTable(innerW, selIdx)
	case TabDoctor:
		header, rows = m.buildDoctorTable(innerW, selIdx)
	case TabEvents:
		header, rows = m.buildEventsTable(innerW, selIdx)
	}

	// Reserve space for Mid-Drain Nodes section at the bottom of 5:Events when present.
	var midDrainLines []string
	if m.activeTab == TabEvents && m.bundle != nil && len(m.bundle.Events.MidDrainNodes) > 0 {
		maxMidLines := min(len(m.bundle.Events.MidDrainNodes)+2, max(innerH/3, 3))
		if innerH-2-maxMidLines >= 2 {
			midDrainLines = m.buildMidDrainSection(innerW, maxMidLines)
		}
	}

	visibleRows := innerH - 2 - len(midDrainLines) // 1 header + 1 hairline + optional mid-drain section
	if visibleRows < 1 {
		visibleRows = 1
	}

	offset := m.offsets[m.activeTab]
	if cur < offset {
		offset = cur
	}
	if cur >= offset+visibleRows {
		offset = cur - visibleRows + 1
	}
	if offset < 0 {
		offset = 0
	}

	var lines []string
	hdrStyle := styleMuted
	if focused {
		hdrStyle = styleHeaderRow
	}
	headerLine := hdrStyle.Render(truncateText(header, innerW))
	var rightParts []string
	if len(rows) > visibleRows {
		var arrows string
		if offset > 0 {
			arrows += "▲"
		}
		if offset+visibleRows < len(rows) {
			arrows += "▼"
		}
		rightParts = append(rightParts, styleMuted.Render(fmt.Sprintf("%s %d/%d", arrows, cur+1, len(rows))))
	}
	if m.mainZoom {
		rightParts = append(rightParts, styleViolet.Render("[z:unzoom]"))
	}
	if len(rightParts) > 0 {
		rightBadge := strings.Join(rightParts, " ")
		badgeW := lipgloss.Width(rightBadge)
		hdrTrimmed := strings.TrimRight(header, " ")
		hdrTrimW := lipgloss.Width(hdrTrimmed)
		if hdrTrimW+1+badgeW <= innerW {
			pad := strings.Repeat(" ", innerW-hdrTrimW-badgeW)
			headerLine = hdrStyle.Render(hdrTrimmed) + pad + rightBadge
		} else if innerW > badgeW+12 {
			truncHdr := truncateText(hdrTrimmed, innerW-badgeW-1)
			pad := strings.Repeat(" ", max(innerW-lipgloss.Width(truncHdr)-badgeW, 1))
			headerLine = hdrStyle.Render(truncHdr) + pad + rightBadge
		}
	}
	lines = append(lines, headerLine)
	lines = append(lines, renderHairline(innerW))

	if len(rows) == 0 {
		emptyLines := m.renderTabEmptyState(innerW)
		if len(emptyLines) > visibleRows {
			emptyLines = emptyLines[:visibleRows]
		}
		lines = append(lines, emptyLines...)
	} else {
		end := offset + visibleRows
		if end > len(rows) {
			end = len(rows)
		}
		for i := offset; i < end; i++ {
			lines = append(lines, truncateANSILine(rows[i], innerW))
		}
	}

	if len(midDrainLines) > 0 {
		// Pad rows above the Mid-Drain section only if we don't exceed innerH.
		remaining := innerH - len(lines)
		if remaining > 0 {
			if len(midDrainLines) > remaining {
				midDrainLines = midDrainLines[:remaining]
			}
			lines = append(lines, midDrainLines...)
		}
	}

	return paneStyle(m.width, focused).Width(paneW - 2).Height(paneH - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderTabEmptyState(innerW int) []string {
	_, total := m.activeFilterCounts()
	if total > 0 {
		return []string{
			"",
			truncateANSILine("  "+styleMuted.Render("No matching items for active filter (press Esc to clear)."), innerW),
		}
	}
	switch m.activeTab {
	case TabPending:
		return renderEmptyStateCard("All pods scheduled — no Pending pods", "Cluster capacity satisfies all current pod requests.", innerW)
	case TabDrift:
		return renderEmptyStateCard("Zero drifted NodeClaims", "All Karpenter nodes match their NodePool & NodeClass specs.", innerW)
	case TabDoctor:
		return renderEmptyStateCard("All Karpenter health checks passing", "No KARP001–KARP011 findings detected.", innerW)
	case TabEvents:
		return renderEmptyStateCard("No active Karpenter disruption, Spot, or capacity events", "Cluster disruption stream is quiet.", innerW)
	default:
		return renderEmptyStateCard("No Karpenter nodes in snapshot", "Check NodePool filters or cluster connectivity.", innerW)
	}
}

func stripAWSDNSSuffix(name string) string {
	if idx := strings.Index(name, ".ec2.internal"); idx > 0 {
		return name[:idx]
	}
	if idx := strings.Index(name, ".compute.internal"); idx > 0 {
		short := name[:idx]
		// Also trim ".us-east-1" style region segment if present after ip-...
		if dot := strings.IndexByte(short, '.'); dot > 0 && strings.HasPrefix(short, "ip-") {
			short = short[:dot]
		}
		return short
	}
	return name
}

func displayNodeName(name string, width int) string {
	if len([]rune(name)) <= width {
		return name
	}
	return stripAWSDNSSuffix(name)
}

func formatTableCost(usd float64, width int) string {
	if width >= 9 {
		return formatUSD(usd)
	}
	return formatUSDWhole(usd)
}

func tableGutter(innerW int) (sep string, gapW int) {
	if innerW >= 64 {
		return "  ", 2
	}
	return " ", 1
}

func (m Model) buildNodesTable(innerW, selIdx int) (string, []string) {
	nodes, _ := m.filteredNodes()
	sep, gapW := tableGutter(innerW)

	hasBlocked := false
	for _, n := range nodes {
		if n.BlockedSavingsUSD > 0 {
			hasBlocked = true
			break
		}
	}
	// Hide BLOCKED column when all nodes are $0 blocked OR when Center pane
	// is < 88 cols (innerW < 84), so VERDICT is never truncated or pushed off-screen.
	showBlocked := hasBlocked && innerW >= 84

	prefixW := 2 // "▸ " or "  "
	if innerW < 60 {
		prefixW = 1 // "▸" or " " on tight 120-col 3-pane terminals
	}
	const typeW = 4 // "SPOT" / "OD  "

	barW := 6
	switch {
	case innerW < 78 || (showBlocked && innerW < 88):
		barW = 0
	case innerW < 88 || (showBlocked && innerW < 102):
		barW = 2
	case innerW < 104 || (showBlocked && innerW < 122):
		barW = 4
	}
	cpuW := 4 // "100%"
	memW := 4
	if barW > 0 {
		cpuW = barW + 5 // bar + " 100%"
		memW = barW + 5
	}

	costW := 9
	if innerW < 88 {
		costW = len("$/MO")
		for _, n := range nodes {
			if l := len(formatUSDWhole(n.MonthlyUSD)); l > costW {
				costW = l
			}
		}
		if innerW < 62 {
			if costW > 6 {
				costW = 6
			}
		} else {
			if costW < 5 {
				costW = 5
			}
			if costW > 7 {
				costW = 7
			}
		}
	}
	blockedW := 0
	if showBlocked {
		blockedW = 7
		if innerW >= 102 {
			blockedW = 9
		}
	}

	verdictW := 14
	if innerW >= 84 {
		verdictW = 16
	}

	numGaps := 6 // 7 columns: NODE INSTANCE TYPE CPU MEM $/MO VERDICT
	if showBlocked {
		numGaps = 7 // 8 columns: + BLOCKED
	}
	gaps := numGaps * gapW

	fixedTotal := prefixW + typeW + cpuW + memW + costW + blockedW + verdictW + gaps
	remForNodeAndInst := innerW - fixedTotal
	if remForNodeAndInst < 12 {
		// Ultra-narrow fallback: keep VERDICT readable while fitting inside innerW.
		remForNodeAndInst = 12
	}

	instW := 11
	if remForNodeAndInst >= 32 {
		instW = 14
	} else if remForNodeAndInst >= 29 {
		instW = 12
	}
	if remForNodeAndInst-instW < 10 {
		instW = remForNodeAndInst * 40 / 100
		if instW < 8 && remForNodeAndInst >= 13 {
			instW = 8
		}
		if instW < 6 {
			instW = 6
		}
	}
	nodeW := remForNodeAndInst - instW
	if nodeW < 5 {
		nodeW = 5
	}
	if nodeW > 34 {
		nodeW = 34
	}

	hdrPrefix := strings.Repeat(" ", prefixW)
	var header string
	if showBlocked {
		header = hdrPrefix + strings.Join([]string{
			padRight("NODE", nodeW),
			padRight("INSTANCE", instW),
			padRight("TYPE", typeW),
			padLeft("CPU%", cpuW),
			padLeft("MEM%", memW),
			padLeft("$/MO", costW),
			padLeft("BLOCKED", blockedW),
			padRight("VERDICT", verdictW),
		}, sep)
	} else {
		header = hdrPrefix + strings.Join([]string{
			padRight("NODE", nodeW),
			padRight("INSTANCE", instW),
			padRight("TYPE", typeW),
			padLeft("CPU%", cpuW),
			padLeft("MEM%", memW),
			padLeft("$/MO", costW),
			padRight("VERDICT", verdictW),
		}, sep)
	}

	stripSuffixAll := nodeW < 28
	if !stripSuffixAll {
		for _, n := range nodes {
			if len([]rune(n.NodeName)) > nodeW && stripAWSDNSSuffix(n.NodeName) != n.NodeName {
				stripSuffixAll = true
				break
			}
		}
	}

	rows := make([]string, 0, len(nodes))
	for i, n := range nodes {
		prefix := hdrPrefix
		nodeLabel := n.NodeName
		if stripSuffixAll {
			nodeLabel = stripAWSDNSSuffix(nodeLabel)
		} else {
			nodeLabel = displayNodeName(nodeLabel, nodeW)
		}
		nodeCell := padRight(nodeLabel, nodeW)
		if i == selIdx {
			if prefixW == 1 {
				prefix = styleViolet.Render("▸")
			} else {
				prefix = styleViolet.Render("▸ ")
			}
			nodeCell = styleViolet.Render(nodeCell)
		}
		instCell := padRight(n.InstanceType, instW)
		typeCell := padRightVisual(renderCapacityBadge(n.CapacityType), typeW)
		var cpuCell, memCell string
		if barW > 0 {
			cpuCell = padRightVisual(fmt.Sprintf("%s %3.0f%%", renderBar(n.CPUUtilizationPct, barW), n.CPUUtilizationPct), cpuW)
			memCell = padRightVisual(fmt.Sprintf("%s %3.0f%%", renderBar(n.MemUtilizationPct, barW), n.MemUtilizationPct), memW)
		} else {
			cpuCell = padLeft(fmt.Sprintf("%.0f%%", n.CPUUtilizationPct), cpuW)
			memCell = padLeft(fmt.Sprintf("%.0f%%", n.MemUtilizationPct), memW)
		}
		costCell := padLeft(formatTableCost(n.MonthlyUSD, costW), costW)
		verdictCell := padRightVisual(renderVerdict(truncateText(n.Verdict, verdictW)), verdictW)

		var row string
		if showBlocked {
			blockedCell := styleMuted.Render(padLeft("-", blockedW))
			if n.BlockedSavingsUSD > 0 {
				blockedCell = styleDanger.Render(padLeft(formatTableCost(n.BlockedSavingsUSD, blockedW), blockedW))
			}
			row = prefix + strings.Join([]string{
				nodeCell,
				instCell,
				typeCell,
				cpuCell,
				memCell,
				costCell,
				blockedCell,
				verdictCell,
			}, sep)
		} else {
			row = prefix + strings.Join([]string{
				nodeCell,
				instCell,
				typeCell,
				cpuCell,
				memCell,
				costCell,
				verdictCell,
			}, sep)
		}
		rows = append(rows, row)
	}
	return header, rows
}

func (m Model) buildPendingTable(innerW, selIdx int) (string, []string) {
	pods, _ := m.filteredPending()
	sep, gapW := tableGutter(innerW)
	const (
		prefixW = 2
		cpuW    = 6
		memW    = 7
		numGaps = 3
	)
	gaps := numGaps * gapW
	podW := 24
	if innerW < 68 {
		podW = 18
	}
	header := "  " + strings.Join([]string{
		padRight("POD", podW),
		padLeft("CPU", cpuW),
		padLeft("MEM", memW),
		"SUMMARY",
	}, sep)
	rows := make([]string, 0, len(pods))
	for i, p := range pods {
		ref := p.Namespace + "/" + p.PodName
		sumW := innerW - prefixW - podW - cpuW - memW - gaps
		if sumW < 10 {
			sumW = 10
		}
		prefix := "  "
		podCell := padRight(ref, podW)
		if i == selIdx {
			prefix = styleViolet.Render("▸ ")
			podCell = styleViolet.Render(podCell)
		}
		row := prefix + strings.Join([]string{
			podCell,
			padLeft(formatCPUMillis(p.Requests.CPUMillis), cpuW),
			padLeft(formatBytes(p.Requests.MemoryBytes), memW),
			truncateText(p.Summary, sumW),
		}, sep)
		rows = append(rows, row)
	}
	return header, rows
}

func (m Model) buildDriftTable(innerW, selIdx int) (string, []string) {
	entries, _ := m.filteredDrift()
	sep, gapW := tableGutter(innerW)
	const (
		prefixW = 2
		numGaps = 3
	)
	gaps := numGaps * gapW
	rotW := 16
	if innerW < 64 {
		rotW = 14
	}
	rem := innerW - prefixW - rotW - gaps
	if rem < 24 {
		rem = 24
	}
	poolW := 12
	if rem >= 66 {
		poolW = 14
	} else if rem < 38 {
		poolW = 8
	}
	nodeW := rem * 42 / 100
	if nodeW < 12 {
		nodeW = 12
	}
	if nodeW > 30 {
		nodeW = 30
	}
	reasonW := rem - nodeW - poolW
	if reasonW < 8 {
		reasonW = 8
	}

	header := "  " + strings.Join([]string{
		padRight("NODE", nodeW),
		padRight("POOL", poolW),
		padRight("REASON", reasonW),
		"ROTATION",
	}, sep)
	rows := make([]string, 0, len(entries))
	for i, e := range entries {
		name := e.NodeName
		if name == "" {
			name = e.NodeClaimName
		}
		prefix := "  "
		nodeCell := padRight(displayNodeName(name, nodeW), nodeW)
		if i == selIdx {
			prefix = styleViolet.Render("▸ ")
			nodeCell = styleViolet.Render(nodeCell)
		}
		row := prefix + strings.Join([]string{
			nodeCell,
			padRight(e.NodePoolName, poolW),
			padRight(e.DriftReason, reasonW),
			renderVerdict(e.RotationStatus),
		}, sep)
		rows = append(rows, row)
	}
	return header, rows
}

func (m Model) buildDoctorTable(innerW, selIdx int) (string, []string) {
	checks, _ := m.filteredDoctor()
	sep, gapW := tableGutter(innerW)
	const (
		prefixW = 2
		statusW = 6
		idW     = 8
		numGaps = 3
	)
	gaps := numGaps * gapW
	rem := innerW - prefixW - statusW - idW - gaps
	if rem < 30 {
		rem = 30
	}
	titleW := rem * 48 / 100
	if titleW < 20 {
		titleW = 20
	}
	if titleW > 38 {
		titleW = 38
	}
	msgW := rem - titleW
	if msgW < 12 {
		msgW = 12
	}

	header := "  " + strings.Join([]string{
		padRight("STATUS", statusW),
		padRight("ID", idW),
		padRight("TITLE", titleW),
		"MESSAGE",
	}, sep)
	rows := make([]string, 0, len(checks))
	for i, c := range checks {
		prefix := "  "
		idCell := padRight(c.ID, idW)
		if i == selIdx {
			prefix = styleViolet.Render("▸ ")
			idCell = styleViolet.Render(idCell)
		}
		row := prefix + strings.Join([]string{
			padRightVisual(renderVerdict(padRight(string(c.Severity), statusW)), statusW),
			idCell,
			padRight(c.Title, titleW),
			truncateText(c.Message, msgW),
		}, sep)
		rows = append(rows, row)
	}
	return header, rows
}

func (m Model) buildEventsTable(innerW, selIdx int) (string, []string) {
	events, _ := m.filteredEvents()
	sep, gapW := tableGutter(innerW)
	const (
		prefixW = 2
		catW    = 10 // "DISRUPTION"
		countW  = 5  // "COUNT"
		ageW    = 4  // "AGE" / "12m"
		numGaps = 5
	)
	gaps := numGaps * gapW
	rem := innerW - prefixW - catW - countW - ageW - gaps
	if rem < 24 {
		rem = 24
	}
	reasonW := rem * 30 / 100
	if reasonW < 10 {
		reasonW = 10
	}
	if reasonW > 20 {
		reasonW = 20
	}
	objW := rem * 32 / 100
	if objW < 10 {
		objW = 10
	}
	if objW > 26 {
		objW = 26
	}
	msgW := rem - reasonW - objW
	if msgW < 8 {
		msgW = 8
	}

	header := "  " + strings.Join([]string{
		padRight("CATEGORY", catW),
		padRight("REASON", reasonW),
		padRight("OBJECT", objW),
		padLeft("COUNT", countW),
		padLeft("AGE", ageW),
		padRight("MESSAGE", msgW),
	}, sep)

	var refTime time.Time
	if m.bundle != nil {
		refTime = m.bundle.CapturedAt
	}

	rows := make([]string, 0, len(events))
	for i, ev := range events {
		prefix := "  "
		reasonCell := padRight(ev.Reason, reasonW)
		if i == selIdx {
			prefix = styleViolet.Render("▸ ")
			reasonCell = styleViolet.Render(reasonCell)
		}
		catCell := renderEventCategoryBadge(ev.Category, catW)
		objCell := padRight(displayNodeName(ev.InvolvedObject, objW), objW)
		countCell := padLeft(fmt.Sprintf("%d", ev.Count), countW)
		ageCell := styleMuted.Render(padLeft(formatEventAge(refTime, ev.LastTimestamp), ageW))
		msgCell := truncateText(ev.Message, msgW)
		row := prefix + strings.Join([]string{
			catCell,
			reasonCell,
			objCell,
			countCell,
			ageCell,
			msgCell,
		}, sep)
		rows = append(rows, row)
	}
	return header, rows
}

func (m Model) buildMidDrainSection(innerW, maxLines int) []string {
	if m.bundle == nil || len(m.bundle.Events.MidDrainNodes) == 0 || maxLines < 2 {
		return nil
	}
	nodes := m.bundle.Events.MidDrainNodes
	out := make([]string, 0, maxLines)
	out = append(out, renderHairline(innerW))
	out = append(out, truncateANSILine(
		styleWarn.Render(fmt.Sprintf("Mid-Drain Nodes (%d):", len(nodes)))+" "+styleMuted.Render("(karpenter.sh/disrupted:NoSchedule)"),
		innerW,
	))
	for i, n := range nodes {
		if len(out) >= maxLines {
			if i < len(nodes) {
				out[len(out)-1] = truncateANSILine(
					styleMuted.Render(fmt.Sprintf("  … +%d more mid-drain nodes", len(nodes)-i+1)),
					innerW,
				)
			}
			break
		}
		podWord := "pods"
		if len(n.RemainingPods) == 1 {
			podWord = "pod"
		}
		capShort := valueOrDash(n.CapacityType)
		switch strings.ToLower(strings.TrimSpace(n.CapacityType)) {
		case "on-demand", "ondemand":
			capShort = "OD"
		case "spot":
			capShort = "SPOT"
		}
		meta := fmt.Sprintf("(%s, %s/%s) · %d %s remaining",
			valueOrDash(n.NodePoolName),
			valueOrDash(n.InstanceType),
			capShort,
			len(n.RemainingPods),
			podWord,
		)
		ln := fmt.Sprintf("  %s %s %s", styleWarn.Render("▸"), styleBold.Render(displayNodeName(n.NodeName, 18)), styleMuted.Render(meta))
		out = append(out, truncateANSILine(ln, innerW))
	}
	return out
}

func formatEventAge(ref, ts time.Time) string {
	if ts.IsZero() {
		return "-"
	}
	if ref.IsZero() {
		ref = time.Now().UTC()
	}
	d := ref.Sub(ts)
	if d < 0 {
		return "0s"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func (m Model) showingPoolDossier() bool {
	if m.bundle == nil || m.sidebarCursor <= 0 || m.sidebarCursor-1 >= len(m.bundle.NodePools) {
		return false
	}
	return m.focus == FocusSidebar || (m.dossierZoom && m.zoomPool)
}

func (m Model) selectedNodeDossierCounts() (isNodeDossier bool, podCount int, eventCount int) {
	if m.bundle == nil || m.showJSON || m.activeTab != TabNodes {
		return false, 0, 0
	}
	if m.showingPoolDossier() {
		return false, 0, 0
	}
	nodes, _ := m.filteredNodes()
	idx := m.cursors[TabNodes]
	if idx < 0 || idx >= len(nodes) {
		return false, 0, 0
	}
	nc := nodes[idx]
	podCount = len(m.bundle.NodePods[nc.NodeName])
	if diag := m.bundle.NodeDiags[nc.NodeName]; diag != nil {
		eventCount = len(deduplicateEvents(diag.Events))
	}
	return true, podCount, eventCount
}

func (m Model) renderDossierSubTabHeader(focused bool, podCount, eventCount, scroll, maxScroll, innerW int) string {
	prefix := ""
	if focused {
		prefix = styleSectionTitle.Render("▸ ")
	}

	overviewText := "Overview"
	podsText := fmt.Sprintf("Pods(%d)", podCount)
	eventsText := fmt.Sprintf("Events(%d)", eventCount)
	if m.dossierZoom {
		overviewText = "1:" + overviewText
		podsText = "2:" + podsText
		eventsText = "3:" + eventsText
	}

	overviewLbl := styleMuted.Render(overviewText)
	if m.dossierTab == dossierTabOverview {
		overviewLbl = styleViolet.Render("[" + overviewText + "]")
	}
	podsLbl := styleMuted.Render(podsText)
	if m.dossierTab == dossierTabPods {
		podsLbl = styleViolet.Render("[" + podsText + "]")
	}
	eventsLbl := styleMuted.Render(eventsText)
	if m.dossierTab == dossierTabEvents {
		eventsLbl = styleViolet.Render("[" + eventsText + "]")
	}

	zoomTag := styleMuted.Render("[z:zoom]")
	if m.dossierZoom {
		if innerW < 64 {
			zoomTag = styleViolet.Render("[←/→ z/Esc:back]")
		} else {
			zoomTag = styleViolet.Render("[←/→:tab  z/Esc:back]")
		}
	}

	scrollTag := ""
	if maxScroll > 0 {
		if innerW < 54 {
			scrollTag = " " + styleMuted.Render(fmt.Sprintf("(%d/%d)", scroll+1, maxScroll+1))
		} else {
			scrollTag = "  " + styleMuted.Render(fmt.Sprintf("(scroll %d/%d)", scroll+1, maxScroll+1))
		}
	}

	sep := "  "
	if innerW < 56 {
		sep = " "
	}
	header := fmt.Sprintf("%s%s%s%s%s%s%s%s%s", prefix, overviewLbl, sep, podsLbl, sep, eventsLbl, scrollTag, sep, zoomTag)
	if scrollTag != "" && lipgloss.Width(header) > innerW {
		// Prioritize keeping sub-tab labels and [z:zoom] intact over scroll indicator.
		header = fmt.Sprintf("%s%s%s%s%s%s%s%s", prefix, overviewLbl, sep, podsLbl, sep, eventsLbl, sep, zoomTag)
	}
	if !m.dossierZoom && lipgloss.Width(header) > innerW {
		// On compact 120..135 col terminals, shorten [z:zoom] to [z] so nothing clips mid-word.
		header = fmt.Sprintf("%s%s%s%s%s%s%s%s", prefix, overviewLbl, sep, podsLbl, sep, eventsLbl, sep, styleMuted.Render("[z]"))
	}
	if !m.dossierZoom && lipgloss.Width(header) > innerW {
		// Keep all three sub-tab labels intact if focus prefix or 2-digit counts crowd [z].
		header = fmt.Sprintf("%s%s%s%s%s%s", prefix, overviewLbl, sep, podsLbl, sep, eventsLbl)
	}
	return truncateANSILine(header, innerW)
}

func (m Model) renderInspectorPane(paneW, paneH int) string {
	innerW, _, chromeLines, bodyH := m.dossierViewportMetrics(paneW, paneH)

	title, body := m.buildInspectorContent(innerW)
	allLines := wrapLines(body, innerW)

	scroll := m.inspectorScroll
	maxScroll := len(allLines) - bodyH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}

	focused := m.focus == FocusDossier || m.dossierZoom
	var headerLine string
	if isNodeDossier, podCount, eventCount := m.selectedNodeDossierCounts(); isNodeDossier {
		headerLine = m.renderDossierSubTabHeader(focused, podCount, eventCount, scroll, maxScroll, innerW)
	} else {
		prefix := ""
		if focused {
			prefix = "▸ "
		}
		modeTag := "[DOSSIER]"
		if m.showJSON {
			modeTag = "[JSON]"
		}
		zoomTag := "[z:zoom]"
		if m.dossierZoom {
			zoomTag = "[z:unzoom]"
		}
		scrollTag := ""
		if maxScroll > 0 {
			scrollTag = fmt.Sprintf("  (scroll %d/%d)", scroll+1, maxScroll+1)
		}
		suffix := scrollTag + "  " + zoomTag
		maxTitleW := innerW - len([]rune(prefix)) - len([]rune(modeTag)) - 1 - len([]rune(suffix))
		if maxTitleW < 14 && scrollTag != "" {
			// Prioritize keeping the dossier title intact over scroll indicator.
			suffix = "  " + zoomTag
			maxTitleW = innerW - len([]rune(prefix)) - len([]rune(modeTag)) - 1 - len([]rune(suffix))
		}
		var displayTitle string
		if maxTitleW > 4 {
			displayTitle = truncateText(title, maxTitleW)
		}
		headerText := fmt.Sprintf("%s%s %s%s", prefix, modeTag, displayTitle, suffix)
		if displayTitle == "" {
			headerText = fmt.Sprintf("%s%s%s", prefix, modeTag, suffix)
		}

		hdrStyle := styleMuted
		if focused {
			hdrStyle = styleSectionTitle
		}
		headerLine = hdrStyle.Render(truncateText(headerText, innerW))
	}

	end := scroll + bodyH
	if end > len(allLines) {
		end = len(allLines)
	}

	visible := make([]string, 0, bodyH+chromeLines)
	visible = append(visible, truncateANSILine(headerLine, innerW))
	if chromeLines >= 2 {
		visible = append(visible, renderHairline(innerW))
	}
	if chromeLines >= 3 {
		visible = append(visible, "")
	}
	for _, ln := range allLines[scroll:end] {
		visible = append(visible, truncateANSILine(ln, innerW))
	}

	return paneStyle(m.width, focused).Width(paneW - 2).Height(paneH - 2).Render(strings.Join(visible, "\n"))
}

// currentCopyCommand returns the exact RUN command for the currently active
// context (Pool Dossier, Node, Pending Pod, Drift NodeClaim, Doctor Check, or Event).
func (m Model) currentCopyCommand() string {
	if m.bundle == nil {
		return ""
	}
	if m.showingPoolDossier() {
		p := m.bundle.NodePools[m.sidebarCursor-1]
		return fmt.Sprintf("kubectl describe nodepool %s", p.Name)
	}
	switch m.activeTab {
	case TabNodes:
		nodes, _ := m.filteredNodes()
		idx := m.cursors[TabNodes]
		if idx >= 0 && idx < len(nodes) && nodes[idx].NodeName != "" {
			return fmt.Sprintf("karplens why %s", nodes[idx].NodeName)
		}
	case TabPending:
		pods, _ := m.filteredPending()
		idx := m.cursors[TabPending]
		if idx >= 0 && idx < len(pods) && pods[idx].PodName != "" {
			if pods[idx].Namespace != "" {
				return fmt.Sprintf("kubectl describe pod %s -n %s", pods[idx].PodName, pods[idx].Namespace)
			}
			return fmt.Sprintf("kubectl describe pod %s", pods[idx].PodName)
		}
	case TabDrift:
		entries, _ := m.filteredDrift()
		idx := m.cursors[TabDrift]
		if idx >= 0 && idx < len(entries) {
			if entries[idx].NodeClaimName != "" {
				return fmt.Sprintf("kubectl describe nodeclaim %s", entries[idx].NodeClaimName)
			}
			if entries[idx].NodeName != "" {
				return fmt.Sprintf("karplens why %s", entries[idx].NodeName)
			}
		}
	case TabDoctor:
		checks, _ := m.filteredDoctor()
		idx := m.cursors[TabDoctor]
		if idx >= 0 && idx < len(checks) {
			hint := strings.TrimSpace(checks[idx].Hint)
			if nl := strings.IndexByte(hint, '\n'); nl >= 0 {
				hint = strings.TrimSpace(hint[:nl])
			}
			if strings.HasPrefix(hint, "karplens ") || strings.HasPrefix(hint, "kubectl ") {
				return hint
			}
			return "karplens doctor"
		}
	case TabEvents:
		events, _ := m.filteredEvents()
		idx := m.cursors[TabEvents]
		if idx >= 0 && idx < len(events) {
			ev := events[idx]
			kind := strings.ToLower(strings.TrimSpace(ev.InvolvedKind))
			switch {
			case kind == "pod" && strings.Contains(ev.InvolvedObject, "/"):
				parts := strings.SplitN(ev.InvolvedObject, "/", 2)
				return fmt.Sprintf("kubectl describe pod %s -n %s", parts[1], parts[0])
			case kind != "" && ev.InvolvedObject != "":
				return fmt.Sprintf("kubectl describe %s %s", kind, ev.InvolvedObject)
			}
		}
		return "karplens events"
	}
	return ""
}

func (m Model) buildInspectorContent(innerW int) (string, string) {
	if m.bundle == nil {
		return "Inspector", "No cluster snapshot loaded."
	}

	// When focused on a specific NodePool in the sidebar (or zoomed from it), show its full pool dossier.
	if m.showingPoolDossier() {
		p := m.bundle.NodePools[m.sidebarCursor-1]
		if m.showJSON {
			return p.Name, marshalIndented(p)
		}
		return "Pool: " + p.Name, formatNodePoolInspector(p, innerW)
	}

	switch m.activeTab {
	case TabNodes:
		nodes, _ := m.filteredNodes()
		idx := m.cursors[TabNodes]
		if idx < 0 || idx >= len(nodes) {
			return "Node Dossier", "Select a node to inspect."
		}
		nc := nodes[idx]
		diag := m.bundle.NodeDiags[nc.NodeName]
		if m.showJSON {
			if diag != nil {
				return nc.NodeName, marshalIndented(diag)
			}
			return nc.NodeName, marshalIndented(nc)
		}
		return nc.NodeName, formatNodeInspectorView(nc, diag, m.bundle.NodePods[nc.NodeName], m.dossierTab, m.showDaemonSets, innerW, m.dossierZoom)

	case TabPending:
		pods, _ := m.filteredPending()
		idx := m.cursors[TabPending]
		if idx < 0 || idx >= len(pods) {
			return "Pending Dossier", "No Pending pods selected."
		}
		p := pods[idx]
		title := p.Namespace + "/" + p.PodName
		if m.showJSON {
			return title, marshalIndented(p)
		}
		return title, formatPendingInspector(p, innerW)

	case TabDrift:
		entries, _ := m.filteredDrift()
		idx := m.cursors[TabDrift]
		if idx < 0 || idx >= len(entries) {
			return "Drift Dossier", "No drifted NodeClaims selected."
		}
		e := entries[idx]
		title := e.NodeName
		if title == "" {
			title = e.NodeClaimName
		}
		if m.showJSON {
			return title, marshalIndented(e)
		}
		return title, formatDriftInspector(e, m.bundle.NodeDiags[e.NodeName], innerW)

	case TabDoctor:
		checks, _ := m.filteredDoctor()
		idx := m.cursors[TabDoctor]
		if idx < 0 || idx >= len(checks) {
			return "Doctor Dossier", "No Doctor checks selected."
		}
		c := checks[idx]
		title := c.ID + " " + c.Title
		if m.showJSON {
			return title, marshalIndented(c)
		}
		return title, formatDoctorInspector(c, innerW)

	case TabEvents:
		events, _ := m.filteredEvents()
		idx := m.cursors[TabEvents]
		if idx < 0 || idx >= len(events) {
			if len(m.bundle.Events.MidDrainNodes) > 0 {
				return "Events Dossier", formatMidDrainOverview(m.bundle.Events.MidDrainNodes, innerW)
			}
			return "Events Dossier", "No active Karpenter disruption, Spot, or capacity events."
		}
		ev := events[idx]
		title := fmt.Sprintf("%s · %s", ev.Reason, ev.InvolvedObject)
		if m.showJSON {
			return title, marshalIndented(ev)
		}
		return title, formatEventInspector(ev, m.bundle.CapturedAt, m.bundle.NodeDiags[ev.InvolvedObject], m.bundle.Events.MidDrainNodes, innerW)
	}

	return "Inspector", ""
}

type dedupEvent struct {
	timestamp string
	reason    string
	message   string
	count     int
}

func deduplicateEvents(events []model.EventInfo) []dedupEvent {
	if len(events) == 0 {
		return nil
	}
	type eventKey struct {
		ts     string
		reason string
		msg    string
	}
	indexByKey := make(map[eventKey]int, len(events))
	out := make([]dedupEvent, 0, len(events))
	for _, ev := range events {
		ts := ev.LastTimestamp.Format("15:04:05")
		k := eventKey{ts: ts, reason: ev.Reason, msg: ev.Message}
		if idx, exists := indexByKey[k]; exists {
			out[idx].count++
			continue
		}
		indexByKey[k] = len(out)
		out = append(out, dedupEvent{
			timestamp: ts,
			reason:    ev.Reason,
			message:   ev.Message,
			count:     1,
		})
	}
	return out
}

func formatDedupEvents(b *strings.Builder, heading string, events []model.EventInfo) {
	deduped := deduplicateEvents(events)
	if len(deduped) == 0 {
		return
	}
	b.WriteString("\n" + styleSectionTitle.Render(heading) + "\n")
	for i, ev := range deduped {
		if i > 0 {
			b.WriteString("\n")
		}
		if ev.count > 1 {
			fmt.Fprintf(b, " • [%s] %s: %s (x%d)\n", ev.timestamp, ev.reason, ev.message, ev.count)
		} else {
			fmt.Fprintf(b, " • [%s] %s: %s\n", ev.timestamp, ev.reason, ev.message)
		}
	}
}

func formatNodeInspector(nc analyzer.NodeCost, diag *analyzer.NodeDiagnosis, pods []PodPackingInfo, innerW int) string {
	return formatNodeInspectorView(nc, diag, pods, dossierTabOverview, false, innerW, false)
}

func formatNodeInspectorView(
	nc analyzer.NodeCost,
	diag *analyzer.NodeDiagnosis,
	pods []PodPackingInfo,
	tab dossierTab,
	showDaemonSets bool,
	innerW int,
	zoomed bool,
) string {
	switch tab {
	case dossierTabPods:
		return formatNodePodsTab(nc, pods, showDaemonSets, innerW, zoomed)
	case dossierTabEvents:
		return formatNodeEventsTab(nc, diag, innerW)
	default:
		return formatNodeOverview(nc, diag, pods, innerW)
	}
}

func renderOverviewResourceRow(label string, gaugePct, usedPct, reqPct, limPct float64, usedVal string, hasUsage bool, innerW int) string {
	switch {
	case innerW >= 58:
		bar := renderGauge(gaugePct, 12)
		if hasUsage {
			return fmt.Sprintf(" %s  %s  %2.0f%% used (%s)  · %2.0f%% req  · %2.0f%% lim",
				styleMuted.Render(label), bar, usedPct, usedVal, reqPct, limPct)
		}
		return fmt.Sprintf(" %s  %s  Used N/A  · %2.0f%% req  · %2.0f%% lim",
			styleMuted.Render(label), bar, reqPct, limPct)

	case innerW >= 46:
		barW := 8
		if innerW < 52 {
			barW = 6
		}
		bar := renderGauge(gaugePct, barW)
		if hasUsage {
			return fmt.Sprintf(" %s  %s %2.0f%% (%s) · %2.0f%% req · %2.0f%% lim",
				styleMuted.Render(label), bar, usedPct, usedVal, reqPct, limPct)
		}
		return fmt.Sprintf(" %s  %s Used N/A · %2.0f%% req · %2.0f%% lim",
			styleMuted.Render(label), bar, reqPct, limPct)

	default:
		bar := renderGauge(gaugePct, 6)
		if hasUsage {
			return fmt.Sprintf(" %s %s %2.0f%%u · %2.0f%%r · %2.0f%%l",
				styleMuted.Render(label), bar, usedPct, reqPct, limPct)
		}
		return fmt.Sprintf(" %s %s N/A · %2.0f%%r · %2.0f%%l",
			styleMuted.Render(label), bar, reqPct, limPct)
	}
}

func wrapDossierCard(text string, cardW int) string {
	if cardW <= 0 {
		return text
	}
	return strings.Join(wrapLines(text, cardW), "\n")
}

func formatNodeOverview(nc analyzer.NodeCost, diag *analyzer.NodeDiagnosis, pods []PodPackingInfo, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder

	// Hero Header with breathing room between bold title and metadata breadcrumb.
	shortName := stripAWSDNSSuffix(nc.NodeName)
	verdictPill := renderVerdictPill(nc.Verdict)
	if cardW > 0 {
		b.WriteString(alignRibbonLine(styleBold.Render(shortName), verdictPill, cardW) + "\n\n")
	} else {
		fmt.Fprintf(&b, "%s  %s\n\n", styleBold.Render(shortName), verdictPill)
	}

	breadcrumb := fmt.Sprintf("%s · %s · %s · %s",
		valueOrDash(nc.NodePoolName),
		valueOrDash(nc.InstanceType),
		valueOrDash(nc.CapacityType),
		valueOrDash(nc.Zone),
	)
	b.WriteString(styleMuted.Render(breadcrumb) + "\n")

	buildHeroCostLine := func(includeHourly bool) string {
		parts := make([]string, 0, 3)
		costStr := styleBold.Render(formatUSD(nc.MonthlyUSD) + "/mo")
		if includeHourly && nc.HourlyUSD > 0 {
			costStr += " " + styleMuted.Render(fmt.Sprintf("($%.4f/hr)", nc.HourlyUSD))
		}
		parts = append(parts, costStr)
		if diag != nil && diag.NodeClaimName != "" {
			parts = append(parts, styleMuted.Render(diag.NodeClaimName))
		}
		if nc.BlockedSavingsUSD > 0 {
			parts = append(parts, styleDanger.Render(fmt.Sprintf("Blocked %s/mo", formatUSD(nc.BlockedSavingsUSD))))
		}
		return strings.Join(parts, styleMuted.Render(" · "))
	}
	costLine := buildHeroCostLine(true)
	if cardW > 0 && lipgloss.Width(costLine) > cardW {
		costLine = buildHeroCostLine(false)
	}
	b.WriteString(costLine + "\n")

	// RESOURCES section.
	b.WriteString("\n" + styleCardSection.Render("RESOURCES") + "\n")
	if diag != nil {
		cpuGaugePct := diag.CPUUtilizationPct
		memGaugePct := diag.MemUtilizationPct
		if diag.HasUsage {
			cpuGaugePct = diag.CPUUsedPct
			memGaugePct = diag.MemUsedPct
		}
		b.WriteString(renderOverviewResourceRow(
			"CPU", cpuGaugePct, diag.CPUUsedPct, diag.CPUUtilizationPct, diag.CPULimitPct,
			formatCPUCompact(diag.CPUUsedMillis), diag.HasUsage, cardW,
		) + "\n")
		b.WriteString(renderOverviewResourceRow(
			"MEM", memGaugePct, diag.MemUsedPct, diag.MemUtilizationPct, diag.MemLimitPct,
			formatBytes(diag.MemUsedBytes), diag.HasUsage, cardW,
		) + "\n")
	} else {
		barW := 10
		if cardW > 0 && cardW < 42 {
			barW = 6
		}
		fmt.Fprintf(&b, " %s  %s  %5.1f%% req\n", styleMuted.Render("CPU"), renderGauge(nc.CPUUtilizationPct, barW), nc.CPUUtilizationPct)
		fmt.Fprintf(&b, " %s  %s  %5.1f%% req\n", styleMuted.Render("MEM"), renderGauge(nc.MemUtilizationPct, barW), nc.MemUtilizationPct)
	}

	// CONSOLIDATION section.
	if diag != nil {
		var consRows []string
		if diag.ConsolidationPolicy != "" {
			consRows = append(consRows, fmt.Sprintf(" %s  %s (%s)",
				styleMuted.Render(padRight("Policy", 7)),
				diag.ConsolidationPolicy,
				valueOrDash(diag.ConsolidateAfter),
			))
		}
		if diag.Budget != nil {
			tag := styleGood.Render("[OK]")
			switch {
			case diag.Budget.Starved:
				tag = styleDanger.Render("[STARVED]")
			case diag.Budget.Locked:
				tag = styleWarn.Render("[LOCKED]")
			}
			consRows = append(consRows, fmt.Sprintf(" %s  %s (%s) %s",
				styleMuted.Render(padRight("Budget", 7)),
				diag.Budget.Summary,
				diag.Budget.Reason,
				tag,
			))
		}
		if diag.Drifted && diag.DriftReason != "" {
			consRows = append(consRows, fmt.Sprintf(" %s  %s",
				styleMuted.Render(padRight("Drift", 7)),
				styleWarn.Render(diag.DriftReason),
			))
		}
		if diag.HasExpiry {
			consRows = append(consRows, fmt.Sprintf(" %s  %s",
				styleMuted.Render(padRight("Expires", 7)),
				formatExpiryCountdown(diag.ExpiresIn),
			))
		}
		if diag.PhantomUtilization {
			phantomText := diag.PhantomSummary
			if phantomText == "" {
				phantomText = "High requests, low actual usage"
			}
			consRows = append(consRows, fmt.Sprintf(" %s  %s",
				styleMuted.Render(padRight("Phantom", 7)),
				styleWarn.Render(phantomText),
			))
		}
		if len(consRows) > 0 {
			b.WriteString("\n" + styleCardSection.Render("CONSOLIDATION") + "\n")
			for _, r := range consRows {
				b.WriteString(r + "\n")
			}
		}
	}

	// BLOCKERS section (only when node or pod blockers exist).
	if diag != nil && (len(diag.NodeBlockers) > 0 || len(diag.PodBlockers) > 0) {
		b.WriteString("\n" + styleDanger.Render("BLOCKERS") + "\n")
		for _, nb := range diag.NodeBlockers {
			fmt.Fprintf(&b, " • %s\n", nb)
		}
		for _, pb := range diag.PodBlockers {
			fmt.Fprintf(&b, " • %s/%s: %s\n", pb.Namespace, pb.PodName, strings.Join(pb.Reasons, "; "))
		}
	}

	// POD PACKING section.
	b.WriteString("\n")
	b.WriteString(renderOverviewPods(pods, cardW))

	// LATEST EVENT section.
	if diag != nil && len(diag.Events) > 0 {
		deduped := deduplicateEvents(diag.Events)
		if len(deduped) > 0 {
			latest := deduped[len(deduped)-1]
			b.WriteString("\n")
			evHdr := styleCardSection.Render("LATEST EVENT")
			if extra := len(deduped) - 1; extra > 0 && cardW > 0 {
				moreHint := styleMuted.Render(fmt.Sprintf("+%d more · ] Events", extra))
				b.WriteString(alignRibbonLine(evHdr, moreHint, cardW) + "\n")
			} else {
				b.WriteString(evHdr + "\n")
			}
			countSuffix := ""
			if latest.count > 1 {
				countSuffix = fmt.Sprintf(" (x%d)", latest.count)
			}
			fmt.Fprintf(&b, " %s  %s%s: %s\n",
				styleMuted.Render(latest.timestamp),
				styleBold.Render(latest.reason),
				styleMuted.Render(countSuffix),
				latest.message,
			)
		}
	}

	// RUN section (uniform 1-space indent under section label).
	runCmd := fmt.Sprintf("%s karplens why %s", styleMuted.Render("$"), nc.NodeName)
	b.WriteString("\n" + styleCardSection.Render("RUN") + "\n")
	b.WriteString(" " + runCmd)
	return wrapDossierCard(b.String(), cardW)
}

func formatExpiryCountdown(d time.Duration) string {
	if d <= 0 {
		return styleDanger.Render("EXPIRED")
	}
	var text string
	switch {
	case d >= 24*time.Hour:
		days := int(d.Hours()) / 24
		hours := int(d.Hours()) % 24
		if hours > 0 {
			text = fmt.Sprintf("in %dd %dh", days, hours)
		} else {
			text = fmt.Sprintf("in %dd", days)
		}
	case d >= time.Hour:
		hours := int(d.Hours())
		mins := int(d.Minutes()) % 60
		if mins > 0 {
			text = fmt.Sprintf("in %dh %dm", hours, mins)
		} else {
			text = fmt.Sprintf("in %dh", hours)
		}
	case d >= time.Minute:
		text = fmt.Sprintf("in %dm", int(d.Minutes()))
	default:
		text = "in <1m"
	}
	switch {
	case d < time.Hour:
		return styleDanger.Render(text)
	case d < 24*time.Hour:
		return styleWarn.Render(text)
	default:
		return text
	}
}

func formatNodePodsTab(nc analyzer.NodeCost, pods []PodPackingInfo, showDaemonSets bool, innerW int, zoomed bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n\n",
		styleBold.Render(nc.NodeName),
		styleMuted.Render(fmt.Sprintf("(%s, %s)", valueOrDash(nc.InstanceType), valueOrDash(nc.CapacityType))),
	)
	b.WriteString(renderDossierPodsTab(pods, showDaemonSets, innerW, zoomed))
	return strings.TrimRight(b.String(), "\n")
}

func formatNodeEventsTab(nc analyzer.NodeCost, diag *analyzer.NodeDiagnosis, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n",
		styleBold.Render(nc.NodeName),
		styleMuted.Render(fmt.Sprintf("(%s, %s)", valueOrDash(nc.InstanceType), valueOrDash(nc.CapacityType))),
	)
	if diag != nil && len(diag.Events) > 0 {
		formatDedupEvents(&b, "Recent Karpenter Events:", diag.Events)
	} else {
		b.WriteString("\n" + styleSectionTitle.Render("Recent Karpenter Events:") + "\n")
		b.WriteString(" " + styleMuted.Render("(no recent Karpenter events for this node)") + "\n")
	}
	fmt.Fprintf(&b, "\n%s\n %s kubectl describe node %s\n %s karplens why %s",
		styleMuted.Render("Read-only Fix Hints:"), styleMuted.Render("$"), nc.NodeName, styleMuted.Render("$"), nc.NodeName)
	return wrapDossierCard(b.String(), cardW)
}

func formatPendingInspector(p analyzer.PendingPodDiagnosis, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder

	podTitle := fmt.Sprintf("%s/%s", p.Namespace, p.PodName)
	pendingPill := styleWarn.Render("● PENDING")
	if cardW > 0 {
		b.WriteString(alignRibbonLine(styleBold.Render(podTitle), pendingPill, cardW) + "\n\n")
	} else {
		fmt.Fprintf(&b, "%s  %s\n\n", styleBold.Render(podTitle), pendingPill)
	}
	breadcrumb := fmt.Sprintf("CPU %s · Mem %s",
		formatCPUMillis(p.Requests.CPUMillis),
		formatBytes(p.Requests.MemoryBytes),
	)
	b.WriteString(styleMuted.Render(breadcrumb) + "\n")

	b.WriteString("\n" + styleCardSection.Render("IDENTITY") + "\n")
	fmt.Fprintf(&b, " Pod:      %s\n", podTitle)
	fmt.Fprintf(&b, " Summary:  %s\n", p.Summary)

	if len(p.NodeSelector) > 0 {
		keys := make([]string, 0, len(p.NodeSelector))
		for k := range p.NodeSelector {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, 0, len(keys))
		for _, k := range keys {
			pairs = append(pairs, fmt.Sprintf("%s=%s", k, p.NodeSelector[k]))
		}
		fmt.Fprintf(&b, " Selector: %s\n", strings.Join(pairs, ", "))
	}

	b.WriteString("\n" + styleCardSection.Render("NODEPOOL EVALUATION") + "\n")
	for _, pr := range p.PoolResults {
		if len(pr.Reasons) == 0 {
			fmt.Fprintf(&b, " • %s: %s\n", pr.NodePoolName, renderVerdict(pr.Verdict))
		} else {
			fmt.Fprintf(&b, " • %s: %s (%s)\n", pr.NodePoolName, renderVerdict(pr.Verdict), strings.Join(pr.Reasons, "; "))
		}
	}

	if len(p.Events) > 0 {
		formatDedupEvents(&b, "RECENT EVENTS", p.Events)
	}

	b.WriteString("\n" + styleCardSection.Render("RUN") + "\n")
	fmt.Fprintf(&b, " %s kubectl describe pod -n %s %s", styleMuted.Render("$"), p.Namespace, p.PodName)
	return wrapDossierCard(b.String(), cardW)
}

func formatDriftInspector(e analyzer.DriftEntry, diag *analyzer.NodeDiagnosis, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder

	heroName := stripAWSDNSSuffix(e.NodeName)
	if heroName == "" {
		heroName = e.NodeClaimName
	}
	rotPill := renderVerdictPill(e.RotationStatus)
	if cardW > 0 {
		b.WriteString(alignRibbonLine(styleBold.Render(heroName), rotPill, cardW) + "\n\n")
	} else {
		fmt.Fprintf(&b, "%s  %s\n\n", styleBold.Render(heroName), rotPill)
	}
	breadcrumb := fmt.Sprintf("%s · %s · %s · %s",
		valueOrDash(e.NodePoolName),
		valueOrDash(e.InstanceType),
		valueOrDash(e.CapacityType),
		valueOrDash(e.Zone),
	)
	b.WriteString(styleMuted.Render(breadcrumb) + "\n")

	b.WriteString("\n" + styleCardSection.Render("IDENTITY") + "\n")
	fmt.Fprintf(&b, " NodeClaim: %s\n", e.NodeClaimName)
	fmt.Fprintf(&b, " ImageID:   %s\n", valueOrDash(e.ImageID))

	b.WriteString("\n" + styleCardSection.Render("DRIFT") + "\n")
	fmt.Fprintf(&b, " Reason:    %s\n", styleWarn.Render(valueOrDash(e.DriftReason)))
	if len(e.DriftSources) > 0 {
		fmt.Fprintf(&b, " Sources:   %s\n", strings.Join(e.DriftSources, ", "))
	}
	if e.DriftMessage != "" {
		fmt.Fprintf(&b, " Detail:    %s\n", e.DriftMessage)
	}

	b.WriteString("\n" + styleCardSection.Render("BLOCKERS") + "\n")
	fmt.Fprintf(&b, " Rotation:  %s\n", renderVerdict(e.RotationStatus))
	if e.BlockerSummary != "" {
		fmt.Fprintf(&b, " Blockers:  %s\n", e.BlockerSummary)
	}
	if diag != nil && diag.Budget != nil {
		fmt.Fprintf(&b, " Budget:    %s (%s)\n", diag.Budget.Summary, diag.Budget.Reason)
	}

	b.WriteString("\n" + styleCardSection.Render("RUN") + "\n")
	fmt.Fprintf(&b, " %s kubectl describe nodeclaim %s", styleMuted.Render("$"), e.NodeClaimName)
	return wrapDossierCard(b.String(), cardW)
}

func formatNodePoolInspector(p NodePoolSummary, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder

	readyPill := styleGood.Render("● READY")
	if !p.Ready {
		readyPill = styleDanger.Render("● NOT READY")
	}
	if cardW > 0 {
		b.WriteString(alignRibbonLine(styleBold.Render(p.Name), readyPill, cardW) + "\n\n")
	} else {
		fmt.Fprintf(&b, "%s  %s\n\n", styleBold.Render(p.Name), readyPill)
	}
	breadcrumb := fmt.Sprintf("NodeClass %s · %s (%s)",
		valueOrDash(p.NodeClassRef),
		valueOrDash(p.ConsolidationPolicy),
		valueOrDash(p.ConsolidateAfter),
	)
	b.WriteString(styleMuted.Render(breadcrumb) + "\n")

	b.WriteString("\n" + styleCardSection.Render("FLEET & RESOURCES") + "\n")
	fmt.Fprintf(&b, " Fleet:     %d nodes (%d spot, %d on-demand)\n", p.NodeCount, p.SpotCount, p.OnDemandCount)
	fmt.Fprintf(&b, " Spend:     %s/mo · Trapped: %s/mo\n", formatUSD(p.MonthlyUSD), formatUSD(p.BlockedMonthlyUSD))
	fmt.Fprintf(&b, " CPU Limit: %s %.1f%% (%s / %s)\n", renderGauge(p.CPUPct, 10), p.CPUPct, formatCPUMillis(p.CPUUsedMillis), formatCPUMillis(p.CPULimitMillis))
	fmt.Fprintf(&b, " Mem Limit: %s %.1f%% (%s / %s)\n", renderGauge(p.MemPct, 10), p.MemPct, formatBytes(p.MemUsedBytes), formatBytes(p.MemLimitBytes))

	if p.DriftedBudget != nil || p.UnderutilizedBudget != nil {
		b.WriteString("\n" + styleCardSection.Render("BUDGETS") + "\n")
		if p.DriftedBudget != nil {
			tag := styleGood.Render(" [OK]")
			switch {
			case p.DriftedBudget.Starved:
				tag = styleDanger.Render(" [STARVED]")
			case p.DriftedBudget.Locked:
				tag = styleWarn.Render(" [LOCKED]")
			}
			fmt.Fprintf(&b, " Drifted:       %s%s\n", p.DriftedBudget.Summary, tag)
		}
		if p.UnderutilizedBudget != nil {
			tag := styleGood.Render(" [OK]")
			switch {
			case p.UnderutilizedBudget.Starved:
				tag = styleDanger.Render(" [STARVED]")
			case p.UnderutilizedBudget.Locked:
				tag = styleWarn.Render(" [LOCKED]")
			}
			fmt.Fprintf(&b, " Underutilized: %s%s\n", p.UnderutilizedBudget.Summary, tag)
		}
	}

	if len(p.Taints) > 0 {
		b.WriteString("\n" + styleCardSection.Render("TAINTS") + "\n")
		for _, t := range p.Taints {
			fmt.Fprintf(&b, " • %s=%s:%s\n", t.Key, t.Value, t.Effect)
		}
	}

	b.WriteString("\n" + styleCardSection.Render("RUN") + "\n")
	fmt.Fprintf(&b, " Press l / Enter to inspect %s nodes\n %s kubectl describe nodepool %s",
		p.Name, styleMuted.Render("$"), p.Name)
	return wrapDossierCard(b.String(), cardW)
}

func formatDoctorInspector(c analyzer.DoctorCheck, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder

	sevPill := renderVerdictPill(string(c.Severity))
	if cardW > 0 {
		b.WriteString(alignRibbonLine(styleBold.Render(c.ID), sevPill, cardW) + "\n\n")
	} else {
		fmt.Fprintf(&b, "%s  %s\n\n", styleBold.Render(c.ID), sevPill)
	}
	breadcrumb := fmt.Sprintf("%s · count=%d", c.Title, c.Count)
	b.WriteString(styleMuted.Render(breadcrumb) + "\n")

	b.WriteString("\n" + styleCardSection.Render("FINDING") + "\n")
	fmt.Fprintf(&b, " %s\n", c.Message)

	if len(c.Targets) > 0 {
		b.WriteString("\n" + styleCardSection.Render("AFFECTED TARGETS") + "\n")
		for _, t := range c.Targets {
			fmt.Fprintf(&b, " • %s\n", t)
		}
	}
	if c.Hint != "" {
		b.WriteString("\n" + styleCardSection.Render("RUN") + "\n")
		fmt.Fprintf(&b, " %s", c.Hint)
	}
	return wrapDossierCard(b.String(), cardW)
}

func formatEventInspector(
	ev analyzer.CategorizedEvent,
	refTime time.Time,
	diag *analyzer.NodeDiagnosis,
	midDrain []analyzer.MidDrainNode,
	innerW int,
) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder

	catPill := renderEventCategoryBadge(ev.Category, len(ev.Category))
	reasonTitle := valueOrDash(ev.Reason)
	if cardW > 0 {
		b.WriteString(alignRibbonLine(styleBold.Render(reasonTitle), catPill, cardW) + "\n\n")
	} else {
		fmt.Fprintf(&b, "%s  %s\n\n", styleBold.Render(reasonTitle), catPill)
	}
	objLabel := valueOrDash(ev.InvolvedObject)
	if ev.InvolvedKind != "" {
		objLabel = ev.InvolvedKind + "/" + objLabel
	}
	breadcrumb := fmt.Sprintf("%s · x%d · %s",
		objLabel,
		ev.Count,
		formatEventAge(refTime, ev.LastTimestamp),
	)
	b.WriteString(styleMuted.Render(breadcrumb) + "\n")

	b.WriteString("\n" + styleCardSection.Render("IDENTITY") + "\n")
	fmt.Fprintf(&b, " Object:   %s\n", objLabel)
	if ev.Type != "" || !ev.LastTimestamp.IsZero() {
		ts := "-"
		if !ev.LastTimestamp.IsZero() {
			ts = ev.LastTimestamp.UTC().Format("2006-01-02 15:04:05 UTC")
		}
		fmt.Fprintf(&b, " Observed: %s (%s)\n", ts, valueOrDash(ev.Type))
	}

	b.WriteString("\n" + styleCardSection.Render("EVENT MESSAGE") + "\n")
	fmt.Fprintf(&b, " %s\n", valueOrDash(ev.Message))

	if diag != nil {
		b.WriteString("\n" + styleCardSection.Render("OBJECT CONTEXT (NODE)") + "\n")
		fmt.Fprintf(&b, " NodePool: %s · %s (%s, %s)\n",
			valueOrDash(diag.NodePoolName),
			valueOrDash(diag.InstanceType),
			valueOrDash(diag.CapacityType),
			valueOrDash(diag.Zone),
		)
		fmt.Fprintf(&b, " Verdict:  %s · CPU %.0f%% · Mem %.0f%%\n",
			renderVerdict(diag.Verdict),
			diag.CPUUtilizationPct,
			diag.MemUtilizationPct,
		)
		if diag.Budget != nil {
			fmt.Fprintf(&b, " Budget:   %s (%s)\n", diag.Budget.Summary, diag.Budget.Reason)
		}
		if len(diag.NodeBlockers) > 0 {
			fmt.Fprintf(&b, " Blockers: %s\n", strings.Join(diag.NodeBlockers, "; "))
		}
	}

	for _, md := range midDrain {
		if md.NodeName == ev.InvolvedObject {
			b.WriteString("\n" + styleWarn.Render("MID-DRAIN STATUS") + "\n")
			fmt.Fprintf(&b, " Taint: karpenter.sh/disrupted:NoSchedule · %d remaining pods\n", len(md.RemainingPods))
			for _, pod := range md.RemainingPods {
				fmt.Fprintf(&b, " • %s\n", pod)
			}
			break
		}
	}

	b.WriteString("\n" + styleCardSection.Render("RUN") + "\n")
	kind := strings.ToLower(ev.InvolvedKind)
	switch {
	case kind == "pod" && strings.Contains(ev.InvolvedObject, "/"):
		parts := strings.SplitN(ev.InvolvedObject, "/", 2)
		fmt.Fprintf(&b, " %s kubectl describe pod -n %s %s\n %s karplens events",
			styleMuted.Render("$"), parts[0], parts[1], styleMuted.Render("$"))
	case kind == "node" || diag != nil:
		fmt.Fprintf(&b, " %s karplens why %s\n %s kubectl describe node %s",
			styleMuted.Render("$"), ev.InvolvedObject, styleMuted.Render("$"), ev.InvolvedObject)
	default:
		fmt.Fprintf(&b, " %s karplens events", styleMuted.Render("$"))
	}
	return wrapDossierCard(b.String(), cardW)
}

func formatMidDrainOverview(nodes []analyzer.MidDrainNode, innerW int) string {
	cardW := dossierCardWidth(innerW)
	var b strings.Builder
	b.WriteString(styleWarn.Render(fmt.Sprintf("Mid-Drain Nodes (%d):", len(nodes))) + "\n")
	b.WriteString(renderHairline(cardW) + "\n")
	for _, n := range nodes {
		fmt.Fprintf(&b, " • %s (%s, %s/%s) — %d pods remaining\n",
			styleBold.Render(n.NodeName),
			valueOrDash(n.NodePoolName),
			valueOrDash(n.InstanceType),
			valueOrDash(n.CapacityType),
			len(n.RemainingPods),
		)
	}
	return wrapDossierCard(strings.TrimRight(b.String(), "\n"), cardW)
}

// simProjectedSavings computes exact Current, Saved, Projected monthly USD and
// percentage reduction for the currently checked What-If blocker buckets.
func (m Model) simProjectedSavings() (currentUSD, savedUSD, projectedUSD, savedPct float64) {
	if m.bundle == nil || m.bundle.Cost == nil {
		return 0, 0, 0, 0
	}
	currentUSD = round2(m.bundle.Cost.TotalMonthlyUSD)
	for _, bk := range m.bundle.WhatIf {
		if m.simSelected[bk.Label] {
			savedUSD += bk.MonthlyUSD
		}
	}
	savedUSD = round2(savedUSD)
	if savedUSD > currentUSD {
		savedUSD = currentUSD
	}
	projectedUSD = round2(currentUSD - savedUSD)
	if currentUSD > 0 {
		savedPct = round1(savedUSD * 100.0 / currentUSD)
	}
	return currentUSD, savedUSD, projectedUSD, savedPct
}

func (m Model) renderSimulatorOverlay(w, h int) string {
	currentUSD, savedUSD, projectedUSD, savedPct := m.simProjectedSavings()

	var lines []string
	lines = append(lines,
		styleTitle.Render("What-If Consolidation Savings Simulator"),
		styleMuted.Render("Toggle blocker fixes to project monthly compute spend reduction"),
		"",
	)

	if m.bundle == nil || len(m.bundle.WhatIf) == 0 {
		lines = append(lines, styleGood.Render("No consolidation blockers detected — $0.00/mo trapped."))
	} else {
		for i, bk := range m.bundle.WhatIf {
			box := styleMuted.Render("[ ]")
			if m.simSelected[bk.Label] {
				box = styleGood.Render("[x]")
			}
			nodeWord := "nodes"
			if bk.NodeCount == 1 {
				nodeWord = "node"
			}
			labelCell := padRight(bk.Label, 22)
			prefix := "  "
			if i == m.simCursor {
				prefix = styleViolet.Render("▸ ")
				labelCell = styleViolet.Render(labelCell)
			}
			row := fmt.Sprintf("%s%s  %s  %2d %-5s  %10s/mo",
				prefix,
				box,
				labelCell,
				bk.NodeCount,
				nodeWord,
				formatUSD(bk.MonthlyUSD),
			)
			lines = append(lines, row)
		}
	}

	barW := 24
	if w < 90 {
		barW = 16
	}
	curBar := renderSplitBar(100, barW, "━", "─", colorViolet, colorBorderMuted)
	projPct := 100.0
	if currentUSD > 0 {
		projPct = projectedUSD * 100.0 / currentUSD
	}
	projBar := renderSplitBar(projPct, barW, "━", "─", colorEmerald, colorBorderMuted)

	lines = append(lines,
		"",
		styleSectionTitle.Render("Before → After Monthly Spend"),
		fmt.Sprintf("  Current:   %s  %s/mo", curBar, styleBold.Render(formatUSD(currentUSD))),
		fmt.Sprintf("  Projected: %s  %s/mo  %s",
			projBar,
			styleGood.Render(formatUSD(projectedUSD)),
			styleGood.Render(fmt.Sprintf("(Save %s/mo · -%.1f%%)", formatUSD(savedUSD), savedPct)),
		),
		"",
		styleMuted.Render("j/k:nav  Space:toggle  a:all/none  w/Esc:close"),
	)

	box := styleSimulatorBox.Render(strings.Join(lines, "\n"))
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderFooter(w int) string {
	compact := w > 0 && w < 134
	subTabLabel := "sub-tab"
	if compact {
		subTabLabel = "tab"
	}
	var hintParts []string
	switch {
	case m.dossierZoom:
		hintParts = []string{
			styleViolet.Render("[ZOOMED DOSSIER]"),
			renderKeyHint("[/]", subTabLabel),
			renderKeyHint("d", "ds"),
			renderKeyHint("j/k", "scroll"),
			renderKeyHint("g/G", "top/bot"),
			renderKeyHint("^d/^u", "page"),
			renderKeyHint("z/Esc", "unzoom"),
			renderKeyHint("y", "copy"),
			renderKeyHint("J", "json"),
			renderKeyHint("e", "export"),
			renderKeyHint("?", "help"),
			renderKeyHint("q", "quit"),
		}
	case m.mainZoom:
		hintParts = []string{
			styleViolet.Render("[ZOOMED TABLE]"),
			renderKeyHint("j/k", "nav"),
			renderKeyHint("1-5", "tabs"),
			renderKeyHint("s/S", "sort"),
			renderKeyHint("/", "filter"),
			renderKeyHint("Enter", "dossier"),
			renderKeyHint("z/Esc", "unzoom"),
			renderKeyHint("y", "copy"),
			renderKeyHint("w", "what-if"),
			renderKeyHint("e", "export"),
			renderKeyHint("?", "help"),
			renderKeyHint("q", "quit"),
		}
	default:
		hintParts = []string{
			renderKeyHint("h/l", "pane"),
			renderKeyHint("j/k", "nav"),
			renderKeyHint("[/]", subTabLabel),
			renderKeyHint("d", "ds"),
			renderKeyHint("z", "zoom"),
			renderKeyHint("y", "copy"),
			renderKeyHint("1-5", "tabs"),
			renderKeyHint("s/S", "sort"),
			renderKeyHint("/", "filter"),
			renderKeyHint("w", "what-if"),
			renderKeyHint("J", "json"),
			renderKeyHint("e", "export"),
			renderKeyHint("?", "help"),
			renderKeyHint("q", "quit"),
		}
	}
	sep := "  "
	if compact {
		sep = " "
	}
	hints := strings.Join(hintParts, sep)
	contentW := w - 2
	if contentW < 1 {
		contentW = 1
	}
	var line string
	switch {
	case m.toast != "":
		cleanToast := strings.ReplaceAll(strings.ReplaceAll(m.toast, "\r", " "), "\n", " ")
		line = truncateANSILine(styleToast.Render(cleanToast)+"  "+hints, contentW)
	case m.lastErr != "":
		cleanErr := strings.ReplaceAll(strings.ReplaceAll(m.lastErr, "\r", " "), "\n", " ")
		line = truncateANSILine(styleDanger.Render("Refresh error: "+cleanErr)+"  "+hints, contentW)
	default:
		line = truncateANSILine(hints, contentW)
	}
	return lipgloss.NewStyle().Padding(0, 1).MaxWidth(w).Render(line)
}

func formatHelpBinding(key, desc string, keyW int) string {
	return "  " + styleFooterKey.Render(padRight(key, keyW)) + " " + desc
}

func (m Model) renderHelpOverlay(w, h int) string {
	const (
		keyW      = 11
		leftColW  = 52
		rightColW = 58
	)
	navLines := []string{
		styleSectionTitle.Render("Navigation"),
		renderHairline(leftColW - 2),
		formatHelpBinding("h/l / ←/→", "Focus Pools ↔ Main ↔ Dossier", keyW),
		formatHelpBinding("j/k / ↑/↓", "Move cursor or scroll Dossier", keyW),
		formatHelpBinding("g / G", "Jump to top / bottom of pane", keyW),
		formatHelpBinding("^d / ^u", "Half-page down / up (PgDn/PgUp)", keyW),
		formatHelpBinding("1-5 / Tab", "Switch tabs (Nodes..Events)", keyW),
		formatHelpBinding("Shift+Tab", "Previous center tab", keyW),
		formatHelpBinding("Esc", "Unzoom → close JSON → unfocus Dossier", keyW),
	}
	dossierLines := []string{
		styleSectionTitle.Render("Dossier"),
		renderHairline(leftColW - 2),
		formatHelpBinding("[ / ]", "Cycle Dossier sub-tabs (O/P/E)", keyW),
		formatHelpBinding("d", "Toggle DaemonSet pods in Pods tab", keyW),
		formatHelpBinding("z / Enter", "Zoom active pane / open Dossier", keyW),
		formatHelpBinding("J", "Toggle Visual Dossier vs JSON", keyW),
	}
	toolsLines := []string{
		styleSectionTitle.Render("Views & Tools"),
		renderHairline(rightColW - 2),
		formatHelpBinding("w", "Open What-If Savings Simulator", keyW),
		formatHelpBinding("s / S", "Cycle sort column / flip order", keyW),
		formatHelpBinding("/", "Live filter (pool:<name> or text)", keyW),
		formatHelpBinding("y", "Copy RUN command to clipboard", keyW),
		formatHelpBinding("Drag mouse", "Select & copy text (--mouse enables clicks)", keyW),
		formatHelpBinding("e", "Export diagnostic bundle JSON", keyW),
		formatHelpBinding("r", "Manual cluster snapshot refresh", keyW),
		formatHelpBinding("Space", "Pause / resume live refresh", keyW),
		formatHelpBinding("?", "Toggle this keybinding overlay", keyW),
		formatHelpBinding("q / Ctrl+C", "Quit karplens top", keyW),
	}

	var body string
	if w >= 120 {
		leftLines := make([]string, 0, len(navLines)+1+len(dossierLines))
		leftLines = append(leftLines, navLines...)
		leftLines = append(leftLines, "")
		leftLines = append(leftLines, dossierLines...)
		rightLines := toolsLines

		rows := max(len(leftLines), len(rightLines))
		divLines := make([]string, rows)
		for i := range divLines {
			divLines[i] = styleHairline.Render(" │ ")
		}

		leftCol := strings.Join(leftLines, "\n")
		rightCol := strings.Join(rightLines, "\n")
		cols := lipgloss.JoinHorizontal(
			lipgloss.Top,
			lipgloss.NewStyle().Width(leftColW).Render(leftCol),
			strings.Join(divLines, "\n"),
			lipgloss.NewStyle().Width(rightColW).Render(rightCol),
		)
		body = strings.Join([]string{
			styleTitle.Render("karplens top — Keybindings & Navigation"),
			"",
			cols,
			"",
			styleMuted.Render("Press ?, Esc, or q to close help."),
		}, "\n")
	} else {
		all := []string{styleTitle.Render("karplens top — Keybindings & Navigation"), ""}
		all = append(all, navLines...)
		all = append(all, "")
		all = append(all, dossierLines...)
		all = append(all, "")
		all = append(all, toolsLines...)
		all = append(all, "", styleMuted.Render("Press ?, Esc, or q to close help."))
		maxLines := h - 4
		if maxLines > 4 && len(all) > maxLines {
			all = append(all[:maxLines-1], styleMuted.Render("Press ?, Esc, or q to close help."))
		}
		body = strings.Join(all, "\n")
	}

	box := styleHelpBox.Render(body)
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) filteredNodes() ([]analyzer.NodeCost, int) {
	if m.bundle == nil || m.bundle.Cost == nil {
		return nil, 0
	}
	all := m.bundle.Cost.Nodes
	total := len(all)

	poolFilter, q := parseFilter(m.filterText)
	if poolFilter == "" && m.selectedPool != "" {
		poolFilter = m.selectedPool
	}
	out := make([]analyzer.NodeCost, 0, total)
	for _, n := range all {
		if poolFilter != "" && !strings.EqualFold(n.NodePoolName, poolFilter) {
			continue
		}
		if q != "" {
			haystack := strings.ToLower(strings.Join([]string{
				n.NodeName, n.NodePoolName, n.InstanceType, n.CapacityType, n.Zone, n.Verdict, n.BlockerSummary,
			}, " "))
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, n)
	}

	sortNodes(out, m.sortCol, m.sortDesc)
	return out, total
}

func sortNodes(nodes []analyzer.NodeCost, col SortColumn, desc bool) {
	sort.SliceStable(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		var cmp int
		switch col {
		case SortBlocked:
			cmp = compareFloat(a.BlockedSavingsUSD, b.BlockedSavingsUSD)
			if cmp == 0 {
				cmp = compareFloat(a.MonthlyUSD, b.MonthlyUSD)
			}
		case SortMonthly:
			cmp = compareFloat(a.MonthlyUSD, b.MonthlyUSD)
		case SortCPU:
			cmp = compareFloat(a.CPUUtilizationPct, b.CPUUtilizationPct)
		case SortMem:
			cmp = compareFloat(a.MemUtilizationPct, b.MemUtilizationPct)
		case SortName:
			cmp = strings.Compare(a.NodeName, b.NodeName)
		}
		if cmp == 0 {
			return a.NodeName < b.NodeName
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}

func (m Model) filteredPending() ([]analyzer.PendingPodDiagnosis, int) {
	if m.bundle == nil {
		return nil, 0
	}
	all := m.bundle.Pending
	total := len(all)
	_, q := parseFilter(m.filterText)
	if q == "" {
		return all, total
	}
	out := make([]analyzer.PendingPodDiagnosis, 0, total)
	for _, p := range all {
		haystack := strings.ToLower(p.Namespace + "/" + p.PodName + " " + p.Summary)
		if strings.Contains(haystack, q) {
			out = append(out, p)
		}
	}
	return out, total
}

func (m Model) filteredDrift() ([]analyzer.DriftEntry, int) {
	if m.bundle == nil || m.bundle.Drift == nil {
		return nil, 0
	}
	all := m.bundle.Drift.Entries
	total := len(all)
	poolFilter, q := parseFilter(m.filterText)
	if poolFilter == "" && m.selectedPool != "" {
		poolFilter = m.selectedPool
	}
	if poolFilter == "" && q == "" {
		return all, total
	}
	out := make([]analyzer.DriftEntry, 0, total)
	for _, e := range all {
		if poolFilter != "" && !strings.EqualFold(e.NodePoolName, poolFilter) {
			continue
		}
		if q != "" {
			haystack := strings.ToLower(strings.Join([]string{
				e.NodeName, e.NodeClaimName, e.NodePoolName, e.DriftReason, e.RotationStatus, e.BlockerSummary,
			}, " "))
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, e)
	}
	return out, total
}

func (m Model) filteredDoctor() ([]analyzer.DoctorCheck, int) {
	if m.bundle == nil || m.bundle.Doctor == nil {
		return nil, 0
	}
	all := m.bundle.Doctor.Checks
	total := len(all)
	_, q := parseFilter(m.filterText)
	if q == "" {
		return all, total
	}
	out := make([]analyzer.DoctorCheck, 0, total)
	for _, c := range all {
		haystack := strings.ToLower(fmt.Sprintf("%s %s %s %s", c.ID, c.Severity, c.Title, c.Message))
		if strings.Contains(haystack, q) {
			out = append(out, c)
		}
	}
	return out, total
}

func (m Model) filteredEvents() ([]analyzer.CategorizedEvent, int) {
	if m.bundle == nil {
		return nil, 0
	}
	all := m.bundle.Events.Events
	total := len(all)
	poolFilter, q := parseFilter(m.filterText)
	if poolFilter == "" && q == "" {
		return all, total
	}
	out := make([]analyzer.CategorizedEvent, 0, total)
	for _, ev := range all {
		if poolFilter != "" {
			matchedPool := strings.EqualFold(ev.InvolvedObject, poolFilter)
			if !matchedPool && m.bundle.NodeDiags != nil {
				if diag := m.bundle.NodeDiags[ev.InvolvedObject]; diag != nil && strings.EqualFold(diag.NodePoolName, poolFilter) {
					matchedPool = true
				}
			}
			if !matchedPool {
				continue
			}
		}
		if q != "" {
			haystack := strings.ToLower(fmt.Sprintf("%s %s %s %s %s",
				ev.Category, ev.Reason, ev.InvolvedKind, ev.InvolvedObject, ev.Message))
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, ev)
	}
	return out, total
}

func parseFilter(raw string) (poolFilter string, query string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "pool:") {
		return strings.TrimSpace(s[len("pool:"):]), ""
	}
	return "", low
}

func compareFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func tickCmd(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func refreshCmd(fn func(ctx context.Context) (*SnapshotBundle, error)) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		b, err := fn(ctx)
		return refreshResultMsg{bundle: b, err: err, duration: time.Since(start)}
	}
}

func exportCmd(bundle *SnapshotBundle, path string) tea.Cmd {
	return func() tea.Msg {
		err := ExportReportJSON(bundle, path)
		return exportResultMsg{path: path, err: err}
	}
}

func clearToastCmd(id int) tea.Cmd {
	return tea.Tick(toastDuration, func(time.Time) tea.Msg {
		return clearToastMsg{id: id}
	})
}

func marshalIndented(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("error encoding json: %v", err)
	}
	return string(b)
}

func wrapLines(text string, width int) []string {
	if width <= 0 {
		return []string{text}
	}
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		// Preserve lines that already fit within width.
		if lipgloss.Width(line) <= width {
			out = append(out, line)
			continue
		}
		if strings.Contains(line, "\x1b[") {
			out = append(out, wrapANSIWords(line, width)...)
			continue
		}
		out = append(out, wrapWords(line, width)...)
	}
	return out
}

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isLeadingTimestamp(plain string) bool {
	// Matches " HH:MM:SS  " (e.g., LATEST EVENT lines).
	if len(plain) < 11 || plain[0] != ' ' || plain[3] != ':' || plain[6] != ':' || plain[9] != ' ' {
		return false
	}
	for _, i := range []int{1, 2, 4, 5, 7, 8} {
		if plain[i] < '0' || plain[i] > '9' {
			return false
		}
	}
	return true
}

func continuationIndent(plain string, width int) string {
	var indent string
	switch {
	case strings.HasPrefix(plain, "  • "), strings.HasPrefix(plain, "  ● "):
		indent = "    "
	case strings.HasPrefix(plain, " • "), strings.HasPrefix(plain, " ● "):
		indent = "   "
	case strings.HasPrefix(plain, " $ "):
		indent = "   "
	case strings.HasPrefix(plain, "    "):
		indent = "    "
	case strings.HasPrefix(plain, "  "):
		indent = "  "
	case isLeadingTimestamp(plain):
		indent = "  "
	default:
		if idx := strings.IndexByte(plain, ':'); idx > 0 && idx <= 14 && idx+1 < len(plain) && plain[idx+1] == ' ' {
			pos := idx + 1
			for pos < len(plain) && plain[pos] == ' ' {
				pos++
			}
			if pos > idx+1 && pos < width/2 {
				indent = strings.Repeat(" ", pos)
			}
		}
		if indent == "" && strings.HasPrefix(plain, " ") {
			indent = " "
		}
	}
	if len(indent) >= width/2 {
		if strings.HasPrefix(plain, " ") && width >= 4 {
			return " "
		}
		return ""
	}
	return indent
}

type ansiCell struct {
	ch   rune
	w    int
	sgr  string // ANSI sequences appearing immediately before this rune
	next string // trailing SGR after this rune (for state tracking)
}

// wrapANSIWords wraps an ANSI-styled line at word boundaries with hanging
// indentation so colored badges and long values never truncate with "…".
func wrapANSIWords(line string, width int) []string {
	if width <= 0 || lipgloss.Width(line) <= width {
		return []string{line}
	}

	plain := stripANSI(line)
	contIndent := continuationIndent(plain, width)

	// Parse line into visible cells carrying their preceding SGR sequences.
	cells := make([]ansiCell, 0, len(plain))
	var pendingSGR strings.Builder
	var activeSGR string

	for i := 0; i < len(line); {
		if line[i] == '\x1b' && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j < len(line) {
				j++
			}
			seq := line[i:j]
			pendingSGR.WriteString(seq)
			if seq == "\x1b[0m" || seq == "\x1b[m" {
				activeSGR = ""
			} else {
				activeSGR += seq
			}
			i = j
			continue
		}
		r := []rune(line[i:])[0]
		rStr := string(r)
		cells = append(cells, ansiCell{
			ch:   r,
			w:    lipgloss.Width(rStr),
			sgr:  pendingSGR.String(),
			next: activeSGR,
		})
		pendingSGR.Reset()
		i += len(rStr)
	}
	trailingSGR := pendingSGR.String()

	if len(cells) == 0 {
		return []string{line}
	}

	var out []string
	cur := cells
	firstLine := true
	carrySGR := ""

	for len(cur) > 0 {
		prefix := ""
		if !firstLine {
			prefix = contIndent
		}
		avail := width - len([]rune(prefix))
		if avail < 1 {
			avail = width
			prefix = ""
		}

		// Measure how many cells fit within avail.
		totalW := 0
		fitIdx := len(cur)
		for i, c := range cur {
			if totalW+c.w > avail {
				fitIdx = i
				break
			}
			totalW += c.w
		}

		if fitIdx == len(cur) {
			out = append(out, renderANSICells(prefix, carrySGR, cur, trailingSGR))
			break
		}

		// Prefer breaking on the last space within fitIdx.
		breakAt := -1
		for i := fitIdx; i >= 1; i-- {
			if i < len(cur) && cur[i].ch == ' ' {
				breakAt = i
				break
			}
		}

		var chunk []ansiCell
		var rest []ansiCell
		if breakAt > 0 {
			end := breakAt
			for end > 0 && cur[end-1].ch == ' ' {
				end--
			}
			chunk = cur[:end]
			next := breakAt + 1
			for next < len(cur) && cur[next].ch == ' ' {
				next++
			}
			rest = cur[next:]
		} else {
			// Single token wider than avail: prefer breaking after punctuation.
			punctAt := -1
			minSplit := fitIdx / 3
			if minSplit < 1 {
				minSplit = 1
			}
			for i := fitIdx - 1; i >= minSplit; i-- {
				switch cur[i].ch {
				case '/', '-', '.', '=', ',', ':', ';':
					punctAt = i + 1
				}
				if punctAt > 0 {
					break
				}
			}
			if punctAt > 0 {
				chunk = cur[:punctAt]
				rest = cur[punctAt:]
			} else {
				if fitIdx < 1 {
					fitIdx = 1
				}
				chunk = cur[:fitIdx]
				rest = cur[fitIdx:]
			}
		}

		nextCarry := carrySGR
		if len(chunk) > 0 {
			nextCarry = chunk[len(chunk)-1].next
		}
		closeSeq := ""
		if nextCarry != "" {
			closeSeq = "\x1b[0m"
		}
		out = append(out, renderANSICells(prefix, carrySGR, chunk, closeSeq))
		carrySGR = nextCarry
		cur = rest
		firstLine = false
	}

	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func renderANSICells(prefix, carrySGR string, cells []ansiCell, suffix string) string {
	var b strings.Builder
	b.WriteString(prefix)
	if carrySGR != "" {
		b.WriteString(carrySGR)
	}
	for _, c := range cells {
		if c.sgr != "" {
			b.WriteString(c.sgr)
		}
		b.WriteRune(c.ch)
	}
	if suffix != "" {
		b.WriteString(suffix)
	}
	return b.String()
}

// wrapWords wraps a plain-text line at word boundaries (spaces, falling back
// to punctuation only for single tokens wider than width) so words are never
// split mid-word across lines.
func wrapWords(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	runes := []rune(s)
	if len(runes) <= width {
		return []string{s}
	}

	contIndent := continuationIndent(s, width)

	var out []string
	cur := runes
	firstLine := true

	for len(cur) > 0 {
		prefix := ""
		if !firstLine {
			prefix = contIndent
		}
		avail := width - len([]rune(prefix))
		if avail < 1 {
			avail = width
			prefix = ""
		}
		if len(cur) <= avail {
			out = append(out, prefix+string(cur))
			break
		}

		// Prefer breaking on the last space within avail.
		breakAt := -1
		for i := avail; i >= 1; i-- {
			if cur[i] == ' ' {
				breakAt = i
				break
			}
		}

		if breakAt > 0 {
			out = append(out, prefix+strings.TrimRight(string(cur[:breakAt]), " "))
			next := breakAt + 1
			for next < len(cur) && cur[next] == ' ' {
				next++
			}
			cur = cur[next:]
		} else {
			// Single token exceeds avail: prefer breaking after punctuation.
			punctAt := -1
			minSplit := avail / 3
			if minSplit < 1 {
				minSplit = 1
			}
			for i := avail - 1; i >= minSplit; i-- {
				switch cur[i] {
				case '/', '-', '.', '=', ',', ':', ';':
					punctAt = i + 1
				}
				if punctAt > 0 {
					break
				}
			}
			if punctAt > 0 {
				out = append(out, prefix+string(cur[:punctAt]))
				cur = cur[punctAt:]
			} else {
				out = append(out, prefix+string(cur[:avail]))
				cur = cur[avail:]
			}
		}
		firstLine = false
	}

	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func valueOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func formatCPUMillis(m int64) string {
	if m >= 1000 && m%1000 == 0 {
		return fmt.Sprintf("%d", m/1000)
	}
	return fmt.Sprintf("%dm", m)
}

func formatCPUCompact(m int64) string {
	return fmt.Sprintf("%dm", m)
}

func formatBytes(b int64) string {
	const (
		gi = 1024 * 1024 * 1024
		mi = 1024 * 1024
	)
	switch {
	case b >= gi:
		return fmt.Sprintf("%.1fGi", float64(b)/float64(gi))
	case b >= mi:
		return fmt.Sprintf("%.0fMi", float64(b)/float64(mi))
	default:
		return fmt.Sprintf("%dB", b)
	}
}
