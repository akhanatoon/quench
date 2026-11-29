package diff

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestGoWorkReverseImportersAndResolve(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "go-work"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"./app/pkg", "./liba/pkg"}
	got := ExpandGoReverseImporters(root, []string{"./liba/pkg"})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	check := config.CheckConfig{Command: "go test {{packages}}", Scope: config.ScopeChangedPackages, Extensions: []string{".go"}}
	result := Resolve(root, config.StackGo, check, []string{"liba/pkg/a.go"})
	if !reflect.DeepEqual(result.TargetPackages, want) || result.Command != "go test ./app/pkg ./liba/pkg" {
		t.Fatalf("unexpected result: %+v", result)
	}
	cmd := exec.Command("go", "test", "./app/pkg", "./liba/pkg")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, output)
	}
}

func TestGoWorkUseSyntax(t *testing.T) {
	for _, work := range []string{
		"go 1.23\nuse ./a // comment\nuse ./b\n",
		"go 1.23\nuse ./a// comment\nuse ( ./b// comment\n)\n",
		"go 1.23\nuse ( ./a ./b ) // comment\n",
		"go 1.23\nuse (\n // comment\n \"./a\"\n ./b\n)\n",
	} {
		t.Run(work, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "go.work", work)
			writeFile(t, root, "a/go.mod", "module example.com/a\n")
			writeFile(t, root, "b/go.mod", "module example.com/b\n")
			writeFile(t, root, "a/a.go", "package a\n")
			writeFile(t, root, "b/b.go", "package b\nimport _ \"example.com/a\"\n")
			got := ExpandGoReverseImporters(root, []string{"./a"})
			if want := []string{"./a", "./b"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}

func TestGoWorkAbsentPreservesModuleAndNoModuleBehavior(t *testing.T) {
	root := t.TempDir()
	input := []string{"./a"}
	if got := ExpandGoReverseImporters(root, input); !reflect.DeepEqual(got, input) {
		t.Fatal(got)
	}
	writeFile(t, root, "go.mod", "module example.com/m\n")
	writeFile(t, root, "a/a.go", "package a\n")
	writeFile(t, root, "b/b.go", "package b\nimport _ \"example.com/m/a\"\n")
	if got := ExpandGoReverseImporters(root, input); !reflect.DeepEqual(got, []string{"./a", "./b"}) {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ExpandGoReverseImporters(root, input); !reflect.DeepEqual(got, input) {
		t.Fatal(got)
	}
}

func TestGoWorkNoRootModFullScopeListsUseModules(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "go-work-nomod"))
	if err != nil {
		t.Fatal(err)
	}
	check := config.CheckConfig{Command: "go test {{packages}}", Scope: config.ScopeChangedPackages, Extensions: []string{".go"}}
	result := ResolveFull(root, check)
	if !result.FullSuite {
		t.Fatalf("expected full suite: %+v", result)
	}
	if want := "go test ./api/... ./kyaml/..."; result.Command != want {
		t.Fatalf("got %q, want %q", result.Command, want)
	}
	if got := expandFullSuiteCommand(root, "go vet {{packages}}"); got != "go vet ./api/... ./kyaml/..." {
		t.Fatalf("vet: got %q", got)
	}
	cmd := exec.Command("go", "test", "./api/...", "./kyaml/...")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, output)
	}
}

func TestGoWorkNoRootModSkipsMissingAndHandlesSingleLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.work", "go 1.23\nuse ./zeta\nuse (\n ./alpha\n ./gone\n)\n")
	writeFile(t, root, "zeta/go.mod", "module example.com/zeta\n")
	writeFile(t, root, "alpha/go.mod", "module example.com/alpha\n")
	if got, want := expandFullSuiteCommand(root, "go vet {{packages}}"), "go vet ./alpha/... ./zeta/..."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestGoWorkWithRootModKeepsDotDotDot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.work", "go 1.23\nuse (\n .\n ./sub\n)\n")
	writeFile(t, root, "go.mod", "module example.com/m\n")
	writeFile(t, root, "sub/go.mod", "module example.com/m/sub\n")
	if got := expandFullSuiteCommand(root, "go test {{packages}}"); got != "go test ./..." {
		t.Fatalf("got %q", got)
	}
	single := t.TempDir()
	writeFile(t, single, "go.mod", "module example.com/s\n")
	if got := expandFullSuiteCommand(single, "go test {{packages}}"); got != "go test ./..." {
		t.Fatalf("got %q", got)
	}
}

func TestGoWorkSkipsUnusedNestedModules(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.work", "go 1.23\nuse ( ./a ./b )\n")
	writeFile(t, root, "a/go.mod", "module example.com/a\n")
	writeFile(t, root, "a/a.go", "package a\n")
	writeFile(t, root, "a/nested/go.mod", "module example.com/nested\n")
	writeFile(t, root, "a/nested/nested.go", "package nested\nimport _ \"example.com/a\"\n")
	writeFile(t, root, "b/go.mod", "module example.com/b\n")
	writeFile(t, root, "b/b.go", "package b\nimport _ \"example.com/a\"\n")
	got := ExpandGoReverseImporters(root, []string{"./a"})
	if want := []string{"./a", "./b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
