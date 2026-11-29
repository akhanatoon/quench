package diff

import (
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

var cargoAuditCheck = config.CheckConfig{Scope: config.ScopeChangedCrates, Command: "cargo test {{crates}}", Extensions: []string{".rs"}}

func cargoPkgToml(name, extra string) string {
	return "[package]\nname = \"" + name + "\"\nversion = \"0.1.0\"\n" + extra
}

func TestCargoAuditRootPackageOnlyOwnsRootSources(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", cargoPkgToml("rootpkg", "[workspace]\nmembers = [\"crates/worker\"]\n"))
	writeFile(t, root, "crates/worker/Cargo.toml", cargoPkgToml("worker", ""))
	for _, f := range []string{"shared/macros.rs", "shared/schema.sql"} {
		got := Resolve(root, config.StackRust, cargoAuditCheck, []string{f})
		if !got.FullSuite || got.FullSuiteReason != "file outside workspace members: "+f {
			t.Fatalf("%s: got %+v", f, got)
		}
	}
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"src/lib.rs"})
	if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"rootpkg"}) {
		t.Fatalf("root src: got %+v", got)
	}
	for _, f := range []string{"tests/it.rs", "benches/b.rs", "examples/e.rs", "build.rs", "tests/fixtures/x.json"} {
		got := Resolve(root, config.StackRust, cargoAuditCheck, []string{f})
		if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"rootpkg"}) {
			t.Fatalf("%s: got %+v", f, got)
		}
	}
}

func TestCargoAuditVirtualWorkspaceSharedFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/api\"]\n")
	writeFile(t, root, "crates/api/Cargo.toml", cargoPkgToml("api", ""))
	for _, f := range []string{"proto/api.proto", "migrations/01.sql", "scripts/gen.sh"} {
		got := Resolve(root, config.StackRust, cargoAuditCheck, []string{f})
		if !got.FullSuite || got.FullSuiteReason != "file outside workspace members: "+f {
			t.Fatalf("%s: got %+v", f, got)
		}
	}
	for _, f := range []string{"clippy.toml", ".clippy.toml", "rustfmt.toml", ".rustfmt.toml", "deny.toml"} {
		got := Resolve(root, config.StackRust, cargoAuditCheck, []string{f})
		if !got.FullSuite || got.FullSuiteReason != "critical file modified: "+f {
			t.Fatalf("%s: got %+v", f, got)
		}
		got = ResolveWithDeleted(root, config.StackRust, cargoAuditCheck, nil, []string{f})
		if !got.FullSuite || got.FullSuiteReason != "critical file deleted: "+f {
			t.Fatalf("deleted %s: got %+v", f, got)
		}
	}
	for _, f := range []string{"README.md", "docs/a.png", ".github/workflows/ci.yml", "LICENSE", "LICENSE-MIT", ".gitignore", ".editorconfig"} {
		got := Resolve(root, config.StackRust, cargoAuditCheck, []string{f})
		if !got.Skip {
			t.Fatalf("%s should skip: %+v", f, got)
		}
	}
}

