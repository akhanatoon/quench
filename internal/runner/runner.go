package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/diff"
	"github.com/akhanatoon/quench/internal/parser"
	"github.com/akhanatoon/quench/internal/sandbox"
)

type Options struct {
	ProjectDir       string
	BaseRef          string
	OnlyChecks       []string
	FailFast         bool
	ChangedLinesOnly bool
	NoCache          bool
	Fix              bool
	Compact          bool
	ForceFull        bool
	// ExactOnlyChecks matches OnlyChecks entries verbatim and case-sensitively.
	ExactOnlyChecks bool
	// RetriesOverride, when non-nil, replaces configured retries for retry-eligible checks.
	RetriesOverride *int
	// OnCheckDone, when set, is invoked (serialized) as each selected check
	// finishes, including skipped and cached ones. done counts 1..total.
	OnCheckDone func(result CheckResult, done, total int)
	// LocalSandbox overrides the host sandbox used for checks routed to `mode: local` while the run is in Docker mode.
	LocalSandbox sandbox.Sandbox
}

// routeCheck decides whether a check runs on the host. note is set when the check's mode
// could not be honored because the whole run is local.
func routeCheck(ch config.CheckConfig, runIsLocal bool) (local bool, note string) {
	switch ch.Mode {
	case config.ModeLocal:
		return true, ""
	case config.ModeDocker:
		if runIsLocal {
			return true, "mode: docker ignored, the run is local"
		}
		return false, ""
	}
	return runIsLocal, ""
}

