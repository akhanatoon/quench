package runner

import (
	"strings"
	"testing"
)

func TestFormatGitHubFlakyWarning(t *testing.T) {
	out := FormatGitHub(&RunReport{Status: StatusPassed, Checks: []CheckResult{{Name: "test", Status: StatusPassed, Flaky: true, Attempts: 2}}})
	if !strings.Contains(out, "::warning title=quench (test)::flaky: passed on attempt 2") {
		t.Fatalf("missing flaky warning: %q", out)
	}
}
