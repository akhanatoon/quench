package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/runner"
)

func auditCleanRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeAuditFile(t, dir, "quench.yaml", "version: 1\nstack: generic\nmode: local\nchecks:\n  - name: hidden\n    command: exit 1\n    scope: project\n    parser: generic\n")
	auditGit(t, dir, "init")
	commitAuditFiles(t, dir)
	return dir
}

func writeAuditFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func auditGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func commitAuditFiles(t *testing.T, dir string) {
	t.Helper()
	auditGit(t, dir, "add", ".")
	auditGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "audit fixture")
}

func TestRunAuditCleanTree(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
			repo := auditCleanRepo(t)
			cmd := NewRootCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"--dir", repo, "run", "--audit", "--compact", "--format", format})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("narrow passed run must exit zero: %v\n%s", err, out.String())
			}
			if format == "json" {
				var report runner.RunReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatal(err)
				}
				if report.Status != runner.StatusPassed || report.Summary.Skipped != 1 || len(report.Checks) != 0 || report.SkippedChecks == nil || report.SkippedChecks.Count != 1 {
					t.Fatalf("unexpected narrow report: %+v", report)
				}
				if report.Audit == nil || report.Audit.FullStatus != runner.StatusFailed || report.Audit.Baseline != "verified" || len(report.Audit.FalseNegatives) != 0 || len(report.Audit.PreexistingFailures) != 1 {
					t.Fatalf("unexpected full-run audit: %+v", report.Audit)
				}
				finding := report.Audit.PreexistingFailures[0]
				if finding.Check != "hidden" || finding.NarrowScope != runner.ScopeSkipped || finding.NarrowReason == "" {
					t.Fatalf("incomplete finding: %+v", finding)
				}
			} else if !strings.Contains(out.String(), "audit: 0 false negative(s)") || !strings.Contains(out.String(), "audit: baseline verified, 1 pre-existing failure(s) excluded") {
				t.Fatalf("missing text audit: %s", out.String())
			}
			recs, err := history.Load(repo, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(recs) != 1 {
				t.Fatalf("expected one combined history entry, got %d", len(recs))
			}
			rec := recs[0]
			if rec.Audit == nil || rec.Audit.FalseNegatives != 0 || rec.Audit.PreexistingFailures != 1 || len(rec.Checks) != 1 || rec.Checks[0].Scope != runner.ScopeSkipped || rec.Checks[0].ScopeReason == "" {
				t.Fatalf("incomplete compact history: %+v", rec)
			}
		})
	}
}

func TestRunAuditBaseline(t *testing.T) {
	const checkName = "hidden,diagnostic"
	const oldFailure = "fixture.go:4: base diagnostic\n"
	const movedOldFailure = "fixture.go:40: base diagnostic\n"
	const newFailure = "fixture.go:45: branch diagnostic\n"
	baseFP := runner.Fingerprint(checkName, runner.Failure{File: "fixture.go", Message: "base diagnostic"})
	newFP := runner.Fingerprint(checkName, runner.Failure{File: "fixture.go", Message: "branch diagnostic"})
	for _, tc := range []struct {
		name, baseDiagnostics, currentDiagnostics, status string
		args, missed, preexisting                         []string
	}{
		{name: "pre-existing", baseDiagnostics: oldFailure, currentDiagnostics: oldFailure, status: "verified", preexisting: []string{baseFP}},
		{name: "introduced by branch", currentDiagnostics: newFailure, status: "verified", args: []string{"--base", "HEAD~1"}, missed: []string{newFP}},
		{name: "partial overlap", baseDiagnostics: oldFailure, currentDiagnostics: movedOldFailure + newFailure, status: "verified", missed: []string{newFP}},
		{name: "disabled", baseDiagnostics: oldFailure, currentDiagnostics: oldFailure, status: "disabled", args: []string{"--no-audit-baseline"}, missed: []string{baseFP}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
			repo := t.TempDir()
			auditGit(t, repo, "init")
			writeAuditFile(t, repo, "quench.yaml", `version: 1
stack: generic
mode: local
checks:
  - name: `+checkName+`
    command: go run check.go
    scope: project
    parser: generic
    extensions: [.verify]
`)
			writeAuditFile(t, repo, "check.go", `package main

import (
	"fmt"
	"os"
)

func main() {
	diagnostics, err := os.ReadFile("diagnostics.txt")
	if err != nil {
		panic(err)
	}
	if len(diagnostics) > 0 {
		fmt.Print(string(diagnostics))
		os.Exit(1)
	}
}
`)
			writeAuditFile(t, repo, "diagnostics.txt", tc.baseDiagnostics)
			writeAuditFile(t, repo, "notes.txt", "base\n")
			commitAuditFiles(t, repo)
			writeAuditFile(t, repo, "diagnostics.txt", tc.currentDiagnostics)
			writeAuditFile(t, repo, "notes.txt", "changed\n")
			if slices.Contains(tc.args, "--base") {
				commitAuditFiles(t, repo)
			}

			cmd := NewRootCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"--dir", repo, "run", "--audit", "--local", "--no-cache", "--json"}, tc.args...))
			if err := cmd.Execute(); err != nil {
				t.Fatalf("narrow passed run must exit zero: %v\n%s", err, out.String())
			}
			var report runner.RunReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Summary.Skipped != 1 || !slices.Contains(report.ChangedFiles, "notes.txt") || report.Audit == nil || report.Audit.Baseline != tc.status {
				t.Fatalf("unexpected report: %s", out.String())
			}
			assertAuditFinding(t, report.Audit.FalseNegatives, checkName, tc.missed)
			assertAuditFinding(t, report.Audit.PreexistingFailures, checkName, tc.preexisting)
			if worktrees := auditGit(t, repo, "worktree", "list", "--porcelain"); strings.Count(worktrees, "worktree ") != 1 {
				t.Fatalf("temporary worktree was not removed:\n%s", worktrees)
			}
		})
	}
}

func assertAuditFinding(t *testing.T, findings []runner.AuditFinding, check string, want []string) {
	t.Helper()
	if len(want) == 0 {
		if len(findings) != 0 {
			t.Fatalf("unexpected findings: %+v", findings)
		}
		return
	}
	if len(findings) != 1 || findings[0].Check != check || findings[0].NarrowScope != runner.ScopeSkipped || !slices.Equal(findings[0].Fingerprints, want) {
		t.Fatalf("findings = %+v, want %s with fingerprints %v", findings, check, want)
	}
}

func TestRunAuditDisabled(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := auditCleanRepo(t)
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--dir", repo, "run", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var report map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if _, ok := report["audit"]; ok {
		t.Fatalf("audit should be absent: %s", out.String())
	}
	recs, err := history.Load(repo, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Audit != nil {
		t.Fatalf("unexpected history: %+v", recs)
	}
}
