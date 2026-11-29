package diff

import (
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestNodeRootToolConfigurationTriggersAllWorkspaceChecks(t *testing.T) {
	root := workspaceFixture(t)
	files := []string{"eslint.config.js", ".eslintrc", ".eslintrc.json", "vitest.workspace.ts", "vitest.config.ts", "jest.config.js", "turbo.json", "nx.json", ".npmrc", ".nvmrc", "tsconfig.json", "tsconfig.base.json", "babel.config.js"}
	for _, file := range files {
		for _, deleted := range []bool{false, true} {
			var changed, removed []string
			if deleted {
				removed = []string{file}
			} else {
				changed = []string{file}
			}
			for _, dir := range []string{"", "apps/web", "apps/admin"} {
				got := ResolveWithDeleted(root, config.StackNode, workspaceCheck(dir, config.KindTest, config.ScopeChangedFiles), changed, removed)
				if got.Skip || !got.FullSuite || !strings.Contains(got.FullSuiteReason, file) {
					t.Errorf("file=%s deleted=%v dir=%s: %+v", file, deleted, dir, got)
				}
			}
		}
	}
}

func TestNodeNestedToolConfigurationDoesNotTriggerOtherWorkspace(t *testing.T) {
	root := workspaceFixture(t)
	for _, file := range []string{"eslint.config.js", ".eslintrc", ".eslintrc.json", "vitest.workspace.ts", "vitest.config.ts", "jest.config.js", "turbo.json", "nx.json", ".npmrc", ".nvmrc", "tsconfig.json", "tsconfig.base.json", "babel.config.js"} {
		if ok, reason := CheckCriticalTrigger(config.StackNode, []string{file}); !ok || reason != file {
			t.Errorf("root %s: trigger=%v reason=%q", file, ok, reason)
		}
		if ok, _ := CheckCriticalTrigger(config.StackNode, []string{"apps/web/" + file}); ok {
			t.Errorf("nested %s triggered direct check", file)
		}
		if ok, _ := CheckCriticalTrigger(config.StackGo, []string{file}); ok {
			t.Errorf("Node configuration %s triggered Go", file)
		}
		for _, dir := range []string{"", "apps/web", "apps/admin"} {
			got := Resolve(root, config.StackNode, workspaceCheck(dir, config.KindTest, config.ScopeChangedFiles), []string{"apps/web/" + file})
			if got.FullSuite {
				t.Errorf("nested %s triggered dir %q: %+v", file, dir, got)
			}
		}
	}
	if ok, reason := CheckCriticalTrigger(config.StackGo, []string{"nested/go.mod"}); !ok || reason != "nested/go.mod" {
		t.Errorf("Go critical matching changed: trigger=%v reason=%q", ok, reason)
	}
}
