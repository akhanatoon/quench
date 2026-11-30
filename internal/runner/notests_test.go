package runner_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/runner"
	"github.com/akhanatoon/quench/internal/sandbox"
)

func runGoTestRepo(t *testing.T, testSrc string) *runner.RunReport {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"go.mod":            "module example.com/nt\n\ngo 1.23\n",
		"calc/calc.go":      "package calc\n\nfunc Add(a, b int) int { return a + b }\n",
		"calc/calc_test.go": testSrc,
	}
	for name, content := range files {
		if testSrc == "" && strings.HasSuffix(name, "_test.go") {
			continue
		}
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitInitCommit(t, repo)
	touchModify(t, filepath.Join(repo, "calc", "calc.go"))

	cfg := &config.Config{
		Version: 1,
		Mode:    config.ModeLocal,
		Stack:   config.StackGo,
		Checks: []config.CheckConfig{
			{
				Name:       "test",
				Command:    "go test -json {{packages}}",
				Scope:      config.ScopeChangedPackages,
				Stack:      config.StackGo,
				Parser:     "go-test",
				Timeout:    "90s",
				Extensions: []string{".go"},
			},
			{
				Name:       "vet",
				Command:    "go vet {{packages}}",
				Scope:      config.ScopeChangedPackages,
				Stack:      config.StackGo,
				Parser:     "go-vet",
				Timeout:    "45s",
				Extensions: []string{".go"},
			},
		},
	}
	rep, err := runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), runner.Options{ProjectDir: repo, NoCache: true})
	if err != nil {
		t.Fatalf("runner.Run: %v", err)
	}
	return rep
}

func TestRunNoTestFilesReportsNoTests(t *testing.T) {
	rep := runGoTestRepo(t, "")
	if rep.Status != runner.StatusPassed {
		t.Fatalf("overall status must stay passed (exit code unchanged), got %q: %+v", rep.Status, rep)
	}
	test, vet := rep.Checks[0], rep.Checks[1]
	if test.Status != runner.StatusNoTests || test.ScopeReason != runner.ScopeReasonNoTests {
		t.Fatalf("expected no_tests with reason, got %+v", test)
	}
	if test.TestsRun == nil || *test.TestsRun != 0 {
		t.Fatalf("expected tests_run=0, got %v", test.TestsRun)
	}
	if rep.Summary.NoTests != 1 || rep.Summary.Passed != 1 {
		t.Fatalf("no_tests must not count as passed: %+v", rep.Summary)
	}
	if vet.Status != runner.StatusPassed || vet.TestsRun != nil {
		t.Fatalf("vet must stay passed without tests_run, got %+v", vet)
	}
}

func TestRunSkippedGoTestsAreCounted(t *testing.T) {
	rep := runGoTestRepo(t, "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n\nfunc TestNeedsEnv(t *testing.T) { t.Skip(\"FOO not set\") }\n")
	test := rep.Checks[0]
	if test.Status != runner.StatusPassed || test.TestsRun == nil || *test.TestsRun != 1 || test.SkippedTests != 1 {
		t.Fatalf("expected passed with tests_run=1 skipped_tests=1, got %+v", test)
	}
	if rep.Summary.NoTests != 0 || rep.Summary.Passed != 2 {
		t.Fatalf("unexpected summary: %+v", rep.Summary)
	}
}

func TestRunAllSkippedGoTestsReportsNoTests(t *testing.T) {
	rep := runGoTestRepo(t, "package calc\n\nimport \"testing\"\n\nfunc TestNeedsEnv(t *testing.T) { t.Skip(\"FOO not set\") }\n")
	test := rep.Checks[0]
	if test.Status != runner.StatusNoTests || test.SkippedTests != 1 {
		t.Fatalf("expected no_tests with skipped_tests=1, got %+v", test)
	}
}

func TestFormatNoTests(t *testing.T) {
	zero := 0
	rep := &runner.RunReport{Status: runner.StatusPassed, Checks: []runner.CheckResult{
		{Name: "web-test", Status: runner.StatusNoTests, ScopeReason: runner.ScopeReasonNoTests, TestsRun: &zero},
	}}
	if gh := runner.FormatGitHub(rep); !strings.Contains(gh, "::warning") || !strings.Contains(gh, "no tests ran") || strings.Contains(gh, "All checks passed") {
		t.Fatalf("github output must warn, got %q", gh)
	}
	sarif, err := runner.FormatSARIF(rep)
	if err != nil || !strings.Contains(string(sarif), "quench/no-tests") {
		t.Fatalf("sarif must carry no-tests result: %v %s", err, sarif)
	}
}

func TestAuditTreatsNoTestsAsMissedCoverage(t *testing.T) {
	narrow := &runner.RunReport{Checks: []runner.CheckResult{{Name: "test", Status: runner.StatusNoTests, Scope: runner.ScopeTargeted, ScopeReason: runner.ScopeReasonNoTests}}}
	full := &runner.RunReport{Checks: []runner.CheckResult{{Name: "test", Status: runner.StatusFailed, Failures: []runner.Failure{{Message: "boom", File: "a.go", Line: 3}}}}}
	audit := runner.CompareAudit(narrow, full)
	if len(audit.FalseNegatives) != 1 || audit.FalseNegatives[0].NarrowReason != runner.ScopeReasonNoTests {
		t.Fatalf("expected no_tests narrow result to be a false negative, got %+v", audit)
	}
}

func runFakePytest(t *testing.T, stdout string, exit int) runner.CheckResult {
	t.Helper()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "helper.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInitCommit(t, repo)
	touchModify(t, filepath.Join(repo, "helper.py"))
	command := fmt.Sprintf("echo %s; exit %d", stdout, exit)
	if runtime.GOOS == "windows" {
		command = fmt.Sprintf("echo %s& exit /b %d", stdout, exit)
	}
	cfg := &config.Config{
		Version: 1,
		Mode:    config.ModeLocal,
		Stack:   config.StackPython,
		Checks: []config.CheckConfig{{
			Name: "py-test", Command: command, Scope: config.ScopeChangedFiles, Stack: config.StackPython,
			Parser: "pytest", Timeout: "30s", Extensions: []string{".py"}, Kind: config.KindTest,
		}},
	}
	retries := 2
	rep, err := runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), runner.Options{ProjectDir: repo, NoCache: true, RetriesOverride: &retries})
	if err != nil {
		t.Fatalf("runner.Run: %v", err)
	}
	return rep.Checks[0]
}

func TestPytestExit5IsNoTestsOnlyWithEvidence(t *testing.T) {
	ch := runFakePytest(t, "no tests ran in 0.01s", 5)
	if ch.Status != runner.StatusNoTests || ch.TestsRun == nil || *ch.TestsRun != 0 || ch.Attempts != 0 || len(ch.Failures) != 0 {
		t.Fatalf("exit 5 with 'no tests ran' must be a single no_tests result, got %+v", ch)
	}
	if ch = runFakePytest(t, "no tests ran in 0.01s", 1); ch.Status != runner.StatusFailed {
		t.Fatalf("other non-zero exits stay failed, got %+v", ch)
	}
	if ch = runFakePytest(t, "something went wrong", 5); ch.Status != runner.StatusFailed {
		t.Fatalf("exit 5 without evidence stays failed, got %+v", ch)
	}
}
