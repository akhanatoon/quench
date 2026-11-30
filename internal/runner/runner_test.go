package runner_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/runner"
	"github.com/akhanatoon/quench/internal/sandbox"
)

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copyDir(%s -> %s): %v", src, dst, err)
	}
}

func gitInitCommit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"add", "."},
		{"commit", "-m", "initial"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
}

func touchModify(t *testing.T, filePath string) {
	t.Helper()
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEndToEndGoBrokenAndFix(t *testing.T) {
	src := filepath.Join("..", "..", "testdata", "go-broken")
	repo := t.TempDir()
	copyDir(t, src, repo)
	gitInitCommit(t, repo)

	// Touch calc/calc.go so git diff picks up ./calc
	touchModify(t, filepath.Join(repo, "calc", "calc.go"))

	cfg, _, err := config.Load(repo)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	sb := sandbox.NewLocal(repo, cfg.Stack)

	rep, err := runner.Run(context.Background(), cfg, sb, runner.Options{ProjectDir: repo})
	if err != nil {
		t.Fatalf("runner.Run: %v", err)
	}
	if rep.Status != runner.StatusFailed || rep.Summary.Failed != 1 || rep.Summary.Passed != 1 {
		t.Fatalf("expected vet pass + test fail, got: %+v", rep)
	}
	var testFailureFound bool
	for _, ch := range rep.Checks {
		if ch.Name == "test" && len(ch.Failures) == 1 {
			f := ch.Failures[0]
			if f.File == "calc/calc_test.go" && f.Symbol == "TestAdd" && strings.Contains(f.Message, "expected 5, got -1") {
				testFailureFound = true
			}
		}
	}
	if !testFailureFound {
		t.Fatalf("expected compact TestAdd failure in report: %+v", rep.Checks)
	}

	// Now fix the bug and confirm verification turns green!
	fixed := "package calc\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "calc", "calc.go"), []byte(fixed), 0o644); err != nil {
		t.Fatal(err)
	}
	repPass, err := runner.Run(context.Background(), cfg, sb, runner.Options{ProjectDir: repo})
	if err != nil {
		t.Fatalf("runner.Run after fix: %v", err)
	}
	if repPass.Status != runner.StatusPassed || repPass.Summary.Passed != 2 {
		t.Fatalf("expected all checks passed after fix, got: %+v", repPass)
	}
}

func TestEndToEndTypeScriptBroken(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	src := filepath.Join("..", "..", "testdata", "ts-broken")
	repo := t.TempDir()
	copyDir(t, src, repo)
	gitInitCommit(t, repo)
	touchModify(t, filepath.Join(repo, "src", "price.ts"))

	cfg, _, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), runner.Options{ProjectDir: repo})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != runner.StatusFailed || len(rep.Checks[0].Failures) != 1 {
		t.Fatalf("expected TS failure, got: %+v", rep)
	}
	f := rep.Checks[0].Failures[0]
	if f.File != "src/price.ts" || f.Line != 2 || f.Symbol != "TS2322" {
		t.Fatalf("unexpected TS failure payload: %+v", f)
	}
}

func TestEndToEndPythonBrokenAndFix(t *testing.T) {
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("python not installed")
	}
	src := filepath.Join("..", "..", "testdata", "py-broken")
	repo := t.TempDir()
	copyDir(t, src, repo)
	gitInitCommit(t, repo)
	touchModify(t, filepath.Join(repo, "app", "math_ops.py"))

	cfg, _, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), runner.Options{ProjectDir: repo})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != runner.StatusFailed || rep.Summary.Failed != 2 {
		t.Fatalf("expected both ruff lint and mapped pytest to fail, got: %+v", rep)
	}

	// Fix both lint (remove unused_var) and bug (a * b)
	fixedPy := "def multiply(a: int, b: int) -> int:\n    return a * b\n"
	if err := os.WriteFile(filepath.Join(repo, "app", "math_ops.py"), []byte(fixedPy), 0o644); err != nil {
		t.Fatal(err)
	}
	repPass, err := runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), runner.Options{ProjectDir: repo})
	if err != nil {
		t.Fatal(err)
	}
	if repPass.Status != runner.StatusPassed || repPass.Summary.Passed != 2 {
		t.Fatalf("expected both python checks to pass after fix, got: %+v", repPass)
	}
}

