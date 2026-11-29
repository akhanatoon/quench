package diff

import (
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func rootScopeFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"name":"root-app","workspaces":["packages/*"],"devDependencies":{"eslint":"1"}}`)
	writeTestFile(t, root, "packages/lib/package.json", `{"name":"lib"}`)
	writeTestFile(t, root, "packages/lib/src/index.ts", `export const v = 1`)
	writeTestFile(t, root, "packages/lib/src/index.test.ts", `import { v } from "./index"; test("v", () => v)`)
	return root
}

func TestRootCheckSeesNestedPackageChanges(t *testing.T) {
	root := rootScopeFixture(t)
	for _, command := range []string{"eslint {{files}}", "vitest run {{files}}", "vitest related {{files}}"} {
		t.Run(command, func(t *testing.T) {
			check := config.CheckConfig{Name: "root", Kind: config.KindTest, Stack: config.StackNode,
				Command: command, Scope: config.ScopeChangedFiles, Extensions: []string{".ts"}}
			got := Resolve(root, config.StackNode, check, []string{"packages/lib/src/index.ts"})
			if got.Skip {
				t.Fatalf("root check must not skip nested package change: %+v", got)
			}
			if !got.FullSuite {
				found := false
				for _, f := range got.MatchedFiles {
					found = found || f == "packages/lib/src/index.ts"
				}
				if !found {
					t.Fatalf("root check must include changed file or be full suite: %+v", got)
				}
			}
		})
	}
}

func TestRootCheckNestedCriticalFileTriggersFullSuite(t *testing.T) {
	root := rootScopeFixture(t)
	writeTestFile(t, root, "packages/lib/package.json", `{"name":"lib","version":"2"}`)
	check := config.CheckConfig{Name: "root", Kind: config.KindTest, Stack: config.StackNode,
		Command: "vitest run {{files}}", Scope: config.ScopeChangedFiles, Extensions: []string{".ts"}}
	got := Resolve(root, config.StackNode, check, []string{"packages/lib/package.json"})
	if got.Skip || !got.FullSuite {
		t.Fatalf("nested package.json must trigger root full suite: %+v", got)
	}
}

func TestDependencyNarrowingSetupHeuristic(t *testing.T) {
	for _, name := range []string{"globalSetup.mjs", "test-env.cts", "testEnv.tsx", "vitest.workspace.ts", "playwright.config.ts", "setup.mts", "jest.setup.cjs"} {
		if !isJSTestSetup("pkg/" + name) {
			t.Errorf("%s must be treated as test setup", name)
		}
	}
	if isJSTestSetup("pkg/src/index.ts") {
		t.Error("plain source is not setup")
	}
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/lib/package.json", `{"name":"@repo/lib"}`)
	writeTestFile(t, root, "packages/lib/src/index.ts", `export const v = 1`)
	writeTestFile(t, root, "packages/app/package.json", `{"name":"app","dependencies":{"@repo/lib":"workspace:*"}}`)
	writeTestFile(t, root, "packages/app/globalSetup.mjs", `import "@repo/lib"`)
	writeTestFile(t, root, "packages/app/src/a.test.ts", `test("a",()=>{})`)
	check := workspaceCheck("packages/app", config.KindTest, config.ScopeMappedTests)
	got := Resolve(root, config.StackNode, check, []string{"packages/lib/src/index.ts"})
	if got.Skip || !got.FullSuite {
		t.Fatalf("setup importer must force full suite: %+v", got)
	}
}
