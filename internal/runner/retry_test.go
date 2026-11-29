package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/sandbox"
)

// scriptSandbox returns scripted results in order (the last one repeats) and counts calls.
type scriptSandbox struct {
	results []sandbox.ExecResult
	calls   int
}

func (s *scriptSandbox) ModeName() string                  { return "fake" }
func (s *scriptSandbox) EnsureWarm(context.Context) error  { return nil }
func (s *scriptSandbox) Teardown(context.Context) error    { return nil }
func (s *scriptSandbox) Reset(context.Context, bool) error { return nil }
func (s *scriptSandbox) Status(context.Context) (sandbox.StatusInfo, error) {
	return sandbox.StatusInfo{Mode: "fake"}, nil
}
func (s *scriptSandbox) Exec(context.Context, string, string, time.Duration) (sandbox.ExecResult, error) {
	i := s.calls
	if i >= len(s.results) {
		i = len(s.results) - 1
	}
	s.calls++
	return s.results[i], nil
}

const goTestFail = "--- FAIL: TestFlaky (0.00s)\n    flaky_test.go:7: boom\nFAIL\n"

var (
	failRes = sandbox.ExecResult{ExitCode: 1, Combined: goTestFail}
	passRes = sandbox.ExecResult{}
)

func retryRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runRetry(t *testing.T, ch config.CheckConfig, cfgRetries int, override *int, results ...sandbox.ExecResult) (CheckResult, *scriptSandbox, *RunReport) {
	t.Helper()
	old := memoDir
	memoDir = t.TempDir()
	t.Cleanup(func() { memoDir = old })
	ch.Name = "t"
	if ch.Command == "" {
		ch.Command = "run-tests"
	}
	ch.Scope = config.ScopeProject
	ch.Timeout = "10s"
	cfg := &config.Config{Version: 1, Mode: config.ModeLocal, DefaultRetries: cfgRetries, Checks: []config.CheckConfig{ch}}
	sb := &scriptSandbox{results: results}
	rep, err := Run(context.Background(), cfg, sb, Options{ProjectDir: retryRepo(t), RetriesOverride: override})
	if err != nil {
		t.Fatal(err)
	}
	return rep.Checks[0], sb, rep
}

func memoFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(memoDir)
	if err != nil {
		return 0
	}
	return len(entries)
}

func TestRetryFlakyPass(t *testing.T) {
	res, sb, rep := runRetry(t, config.CheckConfig{Kind: config.KindTest, Parser: "go-test", Retries: 1}, 0, nil, failRes, passRes)
	if res.Status != StatusPassed || !res.Flaky || res.Attempts != 2 || sb.calls != 2 {
		t.Fatalf("unexpected result %+v calls=%d", res, sb.calls)
	}
	if len(res.FlakyFailures) == 0 || len(res.Failures) != 0 {
		t.Fatalf("expected first-attempt failures kept: %+v", res)
	}
	if rep.Status != StatusPassed || rep.Summary.Passed != 1 {
		t.Fatalf("report: %+v", rep)
	}
	if n := memoFiles(t); n != 0 {
		t.Fatalf("flaky pass must not be memoized, found %d memo files", n)
	}
}

func TestRetryPlainPassIsMemoized(t *testing.T) {
	res, _, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Retries: 2}, 0, nil, passRes)
	if res.Flaky || res.Attempts != 0 {
		t.Fatalf("plain pass flagged: %+v", res)
	}
	if n := memoFiles(t); n == 0 {
		t.Fatal("expected memo for plain pass")
	}
}

func TestRetryZeroFails(t *testing.T) {
	res, sb, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Parser: "go-test"}, 0, nil, failRes, passRes)
	if res.Status != StatusFailed || res.Flaky || res.Attempts != 0 || sb.calls != 1 {
		t.Fatalf("unexpected result %+v calls=%d", res, sb.calls)
	}
}

