package runner

import (
	"sort"
	"strings"
)

// Skip reasons set by Run when a check is skipped because of a failure elsewhere.
const (
	SkipReasonFailFast        = "cancelled by --fail-fast"
	SkipReasonDepFailedPrefix = "dependency failed: "
)

// skippedByFailure reports whether the narrow run already surfaced a failure
// that caused this check to be skipped, so it is not a scope miss.
func skippedByFailure(c CheckResult) bool {
	return c.Status == StatusSkipped &&
		(c.SkipReason == SkipReasonFailFast || strings.HasPrefix(c.SkipReason, SkipReasonDepFailedPrefix))
}

type AuditFinding struct {
	Check        string   `json:"check"`
	NarrowScope  string   `json:"narrow_scope"`
	NarrowReason string   `json:"narrow_reason"`
	Fingerprints []string `json:"fps"`
	// BaselineUnverified marks a finding whose failure could not be compared
	// against the baseline (no parsed fingerprints), so it stays a false negative.
	BaselineUnverified bool `json:"baseline_unverified,omitempty"`
}

type AuditReport struct {
	FullDurationMs      int64          `json:"full_duration_ms"`
	FullStatus          string         `json:"full_status"`
	FalseNegatives      []AuditFinding `json:"false_negatives"`
	EnvFailures         []string       `json:"env_failures"`
	Baseline            string         `json:"baseline,omitempty"`
	PreexistingFailures []AuditFinding `json:"preexisting_failures,omitempty"`
}

// CompareAudit reports failures detected by a full run that the narrow run missed.
func CompareAudit(narrow, full *RunReport) *AuditReport {
	audit := &AuditReport{FullDurationMs: full.DurationMs, FullStatus: full.Status, FalseNegatives: []AuditFinding{}, EnvFailures: []string{}}
	byName := make(map[string]CheckResult, len(narrow.Checks))
	for _, check := range narrow.Checks {
		byName[check.Name] = check
	}
	for _, check := range full.Checks {
		if check.Status != StatusFailed {
			continue
		}
		if check.Environmental {
			audit.EnvFailures = append(audit.EnvFailures, check.Name)
			continue
		}
		fullFP := failureSet(check)
		n, exists := byName[check.Name]
		if exists && skippedByFailure(n) {
			continue
		}
		narrowFP := failureSet(n)
		missing := make([]string, 0)
		for fp := range fullFP {
			if !narrowFP[fp] {
				missing = append(missing, fp)
			}
		}
		sort.Strings(missing)
		if !exists || n.Status == StatusPassed || n.Status == StatusPassedWithFiltered || n.Status == StatusNoTests || n.Status == StatusSkipped || len(missing) > 0 {
			scope := n.Scope
			reason := n.ScopeReason
			if reason == "" {
				reason = n.SkipReason
			}
			if reason == "" {
				reason = "no narrow scope reason provided"
			}
			if !exists {
				scope = ScopeSkipped
				reason = "not present in narrow run"
			}
			audit.FalseNegatives = append(audit.FalseNegatives, AuditFinding{Check: check.Name, NarrowScope: scope, NarrowReason: reason, Fingerprints: missing})
		}
	}
	sort.Strings(audit.EnvFailures)
	sort.Slice(audit.FalseNegatives, func(i, j int) bool { return audit.FalseNegatives[i].Check < audit.FalseNegatives[j].Check })
	return audit
}

func failureSet(check CheckResult) map[string]bool {
	set := make(map[string]bool, len(check.Failures))
	for _, f := range check.Failures {
		set[Fingerprint(check.Name, f)] = true
	}
	if check.Status == StatusFailed && len(check.Failures) == 0 {
		set[Fingerprint(check.Name, Failure{})] = true
	}
	return set
}
