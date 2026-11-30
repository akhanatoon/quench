package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/akhanatoon/quench/internal/runner"
)

func TestRunJSONCompactByDefault(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := auditCleanRepo(t)

	runJSON := func(extra ...string) runner.RunReport {
		t.Helper()
		cmd := NewRootCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"--dir", repo, "run", "--json", "--no-cache"}, extra...))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("run: %v\n%s", err, out.String())
		}
		var rep runner.RunReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		return rep
	}

	compact := runJSON()
	if len(compact.Checks) != 0 || compact.SkippedChecks == nil || compact.SkippedChecks.Count != 1 || compact.SkippedChecks.Names[0] != "hidden" {
		t.Fatalf("expected compact JSON by default, got %+v", compact)
	}
	if compact.Summary.Skipped != 1 {
		t.Fatalf("summary.skipped lost: %+v", compact.Summary)
	}

	full := runJSON("--full")
	if len(full.Checks) != 1 || full.Checks[0].Status != runner.StatusSkipped || full.SkippedChecks != nil {
		t.Fatalf("--full must keep every skipped check object, got %+v", full)
	}
}
