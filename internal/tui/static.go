package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"

	"github.com/sureshkrishnan-v/karplens/internal/analyzer"
)

// RunOptions configures the `karplens top` execution mode (interactive TUI vs
// static non-TTY output).
type RunOptions struct {
	Demo        bool
	NoTUI       bool
	EnableMouse bool
	Interval    time.Duration
	Initial     *SnapshotBundle
	RefreshFn   func(ctx context.Context) (*SnapshotBundle, error)
	Stdout      io.Writer
	Stdin       io.Reader
	ExportDir   string
	DebugLog    func(format string, args ...any)
}

func programOptions(ctx context.Context, opts RunOptions, stdout io.Writer, stdin io.Reader) []tea.ProgramOption {
	progOpts := []tea.ProgramOption{
		tea.WithAltScreen(),
		tea.WithContext(ctx),
		tea.WithOutput(stdout),
		tea.WithInput(stdin),
	}
	if opts.EnableMouse {
		progOpts = append(progOpts, tea.WithMouseCellMotion())
	}
	return progOpts
}

// Run starts the interactive Bubble Tea TUI when stdout is a terminal and
// opts.NoTUI is false, or writes a clean static FinOps/diagnostics summary
// otherwise.
func Run(ctx context.Context, opts RunOptions) error {
	if opts.Initial == nil {
		return errors.New("tui: initial snapshot bundle is required")
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}

	if opts.NoTUI || !isTTYWriter(stdout) {
		return RenderStatic(stdout, opts.Initial)
	}

	m := NewModel(ModelOptions{
		Bundle:    opts.Initial,
		RefreshFn: opts.RefreshFn,
		Interval:  opts.Interval,
		Demo:      opts.Demo,
		ExportDir: opts.ExportDir,
		DebugLog:  opts.DebugLog,
	})

	prog := tea.NewProgram(m, programOptions(ctx, opts, stdout, stdin)...)
	if _, err := prog.Run(); err != nil {
		return fmt.Errorf("run tui: %w", err)
	}
	return nil
}

// RenderStatic writes a concise, pipe-friendly non-TTY summary containing
// Cluster KPIs, What-If Consolidation Savings, the sorted Nodes table, and
// Doctor health findings.
func RenderStatic(w io.Writer, bundle *SnapshotBundle) error {
	if bundle == nil {
		return errors.New("tui: cannot render nil bundle")
	}

	ctxName := bundle.Context
	if ctxName == "" {
		ctxName = "cluster"
	}

	if _, err := fmt.Fprintf(w, "Cluster KPIs (%s)\n", ctxName); err != nil {
		return err
	}
	if bundle.Cost != nil {
		c := bundle.Cost
		if _, err := fmt.Fprintf(w, "  Monthly Spend:                 $%.2f/mo ($%.4f/hr across %d nodes)\n",
			c.TotalMonthlyUSD, c.TotalHourlyUSD, c.TotalNodes); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  Spot Mix:                      %.1f%% (%d spot, %d on-demand)\n",
			c.SpotPct, c.SpotNodes, c.OnDemandNodes); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  Blocked Consolidation Savings: $%.2f/mo\n", c.BlockedMonthlyUSD); err != nil {
			return err
		}
	}
	if bundle.HasClusterUsage {
		if _, err := fmt.Fprintf(w, "  Cluster Utilization:           CPU Req %.1f%% (Used %.1f%%) | Mem Req %.1f%% (Used %.1f%%)\n",
			bundle.ClusterCPUPct, bundle.ClusterCPUUsedPct, bundle.ClusterMemPct, bundle.ClusterMemUsedPct); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(w, "  Cluster Utilization:           CPU Req %.1f%% | Mem Req %.1f%%\n",
			bundle.ClusterCPUPct, bundle.ClusterMemPct); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "  Starved NodePool Budgets:      %d\n", bundle.StarvedBudgets); err != nil {
		return err
	}
	if bundle.Doctor != nil {
		if _, err := fmt.Fprintf(w, "  Doctor Checks:                 %d PASS, %d WARN, %d FAIL\n",
			bundle.Doctor.PassCount, bundle.Doctor.WarnCount, bundle.Doctor.FailCount); err != nil {
			return err
		}
	}

	if len(bundle.WhatIf) > 0 {
		if _, err := fmt.Fprintln(w, "\nWhat-If Consolidation Savings:"); err != nil {
			return err
		}
		wtw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(wtw, "  BLOCKER BUCKET\tNODES\tBLOCKED $/MO")
		for _, b := range bundle.WhatIf {
			_, _ = fmt.Fprintf(wtw, "  %s\t%d\t$%.2f\n", b.Label, b.NodeCount, b.MonthlyUSD)
		}
		if err := wtw.Flush(); err != nil {
			return err
		}
	}

	if bundle.Cost != nil && len(bundle.Cost.Nodes) > 0 {
		if _, err := fmt.Fprintln(w, "\nNodes (sorted by Blocked $/mo DESC):"); err != nil {
			return err
		}
		nodes := make([]analyzer.NodeCost, len(bundle.Cost.Nodes))
		copy(nodes, bundle.Cost.Nodes)
		sortNodes(nodes, SortBlocked, true)

		ntw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(ntw, "  NODE\tNODEPOOL\tINSTANCE\tTYPE\tCPU(U/R/L)\tMEM(U/R/L)\tMONTHLY\tBLOCKED $/MO\tVERDICT")
		for _, n := range nodes {
			cpuCol := fmt.Sprintf("-/%.0f%%/%.0f%%", n.CPUUtilizationPct, n.CPULimitPct)
			memCol := fmt.Sprintf("-/%.0f%%/%.0f%%", n.MemUtilizationPct, n.MemLimitPct)
			if n.HasUsage {
				cpuCol = fmt.Sprintf("%.0f%%/%.0f%%/%.0f%%", n.CPUUsedPct, n.CPUUtilizationPct, n.CPULimitPct)
				memCol = fmt.Sprintf("%.0f%%/%.0f%%/%.0f%%", n.MemUsedPct, n.MemUtilizationPct, n.MemLimitPct)
			}
			_, _ = fmt.Fprintf(ntw, "  %s\t%s\t%s\t%s\t%s\t%s\t$%.2f\t$%.2f\t%s\n",
				n.NodeName,
				valueOrDash(n.NodePoolName),
				valueOrDash(n.InstanceType),
				valueOrDash(n.CapacityType),
				cpuCol,
				memCol,
				n.MonthlyUSD,
				n.BlockedSavingsUSD,
				n.Verdict,
			)
		}
		if err := ntw.Flush(); err != nil {
			return err
		}
	}

	if bundle.Doctor != nil {
		if _, err := fmt.Fprintf(w, "\nDoctor Summary: %d PASS, %d WARN, %d FAIL\n",
			bundle.Doctor.PassCount, bundle.Doctor.WarnCount, bundle.Doctor.FailCount); err != nil {
			return err
		}
		for _, c := range bundle.Doctor.Checks {
			if c.Severity == analyzer.SeverityPass {
				continue
			}
			if _, err := fmt.Fprintf(w, "  [%s] %s %s: %s\n", c.Severity, c.ID, c.Title, c.Message); err != nil {
				return err
			}
		}
	}

	return nil
}

func isTTYWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}
