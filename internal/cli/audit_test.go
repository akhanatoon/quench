package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/runner"
)

func auditCleanRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "quench.yaml"), []byte("version: 1\nstack: generic\nmode: local\nchecks:\n  - name: hidden\n    command: exit 1\n    scope: project\n    parser: generic\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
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
				if report.Status != runner.StatusPassed || report.Summary.Skipped != 1 || len(report.Checks) != 0 {
					t.Fatalf("unexpected narrow report: %+v", report)
				}
				if report.Audit == nil || report.Audit.FullStatus != runner.StatusFailed || len(report.Audit.FalseNegatives) != 1 {
					t.Fatalf("missing full-run failure: %+v", report.Audit)
				}
				finding := report.Audit.FalseNegatives[0]
				if finding.Check != "hidden" || finding.NarrowScope != runner.ScopeSkipped || finding.NarrowReason == "" {
					t.Fatalf("incomplete finding: %+v", finding)
				}
			} else if !strings.Contains(out.String(), "audit: 1 false negative(s)") || !strings.Contains(out.String(), "hidden") {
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
			if rec.Audit == nil || rec.Audit.FalseNegatives != 1 || len(rec.Checks) != 1 || rec.Checks[0].Scope != runner.ScopeSkipped || rec.Checks[0].ScopeReason == "" {
				t.Fatalf("incomplete compact history: %+v", rec)
			}
		})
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