func TestRunFixCommandBeforeVerify(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/fixdemo\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unformatted := "package fixdemo\n\nfunc Hello() string {return \"hi\"}\n"
	if err := os.WriteFile(filepath.Join(repo, "hello.go"), []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}
	testSrc := `package fixdemo

import (
	"bytes"
	"go/format"
	"os"
	"testing"
)

func TestFormatted(t *testing.T) {
	raw, err := os.ReadFile("hello.go")
	if err != nil {
		t.Fatal(err)
	}
	want, err := format.Source(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, want) {
		t.Fatalf("hello.go is not gofmt-formatted")
	}
}
`
	if err := os.WriteFile(filepath.Join(repo, "hello_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInitCommit(t, repo)

	// Modify hello.go (still unformatted) so git diff picks it up.
	unformattedModified := "package fixdemo\n\nfunc Hello() string {return \"hello\"}\n"
	if err := os.WriteFile(filepath.Join(repo, "hello.go"), []byte(unformattedModified), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Version: 1,
		Mode:    config.ModeLocal,
		Stack:   config.StackGo,
		Checks: []config.CheckConfig{
			{
				Name:       "fmtcheck",
				Command:    "go test -json {{packages}}",
				FixCommand: "gofmt -w {{files}}",
				Scope:      config.ScopeChangedPackages,
				Stack:      config.StackGo,
				Parser:     "go-test",
				Timeout:    "60s",
				Extensions: []string{".go"},
			},
		},
	}
	sb := sandbox.NewLocal(repo, cfg.Stack)

	// Without --fix: verification fails and Fixed is false.
	repFail, err := runner.Run(context.Background(), cfg, sb, runner.Options{
		ProjectDir: repo,
	})
	if err != nil {
		t.Fatalf("runner.Run (no fix): %v", err)
	}
	if repFail.Status != runner.StatusFailed || len(repFail.Checks) != 1 || repFail.Checks[0].Fixed {
		t.Fatalf("expected failed non-fixed check, got: %+v", repFail)
	}

	// With --fix: bypasses memo cache, runs gofmt -w before verify, and passes with Fixed: true.
	repFix, err := runner.Run(context.Background(), cfg, sb, runner.Options{
		ProjectDir: repo,
		Fix:        true,
	})
	if err != nil {
		t.Fatalf("runner.Run (fix): %v", err)
	}
	if repFix.Cached {
		t.Fatalf("expected Fix: true to bypass memo cache")
	}
	if repFix.Status != runner.StatusPassed || repFix.Summary.Passed != 1 || len(repFix.Checks) != 1 {
		t.Fatalf("expected check to pass after fix, got: %+v", repFix)
	}
	if !repFix.Checks[0].Fixed {
		t.Fatalf("expected Fixed=true on check result, got: %+v", repFix.Checks[0])
	}
}

func TestRunCompactOmitsSkippedChecks(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/compactdemo\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "calc", "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInitCommit(t, repo)
	touchModify(t, filepath.Join(repo, "calc", "calc.go"))

	cfg := &config.Config{
		Version: 1,
		Mode:    config.ModeLocal,
		Stack:   config.StackPolyglot,
		Checks: []config.CheckConfig{
			{
				Name:       "vet",
				Command:    "go vet {{packages}}",
				Scope:      config.ScopeChangedPackages,
				Stack:      config.StackGo,
				Parser:     "go-vet",
				Timeout:    "45s",
				Extensions: []string{".go"},
			},
			{
				Name:       "py-lint",
				Command:    "ruff check {{files}}",
				Scope:      config.ScopeChangedFiles,
				Stack:      config.StackPython,
				Parser:     "ruff",
				Timeout:    "30s",
				Extensions: []string{".py"},
			},
		},
	}
	sb := sandbox.NewLocal(repo, cfg.Stack)

	// 1. Compact run omits skipped checks from Checks while preserving Summary.Skipped.
	repCompact, err := runner.Run(context.Background(), cfg, sb, runner.Options{
		ProjectDir: repo,
		Compact:    true,
	})
	if err != nil {
		t.Fatalf("runner.Run (compact): %v", err)
	}
	if repCompact.Status != runner.StatusPassed {
		t.Fatalf("expected passed status, got: %+v", repCompact)
	}
	if repCompact.Summary.TotalChecks != 2 || repCompact.Summary.Passed != 1 || repCompact.Summary.Skipped != 1 {
		t.Fatalf("unexpected summary: %+v", repCompact.Summary)
	}
	if len(repCompact.Checks) != 1 || repCompact.Checks[0].Name != "vet" {
		t.Fatalf("expected only non-skipped check in compact report, got: %+v", repCompact.Checks)
	}
	if sk := repCompact.SkippedChecks; sk == nil || sk.Count != 1 || len(sk.Names) != 1 || sk.Names[0] != "py-lint" {
		t.Fatalf("expected skipped_checks {1, [py-lint]}, got: %+v", sk)
	}

	// 2. Non-compact run (even via memo cache) retains skipped checks.
	repFull, err := runner.Run(context.Background(), cfg, sb, runner.Options{
		ProjectDir: repo,
		Compact:    false,
	})
	if err != nil {
		t.Fatalf("runner.Run (full): %v", err)
	}
	if len(repFull.Checks) != 2 || repFull.Checks[1].Status != runner.StatusSkipped {
		t.Fatalf("expected skipped check present when Compact=false, got: %+v", repFull.Checks)
	}

	// 3. Cached compact run still omits skipped checks while preserving Summary.Skipped.
	repCompactCached, err := runner.Run(context.Background(), cfg, sb, runner.Options{
		ProjectDir: repo,
		Compact:    true,
	})
	if err != nil {
		t.Fatalf("runner.Run (compact cached): %v", err)
	}
	if !repCompactCached.Cached {
		t.Fatalf("expected memo cache hit on repeated run")
	}
	if repCompactCached.SkippedChecks == nil || repCompactCached.SkippedChecks.Count != 1 {
		t.Fatalf("expected cached compact report to carry skipped_checks, got: %+v", repCompactCached.SkippedChecks)
	}
	if repCompactCached.Summary.Skipped != 1 || len(repCompactCached.Checks) != 1 {
		t.Fatalf("expected cached compact report to omit skipped checks and preserve Summary.Skipped, got: %+v", repCompactCached)
	}
}

func TestCheckScopes(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/test\n\ngo 1.21\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitInitCommit(t, repo)
	touchModify(t, filepath.Join(repo, "main.go"))
	touchModify(t, filepath.Join(repo, "go.mod"))
	cfg := &config.Config{Stack: config.StackGeneric, Checks: []config.CheckConfig{
		{Name: "target", Command: "go version", Scope: config.ScopeChangedFiles, Extensions: []string{".go"}},
		{Name: "full", Command: "go version", Stack: config.StackGo, Scope: config.ScopeProject, Extensions: []string{".go"}},
		{Name: "skip", Command: "go version", Scope: config.ScopeChangedFiles, Extensions: []string{".py"}},
	}}
	opts := runner.Options{ProjectDir: repo, NoCache: true}
	rep, err := runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), opts)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{runner.ScopeTargeted, runner.ScopeFull, runner.ScopeSkipped} {
		if rep.Checks[i].Scope != want {
			t.Errorf("%s scope = %q, want %q", rep.Checks[i].Name, rep.Checks[i].Scope, want)
		}
	}
	if rep.Checks[2].ScopeReason == "" {
		t.Error("skipped scope has no reason")
	}
	opts.OnlyChecks = []string{"target"}
	rep, err = runner.Run(context.Background(), cfg, sandbox.NewLocal(repo, cfg.Stack), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Checks) != 3 || rep.Checks[1].Scope != runner.ScopeSkipped || rep.Checks[1].ScopeReason != "excluded by --only" {
		t.Fatalf("unexpected --only report: %+v", rep.Checks)
	}
	if rep.Checks[0].Scope != runner.ScopeTargeted {
		t.Fatalf("targeted scope: %+v", rep.Checks[0])
	}
}

