package history

import (
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/runner"
)

func TestFromReportFlakyRecord(t *testing.T) {
	report := &runner.RunReport{Checks: []runner.CheckResult{
		{Name: "test", Status: runner.StatusPassed, Flaky: true, Attempts: 2},
		{Name: "lint", Status: runner.StatusPassed},
	}}
	rec := FromReport("cli", report)
	if !rec.Checks[0].Flaky || rec.Checks[0].Attempts != 2 || rec.Checks[1].Flaky {
		t.Fatalf("unexpected check records: %+v", rec.Checks)
	}
}

func TestSummarizeFlakyAggregation(t *testing.T) {
	var records []Record
	add := func(name string, n int) {
		for i := 0; i < n; i++ {
			records = append(records, Record{Checks: []CheckRecord{{Name: name, Flaky: true, Attempts: 2}, {Name: "ok"}}})
		}
	}
	add("a", 1)
	add("b", 3)
	add("c", 2)
	add("d", 2)
	add("e", 1)
	add("f", 1)
	s := Summarize(records, 7)
	if s.FlakyChecks != 10 {
		t.Fatalf("FlakyChecks = %d, want 10", s.FlakyChecks)
	}
	want := []FlakyCount{{"b", 3}, {"c", 2}, {"d", 2}, {"a", 1}, {"e", 1}}
	if !reflect.DeepEqual(s.TopFlaky, want) {
		t.Fatalf("TopFlaky = %+v, want %+v", s.TopFlaky, want)
	}
	if none := Summarize([]Record{{Checks: []CheckRecord{{Name: "x"}}}}, 7); none.FlakyChecks != 0 || len(none.TopFlaky) != 0 {
		t.Fatalf("unexpected flaky data: %+v", none)
	}
}
