package diff

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCargoWorkspaceFixture(t *testing.T) {
	w := loadCargoWorkspace(filepath.Join("..", "..", "testdata", "rust-workspace"))
	if w == nil || len(w.Crates) != 4 {
		t.Fatalf("workspace: %#v", w)
	}
	for file, want := range map[string]string{"crates/core/src/lib.rs": "core", "crates/api/src/lib.rs": "api", "crates/tools/src/lib.rs": "tools"} {
		if c := w.crateOf(file); c == nil || c.Name != want {
			t.Errorf("crateOf(%q) = %#v", file, c)
		}
	}
	if got := w.transitiveDependents([]string{"core"}); !reflect.DeepEqual(got, []string{"api", "cli"}) {
		t.Fatalf("dependents: %v", got)
	}
}
func TestCargoWorkspaceParsing(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		f := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("Cargo.toml", `[package]
name = "root"
[workspace]
members = [
 'crates/*', # "fake"
 ".",
]
exclude = ['crates/ignored']
[workspace.dependencies]
renamed = { package = "a", path = 'crates/a' }
`)
	write("crates/a/Cargo.toml", "[package]\nname='a'\n[dependencies]\nb={path='../b'}\n")
	write("crates/b/Cargo.toml", "[package]\nname='b'\n[target.'cfg(unix)'.dev-dependencies]\nrenamed.workspace=true\n[build-dependencies.a]\npath='../a'\n")
	write("crates/ignored/Cargo.toml", "[package]\nname='ignored'\n")
	w := loadCargoWorkspace(root)
	if w == nil || len(w.Crates) != 3 {
		t.Fatalf("workspace: %#v", w)
	}
	if c := w.crateOf("crates/a/src/lib.rs"); c == nil || c.Name != "a" {
		t.Fatalf("nested crate: %#v", c)
	}
	if c := w.crateOf("src/other.rs"); c == nil || c.Name != "root" {
		t.Fatalf("root crate: %#v", c)
	}
	if c := w.crateOf("other.rs"); c != nil {
		t.Fatalf("root crate must not own non-source paths: %#v", c)
	}
	if got := w.transitiveDependents([]string{"a"}); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("cycle: %v", got)
	}
	if w := loadCargoWorkspace(t.TempDir()); w != nil {
		t.Fatalf("missing workspace: %#v", w)
	}
}

func TestCargoWorkspaceDependencyForms(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		f := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("Cargo.toml", "[workspace]\nmembers=['outer', 'outer/nested', 'app']\n")
	write("outer/Cargo.toml", "[package]\nname='outer'\n")
	write("outer/nested/Cargo.toml", "[package]\nname='nested'\n")
	write("app/Cargo.toml", "[package]\nname='app'\n[target.'cfg(unix)'.dependencies]\nrenamed={package='nested',path='../outer/nested'}\n[dev-dependencies]\nouter.workspace=true\n[build-dependencies]\nself={path='.'}\n")
	w := loadCargoWorkspace(root)
	if c := w.crateOf("outer/nested/src/lib.rs"); c == nil || c.Name != "nested" {
		t.Fatalf("longest prefix: %#v", c)
	}
	c := w.crateOf("app/src/lib.rs")
	if c == nil || !reflect.DeepEqual(c.Deps, []string{"nested", "outer"}) {
		t.Fatalf("dependency forms: %#v", c)
	}
}

func TestCargoWorkspaceDependencySubtable(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		f := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("Cargo.toml", "[workspace]\nmembers=['crates/real', 'crates/app']\n[workspace.dependencies.'alias']\npackage='real'\npath='crates/real' # path to member\n")
	write("crates/real/Cargo.toml", "[package]\nname='real'\n")
	write("crates/app/Cargo.toml", "[package]\nname='app'\n[dependencies]\nalias.workspace=true\n")
	w := loadCargoWorkspace(root)
	c := w.crateOf("crates/app/src/lib.rs")
	if c == nil || !reflect.DeepEqual(c.Deps, []string{"real"}) {
		t.Fatalf("dependency: %#v", c)
	}
}
