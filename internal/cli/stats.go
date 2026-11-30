package cli

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/runner"
	"github.com/spf13/cobra"
)

func newStatsCmd() *cobra.Command {
	var (
		days    int
		jsonOut bool
		reset   bool
	)

	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Show local verification run metrics and estimated token savings",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectDir, err := resolveProjectDir()
			if err != nil {
				return err
			}
			if reset {
				if err := history.Reset(projectDir); err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Cleared local quench run history.")
				return nil
			}
			if days < 0 {
				return fmt.Errorf("invalid --days %d (expected >= 0)", days)
			}

			records, err := history.Load(projectDir, days)
			if err != nil {
				return err
			}
			summary := history.Summarize(records, days)

			if jsonOut {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(summary)
			}

			out := cmd.OutOrStdout()
			windowLabel := fmt.Sprintf("last %d days", days)
			if days == 0 {
				windowLabel = "all time"
			}
			fmt.Fprintf(out, "quench stats (%s)\n", windowLabel)
			if summary.TotalRuns == 0 {
				fmt.Fprintln(out, "  No verification runs recorded yet.")
				return nil
			}
			fmt.Fprintf(out, "  Runs:          %d total (%d cli, %d mcp | %d passed, %d failed, %d cached | %.1f%% pass)\n",
				summary.TotalRuns, summary.CLIRuns, summary.MCPRuns, summary.PassedRuns, summary.FailedRuns, summary.CachedRuns, summary.PassRatePct)
			if summary.NoTestsChecks > 0 {
				fmt.Fprintf(out, "  No tests ran:  %d check result(s) passed without executing any test (not counted as coverage)\n", summary.NoTestsChecks)
			}
			fmt.Fprintf(out, "  Duration:      %dms total (avg %dms/run)\n", summary.TotalDurationMs, summary.AvgDurationMs)
			fmt.Fprintf(out, "  Output volume: %s raw -> %s report (%.1f%% reduction, ~%d tokens saved)\n",
				formatBytes(summary.TotalRawBytes), formatBytes(summary.TotalReportBytes), summary.ReductionPct, summary.EstTokensSaved)
			fmt.Fprintf(out, "  Checks skipped:%d unrelated checks avoided\n", summary.TotalChecksSkipped)
			fmt.Fprintf(out, "  Audits:        %d runs, %d false negative(s), %d environmental failure(s), %d pre-existing failure(s)\n",
				summary.AuditedRuns, summary.FalseNegatives, summary.EnvFailures, summary.PreexistingFailures)
			fmt.Fprintf(out, "  Check scopes:  %d targeted, %d full, %d skipped\n", summary.ScopeCounts[runner.ScopeTargeted], summary.ScopeCounts[runner.ScopeFull], summary.ScopeCounts[runner.ScopeSkipped])
			if summary.FlakyChecks > 0 {
				fmt.Fprintf(out, "  Flaky checks:  %d flaky pass(es)\n", summary.FlakyChecks)
				for _, f := range summary.TopFlaky {
					fmt.Fprintf(out, "  Flaky:         %s (%d)\n", f.Name, f.Count)
				}
			}
			reasons := make([]string, 0, len(summary.FullSuiteReasons))
			for reason := range summary.FullSuiteReasons {
				reasons = append(reasons, reason)
			}
			sort.Strings(reasons)
			for _, reason := range reasons {
				fmt.Fprintf(out, "  Full suite:    %s (%d)\n", reason, summary.FullSuiteReasons[reason])
			}
			return nil
		},
	}

	cmd.Flags().IntVar(&days, "days", 7, "Include runs from the last N days (0 = all time)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit stats summary as JSON")
	cmd.Flags().BoolVar(&reset, "reset", false, "Clear local run history for this repository")

	return cmd
}

func formatBytes(b int64) string {
	switch {
	case b >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
	case b >= 1024:
		return fmt.Sprintf("%.1f KB", float64(b)/1024)
	default:
		return fmt.Sprintf("%d B", b)
	}
}
