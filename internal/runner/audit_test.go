package runner

import (
	"reflect"
	"sort"
	"testing"
)

func TestCompareAudit(t *testing.T) {
	a := Failure{File: "a.go", Symbol: "A", Message: "failure"}
	b := Failure{File: "b.go", Symbol: "B", Message: "failure"}
	afp, bfp := Fingerprint("test", a), Fingerprint("test", b)
	both := []string{afp, bfp}
	sort.Strings(both)
	fullFailure := CheckResult{Name: "test", Status: StatusFailed, Failures: []Failure{a, b}}
	cases := []struct {
		name    string
		narrow  []CheckResult
		full    []CheckResult
		want    []string
		scope   string
		finding bool
	}{
		{"skipped", []CheckResult{{Name: "test", Status: StatusSkipped, Scope: ScopeSkipped}}, []CheckResult{fullFailure}, both, ScopeSkipped, true},
		{"dep failed skip", []CheckResult{{Name: "test", Status: StatusSkipped, Scope: ScopeSkipped, SkipReason: SkipReasonDepFailedPrefix + "lint"}}, []CheckResult{fullFailure}, nil, "", false},
		{"fail-fast skip", []CheckResult{{Name: "test", Status: StatusSkipped, Scope: ScopeSkipped, SkipReason: SkipReasonFailFast}}, []CheckResult{fullFailure}, nil, "", false},
		{"scope skip reason", []CheckResult{{Name: "test", Status: StatusSkipped, Scope: ScopeSkipped, SkipReason: "no changed files"}}, []CheckResult{fullFailure}, both, ScopeSkipped, true},
		{"same", []CheckResult{{Name: "test", Status: StatusFailed, Failures: []Failure{a, b}}}, []CheckResult{fullFailure}, nil, "", false},
		{"full is subset", []CheckResult{{Name: "test", Status: StatusFailed, Failures: []Failure{a, b}}}, []CheckResult{{Name: "test", Status: StatusFailed, Failures: []Failure{a}}}, nil, "", false},
		{"extra", []CheckResult{{Name: "test", Status: StatusFailed, Scope: ScopeTargeted, Failures: []Failure{a}}}, []CheckResult{fullFailure}, []string{bfp}, ScopeTargeted, true},
		{"passed filtered", []CheckResult{{Name: "test", Status: StatusPassedWithFiltered, Scope: ScopeTargeted}}, []CheckResult{fullFailure}, both, ScopeTargeted, true},
		{"passed", []CheckResult{{Name: "test", Status: StatusPassed}}, []CheckResult{{Name: "test", Status: StatusPassed}}, nil, "", false},
		{"absent", nil, []CheckResult{fullFailure}, both, ScopeSkipped, true},
		{"synthetic", nil, []CheckResult{{Name: "test", Status: StatusFailed}}, []string{Fingerprint("test", Failure{})}, ScopeSkipped, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CompareAudit(&RunReport{Checks: tc.narrow}, &RunReport{Checks: tc.full, DurationMs: 42, Status: StatusFailed})
			count := 0
			if tc.finding {
				count = 1
			}
			if got.FullDurationMs != 42 || got.FullStatus != StatusFailed || len(got.FalseNegatives) != count {
				t.Fatalf("unexpected audit: %+v", got)
			}
			if tc.finding && (!reflect.DeepEqual(got.FalseNegatives[0].Fingerprints, tc.want) || got.FalseNegatives[0].NarrowScope != tc.scope) {
				t.Fatalf("unexpected finding: %+v, want fps %v", got.FalseNegatives[0], tc.want)
			}
		})
	}
}

func TestCompareAuditSortsFindingsAndFingerprints(t *testing.T) {
	a, b := Failure{Message: "a"}, Failure{Message: "b"}
	full := &RunReport{Checks: []CheckResult{{Name: "z", Status: StatusFailed, Failures: []Failure{b, a}}, {Name: "a", Status: StatusFailed, Failures: []Failure{b, a}}}}
	got := CompareAudit(&RunReport{}, full)
	if len(got.FalseNegatives) != 2 || got.FalseNegatives[0].Check != "a" || got.FalseNegatives[1].Check != "z" {
		t.Fatalf("findings order: %+v", got.FalseNegatives)
	}
	for _, finding := range got.FalseNegatives {
		want := []string{Fingerprint(finding.Check, a), Fingerprint(finding.Check, b)}
		sort.Strings(want)
		if !reflect.DeepEqual(finding.Fingerprints, want) {
			t.Fatalf("fingerprints: got %v, want %v", finding.Fingerprints, want)
		}
	}
}
