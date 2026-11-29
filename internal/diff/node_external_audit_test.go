package diff

import (
	"slices"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestAuditExternalTransitiveCycle(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/a/package.json", `{"name":"a"}`)
	writeTestFile(t, root, "packages/a/src/main.ts", `import '../../../shared/middle';`)
	writeTestFile(t, root, "packages/a/src/main.test.ts", `import './main';`)
	writeTestFile(t, root, "shared/middle.ts", "import './leaf';\nimport './cycle';")
	writeTestFile(t, root, "shared/cycle.ts", `import './middle';`)
	writeTestFile(t, root, "shared/leaf.ts", `export const value = 1;`)
	check := workspaceCheck("packages/a", config.KindTest, config.ScopeChangedFiles)
	got := Resolve(root, config.StackNode, check, []string{"shared/leaf.ts"})
	if got.Skip || !slices.Contains(got.MatchedFiles, "src/main.test.ts") {
		t.Fatalf("transitive external import not found: %+v", got)
	}
}

func TestAuditExternalUnresolvedAssets(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	for _, pkg := range []string{"a", "b"} {
		writeTestFile(t, root, "packages/"+pkg+"/package.json", `{"name":"`+pkg+`"}`)
	}
	writeTestFile(t, root, "packages/a/src/main.ts", `import '../../../shared/helper';`)
	writeTestFile(t, root, "packages/b/src/main.ts", `import './local';`)
	writeTestFile(t, root, "shared/helper.ts", `export const x = 1;`)
	for _, file := range []string{"shared/schema.graphql", "shared/data.json", "shared/style.css", "shared/query.sql", "shared/config.yaml"} {
		writeTestFile(t, root, file, "data")
		a := Resolve(root, config.StackNode, workspaceCheck("packages/a", config.KindTest, config.ScopeChangedFiles), []string{file})
		if !a.FullSuite || a.FullSuiteReason != "shared file changed: "+file {
			t.Errorf("%s a: %+v", file, a)
		}
		b := Resolve(root, config.StackNode, workspaceCheck("packages/b", config.KindTest, config.ScopeChangedFiles), []string{file})
		if !b.Skip {
			t.Errorf("%s b: %+v", file, b)
		}
	}
	got := Resolve(root, config.StackNode, workspaceCheck("packages/a", config.KindTest, config.ScopeChangedFiles), []string{"README.md"})
	if !got.Skip {
		t.Errorf("root documentation: %+v", got)
	}
}

func TestAuditExternalResolvedAssetAvoidsFallback(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/a/package.json", `{"name":"a"}`)
	writeTestFile(t, root, "packages/a/src/main.ts", `import '../../../shared/data.json';`)
	writeTestFile(t, root, "shared/data.json", `{}`)
	ws := loadJSWorkspace(root)
	for _, files := range [][]string{{"shared/data.json"}, {"shared/missing.json"}} {
		if files[0] == "shared/missing.json" {
			writeTestFile(t, root, "packages/a/src/main.ts", `import '../../../shared/missing.json';`)
		}
		got := analyzeJSExternalChanges(root, ws, files).sharedFileReason(ws, "packages/a")
		if got != "" {
			t.Errorf("referenced %s should not trigger fallback: %q", files[0], got)
		}
	}
}

func TestAuditExternalAssetImporterAndOrphan(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/a/package.json", `{"name":"a"}`)
	writeTestFile(t, root, "packages/a/src/main.ts", `import '../../../shared/helper';`)
	writeTestFile(t, root, "shared/helper.ts", `export const x = 1;`)
	writeTestFile(t, root, "shared/orphan.ts", `import './asset.json';`)
	writeTestFile(t, root, "shared/asset.json", `{}`)
	ws := loadJSWorkspace(root)
	got := analyzeJSExternalChanges(root, ws, []string{"shared/asset.json"})
	if reason := got.sharedFileReason(ws, "packages/a/src"); reason != "shared file changed: shared/asset.json" {
		t.Errorf("orphan import must not suppress fallback: %q", reason)
	}
	writeTestFile(t, root, "packages/a/src/main.ts", `import '../../../shared/asset.json';`)
	got = analyzeJSExternalChanges(root, ws, []string{"shared/asset.json"})
	if !slices.Contains(got.seeds, "packages/a/src/main.ts") {
		t.Errorf("asset importer not seeded: %v", got.seeds)
	}
	if reason := got.sharedFileReason(ws, "packages/a"); reason != "" {
		t.Errorf("imported asset triggered fallback: %q", reason)
	}
}

func TestAuditExternalAssetAlias(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/a/package.json", `{"name":"a"}`)
	writeTestFile(t, root, "packages/a/tsconfig.json", `{"compilerOptions":{"baseUrl":".","paths":{"@shared/*":["../../shared/*"]}}}`)
	writeTestFile(t, root, "packages/a/src/main.ts", `import data from '@shared/asset.json'; import '../../../shared/helper';`)
	writeTestFile(t, root, "shared/helper.ts", `export const x = 1;`)
	writeTestFile(t, root, "shared/asset.json", `{}`)
	ws := loadJSWorkspace(root)
	got := analyzeJSExternalChanges(root, ws, []string{"shared/asset.json"})
	if !slices.Contains(got.seeds, "packages/a/src/main.ts") || got.sharedFileReason(ws, "packages/a") != "" {
		t.Fatalf("alias asset importer: %+v", got)
	}
}
