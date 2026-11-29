package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, out *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in:\n%s", want, out.String())
}

func TestFingerprintChangesWhenFileContentSizeChanges(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.go")
	if err := os.WriteFile(f, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := computeTreeFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("three"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, _ := computeTreeFingerprint(dir)
	if before == after {
		t.Fatal("fingerprint must change after a file is modified")
	}
}

func TestFingerprintChangesWhenFileIsAdded(t *testing.T) {
	dir := t.TempDir()
	before, _ := computeTreeFingerprint(dir)
	if err := os.WriteFile(filepath.Join(dir, "new.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, _ := computeTreeFingerprint(dir)
	if before == after {
		t.Fatal("fingerprint must change after a file is added")
	}
}

func TestFingerprintIgnoresChangesInIgnoredDirs(t *testing.T) {
	dir := t.TempDir()
	before, _ := computeTreeFingerprint(dir)
	for name := range watchIgnoredDirs {
		sub := filepath.Join(dir, name)
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "junk"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := computeTreeFingerprint(dir)
	if before != after {
		t.Fatal("ignored directories must not affect the fingerprint")
	}
}

func TestFingerprintIsStableWhenTreeIsUnchanged(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, _ := computeTreeFingerprint(dir)
	b, _ := computeTreeFingerprint(dir)
	if a != b {
		t.Fatal("fingerprint must be deterministic")
	}
}

func TestWatchFailsWhenProjectDirDoesNotExist(t *testing.T) {
	_, err := runRoot(t, "--dir", filepath.Join(t.TempDir(), "missing"), "watch", "--local")
	if err == nil || !strings.Contains(err.Error(), "project directory") {
		t.Fatalf("expected project directory error, got %v", err)
	}
}

func TestWatchFailsOnInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "quench.yaml"), []byte("version: 1\nmode: bogus\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runRoot(t, "--dir", dir, "watch", "--local"); err == nil {
		t.Fatal("expected config validation error")
	}
}

func TestWatchRunsInitialVerificationThenRerunsOnChangeAndStopsOnCancel(t *testing.T) {
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	repo := localProject(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orig := watchNotifyContext
	watchNotifyContext = func(context.Context, ...os.Signal) (context.Context, context.CancelFunc) {
		return ctx, func() {}
	}
	defer func() { watchNotifyContext = orig }()

	cmd := NewRootCmd()
	out := &syncBuffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs([]string{"--dir", repo, "watch", "--local", "--debounce", "0s", "--poll-interval", "100ms"})
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()

	waitFor(t, out, "watch: initial verification")
	waitFor(t, out, "mode=local")
	if strings.Contains(out.String(), "change detected") {
		t.Fatalf("no rerun expected before any change:\n%s", out.String())
	}

	if err := os.WriteFile(filepath.Join(repo, "touched.txt"), []byte("change"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "change detected, re-running checks")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watch must exit cleanly on cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watch did not stop after cancel")
	}
	if !strings.Contains(out.String(), "watch: stopped") {
		t.Fatalf("missing stop message:\n%s", out.String())
	}
}
