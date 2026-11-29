package diff

import (
	"context"
	"reflect"
	"testing"
)

func TestUntrackedQuenchConfigExcludedFromChangedSet(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init")
	writeFile(t, repo, "main.go", "package main\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "init")

	writeFile(t, repo, "quench.yaml", "version: 1\n")
	writeFile(t, repo, ".quench.yaml", "version: 1\n")
	writeFile(t, repo, ".quench/state.json", "{}\n")
	writeFile(t, repo, "new.go", "package main\n")

	got, err := ChangedFiles(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"new.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changed = %v, want %v", got, want)
	}
}

func TestTrackedQuenchConfigModificationStillReported(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init")
	writeFile(t, repo, "quench.yaml", "version: 1\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "init")

	writeFile(t, repo, "quench.yaml", "version: 1\n# edited\n")

	got, err := ChangedFiles(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"quench.yaml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changed = %v, want %v", got, want)
	}
}

func TestUntrackedQuenchConfigBesideTrackedKeepsCounting(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init")
	writeFile(t, repo, ".quench.yaml", "version: 1\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "init")
	writeFile(t, repo, "quench.yaml", "version: 1\n")

	got, err := ChangedFiles(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"quench.yaml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changed = %v, want %v", got, want)
	}
}

func TestStagedDeletionThenRecreatedUntrackedConfigCounts(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init")
	writeFile(t, repo, "quench.yaml", "version: 1\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "init")
	runGit(t, repo, "rm", "--cached", "quench.yaml")
	writeFile(t, repo, "quench.yaml", "version: 1\n# new\n")

	got, err := ChangedFiles(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"quench.yaml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changed = %v, want %v", got, want)
	}
}
