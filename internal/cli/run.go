package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/runner"
	"github.com/akhanatoon/quench/internal/sandbox"
	"github.com/spf13/cobra"
)

func newRunCmd() *cobra.Command {
	var (
		baseRef          string
		configSpec       string
		timeoutOverride  string
		jsonOut          bool
		format           string
		forceLocal       bool
		onlyChecks       []string
		failFast         bool
		changedLinesOnly bool
		noCache          bool
		fix              bool
		compact          bool
		full             bool
		audit            bool
		noAuditBaseline  bool
		retries          int
	)

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run diff-aware verification checks in a warm sandbox or locally",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectDir, err := resolveProjectDir()
			if err != nil {
				return err
			}

			cfg, _, err := config.LoadFrom(projectDir, configSpec)
			if err != nil {
				return err
			}

			if strings.TrimSpace(timeoutOverride) != "" {
				d, parseErr := time.ParseDuration(strings.TrimSpace(timeoutOverride))
				if parseErr != nil || d <= 0 {
					return fmt.Errorf("invalid --timeout %q (expected positive duration e.g. 5m)", timeoutOverride)
				}
				for i := range cfg.Checks {
					cfg.Checks[i].Timeout = d.String()
				}
			}

			mode := cfg.Mode
			if forceLocal {
				mode = config.ModeLocal
			}

			var sb sandbox.Sandbox
			if mode == config.ModeLocal {
				sb = sandbox.NewLocal(projectDir, cfg.Stack)
			} else {
				if warnMsg := sandbox.DockerHostOverrideWarning(context.Background()); warnMsg != "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "quench warning: %s\n", warnMsg)
				}
				sb = sandbox.NewDockerPool(projectDir, cfg)
				sandbox.BestEffortGC()
			}

			opts := runner.Options{
				ProjectDir:       projectDir,
				BaseRef:          baseRef,
				OnlyChecks:       onlyChecks,
				FailFast:         failFast,
				ChangedLinesOnly: changedLinesOnly,
				NoCache:          noCache,
				Fix:              fix,
			}
			if cmd.Flags().Changed("retries") {
				if retries < 0 || retries > config.MaxRetries {
					return fmt.Errorf("invalid --retries %d (must be 0-%d)", retries, config.MaxRetries)
				}
				opts.RetriesOverride = &retries
			}
			report, err := runner.Run(context.Background(), cfg, sb, opts)
			if err != nil {
				return err
			}
			if audit {
				fullOpts := opts
				fullOpts.ForceFull = true
				fullOpts.Fix = false
				full, fullErr := runner.Run(context.Background(), cfg, sb, fullOpts)
				if fullErr != nil {
					return fullErr
				}
				report.Audit = runner.CompareAudit(report, full)
				if len(report.Audit.FalseNegatives) > 0 {
					switch {
					case noAuditBaseline:
						report.Audit.Baseline = "disabled"
					case mode != config.ModeLocal:
						report.Audit.Baseline = "skipped: docker sandbox (use --local)"
					default:
						runner.VerifyAuditBaseline(cmd.Context(), projectDir, opts.BaseRef, report.Audit, func(ctx context.Context, dir string, only []string) (*runner.RunReport, error) {
							return runner.Run(ctx, cfg, sandbox.NewLocal(dir, cfg.Stack), runner.Options{
								ProjectDir:      dir,
								OnlyChecks:      only,
								ExactOnlyChecks: true,
								ForceFull:       true,
								NoCache:         true,
								RetriesOverride: opts.RetriesOverride,
							})
						})
					}
				}
			}
			_ = history.Append(projectDir, history.FromReport("cli", report))
			outFmt := strings.ToLower(strings.TrimSpace(format))
			if jsonOut {
				outFmt = "json"
			}
			// JSON output is compact by default; --full restores every skipped check object.
			if compact || (outFmt == "json" && !full) {
				report.Compact()
			}
			switch outFmt {
			case "json":
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				if encErr := enc.Encode(report); encErr != nil {
					return encErr
				}
			case "sarif":
				sarifBytes, sErr := runner.FormatSARIF(report)
				if sErr != nil {
					return sErr
				}
				fmt.Fprintln(cmd.OutOrStdout(), string(sarifBytes))
			case "github":
				fmt.Fprintln(cmd.OutOrStdout(), runner.FormatGitHub(report))
			case "", "text":
				printHumanReport(cmd, report)
			default:
				return fmt.Errorf("unsupported --format %q (expected text, json, sarif, or github)", format)
			}

			if report.Status == runner.StatusFailed {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&baseRef, "base", "", "Compare against git base ref (e.g. main, HEAD~1)")
	cmd.Flags().StringVar(&configSpec, "config", "", "Load config from a file path or git ref spec (e.g. origin/main:quench.yaml)")
	cmd.Flags().StringVar(&timeoutOverride, "timeout", "", "Override per-check timeout for this run (e.g. 5m)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit token-lean JSON report (shorthand for --format json)")
	cmd.Flags().StringVar(&format, "format", "text", "Output format: text, json, sarif, or github")
	cmd.Flags().BoolVar(&forceLocal, "local", false, "Run checks directly on host instead of Docker sandbox")
	cmd.Flags().StringSliceVar(&onlyChecks, "only", nil, "Comma-separated check names to run (e.g. lint,test)")
	cmd.Flags().BoolVar(&failFast, "fail-fast", false, "Cancel remaining checks on first failure")
	cmd.Flags().BoolVar(&changedLinesOnly, "changed-lines-only", false, "Suppress non-test diagnostics on lines untouched by git diff")
	cmd.Flags().BoolVar(&noCache, "no-cache", false, "Bypass result memoization cache")
	cmd.Flags().BoolVar(&fix, "fix", false, "Run configured auto-fix commands before verification")
	cmd.Flags().BoolVar(&compact, "compact", false, "Omit skipped checks from report output (default for JSON)")
	cmd.Flags().BoolVar(&full, "full", false, "Keep every skipped check object in JSON output")
	cmd.Flags().IntVar(&retries, "retries", 0, "Re-run failing test checks up to N times (0-3) to detect flaky tests; overrides config")
	cmd.Flags().BoolVar(&audit, "audit", false, "Also run the full suite and report checks the diff-scoped run missed")
	cmd.Flags().BoolVar(&noAuditBaseline, "no-audit-baseline", false, "Skip rechecking audit findings at the base revision")

	return cmd
}

func skippedNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d skipped", n)
}

func printHumanReport(cmd *cobra.Command, r *runner.RunReport) {
	out := cmd.OutOrStdout()
	extra := ""
	if r.Cached {
		extra += " | cached"
	}
	if r.OutputStats != nil && r.OutputStats.ReductionPct > 0 {
		extra += fmt.Sprintf(" | %.1f%% log reduction", r.OutputStats.ReductionPct)
	}
	fmt.Fprintf(out, "quench [%s] — %s in %dms (%d changed files%s)\n",
		r.Mode, strings.ToUpper(r.Status), r.DurationMs, len(r.ChangedFiles), extra)
	if r.FullSuiteTriggered && r.ScopeReason != "" {
		fmt.Fprintf(out, "  note: full suite triggered (%s)\n", r.ScopeReason)
	}
	shownSkipped := 0
	for _, ch := range r.Checks {
		fixTag := ""
		if ch.Fixed {
			fixTag = " (fixed)"
		}
		switch ch.Status {
		case runner.StatusPassed:
			if ch.Flaky {
				fmt.Fprintf(out, "  [PASS~] %-11s (%dms, flaky: passed on attempt %d)%s\n", ch.Name, ch.DurationMs, ch.Attempts, fixTag)
				break
			}
			fmt.Fprintf(out, "  [PASS] %-12s (%dms)%s\n", ch.Name, ch.DurationMs, fixTag)
		case runner.StatusNoTests:
			fmt.Fprintf(out, "  [NO TESTS] %-8s (%dms, %s: 0 tests ran%s)%s\n", ch.Name, ch.DurationMs, ch.ScopeReason, skippedNote(ch.SkippedTests), fixTag)
		case runner.StatusPassedWithFiltered:
			fmt.Fprintf(out, "  [PASS*] %-11s (%dms, %d legacy lint issues outside diff filtered)%s\n", ch.Name, ch.DurationMs, ch.FilteredOut, fixTag)
		case runner.StatusSkipped:
			shownSkipped++
			fmt.Fprintf(out, "  [SKIP] %-12s (%s)\n", ch.Name, ch.SkipReason)
		case runner.StatusFailed:
			attemptTag := ""
			if ch.Attempts > 1 {
				attemptTag = fmt.Sprintf(" after %d attempts", ch.Attempts)
			}
			badge := "FAIL"
			if ch.Environmental {
				badge = "ENV"
			}
			fmt.Fprintf(out, "  [%s] %-12s (%dms%s)%s\n", badge, ch.Name, ch.DurationMs, attemptTag, fixTag)
			if ch.Environmental {
				hint := ch.EnvironmentalHint
				if hint == "" {
					hint = runner.EnvironmentalHint(ch.Command, ch.Failures)
				}
				fmt.Fprintf(out, "         hint: %s\n", hint)
			}
			for _, f := range ch.Failures {
				loc := f.File
				if loc != "" && f.Line > 0 {
					loc = fmt.Sprintf("%s:%d", f.File, f.Line)
				}
				if loc != "" && f.Symbol != "" {
					fmt.Fprintf(out, "         • %s (%s): %s\n", loc, f.Symbol, f.Message)
				} else if loc != "" {
					fmt.Fprintf(out, "         • %s: %s\n", loc, f.Message)
				} else {
					fmt.Fprintf(out, "         • %s\n", f.Message)
				}
			}
			if ch.TruncatedCount > 0 {
				fmt.Fprintf(out, "         … +%d more failures truncated\n", ch.TruncatedCount)
			}
		}
	}
	if omitted := r.Summary.Skipped - shownSkipped; omitted > 0 {
		fmt.Fprintf(out, "  (%d skipped checks omitted; use without --compact to show)\n", omitted)
	}
	if r.Audit != nil {
		fmt.Fprintf(out, "audit: %d false negative(s) (full suite %s)\n", len(r.Audit.FalseNegatives), time.Duration(r.Audit.FullDurationMs)*time.Millisecond)
		if n := len(r.Audit.PreexistingFailures); n > 0 || (r.Audit.Baseline != "" && r.Audit.Baseline != "verified") {
			fmt.Fprintf(out, "audit: baseline %s, %d pre-existing failure(s) excluded\n", r.Audit.Baseline, n)
		}
		for _, name := range r.Audit.EnvFailures {
			fmt.Fprintf(out, "  [ENV] %s (full suite)\n", name)
		}
		for _, finding := range r.Audit.FalseNegatives {
			note := ""
			if finding.BaselineUnverified {
				note = " (baseline unverified: unparsed failure)"
			}
			fmt.Fprintf(out, "  - %s (narrow: %s) %d missed failure(s)%s\n", finding.Check, finding.NarrowScope, len(finding.Fingerprints), note)
		}
	}
}
