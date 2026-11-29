package diff

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestJSWorkspaceEntryAndDependencies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields map[string]any
		files  []string
		want   string
	}{
		{"exports conditions", map[string]any{"exports": map[string]any{".": map[string]string{"import": "missing.ts", "default": "default.ts", "require": "require.ts", "types": "types.ts"}}, "module": "module.ts"}, []string{"default.ts", "require.ts", "types.ts", "module.ts"}, "default.ts"},
		{"module", map[string]any{"module": "module.ts", "main": "main.js"}, []string{"module.ts", "main.js"}, "module.ts"},
		{"main", map[string]any{"module": "missing.ts", "main": "main.js"}, []string{"main.js", "src/index.ts"}, "main.js"},
		{"source index", nil, []string{"src/index.tsx", "src/index.mjs", "index.ts"}, "src/index.tsx"},
		{"index", nil, []string{"index.mjs", "src/index.mts"}, "index.mjs"},
		{"no entry", nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "package.json", `{"workspaces":["modules/**"]}`)
			fields := tc.fields
			if fields == nil {
				fields = map[string]any{}
			}
			fields["name"] = "a"
			for _, group := range []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
				fields[group] = map[string]string{"a": "workspace:*", "b": "any-version", "external": "*"}
			}
			data, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, root, "modules/a/package.json", string(data))
			writeTestFile(t, root, "modules/a/nested/package.json", `{"name":"b"}`)
			for _, file := range tc.files {
				writeTestFile(t, root, "modules/a/"+file, "export {};")
			}
			ws := loadJSWorkspace(root)
			if ws == nil {
				t.Fatal("workspace not loaded")
			}
			want := tc.want
			if want != "" {
				want = "modules/a/" + want
			}
			if got := ws.byName["a"].Entry; got != want {
				t.Fatalf("entry=%q want %q", got, want)
			}
			if got := ws.byName["a"].Deps; len(got) != 1 || got[0] != "b" {
				t.Fatalf("deps=%v want [b]", got)
			}
			if got := ws.packageOf("modules/a/nested/src/x.ts"); got == nil || got.Name != "b" {
				t.Fatalf("nested owner: %+v", got)
			}
			if got := ws.packageOf("modules/ab/x.ts"); got != nil {
				t.Fatalf("prefix boundary owner: %+v", got)
			}
			if got := resolveJSSpecifierWithPaths(root, "", "a", nil, ws); got != want {
				t.Fatalf("bare spec=%q want %q", got, want)
			}
		})
	}
}

func workspaceFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join("..", "..", "testdata", "node-pnpm-monorepo")
	if err := filepath.WalkDir(source, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		writeTestFile(t, root, filepath.ToSlash(rel), string(data))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return root
}

func workspaceCheck(dir, kind, scope string) config.CheckConfig {
	command := "vitest run {{files}}"
	if scope == config.ScopeMappedTests {
		command = "vitest run {{tests}}"
	}
	if kind == config.KindTypecheck {
		command = "tsc --noEmit"
	}
	return config.CheckConfig{Name: "verify", Kind: kind, Stack: config.StackNode,
		WorkingDir: dir, Command: command, Scope: scope, Extensions: []string{".ts", ".tsx", ".js"}}
}

func TestNodeWorkspaceDependencyAcceptance(t *testing.T) {
	root := workspaceFixture(t)
	changed := []string{"packages/utils/src/index.ts"}
	for _, scope := range []string{config.ScopeChangedFiles, config.ScopeMappedTests} {
		for _, tc := range []struct{ dir, target string }{
			{"packages/ui", "src/button.test.ts"}, {"apps/web", "src/page.test.ts"},
		} {
			t.Run(scope+"/"+tc.dir, func(t *testing.T) {
				res := Resolve(root, config.StackPolyglot, workspaceCheck(tc.dir, config.KindTest, scope), changed)
				if res.Skip || res.FullSuite || !slices.Contains(res.MatchedFiles, tc.target) || !strings.Contains(res.Command, tc.target) {
					t.Fatalf("expected targeted importer test %s, got %+v", tc.target, res)
				}
				for _, target := range res.MatchedFiles {
					if strings.HasPrefix(target, "../") {
						t.Fatalf("target escaped working dir: %q", target)
					}
				}
			})
		}
	}
	res := Resolve(root, config.StackNode, workspaceCheck("apps/web", config.KindTypecheck, config.ScopeProject), changed)
	if res.Skip || !res.FullSuite || res.FullSuiteReason != "workspace dependency changed: @fx/utils" {
		t.Fatalf("expected typecheck full suite with utils reason, got %+v", res)
	}
	for _, kind := range []string{config.KindTest, config.KindTypecheck} {
		res := Resolve(root, config.StackNode, workspaceCheck("apps/admin", kind, config.ScopeChangedFiles), changed)
		if !res.Skip {
			t.Fatalf("unrelated admin must skip: %+v", res)
		}
	}
}

