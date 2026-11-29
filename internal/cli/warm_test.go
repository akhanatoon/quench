package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// noDocker empties PATH so the docker CLI cannot be found.
func noDocker(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func TestWarmStatusAllReportsDaemonUnavailableWithoutDocker(t *testing.T) {
	noDocker(t)
	_, err := runRoot(t, "warm", "status", "--all")
	if err == nil || !strings.Contains(err.Error(), "docker CLI not found") {
		t.Fatalf("expected docker-not-found error, got %v", err)
	}
}

func TestWarmGCReportsDaemonUnavailableWithoutDocker(t *testing.T) {
	noDocker(t)
	for _, args := range [][]string{{"warm", "gc"}, {"warm", "gc", "--all"}} {
		_, err := runRoot(t, args...)
		if err == nil || !strings.Contains(err.Error(), "docker CLI not found") {
			t.Fatalf("%v: expected docker-not-found error, got %v", args, err)
		}
	}
}

func TestWarmUpFailsWithoutDocker(t *testing.T) {
	repo := localProject(t)
	noDocker(t)
	if _, err := runRoot(t, "--dir", repo, "warm", "up"); err == nil {
		t.Fatal("expected error when docker is unavailable")
	}
}

func TestWarmStatusFailsWithoutDocker(t *testing.T) {
	repo := localProject(t)
	noDocker(t)
	if _, err := runRoot(t, "--dir", repo, "warm", "status"); err == nil {
		t.Fatal("expected error when docker is unavailable")
	}
}

func TestWarmDownFailsWithoutDocker(t *testing.T) {
	repo := localProject(t)
	noDocker(t)
	for _, args := range [][]string{{"warm", "down"}, {"warm", "down", "--purge-cache"}} {
		full := append([]string{"--dir", repo}, args...)
		if _, err := runRoot(t, full...); err == nil {
			t.Fatalf("%v: expected error when docker is unavailable", args)
		}
	}
}

func TestWarmSubcommandsFailOnMissingProjectDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, sub := range []string{"up", "status", "down"} {
		_, err := runRoot(t, "--dir", missing, "warm", sub)
		if err == nil || !strings.Contains(err.Error(), "project directory") {
			t.Fatalf("%s: expected project directory error, got %v", sub, err)
		}
	}
}
