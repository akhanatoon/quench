package diff

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestResolveChangedCrates(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "rust-workspace")
	check := config.CheckConfig{Scope: config.ScopeChangedCrates, Command: "cargo test {{crates}}", Extensions: []string{".rs"}}
	for _, tc := range []struct {
		name             string
		changed, deleted []string
		cmd, reason      string
		targets, matched []string
		skip             bool
	}{
		{name: "core", changed: []string{"crates/core/src/lib.rs"}, cmd: "cargo test -p 'api' -p 'cli' -p 'core'", targets: []string{"api", "cli", "core"}, matched: []string{"crates/core/src/lib.rs"}},
		{name: "tools", changed: []string{"crates/tools/build.rs"}, cmd: "cargo test -p 'tools'", targets: []string{"tools"}, matched: []string{"crates/tools/build.rs"}},
		{name: "tools source", changed: []string{"crates/tools/src/lib.rs"}, cmd: "cargo test -p 'tools'", targets: []string{"tools"}, matched: []string{"crates/tools/src/lib.rs"}},
		{name: "manifest", changed: []string{"crates/api/Cargo.toml"}, cmd: "cargo test -p 'api' -p 'cli'", targets: []string{"api", "cli"}, matched: []string{"crates/api/Cargo.toml"}},
		{name: "deleted", deleted: []string{"crates/api/src/old.rs"}, cmd: "cargo test -p 'api' -p 'cli'", targets: []string{"api", "cli"}},
		{name: "lock", changed: []string{"Cargo.lock"}, cmd: "cargo test", reason: "critical file modified: Cargo.lock"},
		{name: "toolchain", deleted: []string{"rust-toolchain.toml"}, cmd: "cargo test", reason: "critical file deleted: rust-toolchain.toml"},
		{name: "outside", changed: []string{"other/a.rs"}, cmd: "cargo test", reason: "file outside workspace members: other/a.rs", matched: []string{"other/a.rs"}},
		{name: "irrelevant", changed: []string{"README.md"}, skip: true},
		{name: "member data file", changed: []string{"crates/core/src/data.json"}, cmd: "cargo test -p 'api' -p 'cli' -p 'core'", targets: []string{"api", "cli", "core"}, matched: []string{"crates/core/src/data.json"}},
		{name: "member fixture", changed: []string{"crates/tools/tests/fixtures/x.txt"}, cmd: "cargo test -p 'tools'", targets: []string{"tools"}, matched: []string{"crates/tools/tests/fixtures/x.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveWithDeleted(root, config.StackRust, check, tc.changed, tc.deleted)
			if got.Command != tc.cmd || got.FullSuiteReason != tc.reason || got.FullSuite != (tc.reason != "") || got.Skip != tc.skip || !reflect.DeepEqual(got.TargetPackages, tc.targets) || !reflect.DeepEqual(got.MatchedFiles, tc.matched) {
				t.Fatalf("got %+v", got)
			}
		})
	}
	for _, file := range []string{"Cargo.toml", "Cargo.lock", "rust-toolchain", "rust-toolchain.toml", ".cargo/config", ".cargo/config.toml"} {
		t.Run("critical/"+file, func(t *testing.T) {
			got := Resolve(root, config.StackRust, check, []string{file})
			if !got.FullSuite || got.FullSuiteReason != "critical file modified: "+file || got.Command != "cargo test" {
				t.Fatalf("got %+v", got)
			}
		})
	}
	t.Run("forced full", func(t *testing.T) {
		got := ResolveFull(root, check)
		if !got.FullSuite || got.Command != "cargo test" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("single crate", func(t *testing.T) {
		got := Resolve(t.TempDir(), config.StackRust, check, []string{"src/lib.rs"})
		if !got.FullSuite || got.FullSuiteReason != "single crate (no cargo workspace)" || got.Command != "cargo test" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("working directory", func(t *testing.T) {
		check.WorkingDir = "rust-workspace"
		got := Resolve(filepath.Dir(root), config.StackRust, check, []string{"rust-workspace/crates/core/src/lib.rs"})
		if got.Command != "cargo test -p 'api' -p 'cli' -p 'core'" || got.WorkingDir != "rust-workspace" {
			t.Fatalf("got %+v", got)
		}
	})
}