func TestRetryAlwaysFailing(t *testing.T) {
	res, sb, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Parser: "go-test", Retries: 2}, 0, nil, failRes)
	if res.Status != StatusFailed || res.Flaky || res.Attempts != 3 || sb.calls != 3 || len(res.Failures) == 0 {
		t.Fatalf("unexpected result %+v calls=%d", res, sb.calls)
	}
}

func TestRetryDefaultAndOverride(t *testing.T) {
	res, _, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest}, 1, nil, failRes, passRes)
	if !res.Flaky || res.Attempts != 2 {
		t.Fatalf("default_retries not applied: %+v", res)
	}
	zero := 0
	res, sb, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Retries: 2}, 0, &zero, failRes, passRes)
	if res.Status != StatusFailed || sb.calls != 1 {
		t.Fatalf("override 0 not applied: %+v calls=%d", res, sb.calls)
	}
	two := 2
	res, _, _ = runRetry(t, config.CheckConfig{Kind: config.KindTest}, 0, &two, failRes, failRes, passRes)
	if !res.Flaky || res.Attempts != 3 {
		t.Fatalf("override 2 not applied: %+v", res)
	}
}

func TestRetryNotForLintTypecheckBuild(t *testing.T) {
	for _, kind := range []string{config.KindLint, config.KindTypecheck, config.KindBuild} {
		res, sb, _ := runRetry(t, config.CheckConfig{Kind: kind, Retries: 3}, 3, nil, failRes, passRes)
		if res.Status != StatusFailed || sb.calls != 1 || res.Attempts != 0 {
			t.Fatalf("%s retried: %+v calls=%d", kind, res, sb.calls)
		}
	}
	two := 2
	res, sb, _ := runRetry(t, config.CheckConfig{Kind: config.KindLint}, 0, &two, failRes, passRes)
	if res.Status != StatusFailed || sb.calls != 1 {
		t.Fatalf("override retried lint: %+v", res)
	}
}

func TestRetryEmptyKindUsesTestParser(t *testing.T) {
	res, _, _ := runRetry(t, config.CheckConfig{Parser: "pytest", Retries: 1}, 0, nil, failRes, passRes)
	if !res.Flaky {
		t.Fatalf("pytest parser should be retry-eligible: %+v", res)
	}
	res, sb, _ := runRetry(t, config.CheckConfig{Parser: "eslint", Retries: 1}, 0, nil, failRes, passRes)
	if res.Flaky || sb.calls != 1 {
		t.Fatalf("eslint parser must not retry: %+v", res)
	}
}

func TestRetryTimeoutNotRetried(t *testing.T) {
	res, sb, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Retries: 2}, 0, nil, sandbox.ExecResult{TimedOut: true, ExitCode: -1}, passRes)
	if res.Status != StatusFailed || sb.calls != 1 || res.Attempts != 0 {
		t.Fatalf("timeout retried: %+v calls=%d", res, sb.calls)
	}
}

func TestRetryTimeoutOnRetryStops(t *testing.T) {
	res, sb, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Retries: 3}, 0, nil, failRes, sandbox.ExecResult{TimedOut: true, ExitCode: -1}, passRes)
	if res.Status != StatusFailed || sb.calls != 2 || res.Attempts != 2 {
		t.Fatalf("timeout on retry should stop: %+v calls=%d", res, sb.calls)
	}
}

func TestAuditFlakyPassThenFullFailureCountsNormally(t *testing.T) {
	f := Failure{File: "a_test.go", Symbol: "TestFlaky", Message: "boom"}
	narrow := &RunReport{Checks: []CheckResult{{Name: "test", Status: StatusPassed, Scope: ScopeTargeted, Flaky: true, Attempts: 2, FlakyFailures: []Failure{f}}}}
	full := &RunReport{Status: StatusFailed, Checks: []CheckResult{{Name: "test", Status: StatusFailed, Failures: []Failure{f}}}}
	audit := CompareAudit(narrow, full)
	if len(audit.FalseNegatives) != 1 || audit.FalseNegatives[0].Check != "test" {
		t.Fatalf("flaky narrow pass should be a false negative: %+v", audit)
	}
}

