package diff

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/akhanatoon/quench/internal/config"
)

func TestWorkspaceFollowupCacheAndIdentity(t *testing.T) {
	root := workspaceFixture(t)
	first := loadJSWorkspace(root)
	if first == nil || loadJSWorkspace(root) != first {
		t.Fatal("unchanged workspace should reuse cache")
	}
	manifest := filepath.Join(root, "packages", "utils", "package.json")
	future := time.Now().Add(3 * time.Second)
	if err := os.Chtimes(manifest, future, future); err != nil {
		t.Fatal(err)
	}
	second := loadJSWorkspace(root)
	if second == nil || second == first {
		t.Fatal("manifest timestamp change did not invalidate cache")
	}
	for _, file := range []string{"package.json", "pnpm-workspace.yaml"} {
		manifest := filepath.Join(root, file)
		if err := os.Chtimes(manifest, future, future); err != nil {
			t.Fatal(err)
		}
		next := loadJSWorkspace(root)
		if next == second {
			t.Fatalf("%s timestamp change did not invalidate cache", file)
		}
		second = next
	}
	writeTestFile(t, root, "packages/aaa/package.json", `{"name":"duplicate"}`)
	writeTestFile(t, root, "packages/zzz/package.json", `{"name":"duplicate"}`)
	writeTestFile(t, root, "packages/unnamed/package.json", `{"dependencies":{"@fx/utils":"*"}}`)
	ws := loadJSWorkspace(root)
	if ws == second {
		t.Fatal("new package directories did not invalidate cache")
	}
	if p := ws.byName["duplicate"]; p == nil || p.Dir != "packages/aaa" {
		t.Fatalf("duplicate name: %+v", p)
	}
	p := ws.packageOf("packages/unnamed/src/a.ts")
	if p == nil || p.Dir != "packages/unnamed" || !slices.Contains(p.Deps, "@fx/utils") {
		t.Fatalf("unnamed package: %+v", p)
	}
	if ws.byName[""] != nil {
		t.Fatal("unnamed package must not appear in byName")
	}
	check := workspaceCheck("packages/unnamed", config.KindTypecheck, config.ScopeProject)
	if got := Resolve(root, config.StackNode, check, []string{"packages/utils/src/index.ts"}); got.Skip || !got.FullSuite {
		t.Fatalf("unnamed dependent must run: %+v", got)
	}
}

func TestWorkspaceFollowupRelatedCommands(t *testing.T) {
	root := workspaceFixture(t)
	for _, command := range []string{"vitest related {{files}}", "jest --findRelatedTests {{files}}"} {
		for _, changes := range [][]string{{"packages/utils/src/index.ts"}, {"packages/utils/src/index.ts", "apps/web/src/page.ts"}} {
			check := workspaceCheck("apps/web", config.KindTest, config.ScopeChangedFiles)
			check.Command = command
			got := Resolve(root, config.StackNode, check, changes)
			if got.Skip || !got.FullSuite || got.FullSuiteReason != "workspace dependency changed: @fx/utils (related-tests command)" {
				t.Errorf("%s %v: %+v", command, changes, got)
			}
		}
		check := workspaceCheck("apps/web", config.KindTest, config.ScopeChangedFiles)
		check.Command = command
		got := Resolve(root, config.StackNode, check, []string{"apps/web/src/page.ts"})
		if got.Skip || got.FullSuite || !slices.Contains(got.MatchedFiles, "src/page.ts") {
			t.Errorf("local %s: %+v", command, got)
		}
	}
	for _, kind := range []string{config.KindTypecheck, ""} {
		check := workspaceCheck("apps/web", kind, config.ScopeProject)
		got := Resolve(root, config.StackNode, check, []string{"packages/utils/src/index.ts"})
		if got.Skip || !got.FullSuite || got.FullSuiteReason != "workspace dependency changed: @fx/utils" {
			t.Errorf("kind %q: %+v", kind, got)
		}
	}
}

func TestWorkspaceFollowupExternalImport(t *testing.T) {
	root := workspaceFixture(t)
	writeTestFile(t, root, "shared/value.ts", "export const value = 1;")
	writeTestFile(t, root, "packages/utils/src/index.ts", "import { value } from '../../../shared/value';\nexport const label = () => value;")
	for _, tc := range []struct{ dir, kind, target string }{
		{"packages/utils", config.KindTest, "src/index.ts"},
		{"packages/ui", config.KindTest, "src/button.test.ts"},
		{"apps/web", config.KindTest, "src/page.test.ts"},
		{"apps/web", config.KindTypecheck, ""},
	} {
		got := Resolve(root, config.StackNode, workspaceCheck(tc.dir, tc.kind, config.ScopeChangedFiles), []string{"shared/value.ts"})
		if got.Skip || (tc.target != "" && !slices.Contains(got.MatchedFiles, tc.target)) || (tc.kind == config.KindTypecheck && !got.FullSuite) {
			t.Errorf("%s %s: %+v", tc.dir, tc.kind, got)
		}
	}
	writeTestFile(t, root, "shared/unused.ts", "export const unused = 1;")
	for _, dir := range []string{"packages/utils", "packages/ui", "apps/web"} {
		got := Resolve(root, config.StackNode, workspaceCheck(dir, config.KindTest, config.ScopeChangedFiles), []string{"shared/unused.ts"})
		if !got.Skip {
			t.Errorf("unimported %s: %+v", dir, got)
		}
	}
}

func TestWorkspaceFollowupDeletedExternalImport(t *testing.T) {
	for _, spec := range []string{"../../../shared/value", "../../../shared/value.js", "../../../shared/value.ts?raw", "../../../shared"} {
		t.Run(spec, func(t *testing.T) {
			root := workspaceFixture(t)
			deleted := "shared/value.ts"
			if spec == "../../../shared" {
				deleted = "shared/index.ts"
			}
			// A remaining extension must not hide the removed resolution target.
			writeTestFile(t, root, "shared/value.tsx", "export const value = 2;")
			writeTestFile(t, root, "shared/index.tsx", "export const value = 2;")
			writeTestFile(t, root, "packages/utils/src/index.ts", "export {value} from '"+spec+"';")
			for _, dir := range []string{"packages/utils", "packages/ui", "apps/web"} {
				got := ResolveWithDeleted(root, config.StackNode, workspaceCheck(dir, config.KindTest, config.ScopeChangedFiles), nil, []string{deleted})
				if got.Skip || len(got.MatchedFiles) == 0 {
					t.Fatalf("deleted shared source must reach %s: %+v", dir, got)
				}
			}
		})
	}
}

func TestWorkspaceFollowupSinglePackageExternalImport(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/only/package.json", `{"name":"only"}`)
	writeTestFile(t, root, "shared.ts", "export const value = 1;")
	writeTestFile(t, root, "packages/only/source.ts", "export {value} from '../../shared';")
	writeTestFile(t, root, "packages/only/source.test.ts", "import './source';")
	got := Resolve(root, config.StackNode, workspaceCheck("packages/only", config.KindTest, config.ScopeChangedFiles), []string{"shared.ts"})
	if got.Skip || !slices.Contains(got.MatchedFiles, "source.test.ts") {
		t.Fatalf("single workspace package must own shared-source importers: %+v", got)
	}
}
