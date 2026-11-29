package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localProject creates a committed git repo with a trivial local-mode check.
func localProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := "version: 1\nstack: generic\nmode: local\nchecks:\n  - name: ok\n    command: exit 0\n    scope: project\n    parser: generic\n"
	if err := os.WriteFile(filepath.Join(dir, "quench.yaml"), []byte(cfg), 0o644); err != nil {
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

func runRoot(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestBenchRejectsRunsBelowOne(t *testing.T) {
	for _, runs := range []string{"0", "-3"} {
		_, err := runRoot(t, "--dir", t.TempDir(), "bench", "--runs", runs)
		if err == nil || !strings.Contains(err.Error(), "--runs must be >= 1") {
			t.Fatalf("runs=%s: expected validation error, got %v", runs, err)
		}
	}
}

func TestBenchFailsWhenProjectDirDoesNotExist(t *testing.T) {
	_, err := runRoot(t, "--dir", filepath.Join(t.TempDir(), "missing"), "bench", "--runs", "1")
	if err == nil || !strings.Contains(err.Error(), "project directory") {
		t.Fatalf("expected project directory error, got %v", err)
	}
}

func TestBenchLocalOnlyJSONReportsBothLocalModes(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := localProject(t)
	out, err := runRoot(t, "--dir", repo, "bench", "--runs", "2", "--local-only", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var rep BenchReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if !rep.LocalOnly || rep.DockerAvailable || rep.Runs != 2 || rep.Stack != "generic" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if len(rep.Results) != 2 || rep.Results[0].Mode != "local (uncached)" || rep.Results[1].Mode != "local (memo-cached)" {
		t.Fatalf("unexpected modes: %+v", rep.Results)
	}
	for _, r := range rep.Results {
		if len(r.SamplesMs) != 2 || r.MinMs > r.AvgMs || r.AvgMs > r.MaxMs {
			t.Fatalf("inconsistent stats: %+v", r)
		}
	}
}

func TestBenchLocalOnlyMarkdownHasTableAndNoDockerNote(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := localProject(t)
	out, err := runRoot(t, "--dir", repo, "bench", "--runs", "1", "--local-only")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"### Quench Benchmark", "| Mode | Runs |", "| local (uncached) | 1 |", "| local (memo-cached) | 1 |"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Docker daemon unavailable") {
		t.Fatalf("local-only must not mention docker:\n%s", out)
	}
}

func TestComputeBenchStatsReturnsMinAvgMax(t *testing.T) {
	minMs, avgMs, maxMs := computeBenchStats([]int64{30, 10, 20, 41})
	if minMs != 10 || avgMs != 25 || maxMs != 41 {
		t.Fatalf("got min=%d avg=%d max=%d", minMs, avgMs, maxMs)
	}
}

func TestComputeBenchStatsReturnsZerosForNoSamples(t *testing.T) {
	minMs, avgMs, maxMs := computeBenchStats(nil)
	if minMs != 0 || avgMs != 0 || maxMs != 0 {
		t.Fatalf("got %d %d %d", minMs, avgMs, maxMs)
	}
}

func TestFormatBenchMarkdownAnnotatesCachedAndUnknownStatus(t *testing.T) {
	out := formatBenchMarkdown(BenchReport{
		ProjectDir: "/work/my-repo", Stack: "go", Runs: 3,
		Results: []BenchModeResult{
			{Mode: "a", Runs: 3, MinMs: 1, AvgMs: 2, MaxMs: 3, Status: "passed", Cached: true},
			{Mode: "b", Runs: 3, MinMs: 4, AvgMs: 5, MaxMs: 6},
		},
	})
	for _, want := range []string{"(`my-repo` · `go` · 3 runs)", "| a | 3 | 1 | 2 | 3 | passed (cached) |", "| b | 3 | 4 | 5 | 6 | unknown |"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestFormatBenchMarkdownNotesDockerUnavailableOnlyWhenNotLocalOnly(t *testing.T) {
	note := "Docker daemon unavailable"
	if out := formatBenchMarkdown(BenchReport{ProjectDir: "/r", Runs: 1}); !strings.Contains(out, note) {
		t.Fatalf("expected note:\n%s", out)
	}
	if out := formatBenchMarkdown(BenchReport{ProjectDir: "/r", Runs: 1, DockerAvailable: true}); strings.Contains(out, note) {
		t.Fatalf("unexpected note when docker available:\n%s", out)
	}
	if out := formatBenchMarkdown(BenchReport{ProjectDir: "/r", Runs: 1, LocalOnly: true}); strings.Contains(out, note) {
		t.Fatalf("unexpected note when local-only:\n%s", out)
	}
}
