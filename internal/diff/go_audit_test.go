package diff

import (
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

var goAuditCheck = config.CheckConfig{Command: "go test {{packages}}", Scope: config.ScopeChangedPackages, Extensions: []string{".go"}}

func TestGoAuditWorkPrefixShadowing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.work", "go 1.23\nuse (\n .\n ./services/auth\n)\n")
	writeFile(t, root, "go.mod", "module example.com/app\n")
	writeFile(t, root, "services/auth/go.mod", "module example.com/app/auth\n")
	writeFile(t, root, "services/auth/jwt/jwt.go", "package jwt\n")
	writeFile(t, root, "cmd/web/main.go", "package main\nimport _ \"example.com/app/auth/jwt\"\n")
	got := ExpandGoReverseImporters(root, []string{"./services/auth/jwt"})
	if want := []string{"./cmd/web", "./services/auth/jwt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestGoAuditNonGoSourceForcesFullSuite(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n")
	writeFile(t, root, "pkg/cwrap/w.go", "package cwrap\n// #include \"../../csrc/lib.h\"\nimport \"C\"\n")
	writeFile(t, root, "csrc/lib.h", "int x;\n")
	for _, f := range []string{"csrc/lib.h", "csrc/a.c", "csrc/a.cc", "csrc/a.cpp", "pkg/cwrap/a.s", "pkg/cwrap/a.S", "pkg/cwrap/a.syso", "pkg/cwrap/a.m", "csrc/a.cxx", "csrc/a.hpp", "csrc/a.f90"} {
		got := Resolve(root, config.StackGo, goAuditCheck, []string{f})
		if !got.FullSuite || got.FullSuiteReason != "non-Go source changed: "+f {
			t.Fatalf("%s: got %+v", f, got)
		}
		got = ResolveWithDeleted(root, config.StackGo, goAuditCheck, nil, []string{f})
		if !got.FullSuite || got.FullSuiteReason != "non-Go source changed: "+f {
			t.Fatalf("deleted %s: got %+v", f, got)
		}
	}
	if got := Resolve(root, config.StackGo, goAuditCheck, []string{"README.md"}); !got.Skip {
		t.Fatalf("README should skip: %+v", got)
	}
}

func TestGoAuditLocalReplace(t *testing.T) {
	for name, mod := range map[string]string{
		"single": "module example.com/app\nrequire example.com/lib v0.0.0\nreplace example.com/lib => ./sub/lib\n",
		"block":  "module example.com/app\nrequire example.com/lib v0.0.0\nreplace (\n\texample.com/lib v0.0.0 => ./sub/lib // local\n)\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "go.mod", mod)
			writeFile(t, root, "sub/lib/go.mod", "module example.com/lib\n")
			writeFile(t, root, "sub/lib/a.go", "package lib\n")
			writeFile(t, root, "pkg/user/u.go", "package user\nimport _ \"example.com/lib\"\n")
			got := Resolve(root, config.StackGo, goAuditCheck, []string{"sub/lib/a.go"})
			if want := []string{"./pkg/user"}; !reflect.DeepEqual(got.TargetPackages, want) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestGoAuditLocalReplaceWithoutImportersKeepsPackage(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/app\nrequire example.com/lib v0.0.0\nreplace example.com/lib => ./sub/lib\n")
	writeFile(t, root, "sub/lib/go.mod", "module example.com/lib\n")
	writeFile(t, root, "sub/lib/a.go", "package lib\n")
	got := Resolve(root, config.StackGo, goAuditCheck, []string{"sub/lib/a.go"})
	if want := []string{"./sub/lib"}; got.Skip || !reflect.DeepEqual(got.TargetPackages, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestGoAuditWindowsStyleLocalReplace(t *testing.T) {
	for name, repl := range map[string]string{
		"quoted-escaped": `".\sub\lib"`,
		"quoted":         `".\sub\lib"`,
		"bare":           `.\sub\lib`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "go.mod", "module example.com/app\nrequire example.com/lib v0.0.0\nreplace example.com/lib => "+repl+"\n")
			writeFile(t, root, "sub/lib/go.mod", "module example.com/lib\n")
			writeFile(t, root, "sub/lib/a.go", "package lib\n")
			writeFile(t, root, "pkg/user/u.go", "package user\nimport _ \"example.com/lib\"\n")
			got := Resolve(root, config.StackGo, goAuditCheck, []string{"sub/lib/a.go"})
			if want := []string{"./pkg/user"}; !reflect.DeepEqual(got.TargetPackages, want) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}