func TestForceFullRunsCleanTreeAndBypassesControls(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "x.go"), []byte("package pkg\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitInitCommit(t, repo)
	cfg := &config.Config{Stack: config.StackGo, Checks: []config.CheckConfig{
		{Name: "first", Command: "go test {{packages}}", Scope: config.ScopeChangedPackages, WorkingDir: "pkg"},
		{Name: "second", Command: "go test {{packages}}", Scope: config.ScopeChangedPackages, WorkingDir: "pkg", DependsOn: []string{"first"}},
	}}
	sb := &auditSandbox{Sandbox: sandbox.NewLocal(repo, cfg.Stack)}
	opts := runner.Options{ProjectDir: repo, ForceFull: true, FailFast: true, ChangedLinesOnly: true}
	for i := 0; i < 2; i++ {
		rep, err := runner.Run(context.Background(), cfg, sb, opts)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Cached || len(rep.Checks) != 2 || rep.Checks[0].Status != runner.StatusFailed || rep.Checks[1].Status != runner.StatusPassed {
			t.Fatalf("forced report: %+v", rep)
		}
		for _, ch := range rep.Checks {
			if ch.Scope != runner.ScopeFull || ch.ScopeReason != "audit: forced full suite" || ch.WorkingDir != "pkg" {
				t.Fatalf("forced scope: %+v", ch)
			}
		}
	}
	if len(sb.calls) != 4 {
		t.Fatalf("expected four executions, got %v", sb.calls)
	}
	for _, call := range sb.calls {
		if !strings.Contains(call, "./...") || strings.Contains(call, "{{") {
			t.Fatalf("bad expanded command: %s", call)
		}
	}
}

