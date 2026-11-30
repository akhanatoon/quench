package history

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/akhanatoon/quench/internal/runner"
)

const (
	DirName  = ".quench"
	FileName = "history.jsonl"
)

var appendMu sync.Mutex

var renameFile = os.Rename

var maxHistoryBytes int64 = 5 * 1024 * 1024

type CheckRecord struct {
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Scope        string   `json:"scope,omitempty"`
	ScopeReason  string   `json:"scope_reason,omitempty"`
	DurationMs   int64    `json:"duration_ms"`
	Fingerprints []string `json:"fps,omitempty"`
	Flaky        bool     `json:"flaky,omitempty"`
	Attempts     int      `json:"attempts,omitempty"`
}

type AuditRecord struct {
	FullDurationMs      int64 `json:"full_duration_ms"`
	FalseNegatives      int   `json:"false_negatives"`
	EnvFailures         int   `json:"env_failures,omitempty"`
	PreexistingFailures int   `json:"preexisting_failures,omitempty"`
}

// Record stores scope decisions and aggregate telemetry without raw diagnostics.
type Record struct {
	Timestamp   time.Time     `json:"ts"`
	Source      string        `json:"source"` // "cli" or "mcp"
	Mode        string        `json:"mode"`
	Status      string        `json:"status"`
	DurationMs  int64         `json:"duration_ms"`
	RawBytes    int64         `json:"raw_bytes"`
	ReportBytes int64         `json:"report_bytes"`
	TotalChecks int           `json:"total_checks"`
	Passed      int           `json:"passed"`
	Failed      int           `json:"failed"`
	Skipped     int           `json:"skipped"`
	NoTests     int           `json:"no_tests,omitempty"`
	Cached      bool          `json:"cached"`
	Checks      []CheckRecord `json:"checks,omitempty"`
	ChangedHash string        `json:"changed_hash,omitempty"`
	Audit       *AuditRecord  `json:"audit,omitempty"`
}

// Summary aggregates metrics across a window of recorded runs.
type Summary struct {
	Days                int            `json:"days"`
	TotalRuns           int            `json:"total_runs"`
	CLIRuns             int            `json:"cli_runs"`
	MCPRuns             int            `json:"mcp_runs"`
	PassedRuns          int            `json:"passed_runs"`
	FailedRuns          int            `json:"failed_runs"`
	NoTestsChecks       int            `json:"no_tests_checks,omitempty"`
	CachedRuns          int            `json:"cached_runs"`
	PassRatePct         float64        `json:"pass_rate_pct"`
	TotalDurationMs     int64          `json:"total_duration_ms"`
	AvgDurationMs       int64          `json:"avg_duration_ms"`
	TotalRawBytes       int64          `json:"total_raw_bytes"`
	TotalReportBytes    int64          `json:"total_report_bytes"`
	ReductionPct        float64        `json:"reduction_pct"`
	EstTokensSaved      int64          `json:"est_tokens_saved"`
	TotalChecksSkipped  int            `json:"total_checks_skipped"`
	AuditedRuns         int            `json:"audited_runs"`
	FalseNegatives      int            `json:"false_negatives"`
	EnvFailures         int            `json:"env_failures"`
	PreexistingFailures int            `json:"preexisting_failures"`
	ScopeCounts         map[string]int `json:"scope_counts"`
	FullSuiteReasons    map[string]int `json:"full_suite_reasons"`
	FlakyChecks         int            `json:"flaky_checks"`
	TopFlaky            []FlakyCount   `json:"top_flaky,omitempty"`
}

// FlakyCount is the number of flaky passes recorded for one check name.
type FlakyCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Path returns the per-repository JSONL history path under the user cache directory
// (never polluting the repository working tree or git status).
func Path(projectDir string) string {
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		abs = projectDir
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	id := hex.EncodeToString(sum[:])[:12]
	if override := strings.TrimSpace(os.Getenv("QUENCH_HISTORY_DIR")); override != "" {
		return filepath.Join(override, id+".jsonl")
	}
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "quench", "history", id+".jsonl")
}

// FromReport converts a RunReport into history with hashed changed paths and failures.
func FromReport(source string, report *runner.RunReport) Record {
	rec := Record{
		Timestamp: time.Now().UTC(),
		Source:    source,
	}
	if report == nil {
		return rec
	}
	rec.Mode = report.Mode
	rec.Status = report.Status
	rec.DurationMs = report.DurationMs
	rec.TotalChecks = report.Summary.TotalChecks
	rec.Passed = report.Summary.Passed
	rec.Failed = report.Summary.Failed
	rec.Skipped = report.Summary.Skipped
	rec.NoTests = report.Summary.NoTests
	rec.Cached = report.Cached
	if report.Audit != nil {
		rec.Audit = &AuditRecord{
			FullDurationMs:      report.Audit.FullDurationMs,
			FalseNegatives:      len(report.Audit.FalseNegatives),
			EnvFailures:         len(report.Audit.EnvFailures),
			PreexistingFailures: len(report.Audit.PreexistingFailures),
		}
	}
	paths := append([]string{}, report.ChangedFiles...)
	paths = append(paths, report.DeletedFiles...)
	sort.Strings(paths)
	sum := sha256.Sum256([]byte(strings.Join(paths, "\n")))
	rec.ChangedHash = hex.EncodeToString(sum[:])[:16]
	for _, ch := range report.Checks {
		reason := []rune(ch.ScopeReason)
		if len(reason) > 120 {
			reason = reason[:120]
		}
		cr := CheckRecord{
			Name: ch.Name, Status: ch.Status, Scope: ch.Scope,
			ScopeReason: string(reason), DurationMs: ch.DurationMs,
			Flaky: ch.Flaky, Attempts: ch.Attempts,
		}
		seen := make(map[string]bool)
		for _, failure := range ch.Failures {
			fp := runner.Fingerprint(ch.Name, failure)
			if !seen[fp] {
				cr.Fingerprints = append(cr.Fingerprints, fp)
				seen[fp] = true
			}
		}
		sort.Strings(cr.Fingerprints)
		rec.Checks = append(rec.Checks, cr)
	}
	if report.OutputStats != nil {
		rec.RawBytes = int64(report.OutputStats.RawBytes)
		rec.ReportBytes = int64(report.OutputStats.ReportBytes)
	}
	return rec
}

