package diff

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestNodeAuditRelatedCommandMixedChanges(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/app/package.json", `{"name":"@repo/app","dependencies":{"@repo/lib":"*"}}`)
	writeTestFile(t, root, "packages/lib/package.json", `{"name":"@repo/lib"}`)
	writeTestFile(t, root, "packages/lib/src/index.ts", "export const value = 1;")
	writeTestFile(t, root, "shared/value.ts", "export const local = 1;")
	writeTestFile(t, root, "packages/app/src/app.ts", "export { local } from '../../../shared/value';")
	for _, command := range []string{"vitest related {{files}}", "jest --findRelatedTests {{files}}"} {
		for _, tc := range []struct {
			name, dependency string
			changed, deleted []string
		}{
			{"dependency", "@repo/lib", []string{"packages/lib/src/index.ts"}, nil},
			{"deleted dependency", "@repo/lib", nil, []string{"packages/lib/src/old.ts"}},
			{"external seed", "@repo/app", []string{"shared/value.ts"}, nil},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				check := workspaceCheck("packages/app", config.KindTest, config.ScopeChangedFiles)
				check.Command = command
				changed := append([]string{"packages/app/src/app.ts"}, tc.changed...)
				got := ResolveWithDeleted(root, config.StackNode, check, changed, tc.deleted)
				if got.Skip || !got.FullSuite || got.FullSuiteReason != "workspace dependency changed: "+tc.dependency+" (related-tests command)" {
					t.Fatalf("expected a full related-tests run, got %+v", got)
				}
			})
		}
	}
}

func TestNodeAuditDeletedLocalSource(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/app/package.json", `{"name":"@repo/app"}`)
	writeTestFile(t, root, "packages/app/src/old.ts", "export const old = 1;")
	writeTestFile(t, root, "packages/app/src/app.test.ts", "import { old } from './old';")
	deleted := "packages/app/src/old.ts"
	if err := os.Remove(filepath.Join(root, deleted)); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{config.ScopeMappedTests, config.ScopeChangedFiles} {
		t.Run(scope, func(t *testing.T) {
			check := workspaceCheck("packages/app", config.KindTest, scope)
			got := ResolveWithDeleted(root, config.StackNode, check, nil, []string{deleted})
			if got.Skip || (!got.FullSuite && !slices.Contains(got.MatchedFiles, "src/app.test.ts")) {
				t.Fatalf("deleted source must still run its importer test, got %+v", got)
			}
		})
	}
}

func TestNodeAuditDependencyNonTestImporters(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		transitive, directTest, setupTest bool
	}{
		{name: "implicit setup"},
		{name: "implicit setup alongside a direct test", directTest: true},
		{name: "global setup also imported by a test", setupTest: true},
		{name: "transitive test importer", transitive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
			writeTestFile(t, root, "packages/app/package.json", `{"name":"@repo/app","dependencies":{"@repo/lib":"*"}}`)
			writeTestFile(t, root, "packages/lib/package.json", `{"name":"@repo/lib","main":"./src/index.ts"}`)
			writeTestFile(t, root, "packages/lib/src/index.ts", "export const value = 1;")
			if tc.transitive {
				writeTestFile(t, root, "packages/app/src/lib/x.ts", "export { value } from '@repo/lib';")
				writeTestFile(t, root, "packages/app/src/app.ts", "export { value } from './lib/x';")
				writeTestFile(t, root, "packages/app/src/app.test.ts", "import { value } from './app';")
			} else {
				writeTestFile(t, root, "packages/app/vitest.config.ts", "export default {test: {setupFiles: ['./vitest.setup.ts']}};")
				writeTestFile(t, root, "packages/app/vitest.setup.ts", "import '@repo/lib';")
				writeTestFile(t, root, "packages/app/src/app.test.ts", "import { test } from 'vitest';\ntest('works', () => {});")
				if tc.directTest {
					writeTestFile(t, root, "packages/app/src/direct.test.ts", "import { value } from '@repo/lib';")
				}
				if tc.setupTest {
					writeTestFile(t, root, "packages/app/src/direct.test.ts", "import '../vitest.setup';")
				}
			}
			check := workspaceCheck("packages/app", config.KindTest, config.ScopeMappedTests)
			got := Resolve(root, config.StackNode, check, []string{"packages/lib/src/index.ts"})
			if tc.transitive {
				if got.Skip || got.FullSuite || !slices.Equal(got.TargetTests, []string{"src/app.test.ts"}) {
					t.Fatalf("expected only the transitive test importer, got %+v", got)
				}
			} else {
				reason := "workspace dependency changed: @repo/lib (no test importers found)"
				if tc.directTest || tc.setupTest {
					reason = "workspace dependency changed: @repo/lib (test setup/config importer)"
				}
				if got.Skip || !got.FullSuite || got.FullSuiteReason != reason {
					t.Fatalf("global setup must trigger the full suite, got %+v", got)
				}
			}
		})
	}
}

func TestNodeAuditCrossPackagePathAlias(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/app/package.json", `{"name":"@repo/app","dependencies":{"@repo/ui":"*"}}`)
	writeTestFile(t, root, "packages/app/tsconfig.json", `{"compilerOptions":{"paths":{"@ui":["../ui/src/index.ts"]}}}`)
	writeTestFile(t, root, "packages/app/src/view.test.ts", "import { Button } from '@ui';")
	writeTestFile(t, root, "packages/ui/package.json", `{"name":"@repo/ui","dependencies":{"@repo/core":"*"}}`)
	writeTestFile(t, root, "packages/ui/src/index.ts", "export { Button } from './button';")
	writeTestFile(t, root, "packages/ui/src/button.ts", "export const Button = () => 'button';")
	writeTestFile(t, root, "packages/core/package.json", `{"name":"@repo/core"}`)
	writeTestFile(t, root, "packages/core/src/theme.ts", "export const theme = 'dark';")
	for _, changed := range []string{"packages/ui/src/button.ts", "packages/core/src/theme.ts"} {
		t.Run(changed, func(t *testing.T) {
			check := workspaceCheck("packages/app", config.KindTest, config.ScopeMappedTests)
			got := Resolve(root, config.StackNode, check, []string{changed})
			if got.Skip || got.FullSuite || !slices.Equal(got.TargetTests, []string{"src/view.test.ts"}) {
				t.Fatalf("expected the cross-package alias importer, got %+v", got)
			}
		})
	}
	t.Run("alias without a manifest dependency", func(t *testing.T) {
		writeTestFile(t, root, "packages/app/package.json", `{"name":"@repo/app"}`)
		check := workspaceCheck("packages/app", config.KindTest, config.ScopeMappedTests)
		got := Resolve(root, config.StackNode, check, []string{"packages/ui/src/button.ts"})
		if got.Skip || got.FullSuite || !slices.Equal(got.TargetTests, []string{"src/view.test.ts"}) {
			t.Fatalf("expected the cross-package alias importer without a manifest edge, got %+v", got)
		}
	})
}