func TestCargoAuditDoublestarMembers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/**\"]\nexclude = [\"crates/skip/**\"]\n")
	writeFile(t, root, "crates/a/core/Cargo.toml", cargoPkgToml("core", ""))
	writeFile(t, root, "crates/app/Cargo.toml", cargoPkgToml("app", "[dependencies]\ncore = { path = \"../a/core\" }\n"))
	writeFile(t, root, "crates/skip/x/Cargo.toml", cargoPkgToml("skipped", ""))
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/a/core/fixtures/x.json"})
	if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"app", "core"}) {
		t.Fatalf("got %+v", got)
	}
	ws := loadCargoWorkspace(root)
	if ws == nil || ws.crateOf("crates/skip/x/a.rs") != nil {
		t.Fatalf("excluded crate leaked: %+v", ws)
	}
}

func TestCargoAuditPatchAndDottedWorkspaceDeps(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n[patch.crates-io]\ncore = { path = \"crates/core\" }\n")
	writeFile(t, root, "crates/core/Cargo.toml", cargoPkgToml("core", ""))
	writeFile(t, root, "crates/app/Cargo.toml", cargoPkgToml("app", "[dependencies]\ncore = \"0.1\"\n"))
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/core/src/lib.rs"})
	if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"app", "core"}) {
		t.Fatalf("patch table: got %+v", got)
	}
	// [patch.crates-io.core] sub-table form
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n[patch.crates-io.core]\npath = \"crates/core\"\n")
	got = Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/core/src/lib.rs"})
	if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"app", "core"}) {
		t.Fatalf("patch subtable: got %+v", got)
	}
	// dotted key in [workspace.dependencies]
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n[workspace.dependencies]\nshared.path = \"crates/core\"\n")
	writeFile(t, root, "crates/app/Cargo.toml", cargoPkgToml("app", "[dependencies]\nshared = { workspace = true }\n"))
	got = Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/core/src/lib.rs"})
	if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"app", "core"}) {
		t.Fatalf("dotted ws dep: got %+v", got)
	}
}

func TestCargoAuditUnparsedPatchForcesFullSuite(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n[patch]\nbad = 1\n")
	writeFile(t, root, "crates/core/Cargo.toml", cargoPkgToml("core", ""))
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/core/src/lib.rs"})
	if !got.FullSuite || got.FullSuiteReason != "unparsed [patch] section in Cargo.toml" {
		t.Fatalf("got %+v", got)
	}
}

func TestCargoAuditDocReferencedByIncludeStr(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/api\"]\n")
	writeFile(t, root, "crates/api/Cargo.toml", cargoPkgToml("api", ""))
	writeFile(t, root, "crates/api/src/lib.rs", "pub const S: &str = include_str!(\"../../../docs/schema.md\");\n")
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"docs/schema.md"})
	if !got.FullSuite || got.FullSuiteReason != "shared file changed: docs/schema.md" {
		t.Fatalf("referenced doc: got %+v", got)
	}
	for _, f := range []string{"README.md", "docs/other.md"} {
		if got := Resolve(root, config.StackRust, cargoAuditCheck, []string{f}); !got.Skip {
			t.Fatalf("%s unreferenced should skip: %+v", f, got)
		}
	}
}

func TestCargoAuditRenamedDepPatchMatchesPackage(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n[patch.crates-io]\ncore = { path = \"crates/core\" }\n")
	writeFile(t, root, "crates/core/Cargo.toml", cargoPkgToml("core", ""))
	writeFile(t, root, "crates/app/Cargo.toml", cargoPkgToml("app", "[dependencies]\nmycore = { package = \"core\", version = \"0.1\" }\n"))
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/core/src/lib.rs"})
	if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"app", "core"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestCargoAuditQuotedDottedWorkspaceDeps(t *testing.T) {
	for _, key := range []string{`"shared".path`, `'shared'.path`} {
		root := t.TempDir()
		writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/*\"]\n[workspace.dependencies]\n"+key+" = \"crates/core\"\n")
		writeFile(t, root, "crates/core/Cargo.toml", cargoPkgToml("core", ""))
		writeFile(t, root, "crates/app/Cargo.toml", cargoPkgToml("app", "[dependencies]\nshared = { workspace = true }\n"))
		got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/core/src/lib.rs"})
		if got.FullSuite || !reflect.DeepEqual(got.TargetPackages, []string{"app", "core"}) {
			t.Fatalf("%s: got %+v", key, got)
		}
	}
}

func TestCargoAuditGlobTooDeepForcesFullSuite(t *testing.T) {
	old := cargoGlobMaxDepth
	cargoGlobMaxDepth = 2
	defer func() { cargoGlobMaxDepth = old }()
	root := t.TempDir()
	writeFile(t, root, "Cargo.toml", "[workspace]\nmembers = [\"crates/**\"]\n")
	writeFile(t, root, "crates/a/b/c/Cargo.toml", cargoPkgToml("deep", ""))
	writeFile(t, root, "crates/x/Cargo.toml", cargoPkgToml("x", ""))
	got := Resolve(root, config.StackRust, cargoAuditCheck, []string{"crates/x/src/lib.rs"})
	if !got.FullSuite || got.FullSuiteReason != "workspace glob too deep" {
		t.Fatalf("got %+v", got)
	}
}
