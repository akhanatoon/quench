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
)

type CheckResult struct {
	Name              string    `json:"name"`
	Status            string    `json:"status"`
	Environmental     bool      `json:"environmental,omitempty"`
	EnvironmentalHint string    `json:"environmental_hint,omitempty"`
	Scope             string    `json:"scope,omitempty"`
	ScopeReason       string    `json:"scope_reason,omitempty"`
	Fixed             bool      `json:"fixed,omitempty"`
	WorkingDir        string    `json:"working_dir,omitempty"`
	DurationMs        int64     `json:"duration_ms"`
	Command           string    `json:"command,omitempty"`
	SkipReason        string    `json:"skip_reason,omitempty"`
	FilteredOut       int       `json:"filtered_out,omitempty"`
	TruncatedCount    int       `json:"truncated_count,omitempty"`
	Failures          []Failure `json:"failures,omitempty"`
	Flaky             bool      `json:"flaky,omitempty"`
	Attempts          int       `json:"attempts,omitempty"`
	FlakyFailures     []Failure `json:"flaky_failures,omitempty"`
	FlakyTruncated    int       `json:"flaky_truncated,omitempty"`

	executionFailed bool
}

type Summary struct {
	TotalChecks int `json:"total_checks"`
	Passed      int `json:"passed"`
	Failed      int `json:"failed"`
	Skipped     int `json:"skipped"`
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
}