// Run executes diff-aware checks against sb in parallel while preserving configured check order.
func Run(ctx context.Context, cfg *config.Config, sb sandbox.Sandbox, opts Options) (*RunReport, error) {
	started := time.Now()
	absDir, err := filepath.Abs(opts.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve project dir: %w", err)
	}

	changeSet, err := diff.ChangedFilesDetail(ctx, absDir, opts.BaseRef)
	if err != nil {
		return nil, err
	}
	changed := changeSet.Changed
	if changed == nil {
		changed = []string{}
	}
	deleted := changeSet.Deleted

	var selected []config.CheckConfig
	if opts.ExactOnlyChecks && len(opts.OnlyChecks) > 0 {
		for _, check := range cfg.Checks {
			if slices.Contains(opts.OnlyChecks, check.Name) {
				selected = append(selected, check)
			}
		}
	} else {
		selected = filterChecks(cfg.Checks, opts.OnlyChecks)
	}
	if len(opts.OnlyChecks) > 0 && len(selected) == 0 {
		return nil, fmt.Errorf("none of requested checks (%s) exist in configuration", strings.Join(opts.OnlyChecks, ", "))
	}

	var memoKey string
	if !opts.NoCache && !opts.Fix && !opts.ForceFull {
		checkSpecs := make([]string, len(selected)+1)
		checkSpecs[len(selected)] = "scope-report-v1"
		for i, ch := range selected {
			checkSpecs[i] = ch.Name + "|" + ch.Command + "|" + ch.Image + "|" + ch.WorkingDir + "|" + formatCheckEnvSpec(ch.Env) + "|" + ch.Mode
		}
		memoKey = ComputeMemoKeyWithEnv(
			absDir, sb.ModeName(), opts.BaseRef, opts.OnlyChecks, opts.FailFast, opts.ChangedLinesOnly,
			changed, deleted, checkSpecs,
			DetectToolchainFingerprint(ctx, sb.ModeName(), cfg.Sandbox.Image, cfg.Stack),
		)
		if cachedRep, hit := LoadMemo(memoKey, 15*time.Minute); hit {
			cachedRep.Cached = true
			cachedRep.DurationMs = time.Since(started).Milliseconds()
			if opts.OnCheckDone != nil {
				for i, ch := range cachedRep.Checks {
					opts.OnCheckDone(ch, i+1, len(cachedRep.Checks))
				}
			}
			if opts.Compact {
				cachedRep.Compact()
			}
			return cachedRep, nil
		}
	}

	var hunkRanges map[string][]diff.LineRange
	if opts.ChangedLinesOnly && !opts.ForceFull && len(changed) > 0 {
		hunkRanges, _ = diff.ChangedLineRanges(ctx, absDir, opts.BaseRef)
	}

	type plannedCheck struct {
		index    int
		cfg      config.CheckConfig
		resolved diff.ResolvedCheck
		sb       sandbox.Sandbox
		note     string
	}

	runIsLocal := sb.ModeName() == config.ModeLocal
	hostSB := sb
	if !runIsLocal {
		hostSB = opts.LocalSandbox
		if hostSB == nil {
			hostSB = sandbox.NewLocal(absDir, cfg.Stack)
		}
	}

	plans := make([]plannedCheck, len(selected))
	results := make([]CheckResult, len(selected))
	anyActive := false
	fullSuite := false
	var doneMu sync.Mutex
	doneCount := 0
	notifyDone := func(idx int) {
		if opts.OnCheckDone == nil {
			return
		}
		doneMu.Lock()
		defer doneMu.Unlock()
		doneCount++
		opts.OnCheckDone(results[idx], doneCount, len(selected))
	}
	var scopeReason string

	for i, ch := range selected {
		var res diff.ResolvedCheck
		if opts.ForceFull {
			res = diff.ResolveFull(absDir, ch)
		} else {
			res = diff.ResolveWithDeleted(absDir, cfg.Stack, ch, changed, deleted)
		}
		plans[i] = plannedCheck{index: i, cfg: ch, resolved: res, sb: sb}
		if local, note := routeCheck(ch, runIsLocal); local {
			plans[i].sb = hostSB
			plans[i].note = note
		}
		if res.FullSuite {
			fullSuite = true
			if scopeReason == "" {
				scopeReason = res.FullSuiteReason
			}
		}
		if res.Skip {
			results[i] = CheckResult{
				Name:       ch.Name,
				Status:     StatusSkipped,
				WorkingDir: ch.WorkingDir,
				SkipReason: res.SkipReason,
			}
			notifyDone(i)
		} else {
			anyActive = true
		}
	}

	var totalRawBytes atomic.Int64

	if anyActive {
		waves, waveErr := BuildWaves(selected)
		if waveErr != nil {
			return nil, waveErr
		}

		// Start the primary sandbox only when an active check actually runs on it.
		for _, p := range plans {
			if !p.resolved.Skip && p.sb == sb {
				if err := sb.EnsureWarm(ctx); err != nil {
					return nil, err
				}
				break
			}
		}

		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		statusByName := make(map[string]string, len(selected))
		for _, p := range plans {
			if p.resolved.Skip {
				statusByName[p.cfg.Name] = StatusSkipped
			}
		}

		var statusMu sync.Mutex
		for _, wave := range waves {
			if opts.FailFast && !opts.ForceFull && runCtx.Err() != nil {
				for _, idx := range wave {
					p := plans[idx]
					if p.resolved.Skip {
						continue
					}
					results[p.index] = CheckResult{
						Name:       p.cfg.Name,
						Status:     StatusSkipped,
						WorkingDir: p.resolved.WorkingDir,
						SkipReason: SkipReasonFailFast,
					}
					statusByName[p.cfg.Name] = StatusSkipped
					notifyDone(p.index)
				}
				continue
			}

			var wg sync.WaitGroup
			var sem chan struct{}
			if cfg.MaxParallel > 0 {
				sem = make(chan struct{}, cfg.MaxParallel)
			}
			for _, idx := range wave {
				p := plans[idx]
				if p.resolved.Skip {
					continue
				}
				if dep, failed := FailedDependency(p.cfg, statusByName); failed && !opts.ForceFull {
					results[p.index] = CheckResult{
						Name:       p.cfg.Name,
						Status:     StatusSkipped,
						WorkingDir: p.resolved.WorkingDir,
						SkipReason: SkipReasonDepFailedPrefix + dep,
					}
					statusByName[p.cfg.Name] = StatusDepFailed
					notifyDone(p.index)
					continue
				}

				wg.Add(1)
				go func(plan plannedCheck) {
					defer wg.Done()
					defer notifyDone(plan.index)
					if sem != nil {
						sem <- struct{}{}
						defer func() { <-sem }()
					}
					if opts.FailFast && !opts.ForceFull && runCtx.Err() != nil {
						results[plan.index] = CheckResult{
							Name: plan.cfg.Name, Status: StatusSkipped, WorkingDir: plan.resolved.WorkingDir,
							SkipReason: SkipReasonFailFast,
						}
						statusMu.Lock()
						statusByName[plan.cfg.Name] = StatusSkipped
						statusMu.Unlock()
						return
					}
					cStart := time.Now()
					fixed := false
					if opts.Fix && plan.cfg.FixCommand != "" {
						fixCfg := plan.cfg
						fixCfg.Command = plan.cfg.FixCommand
						var fixRes diff.ResolvedCheck
						if opts.ForceFull {
							fixRes = diff.ResolveFull(absDir, fixCfg)
						} else {
							fixRes = diff.ResolveWithDeleted(absDir, cfg.Stack, fixCfg, changed, deleted)
						}
						if !fixRes.Skip {
							var (
								fixExecRes sandbox.ExecResult
								fixErr     error
							)
							if envSB, ok := plan.sb.(sandbox.EnvAwareSandbox); ok && (len(plan.cfg.Env) > 0 || plan.cfg.Image != "") {
								fixExecRes, fixErr = envSB.ExecWithEnv(runCtx, fixRes.WorkingDir, plan.cfg.Image, fixRes.Command, plan.cfg.Env, plan.cfg.ParsedTimeout())
							} else if imgSB, ok := plan.sb.(sandbox.ImageAwareSandbox); ok && plan.cfg.Image != "" {
								fixExecRes, fixErr = imgSB.ExecWithImage(runCtx, fixRes.WorkingDir, plan.cfg.Image, fixRes.Command, plan.cfg.ParsedTimeout())
							} else {
								fixExecRes, fixErr = plan.sb.Exec(runCtx, fixRes.WorkingDir, fixRes.Command, plan.cfg.ParsedTimeout())
							}
							totalRawBytes.Add(int64(len(fixExecRes.Combined)))
							if fixErr == nil && !fixExecRes.TimedOut {
								fixed = true
							}
						}
					}
					var lastRawBytes int
					execute := func() (sandbox.ExecResult, error) {
						var (
							res sandbox.ExecResult
							err error
						)
						if envSB, ok := plan.sb.(sandbox.EnvAwareSandbox); ok && (len(plan.cfg.Env) > 0 || plan.cfg.Image != "") {
							res, err = envSB.ExecWithEnv(runCtx, plan.resolved.WorkingDir, plan.cfg.Image, plan.resolved.Command, plan.cfg.Env, plan.cfg.ParsedTimeout())
						} else if imgSB, ok := plan.sb.(sandbox.ImageAwareSandbox); ok && plan.cfg.Image != "" {
							res, err = imgSB.ExecWithImage(runCtx, plan.resolved.WorkingDir, plan.cfg.Image, plan.resolved.Command, plan.cfg.ParsedTimeout())
						} else {
							res, err = plan.sb.Exec(runCtx, plan.resolved.WorkingDir, plan.resolved.Command, plan.cfg.ParsedTimeout())
						}
						lastRawBytes = len(res.Combined)
						return res, err
					}
					execRes, execErr := execute()

					// Retry failing test checks; timeouts, execution errors and cancellation are never retried.
					attempts := 1
					retryBudget := effectiveRetries(cfg, plan.cfg, opts)
					var firstFail *sandbox.ExecResult
					for attempts <= retryBudget && execErr == nil && !execRes.TimedOut && execRes.ExitCode != 0 && !pytestNoTestsExit(plan.cfg.Parser, plan.resolved.Command, execRes) && runCtx.Err() == nil {
						if firstFail == nil {
							first := execRes
							firstFail = &first
						}
						execRes, execErr = execute()
						attempts++
					}
					totalRawBytes.Add(int64(lastRawBytes))
					attemptsField := 0
					if attempts > 1 {
						attemptsField = attempts
					}
					dur := time.Since(cStart).Milliseconds()

					setStatus := func(st string) {
						statusMu.Lock()
						statusByName[plan.cfg.Name] = st
						statusMu.Unlock()
					}

					if execErr != nil {
						results[plan.index] = CheckResult{
							Name:            plan.cfg.Name,
							Status:          StatusFailed,
							Fixed:           fixed,
							WorkingDir:      plan.resolved.WorkingDir,
							DurationMs:      dur,
							Command:         plan.resolved.Command,
							Attempts:        attemptsField,
							executionFailed: true,
							Failures: []Failure{
								{
									Message:    fmt.Sprintf("execution error: %v", execErr),
									RawExcerpt: execErr.Error(),
								},
							},
						}
						setStatus(StatusFailed)
						if opts.FailFast && !opts.ForceFull {
							cancel()
						}
						return
					}

					if execRes.TimedOut {
						results[plan.index] = CheckResult{
							Name:            plan.cfg.Name,
							Status:          StatusFailed,
							Fixed:           fixed,
							WorkingDir:      plan.resolved.WorkingDir,
							DurationMs:      dur,
							Command:         plan.resolved.Command,
							Attempts:        attemptsField,
							executionFailed: true,
							Failures: []Failure{
								{
									Message:    fmt.Sprintf("check timed out after %s", plan.cfg.ParsedTimeout()),
									RawExcerpt: truncateTail(execRes.Combined, 240),
								},
							},
						}
						setStatus(StatusFailed)
						if opts.FailFast && !opts.ForceFull {
							cancel()
						}
						return
					}

					parseRoot := absDir
					if plan.resolved.WorkingDir != "" {
						parseRoot = filepath.Join(absDir, filepath.FromSlash(plan.resolved.WorkingDir))
					}
					parseFailures := func(combined string) (failures, fallback []Failure, truncated int) {
						failures, fallback, truncated = parser.ParseWithFallback(plan.cfg.Parser, plan.resolved.Command, parseRoot, combined)
						// Prefix Failure.File with WorkingDir so agents always get repo-root-relative paths
						if plan.resolved.WorkingDir != "" {
							prefix := strings.TrimSuffix(plan.resolved.WorkingDir, "/") + "/"
							for i := range failures {
								if failures[i].File != "" && !strings.HasPrefix(failures[i].File, prefix) {
									failures[i].File = prefix + failures[i].File
								}
							}
						}
						return failures, fallback, truncated
					}
					counts := parser.CountTests(plan.cfg.Parser, plan.resolved.Command, execRes.Combined)
					if execRes.ExitCode == 0 || pytestNoTestsExit(plan.cfg.Parser, plan.resolved.Command, execRes) {
						passed := CheckResult{
							Name:       plan.cfg.Name,
							Status:     StatusPassed,
							Fixed:      fixed,
							WorkingDir: plan.resolved.WorkingDir,
							DurationMs: dur,
						}
						applyTestCounts(&passed, counts)
						if counts.Known && counts.Run == 0 {
							passed.Status = StatusNoTests
							passed.ScopeReason = ScopeReasonNoTests
						}
						if firstFail != nil {
							passed.Flaky = true
							passed.Attempts = attempts
							var fallback []Failure
							passed.FlakyFailures, fallback, passed.FlakyTruncated = parseFailures(firstFail.Combined)
							if len(passed.FlakyFailures) == 0 {
								passed.FlakyFailures = fallback
							}
						}
						results[plan.index] = passed
						setStatus(passed.Status)
						return
					}

					failures, fallback, truncated := parseFailures(execRes.Combined)
					environmental := IsPlatformBinaryError(execRes.Combined) || (len(failures) == 0 && IsEnvironmental(execRes.ExitCode, execRes.Combined, plan.resolved.Command))
					hint := ""
					if environmental {
						hint = environmentalHintForOutput(execRes.ExitCode, plan.resolved.Command, execRes.Combined)
					}
					filteredOut := 0
					if opts.ChangedLinesOnly && !opts.ForceFull && isLinterCheck(plan.cfg) && len(hunkRanges) > 0 && len(failures) > 0 {
						var kept []Failure
						for _, f := range failures {
							repoRel := f.File
							if plan.resolved.WorkingDir != "" && repoRel != "" && !strings.HasPrefix(repoRel, plan.resolved.WorkingDir+"/") {
								repoRel = plan.resolved.WorkingDir + "/" + repoRel
							}
							if diff.IsTestFile(repoRel) || diff.LineInDiff(hunkRanges, repoRel, f.Line) {
								kept = append(kept, f)
							} else {
								filteredOut++
							}
						}
						failures = kept
						if len(failures) == 0 && filteredOut > 0 {
							results[plan.index] = CheckResult{
								Name:        plan.cfg.Name,
								Status:      StatusPassedWithFiltered,
								Fixed:       fixed,
								WorkingDir:  plan.resolved.WorkingDir,
								DurationMs:  dur,
								FilteredOut: filteredOut,
							}
							setStatus(StatusPassedWithFiltered)
							return
						}
					}
					if len(failures) == 0 {
						failures = fallback
					}
					if len(failures) == 0 {
						failures = []Failure{
							{
								Message:    fmt.Sprintf("command exited with code %d", execRes.ExitCode),
								RawExcerpt: truncateTail(execRes.Combined, 240),
							},
						}
					}
					if !environmental && strings.Contains(plan.resolved.Command, "npx --no-install") {
						lowerOut := strings.ToLower(execRes.Combined)
						if strings.Contains(lowerOut, "could not determine executable") ||
							strings.Contains(lowerOut, "command not found") ||
							strings.Contains(lowerOut, "is not recognized") ||
							strings.Contains(lowerOut, "enoent") ||
							execRes.ExitCode == 127 {
							scopeDir := plan.resolved.WorkingDir
							if scopeDir == "" {
								scopeDir = "."
							}
							hint := fmt.Sprintf(" (hint: local Node dependencies may not be installed; run 'npm ci' or 'npm install' in %s first)", scopeDir)
							if !strings.Contains(failures[0].Message, "npm ci") {
								failures[0].Message += hint
							}
						}
					}
					results[plan.index] = CheckResult{
						Name:              plan.cfg.Name,
						Status:            StatusFailed,
						Environmental:     environmental,
						EnvironmentalHint: hint,
						Fixed:             fixed,
						WorkingDir:        plan.resolved.WorkingDir,
						DurationMs:        dur,
						Command:           plan.resolved.Command,
						Attempts:          attemptsField,
						FilteredOut:       filteredOut,
						TruncatedCount:    truncated,
						Failures:          failures,
					}
					applyTestCounts(&results[plan.index], counts)
					setStatus(StatusFailed)
					if opts.FailFast && !opts.ForceFull {
						cancel()
					}
				}(p)
			}
			wg.Wait()
		}
	}

	// Record the scope that actually ran, including checks stopped before execution.
	for i, plan := range plans {
		result := &results[i]
		if result.Status != StatusSkipped {
			if plan.sb.ModeName() != sb.ModeName() {
				result.Sandbox = plan.sb.ModeName()
			}
			result.Note = plan.note
		}
		if result.Status == StatusSkipped {
			result.Scope = ScopeSkipped
			result.ScopeReason = result.SkipReason
		} else if plan.resolved.FullSuite {
			result.Scope = ScopeFull
			result.ScopeReason = plan.resolved.FullSuiteReason
			if result.Status == StatusNoTests {
				result.ScopeReason = ScopeReasonNoTests + " (" + plan.resolved.FullSuiteReason + ")"
			}
		} else {
			result.Scope = ScopeTargeted
		}
	}
	if len(selected) != len(cfg.Checks) {
		selectedResults := make(map[string]CheckResult, len(results))
		for _, result := range results {
			selectedResults[opts.checkNameKey(result.Name)] = result
		}
		allResults := make([]CheckResult, 0, len(cfg.Checks))
		for _, check := range cfg.Checks {
			if result, ok := selectedResults[opts.checkNameKey(check.Name)]; ok {
				allResults = append(allResults, result)
			} else {
				allResults = append(allResults, CheckResult{Name: check.Name, Status: StatusSkipped, Scope: ScopeSkipped, WorkingDir: check.WorkingDir, SkipReason: "excluded by --only", ScopeReason: "excluded by --only"})
			}
		}
		results = allResults
	}

	var summary Summary
	summary.TotalChecks = len(results)
	anyFiltered := false
	for _, r := range results {
		switch r.Status {
		case StatusPassed:
			summary.Passed++
		case StatusPassedWithFiltered:
			summary.Passed++
			anyFiltered = true
		case StatusNoTests:
			summary.NoTests++
		case StatusFailed:
			summary.Failed++
		case StatusSkipped:
			summary.Skipped++
		}
	}

	overallStatus := StatusPassed
	if summary.Failed > 0 {
		overallStatus = StatusFailed
	} else if anyFiltered {
		overallStatus = StatusPassedWithFiltered
	}

	report := &RunReport{
		Status:             overallStatus,
		Mode:               sb.ModeName(),
		ProjectDir:         filepath.ToSlash(absDir),
		DurationMs:         time.Since(started).Milliseconds(),
		FullSuiteTriggered: fullSuite,
		ScopeReason:        scopeReason,
		ChangedFiles:       changed,
		DeletedFiles:       deleted,
		Summary:            summary,
		Checks:             results,
	}
	if opts.Compact {
		report.Compact()
	}

	rawBytes := int(totalRawBytes.Load())
	if rawBytes > 0 {
		encoded, _ := json.Marshal(report)
		repBytes := len(encoded)
		pct := 0.0
		if rawBytes > repBytes {
			pct = math.Round((1.0-float64(repBytes)/float64(rawBytes))*1000) / 10
		}
		report.OutputStats = &OutputStats{
			RawBytes:     rawBytes,
			ReportBytes:  repBytes,
			ReductionPct: pct,
		}
	}

	anyFlaky := false
	for _, r := range results {
		if r.Flaky {
			anyFlaky = true
		}
	}
	if !opts.NoCache && !opts.Fix && !opts.ForceFull && memoKey != "" && anyActive && !anyFlaky && ctx.Err() == nil {
		memoReport := *report
		memoReport.Checks = results
		SaveMemo(memoKey, &memoReport)
	}

	return report, nil
}

