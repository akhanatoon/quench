package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/sandbox"
)

func TestClassifyBaselineFinding(t *testing.T) {
	const check = "test"
	original := Failure{File: "a.go", Line: 4, Symbol: "TestA", Message: "failure"}
	moved := original
	moved.Line = 100
	knownFP := Fingerprint(check, original)
	newFP := Fingerprint(check, Failure{File: "b.go", Symbol: "TestB", Message: "failure"})
	syntheticFP := Fingerprint(check, Failure{})

	failed := CheckResult{Name: check, Status: StatusFailed, Failures: []Failure{moved}}
	environmental := failed
	environmental.Environmental = true
	executionFailed := failed
	executionFailed.executionFailed = true

	cases := []struct {
		name        string
		fps         []string
		base        *RunReport
		want        []string
		preexisting bool
		unverified  bool
	}{
		{"all match across line shifts", []string{knownFP}, baselineCheck(failed), []string{knownFP}, true, false},
		{"partial match", []string{knownFP, newFP}, baselineCheck(failed), []string{newFP}, false, false},
		{"no matching fingerprints", []string{newFP}, baselineCheck(failed), []string{newFP}, false, false},
		{"empty fingerprints with failed check", nil, baselineCheck(failed), nil, false, true},
		{"synthetic fingerprints stay unverified", []string{syntheticFP}, baselineCheck(CheckResult{Name: check, Status: StatusFailed}), []string{syntheticFP}, false, true},
		{"synthetic fingerprints with parsed base failures", []string{syntheticFP}, baselineCheck(failed), []string{syntheticFP}, false, true},
		{"empty fingerprints with passed check", nil, baselineCheck(CheckResult{Name: check, Status: StatusPassed}), nil, false, false},
		{"skipped check", []string{knownFP}, baselineCheck(CheckResult{Name: check, Status: StatusSkipped, Failures: []Failure{moved}}), []string{knownFP}, false, false},
		{"environmental failure", []string{knownFP}, baselineCheck(environmental), []string{knownFP}, false, false},
		{"execution failure", []string{knownFP}, baselineCheck(executionFailed), []string{knownFP}, false, false},
		{"environmental failure with empty fingerprints", nil, baselineCheck(environmental), nil, false, false},
		{"other check failed", nil, baselineCheck(CheckResult{Name: "dependency", Status: StatusFailed}), nil, false, false},
		{"missing report", []string{knownFP}, nil, []string{knownFP}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			finding := AuditFinding{Check: check, NarrowScope: ScopeTargeted, NarrowReason: "scope reason", Fingerprints: tc.fps}
			want := finding
			want.Fingerprints = tc.want
			want.BaselineUnverified = tc.unverified
			got, preexisting := classifyBaselineFinding(finding, tc.base)
			if preexisting != tc.preexisting || !reflect.DeepEqual(got, want) {
				t.Fatalf("got (%+v, %t), want (%+v, %t)", got, preexisting, want, tc.preexisting)
			}
		})
	}
}

func TestVerifyAuditBaselineGenericFingerprintCollision(t *testing.T) {
	const check = "test"
	generic := Fingerprint(check, Failure{})
	audit := &AuditReport{FalseNegatives: []AuditFinding{{Check: check, Fingerprints: []string{generic}}}}
	repo := baselineRepo(t, ".")
	VerifyAuditBaseline(context.Background(), repo, "", audit, func(_ context.Context, _ string, _ []string) (*RunReport, error) {
		return baselineCheck(CheckResult{Name: check, Status: StatusFailed}), nil
	})
	if audit.Baseline != "verified" || len(audit.PreexistingFailures) != 0 || len(audit.FalseNegatives) != 1 || !audit.FalseNegatives[0].BaselineUnverified {
		t.Fatalf("generic collision must stay a false negative: %+v", audit)
	}
}

