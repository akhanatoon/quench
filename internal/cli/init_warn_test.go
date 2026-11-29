package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitWarnsWhenProgramMissingFromPath(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.com/demo\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".golangci.yml"), []byte("version: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())

	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"-C", tmp, "init"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), `warning: check "vet" needs "go", not found on PATH (fine if you use the Docker sandbox)`) {
		t.Fatalf("missing warning:\n%s", out.String())
	}
	if !strings.Contains(out.String(), `needs "golangci-lint"`) {
		t.Fatalf("missing golangci-lint warning:\n%s", out.String())
	}
}

func TestVersionSubcommandMatchesVersionFlag(t *testing.T) {
	run := func(args ...string) string {
		cmd := NewRootCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	a, b := run("version"), run("--version")
	if a != b || !strings.Contains(a, Version) {
		t.Fatalf("version=%q --version=%q", a, b)
	}
}