// pytestNoTestsExit reports pytest exit code 5 (no tests collected) backed by output evidence.
// A narrowed scope can legitimately select nothing, so this is no_tests rather than a failure.
func pytestNoTestsExit(parserName, command string, res sandbox.ExecResult) bool {
	if res.ExitCode != 5 || parser.ResolveKind(parserName, command) != "pytest" {
		return false
	}
	c := parser.CountTests(parserName, command, res.Combined)
	return c.Known && c.Run == 0
}

// applyTestCounts records executed/skipped test counts when the parser had evidence for them.
func applyTestCounts(r *CheckResult, c parser.TestCounts) {
	if !c.Known {
		return
	}
	run := c.Run
	r.TestsRun = &run
	r.SkippedTests = c.Skipped
}

var testParsers = []string{"go-test", "vitest", "jest", "pytest", "rust-test", "nextest", "node-test", "bun-test", "junit-xml"}

// retryEligible reports whether a check is a test check; lint, typecheck and build are never retried.
func retryEligible(ch config.CheckConfig) bool {
	if ch.Kind != "" {
		return ch.Kind == config.KindTest
	}
	return slices.Contains(testParsers, parser.ResolveKind(ch.Parser, ch.Command))
}

// effectiveRetries resolves the retry budget: CLI override, then check retries, then default_retries.
func effectiveRetries(cfg *config.Config, ch config.CheckConfig, opts Options) int {
	if !retryEligible(ch) {
		return 0
	}
	n := cfg.DefaultRetries
	if ch.Retries > 0 {
		n = ch.Retries
	}
	if opts.RetriesOverride != nil {
		n = *opts.RetriesOverride
	}
	return min(max(n, 0), config.MaxRetries)
}