func TestVerifyAuditBaselineSubdirectory(t *testing.T) {
	const check = "test"
	failure := Failure{File: "a_test.go", Symbol: "TestA", Message: "failure"}
	fp := Fingerprint(check, failure)
	repo := baselineRepo(t, "sub")
	var ranIn string
	audit := &AuditReport{FalseNegatives: []AuditFinding{{Check: check, Fingerprints: []string{fp}}}}
	VerifyAuditBaseline(context.Background(), filepath.Join(repo, "sub"), "", audit, func(_ context.Context, dir string, _ []string) (*RunReport, error) {
		ranIn = dir
		if _, err := os.Stat(filepath.Join(dir, "quench.yaml")); err != nil {
			return baselineCheck(CheckResult{Name: check, Status: StatusPassed}), nil
		}
		return baselineCheck(CheckResult{Name: check, Status: StatusFailed, Failures: []Failure{failure}}), nil
	})
	if audit.Baseline != "verified" || len(audit.FalseNegatives) != 0 || len(audit.PreexistingFailures) != 1 {
		t.Fatalf("subdirectory baseline not verified (ran in %q): %+v", ranIn, audit)
	}
}

// baselineRepo creates a git repository whose quench.yaml lives in sub.
func baselineRepo(t *testing.T, sub string) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, sub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, sub, "quench.yaml"), []byte("mode: local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return repo
}

func baselineCheck(check CheckResult) *RunReport {
	return &RunReport{Checks: []CheckResult{check}}
}

func TestVerifyAuditBaselineWithoutFindings(t *testing.T) {
	audit := &AuditReport{FalseNegatives: []AuditFinding{}}
	VerifyAuditBaseline(context.Background(), "unused repository", "unused revision", audit, nil)
	if audit.Baseline != "" || len(audit.FalseNegatives) != 0 || len(audit.PreexistingFailures) != 0 {
		t.Fatalf("unexpected audit: %+v", audit)
	}
}

func TestVerifyAuditBaselineCheckoutFailure(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "missing")
	findings := []AuditFinding{{Check: "test", Fingerprints: []string{"a"}}}
	audit := &AuditReport{FalseNegatives: findings}
	VerifyAuditBaseline(context.Background(), repoDir, "", audit, nil)
	if !strings.HasPrefix(audit.Baseline, "unavailable: ") || strings.ContainsAny(audit.Baseline, "\r\n") {
		t.Fatalf("unexpected baseline status: %q", audit.Baseline)
	}
	if !reflect.DeepEqual(audit.FalseNegatives, findings) || len(audit.PreexistingFailures) != 0 {
		t.Fatalf("unexpected audit findings: %+v", audit)
	}
}

func TestUnavailableBaselineUsesFirstLine(t *testing.T) {
	got := unavailableBaseline(errors.New("fatal: invalid reference\r\nmore details"))
	if want := "unavailable: fatal: invalid reference"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRunExactOnlyChecks(t *testing.T) {
	const selected = "Lint,unit"
	names := []string{"Lint", "unit", "lint,unit", selected}
	cfg := &config.Config{Mode: config.ModeLocal}
	for _, name := range names {
		cfg.Checks = append(cfg.Checks, config.CheckConfig{Name: name, Scope: config.ScopeProject, Command: "run-check"})
	}
	sb := &scriptSandbox{results: []sandbox.ExecResult{passRes}}
	report, err := Run(context.Background(), cfg, sb, Options{
		ProjectDir:      retryRepo(t),
		OnlyChecks:      []string{selected},
		ExactOnlyChecks: true,
		ForceFull:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sb.calls != 1 || len(report.Checks) != len(names) {
		t.Fatalf("expected one execution and %d check results, got %d executions and %+v", len(names), sb.calls, report.Checks)
	}
	for i, name := range names {
		wantStatus := StatusSkipped
		if name == selected {
			wantStatus = StatusPassed
		}
		if got := report.Checks[i]; got.Name != name || got.Status != wantStatus {
			t.Errorf("check %d was %+v, want %q with status %q", i, got, name, wantStatus)
		}
	}
}
