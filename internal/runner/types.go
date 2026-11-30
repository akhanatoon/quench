package runner

import "github.com/akhanatoon/quench/internal/parser"

type Failure = parser.Failure

const (
	ScopeTargeted = "targeted"
	ScopeFull     = "full"
	ScopeSkipped  = "skipped"

	StatusPassed             = "passed"
	StatusPassedWithFiltered = "passed_with_filtered"
	StatusFailed             = "failed"
	StatusSkipped            = "skipped"
	// StatusNoTests marks a test check that exited 0 but executed zero tests. It is not
	// a failure (exit codes are unchanged) and it is not counted as passed coverage.
	StatusNoTests = "no_tests"

	// ScopeReasonNoTests explains a StatusNoTests result.
	ScopeReasonNoTests = "no tests selected"
)

type CheckResult struct {
	Name              string `json:"name"`
	Status            string `json:"status"`
	Environmental     bool   `json:"environmental,omitempty"`
	EnvironmentalHint string `json:"environmental_hint,omitempty"`
	Scope             string `json:"scope,omitempty"`
	ScopeReason       string `json:"scope_reason,omitempty"`
	// Sandbox is the sandbox mode that ran the check when it differs from the run's mode (per-check `mode`).
	Sandbox string `json:"sandbox,omitempty"`
	// Note explains a per-check mode that could not be honored (e.g. `mode: docker` under --local).
	Note           string    `json:"note,omitempty"`
	Fixed          bool      `json:"fixed,omitempty"`
	WorkingDir     string    `json:"working_dir,omitempty"`
	DurationMs     int64     `json:"duration_ms"`
	Command        string    `json:"command,omitempty"`
	SkipReason     string    `json:"skip_reason,omitempty"`
	FilteredOut    int       `json:"filtered_out,omitempty"`
	TestsRun       *int      `json:"tests_run,omitempty"`
	SkippedTests   int       `json:"skipped_tests,omitempty"`
	TruncatedCount int       `json:"truncated_count,omitempty"`
	Failures       []Failure `json:"failures,omitempty"`
	Flaky          bool      `json:"flaky,omitempty"`
	Attempts       int       `json:"attempts,omitempty"`
	FlakyFailures  []Failure `json:"flaky_failures,omitempty"`
	FlakyTruncated int       `json:"flaky_truncated,omitempty"`

	executionFailed bool
}

type Summary struct {
	TotalChecks int `json:"total_checks"`
	Passed      int `json:"passed"`
	Failed      int `json:"failed"`
	Skipped     int `json:"skipped"`
	// NoTests counts test checks that passed without executing any test; excluded from Passed.
	NoTests int `json:"no_tests,omitempty"`
}

type OutputStats struct {
	RawBytes     int     `json:"raw_bytes"`
	ReportBytes  int     `json:"report_bytes"`
	ReductionPct float64 `json:"reduction_pct"`
}

type RunReport struct {
	Audit              *AuditReport  `json:"audit,omitempty"`
	Status             string        `json:"status"`
	Mode               string        `json:"mode"`
	Cached             bool          `json:"cached,omitempty"`
	ProjectDir         string        `json:"project_dir"`
	DurationMs         int64         `json:"duration_ms"`
	FullSuiteTriggered bool          `json:"full_suite_triggered,omitempty"`
	ScopeReason        string        `json:"scope_reason,omitempty"`
	ChangedFiles       []string      `json:"changed_files"`
	DeletedFiles       []string      `json:"deleted_files,omitempty"`
	Summary            Summary       `json:"summary"`
	OutputStats        *OutputStats  `json:"output_stats,omitempty"`
	Checks             []CheckResult `json:"checks"`
	// SkippedChecks replaces the per-check objects of skipped checks in a compact report.
	SkippedChecks *SkippedChecks `json:"skipped_checks,omitempty"`
}

// SkippedChecks is the compact form of skipped checks: a count and their names.
type SkippedChecks struct {
	Count int      `json:"count"`
	Names []string `json:"names"`
}
