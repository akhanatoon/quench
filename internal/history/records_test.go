package history

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/runner"
)

func TestFromReportCheckRecordsAndChangedHash(t *testing.T) {
	failure := runner.Failure{File: "private/a.go", Symbol: "TestSecret", Message: "sensitive diagnostic"}
	report := &runner.RunReport{
		ChangedFiles: []string{"private/z.go", "private/a.go"},
		DeletedFiles: []string{"private/deleted.go"},
		Checks: []runner.CheckResult{{
			Name: "test", Status: runner.StatusFailed, Scope: runner.ScopeFull,
			ScopeReason: strings.Repeat("é", 130), DurationMs: 42,
			Failures: []runner.Failure{failure, failure},
		}},
	}
	rec := FromReport("cli", report)
	sum := sha256.Sum256([]byte("private/a.go\nprivate/deleted.go\nprivate/z.go"))
	if rec.ChangedHash != hex.EncodeToString(sum[:])[:16] {
		t.Fatalf("unexpected changed hash: %s", rec.ChangedHash)
	}
	if len(rec.Checks) != 1 {
		t.Fatalf("unexpected checks: %+v", rec.Checks)
	}
	ch := rec.Checks[0]
	if ch.Name != "test" || ch.Status != runner.StatusFailed || ch.Scope != runner.ScopeFull || ch.DurationMs != 42 || len([]rune(ch.ScopeReason)) != 120 {
		t.Fatalf("unexpected check metadata: %+v", ch)
	}
	if len(ch.Fingerprints) != 1 || ch.Fingerprints[0] != runner.Fingerprint("test", failure) {
		t.Fatalf("unexpected fingerprints: %v", ch.Fingerprints)
	}
	encoded, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"private/", "TestSecret", "sensitive diagnostic"} {
		if strings.Contains(string(encoded), sensitive) {
			t.Fatalf("record contains %q: %s", sensitive, encoded)
		}
	}
	// Sorting must not mutate the report and input order must not affect the hash.
	if report.ChangedFiles[0] != "private/z.go" {
		t.Fatal("FromReport mutated changed files")
	}
	report.ChangedFiles[0], report.ChangedFiles[1] = report.ChangedFiles[1], report.ChangedFiles[0]
	if FromReport("cli", report).ChangedHash != rec.ChangedHash {
		t.Fatal("changed hash depends on input order")
	}
}

func TestSummarizeScopesAndAudits(t *testing.T) {
	records := []Record{
		{Checks: []CheckRecord{
			{Scope: runner.ScopeFull, ScopeReason: "critical file modified: go.mod"},
			{Scope: runner.ScopeFull, ScopeReason: "critical file modified: package.json"},
			{Scope: runner.ScopeTargeted},
			{Scope: runner.ScopeSkipped, ScopeReason: "no changed files"},
		}, Audit: &AuditRecord{FullDurationMs: 123, FalseNegatives: 2}},
		{Checks: []CheckRecord{
			{Scope: runner.ScopeFull, ScopeReason: "deleted source file: src/a.go"},
			{Scope: runner.ScopeFull, ScopeReason: "audit: forced full suite"},
			{Scope: runner.ScopeFull, ScopeReason: "reason without colon"},
			{Scope: runner.ScopeTargeted},
		}, Audit: &AuditRecord{}},
		{}, // Old records have no scope or audit metadata.
	}
	s := Summarize(records, 7)
	if s.AuditedRuns != 2 || s.FalseNegatives != 2 {
		t.Fatalf("unexpected audit totals: %+v", s)
	}
	if !reflect.DeepEqual(s.ScopeCounts, map[string]int{"targeted": 2, "full": 5, "skipped": 1}) {
		t.Fatalf("unexpected scope counts: %v", s.ScopeCounts)
	}
	if !reflect.DeepEqual(s.FullSuiteReasons, map[string]int{"critical file modified": 2, "deleted source file": 1, "audit": 1, "reason without colon": 1}) {
		t.Fatalf("unexpected full suite reasons: %v", s.FullSuiteReasons)
	}
	empty := Summarize(nil, 0)
	if len(empty.ScopeCounts) != 3 || empty.FullSuiteReasons == nil {
		t.Fatalf("empty summary maps not initialized: %+v", empty)
	}
}

func TestFromReportAudit(t *testing.T) {
	rec := FromReport("cli", &runner.RunReport{Audit: &runner.AuditReport{
		FullDurationMs: 1200,
		FalseNegatives: []runner.AuditFinding{{Check: "test", Fingerprints: []string{"a", "b"}}},
	}})
	if rec.Audit == nil || rec.Audit.FullDurationMs != 1200 || rec.Audit.FalseNegatives != 1 {
		t.Fatalf("unexpected audit record: %+v", rec.Audit)
	}
}

func TestLoadOldFormatRecord(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := t.TempDir()
	old := `{"ts":"2026-11-27T18:00:00Z","source":"cli","mode":"local","status":"passed","duration_ms":12,"total_checks":1,"passed":1}` + "\n"
	if err := os.WriteFile(Path(repo), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	records, err := Load(repo, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Passed != 1 || records[0].Checks != nil || records[0].ChangedHash != "" || records[0].Audit != nil {
		t.Fatalf("old record failed to load: %+v", records)
	}
}

func TestEnvironmentalAuditHistory(t *testing.T) {
	rec := FromReport("cli", &runner.RunReport{Audit: &runner.AuditReport{EnvFailures: []string{"a", "b"}}})
	if rec.Audit == nil || rec.Audit.EnvFailures != 2 {
		t.Fatalf("record: %+v", rec.Audit)
	}
	if summary := Summarize([]Record{rec}, 30); summary.EnvFailures != 2 {
		t.Fatalf("summary: %+v", summary)
	}
}