type auditSandbox struct {
	sandbox.Sandbox
	calls []string
}

func (s *auditSandbox) EnsureWarm(context.Context) error { return nil }
func (s *auditSandbox) Exec(_ context.Context, dir, command string, _ time.Duration) (sandbox.ExecResult, error) {
	s.calls = append(s.calls, dir+":"+command)
	if len(s.calls)%2 == 1 {
		return sandbox.ExecResult{ExitCode: 1, Combined: "failure"}, nil
	}
	return sandbox.ExecResult{}, nil
}

func TestReportCompactRefreshesOutputStats(t *testing.T) {
	rep := &runner.RunReport{
		Status:       runner.StatusPassed,
		ChangedFiles: []string{"a.md"},
		Checks:       []runner.CheckResult{{Name: "lint", Status: runner.StatusSkipped, SkipReason: "no matching files"}, {Name: "test", Status: runner.StatusSkipped, SkipReason: "no matching files"}},
	}
	for i := 0; i < 20; i++ {
		rep.Checks = append(rep.Checks, runner.CheckResult{Name: "extra", Status: runner.StatusSkipped, SkipReason: "no matching files for this check"})
	}
	full, _ := json.Marshal(rep)
	rep.OutputStats = &runner.OutputStats{RawBytes: 10 * len(full), ReportBytes: len(full)}

	rep.Compact()

	if len(rep.Checks) != 0 || rep.SkippedChecks == nil || rep.SkippedChecks.Count != 22 || len(rep.SkippedChecks.Names) != 22 {
		t.Fatalf("unexpected compact report: %+v", rep)
	}
	encoded, _ := json.Marshal(rep)
	if rep.OutputStats.ReportBytes >= len(full) || rep.OutputStats.ReportBytes > len(encoded) || rep.OutputStats.ReductionPct <= 90 {
		t.Fatalf("output stats not refreshed: %+v (full %d, compact %d)", rep.OutputStats, len(full), len(encoded))
	}
}