// Append writes one JSONL record to the repository's cache history, rotating once
// the current file exceeds maxHistoryBytes before the append.
func Append(projectDir string, rec Record) error {
	if strings.TrimSpace(projectDir) == "" {
		return nil
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	appendMu.Lock()
	defer appendMu.Unlock()

	p := Path(projectDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(p); err == nil {
		if info.Size() > maxHistoryBytes {
			rotated := rotatedPath(p)
			// Rotation is best effort (e.g. Windows file held open by another
			// process): on failure keep appending to the current file.
			if err := os.Remove(rotated); err == nil || errors.Is(err, os.ErrNotExist) {
				_ = renameFile(p, rotated)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// Load reads the retained history followed by the current history file.
// When days > 0, only records within the last days*24h are returned.
func Load(projectDir string, days int) ([]Record, error) {
	return loadAt(projectDir, days, time.Now().UTC())
}

func loadAt(projectDir string, days int, now time.Time) ([]Record, error) {
	appendMu.Lock()
	defer appendMu.Unlock()

	var cutoff time.Time
	if days > 0 {
		cutoff = now.Add(-time.Duration(days) * 24 * time.Hour)
	}

	var out []Record
	p := Path(projectDir)
	for _, name := range []string{rotatedPath(p), p} {
		records, err := loadFile(name, cutoff)
		out = append(out, records...)
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func loadFile(name string, cutoff time.Time) ([]Record, error) {
	f, err := os.Open(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec Record
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if !cutoff.IsZero() && !rec.Timestamp.IsZero() && rec.Timestamp.Before(cutoff) {
			continue
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, nil
}

func rotatedPath(p string) string {
	return strings.TrimSuffix(p, ".jsonl") + ".1.jsonl"
}

// Reset removes both current and retained history files if present.
func Reset(projectDir string) error {
	appendMu.Lock()
	defer appendMu.Unlock()
	p := Path(projectDir)
	var errs []error
	for _, name := range []string{rotatedPath(p), p} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Summarize aggregates records into a Summary.
func Summarize(records []Record, days int) Summary {
	s := Summary{
		Days:             days,
		TotalRuns:        len(records),
		ScopeCounts:      map[string]int{runner.ScopeTargeted: 0, runner.ScopeFull: 0, runner.ScopeSkipped: 0},
		FullSuiteReasons: make(map[string]int),
	}
	if len(records) == 0 {
		return s
	}
	flakyByName := make(map[string]int)
	for _, r := range records {
		switch strings.ToLower(r.Source) {
		case "mcp":
			s.MCPRuns++
		default:
			s.CLIRuns++
		}
		if r.Status == runner.StatusFailed {
			s.FailedRuns++
		} else {
			s.PassedRuns++
		}
		s.NoTestsChecks += r.NoTests
		if r.Cached {
			s.CachedRuns++
		}
		if r.Audit != nil {
			s.AuditedRuns++
			s.FalseNegatives += r.Audit.FalseNegatives
			s.EnvFailures += r.Audit.EnvFailures
			s.PreexistingFailures += r.Audit.PreexistingFailures
		}
		for _, check := range r.Checks {
			if check.Flaky {
				s.FlakyChecks++
				flakyByName[check.Name]++
			}
			switch check.Scope {
			case runner.ScopeTargeted, runner.ScopeFull, runner.ScopeSkipped:
				s.ScopeCounts[check.Scope]++
			}
			if check.Scope == runner.ScopeFull && check.ScopeReason != "" {
				reason, _, _ := strings.Cut(check.ScopeReason, ":")
				s.FullSuiteReasons[strings.TrimSpace(reason)]++
			}
		}
		s.TotalDurationMs += r.DurationMs
		s.TotalRawBytes += r.RawBytes
		s.TotalReportBytes += r.ReportBytes
		s.TotalChecksSkipped += r.Skipped
	}
	for name, count := range flakyByName {
		s.TopFlaky = append(s.TopFlaky, FlakyCount{Name: name, Count: count})
	}
	sort.Slice(s.TopFlaky, func(i, j int) bool {
		if s.TopFlaky[i].Count != s.TopFlaky[j].Count {
			return s.TopFlaky[i].Count > s.TopFlaky[j].Count
		}
		return s.TopFlaky[i].Name < s.TopFlaky[j].Name
	})
	if len(s.TopFlaky) > 5 {
		s.TopFlaky = s.TopFlaky[:5]
	}
	s.AvgDurationMs = s.TotalDurationMs / int64(s.TotalRuns)
	s.PassRatePct = round1(float64(s.PassedRuns) * 100 / float64(s.TotalRuns))
	if s.TotalRawBytes > 0 && s.TotalRawBytes > s.TotalReportBytes {
		savedBytes := s.TotalRawBytes - s.TotalReportBytes
		s.ReductionPct = round1(float64(savedBytes) * 100 / float64(s.TotalRawBytes))
		s.EstTokensSaved = savedBytes / 4
	}
	return s
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
