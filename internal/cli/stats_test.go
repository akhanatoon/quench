package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/runner"
)

func TestStatsAuditAndScopeOutput(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := t.TempDir()
	if err := history.Append(repo, history.FromReport("cli", &runner.RunReport{
		Status: runner.StatusPassed,
		Checks: []runner.CheckResult{
			{Scope: runner.ScopeTargeted},
			{Scope: runner.ScopeFull, ScopeReason: "critical file modified: go.mod"},
			{Scope: runner.ScopeSkipped},
		},
		Audit: &runner.AuditReport{
			FullDurationMs: 100,
			FalseNegatives: []runner.AuditFinding{{Check: "build"}, {Check: "typecheck"}},
			PreexistingFailures: []runner.AuditFinding{
				{Check: "lint"}, {Check: "unit"}, {Check: "integration"},
			},
		},
	})); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			cmd := NewRootCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			args := []string{"--dir", repo, "stats", "--days", "0"}
			if format == "json" {
				args = append(args, "--json")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if format == "json" {
				var summary history.Summary
				if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
					t.Fatal(err)
				}
				if summary.AuditedRuns != 1 || summary.FalseNegatives != 2 || summary.ScopeCounts[runner.ScopeFull] != 1 || summary.FullSuiteReasons["critical file modified"] != 1 {
					t.Fatalf("unexpected stats JSON: %s", out.String())
				}
				if summary.PreexistingFailures != 3 {
					t.Fatalf("expected 3 pre-existing failures, got %d", summary.PreexistingFailures)
				}
			} else {
				for _, want := range []string{"1 runs, 2 false negative(s)", "3 pre-existing failure(s)", "1 targeted, 1 full, 1 skipped", "critical file modified (1)"} {
					if !strings.Contains(out.String(), want) {
						t.Fatalf("stats text lacks %q: %s", want, out.String())
					}
				}
			}
		})
	}
}
