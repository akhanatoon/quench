package diff

import (
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestAuditRootWorkspaceDependency(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"name":"root-app","workspaces":["packages/*"],"dependencies":{"@repo/lib":"workspace:*"}}`)
	writeTestFile(t, root, "packages/lib/package.json", `{"name":"@repo/lib"}`)
	writeTestFile(t, root, "packages/lib/src/index.ts", `export const value = 1`)
	ws := loadJSWorkspace(root)
	if owner := ws.packageOf("packages/lib/src/index.ts"); owner == nil || owner.Dir != "packages/lib" {
		t.Fatalf("nested files must belong to the most specific package, got %+v", owner)
	}
	check := workspaceCheck("", config.KindTypecheck, config.ScopeProject)
	got := Resolve(root, config.StackNode, check, []string{"packages/lib/src/index.ts"})
	if got.Skip || !got.FullSuite || got.FullSuiteReason != "workspace dependency changed: @repo/lib" {
		t.Fatalf("root dependency must trigger full suite: %+v", got)
	}
}

func TestAuditLintWorkspaceDependency(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "package.json", `{"workspaces":["packages/*"]}`)
	writeTestFile(t, root, "packages/app/package.json", `{"name":"app","dependencies":{"@repo/lib":"workspace:*"}}`)
	writeTestFile(t, root, "packages/lib/package.json", `{"name":"@repo/lib"}`)
	writeTestFile(t, root, "packages/lib/src/index.ts", `export const value = 1`)
	for _, tc := range []struct {
		name, setting string
		skip          bool
	}{{"default", "", false}, {"opt out", "    skip_on_dependency_change: true\n", true}} {
		t.Run(tc.name, func(t *testing.T) {
			writeTestFile(t, root, "quench.yaml", `stack: node
checks:
  - name: lint
    kind: lint
    command: eslint {{files}}
    working_dir: packages/app
    scope: changed_files
    extensions: [".ts"]
`+tc.setting)
			cfg, _, err := config.Load(root)
			if err != nil {
				t.Fatal(err)
			}
			got := Resolve(root, config.StackNode, cfg.Checks[0], []string{"packages/lib/src/index.ts"})
			if tc.skip {
				if !got.Skip {
					t.Fatalf("expected opt-out skip: %+v", got)
				}
			} else if got.Skip || !got.FullSuite || got.FullSuiteReason != "workspace dependency changed: @repo/lib" {
				t.Fatalf("expected full lint suite: %+v", got)
			}
		})
	}
}
