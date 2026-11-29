package history

import (
	"os"
	"testing"
	"time"
)

func TestHistoryRotationLoadAndReset(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := t.TempDir()
	previous := maxHistoryBytes
	maxHistoryBytes = 1
	t.Cleanup(func() { maxHistoryBytes = previous })
	now := time.Now().UTC()
	for _, source := range []string{"old", "retained", "current"} {
		if err := Append(repo, Record{Timestamp: now, Source: source}); err != nil {
			t.Fatal(err)
		}
	}
	records, err := loadAt(repo, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Source != "retained" || records[1].Source != "current" {
		t.Fatalf("unexpected retained order: %+v", records)
	}
	// The retained file remains readable when the current file is absent.
	if err := os.Remove(Path(repo)); err != nil {
		t.Fatal(err)
	}
	records, err = loadAt(repo, 0, now)
	if err != nil || len(records) != 1 || records[0].Source != "retained" {
		t.Fatalf("load retained-only: %+v, %v", records, err)
	}
	if err := Append(repo, Record{Timestamp: now.Add(-48 * time.Hour), Source: "expired"}); err != nil {
		t.Fatal(err)
	}
	records, err = loadAt(repo, 1, now)
	if err != nil || len(records) != 1 || records[0].Source != "retained" {
		t.Fatalf("time filtering across files: %+v, %v", records, err)
	}
	if err := Reset(repo); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{Path(repo), rotatedPath(Path(repo))} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("Reset left file %s: %v", name, err)
		}
	}
	if err := Reset(repo); err != nil {
		t.Fatalf("repeated Reset: %v", err)
	}
}

func TestHistoryRotatesOnlyWhenAlreadyOverLimit(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := t.TempDir()
	previous := maxHistoryBytes
	maxHistoryBytes = 2
	t.Cleanup(func() { maxHistoryBytes = previous })
	if err := os.WriteFile(Path(repo), []byte("\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Append(repo, Record{Source: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rotatedPath(Path(repo))); !os.IsNotExist(err) {
		t.Fatalf("rotated at limit instead of above limit: %v", err)
	}
	if err := Append(repo, Record{Source: "second"}); err != nil {
		t.Fatal(err)
	}
	records, err := Load(repo, 0)
	if err != nil || len(records) != 2 || records[0].Source != "first" || records[1].Source != "second" {
		t.Fatalf("unexpected boundary rotation: %+v, %v", records, err)
	}
}

func TestAppendSurvivesRotationRenameFailure(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := t.TempDir()
	prevMax, prevRename := maxHistoryBytes, renameFile
	maxHistoryBytes = 1
	renameFile = func(string, string) error { return os.ErrPermission }
	t.Cleanup(func() { maxHistoryBytes, renameFile = prevMax, prevRename })
	now := time.Now().UTC()
	for _, source := range []string{"a", "b"} {
		if err := Append(repo, Record{Timestamp: now, Source: source}); err != nil {
			t.Fatal(err)
		}
	}
	records, err := loadAt(repo, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Source != "a" || records[1].Source != "b" {
		t.Fatalf("records lost on rename failure: %+v", records)
	}
}