func TestRetryEmptyKindAndParserUsesCommandDetection(t *testing.T) {
	res, _, _ := runRetry(t, config.CheckConfig{Command: "go test ./...", Retries: 1}, 0, nil, failRes, passRes)
	if !res.Flaky || res.Attempts != 2 {
		t.Fatalf("go test should be retry-eligible: %+v", res)
	}
	res, sb, _ := runRetry(t, config.CheckConfig{Command: "golangci-lint run", Retries: 1}, 0, nil, failRes, passRes)
	if res.Flaky || sb.calls != 1 {
		t.Fatalf("golangci-lint must not retry: %+v calls=%d", res, sb.calls)
	}
}

func TestRetryRawBytesCountFinalAttemptOnly(t *testing.T) {
	big := sandbox.ExecResult{ExitCode: 1, Combined: goTestFail + strings.Repeat("x", 5000)}
	pass := sandbox.ExecResult{Combined: "ok"}
	_, _, rep := runRetry(t, config.CheckConfig{Kind: config.KindTest, Parser: "go-test", Retries: 1}, 0, nil, big, pass)
	_, _, base := runRetry(t, config.CheckConfig{Kind: config.KindTest, Parser: "go-test"}, 0, nil, pass)
	if rep.OutputStats == nil || base.OutputStats == nil || rep.OutputStats.RawBytes != base.OutputStats.RawBytes {
		t.Fatalf("raw bytes inflated by retries: %d vs %d", rep.OutputStats.RawBytes, base.OutputStats.RawBytes)
	}
}

func TestRetryFlakyThenCleanRunWritesMemo(t *testing.T) {
	old := memoDir
	memoDir = t.TempDir()
	t.Cleanup(func() { memoDir = old })
	cfg := &config.Config{Version: 1, Mode: config.ModeLocal, Checks: []config.CheckConfig{{Name: "t", Command: "run-tests", Kind: config.KindTest, Parser: "go-test", Retries: 1, Scope: config.ScopeProject, Timeout: "10s"}}}
	sb := &scriptSandbox{results: []sandbox.ExecResult{failRes, passRes}}
	dir := retryRepo(t)
	for i := 0; i < 2; i++ {
		if _, err := Run(context.Background(), cfg, sb, Options{ProjectDir: dir}); err != nil {
			t.Fatal(err)
		}
		if i == 0 && memoFiles(t) != 0 {
			t.Fatal("flaky run must not write memo")
		}
	}
	if memoFiles(t) == 0 {
		t.Fatal("clean run after flaky must write memo")
	}
}

func TestRetryOnCheckDoneFiresOnceWithFinalFlakyStatus(t *testing.T) {
	old := memoDir
	memoDir = t.TempDir()
	t.Cleanup(func() { memoDir = old })
	ch := config.CheckConfig{Name: "t", Command: "run-tests", Kind: config.KindTest, Parser: "go-test", Retries: 1, Scope: config.ScopeProject, Timeout: "10s"}
	cfg := &config.Config{Version: 1, Mode: config.ModeLocal, Checks: []config.CheckConfig{ch}}
	sb := &scriptSandbox{results: []sandbox.ExecResult{failRes, passRes}}
	var got []CheckResult
	_, err := Run(context.Background(), cfg, sb, Options{ProjectDir: retryRepo(t), OnCheckDone: func(r CheckResult, done, total int) {
		got = append(got, r)
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Status != StatusPassed || !got[0].Flaky || got[0].Attempts != 2 {
		t.Fatalf("expected one final flaky callback, got %+v", got)
	}
	if n := memoFiles(t); n != 0 {
		t.Fatalf("flaky pass must not be memoized, found %d", n)
	}
}