func TestNodeWorkspaceAdminChangeIsIsolated(t *testing.T) {
	root := workspaceFixture(t)
	for _, dir := range []string{"apps/admin", "apps/web", "packages/ui", "packages/utils"} {
		for _, kind := range []string{config.KindTest, config.KindTypecheck} {
			res := Resolve(root, config.StackNode, workspaceCheck(dir, kind, config.ScopeChangedFiles), []string{"apps/admin/x.ts"})
			if res.Skip != (dir != "apps/admin") {
				t.Fatalf("%s %s: %+v", dir, kind, res)
			}
		}
	}
}

func TestNodeWorkspaceRootCriticalFiles(t *testing.T) {
	root := workspaceFixture(t)
	for _, file := range []string{"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "pnpm-workspace.yaml"} {
		for _, dir := range []string{"apps/web", "apps/admin", "packages/ui"} {
			for _, deleted := range []bool{false, true} {
				var changed, removed []string
				if deleted {
					removed = []string{file}
				} else {
					changed = []string{file}
				}
				res := ResolveWithDeleted(root, config.StackNode, workspaceCheck(dir, config.KindTest, config.ScopeChangedFiles), changed, removed)
				if res.Skip || !res.FullSuite || !strings.Contains(res.FullSuiteReason, file) {
					t.Fatalf("%s deleted=%v: %+v", file, deleted, res)
				}
			}
		}
	}
}

func TestNodeWorkspaceLegacyKindAndExplicitKind(t *testing.T) {
	root := workspaceFixture(t)
	check := workspaceCheck("apps/web", "", config.ScopeChangedFiles)
	check.Name = "unit-test"
	for _, changed := range [][]string{{"packages/utils/src/index.ts"}, {"apps/web/src/page.ts"}} {
		res := Resolve(root, config.StackNode, check, changed)
		if res.Skip || res.FullSuite || !slices.Contains(res.MatchedFiles, "src/page.test.ts") {
			t.Fatalf("legacy expansion: %+v", res)
		}
	}
	check.Kind = config.KindLint
	res := Resolve(root, config.StackNode, check, []string{"apps/web/src/page.ts"})
	if res.Skip || slices.Contains(res.MatchedFiles, "src/page.test.ts") {
		t.Fatalf("explicit lint overrides name: %+v", res)
	}
	check.SkipOnDependencyChange = true
	res = Resolve(root, config.StackNode, check, []string{"packages/utils/src/index.ts"})
	if !res.Skip || res.SkipReason != "only workspace dependencies changed" {
		t.Fatalf("dependency-only lint: %+v", res)
	}
}

func TestNodeWorkspaceFallbackDeletedAndMixedChanges(t *testing.T) {
	root := workspaceFixture(t)
	check := workspaceCheck("apps/web", config.KindTest, config.ScopeChangedFiles)
	res := ResolveWithDeleted(root, config.StackNode, check, nil, []string{"packages/utils/src/deleted.ts"})
	if res.Skip || res.FullSuite || !slices.Contains(res.MatchedFiles, "src/page.test.ts") {
		t.Fatalf("deleted dependency: %+v", res)
	}
	writeTestFile(t, root, "apps/web/src/unrelated.ts", "export const unrelated = true;")
	res = Resolve(root, config.StackNode, check, []string{"apps/web/src/unrelated.ts", "packages/utils/src/index.ts"})
	if res.Skip || res.FullSuite || !slices.Contains(res.MatchedFiles, "src/page.test.ts") || !slices.Contains(res.MatchedFiles, "src/unrelated.ts") {
		t.Fatalf("mixed changes: %+v", res)
	}
	res = ResolveWithDeleted(root, config.StackNode, check, []string{"apps/web/src/unrelated.ts"}, []string{"packages/utils/src/deleted.ts"})
	if res.Skip || res.FullSuite || !slices.Contains(res.MatchedFiles, "src/page.test.ts") || !slices.Contains(res.MatchedFiles, "src/unrelated.ts") {
		t.Fatalf("mixed local change and deleted dependency: %+v", res)
	}
	res = Resolve(root, config.StackNode, check, []string{"apps/web/notes.md", "packages/utils/src/index.ts"})
	if res.Skip || res.FullSuite || !slices.Contains(res.MatchedFiles, "src/page.test.ts") {
		t.Fatalf("local excluded extension must not hide dependency change: %+v", res)
	}
	if err := os.Remove(filepath.Join(root, "apps/web/src/page.ts")); err != nil {
		t.Fatal(err)
	}
	res = Resolve(root, config.StackNode, check, []string{"packages/utils/src/index.ts"})
	if res.Skip || !res.FullSuite || res.FullSuiteReason != "workspace dependency changed: @fx/utils (no test importers found)" {
		t.Fatalf("no importer fallback: %+v", res)
	}
	for _, tc := range []struct{ kind, scope string }{
		{config.KindBuild, config.ScopeChangedFiles}, {config.KindTypecheck, config.ScopeChangedFiles},
		{config.KindTest, config.ScopeProject}, {config.KindTest, config.ScopeChangedPackages},
	} {
		res := Resolve(root, config.StackNode, workspaceCheck("apps/web", tc.kind, tc.scope), []string{"packages/utils/src/index.ts"})
		if res.Skip || !res.FullSuite || res.FullSuiteReason != "workspace dependency changed: @fx/utils" {
			t.Fatalf("%+v: %+v", tc, res)
		}
	}
}