// Compact replaces skipped checks with a count and name list and refreshes
// OutputStats so report_bytes and reduction_pct describe the compact report.
// The result slice is rebuilt, so callers sharing the original are unaffected.
func (r *RunReport) Compact() {
	kept := make([]CheckResult, 0, len(r.Checks))
	var names []string
	for _, ch := range r.Checks {
		if ch.Status == StatusSkipped {
			names = append(names, ch.Name)
			continue
		}
		kept = append(kept, ch)
	}
	r.Checks = kept
	if len(names) > 0 {
		r.SkippedChecks = &SkippedChecks{Count: len(names), Names: names}
	}
	if st := r.OutputStats; st != nil {
		r.OutputStats = nil
		encoded, _ := json.Marshal(r)
		st.ReportBytes = len(encoded)
		st.ReductionPct = 0
		if st.RawBytes > st.ReportBytes {
			st.ReductionPct = math.Round((1.0-float64(st.ReportBytes)/float64(st.RawBytes))*1000) / 10
		}
		r.OutputStats = st
	}
}

func (opts Options) checkNameKey(name string) string {
	if opts.ExactOnlyChecks {
		return name
	}
	return strings.ToLower(name)
}

func filterChecks(all []config.CheckConfig, only []string) []config.CheckConfig {
	if len(only) == 0 {
		return all
	}
	norm := make([]string, 0, len(only))
	for _, o := range only {
		for _, part := range strings.Split(o, ",") {
			t := strings.TrimSpace(part)
			if t != "" {
				norm = append(norm, strings.ToLower(t))
			}
		}
	}
	if len(norm) == 0 {
		return all
	}
	var out []config.CheckConfig
	for _, ch := range all {
		if slices.Contains(norm, strings.ToLower(ch.Name)) {
			out = append(out, ch)
		}
	}
	return out
}

func isLinterCheck(ch config.CheckConfig) bool {
	p := strings.ToLower(strings.TrimSpace(ch.Parser))
	switch p {
	case "eslint", "ruff", "golangci-lint", "go-vet":
		return true
	case "tsc", "mypy", "pyright", "go-test", "vitest", "jest", "pytest", "rust-cargo", "rust-test":
		return false
	}
	cmd := strings.ToLower(ch.Command)
	return strings.Contains(cmd, "eslint") || strings.Contains(cmd, "ruff") || strings.Contains(cmd, "golangci-lint") || strings.Contains(cmd, "go vet")
}

func truncateTail(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return "..." + s[len(s)-maxLen+3:]
}

func formatCheckEnvSpec(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+env[k])
	}
	return strings.Join(parts, ",")
}
