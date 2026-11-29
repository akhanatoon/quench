package diff

import (
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func goDepsRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "go-work-deps"))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func goModuleCheck(dir string) config.CheckConfig {
	return config.CheckConfig{Command: "go test {{packages}}", Scope: config.ScopeChangedPackages, Extensions: []string{".go"}, WorkingDir: dir, Stack: config.StackGo}
}

func TestGoWorkCrossModuleTriggersDependentCheck(t *testing.T) {
	root := goDepsRoot(t)
	got := Resolve(root, config.StackGo, goModuleCheck("app"), []string{"lib/lib.go"})
	if got.Skip {
		t.Fatalf("app check skipped: %+v", got)
	}
	want := []string{".", "./cmd"}
	if !reflect.DeepEqual(got.TargetPackages, want) || got.Command != "go test . ./cmd" {
		t.Fatalf("got %+v, want packages %v", got, want)
	}
	// a nested package of lib is also imported transitively via lib? sub is not imported: no trigger
	if r := Resolve(root, config.StackGo, goModuleCheck("app"), []string{"lib/sub/sub.go"}); !r.Skip {
		t.Fatalf("lib/sub has no importers in app: %+v", r)
	}
	// the change's own module still resolves as before
	own := Resolve(root, config.StackGo, goModuleCheck("lib"), []string{"lib/lib.go"})
	if own.Skip || !reflect.DeepEqual(own.TargetPackages, []string{"."}) {
		t.Fatalf("lib: %+v", own)
	}
	// real go test from the module dir with the computed package list
	cmd := exec.Command("go", "test", ".", "./cmd")
	cmd.Dir = filepath.Join(root, "app")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
}

func TestGoWorkCrossModuleUnrelatedModuleStaysSkipped(t *testing.T) {
	root := goDepsRoot(t)
	got := Resolve(root, config.StackGo, goModuleCheck("other"), []string{"lib/lib.go"})
	if !got.Skip {
		t.Fatalf("other must stay skipped: %+v", got)
	}
}

func TestGoWorkCrossModuleMergesOwnAndForeignChanges(t *testing.T) {
	root := goDepsRoot(t)
	got := Resolve(root, config.StackGo, goModuleCheck("app"), []string{"lib/lib.go", "app/cmd/main.go"})
	if want := []string{".", "./cmd"}; !reflect.DeepEqual(got.TargetPackages, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestGoWorkCrossModuleDeletedForeignFile(t *testing.T) {
	root := goDepsRoot(t)
	got := ResolveWithDeleted(root, config.StackGo, goModuleCheck("app"), nil, []string{"lib/lib.go"})
	if got.Skip || !reflect.DeepEqual(got.TargetPackages, []string{".", "./cmd"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestGoWorkCrossModuleProjectScopeOverSelects(t *testing.T) {
	root := goDepsRoot(t)
	check := goModuleCheck("app")
	check.Scope = config.ScopeProject
	got := Resolve(root, config.StackGo, check, []string{"lib/lib.go"})
	if got.Skip {
		t.Fatalf("skipped: %+v", got)
	}
}

func TestGoWorkCrossModuleUnreadableWorkspaceOverSelects(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.work", "go 1.23\n")
	writeFile(t, root, "a/go.mod", "module example.com/a\n")
	writeFile(t, root, "a/a.go", "package a\n")
	writeFile(t, root, "b/go.mod", "module example.com/b\n")
	writeFile(t, root, "b/b.go", "package b\n")
	got := Resolve(root, config.StackGo, goModuleCheck("b"), []string{"a/a.go"})
	if got.Skip || !got.FullSuite {
		t.Fatalf("expected over-select, got %+v", got)
	}
}
