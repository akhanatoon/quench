package config

import "testing"

func TestDetectJSWorkspaceRootVitestOnlyOneNodeTestCheck(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"package.json":            `{"name":"mono","private":true,"workspaces":["packages/*"],"devDependencies":{"vitest":"^2"}}`,
		"pnpm-lock.yaml":          "",
		"vitest.config.ts":        "export default {}\n",
		"packages/a/package.json": `{"name":"a","scripts":{"test":"vitest"}}`,
		"packages/b/package.json": `{"name":"b","scripts":{"test":"vitest"}}`,
		"packages/c/package.json": `{"name":"c","scripts":{"test":"vitest"}}`,
	})
	cfg, err := DetectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	tests := 0
	for _, c := range cfg.Checks {
		if c.Kind == KindTest && c.Stack == StackNode {
			tests++
			if c.Command != "pnpm exec vitest related --run {{files}}" || c.Scope != ScopeChangedFiles || c.WorkingDir != "" {
				t.Fatalf("unexpected root test check: %+v", c)
			}
		}
	}
	if tests != 1 {
		t.Fatalf("expected exactly 1 node test check, got %d: %+v", tests, cfg.Checks)
	}
}

func TestDetectJSWorkspaceRootRunnerKeepsOtherStacks(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"package.json":            `{"name":"mono","workspaces":["packages/*"],"devDependencies":{"jest":"^29"}}`,
		"packages/a/package.json": `{"name":"a","devDependencies":{"jest":"^29"}}`,
		"packages/g/go.mod":       "module example.com/g\n\ngo 1.23\n",
	})
	cfg, err := DetectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	var goChecks, nodeTests int
	for _, c := range cfg.Checks {
		if c.Stack == StackGo {
			goChecks++
		}
		if c.Stack == StackNode && c.Kind == KindTest {
			nodeTests++
		}
	}
	if goChecks == 0 || nodeTests != 1 {
		t.Fatalf("go=%d nodeTests=%d: %+v", goChecks, nodeTests, cfg.Checks)
	}
}

func TestDetectJSWorkspaceWithoutRootRunnerKeepsPerPackage(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"package.json":            `{"name":"mono","workspaces":["packages/*"]}`,
		"packages/a/package.json": `{"name":"a","scripts":{"test":"mocha"}}`,
		"packages/b/package.json": `{"name":"b","scripts":{"test":"mocha"}}`,
	})
	cfg, err := DetectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	perPkg := 0
	for _, c := range cfg.Checks {
		if c.WorkingDir != "" && c.Kind == KindTest {
			perPkg++
		}
	}
	if perPkg != 2 {
		t.Fatalf("expected per-package checks kept, got %d: %+v", perPkg, cfg.Checks)
	}
}

func TestDetectJSWorkspaceRootRunnerKeepsNonTestChecksAndDivergentPackages(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"package.json":                  `{"name":"mono","workspaces":["packages/*"],"devDependencies":{"vitest":"^2"}}`,
		"vitest.config.ts":              "export default {}\n",
		"packages/plain/package.json":   `{"name":"plain","devDependencies":{"vitest":"^2"}}`,
		"packages/lint/package.json":    `{"name":"lint","devDependencies":{"vitest":"^2","eslint":"^9","typescript":"^5"}}`,
		"packages/lint/tsconfig.json":   "{}",
		"packages/jestpkg/package.json": `{"name":"jestpkg","devDependencies":{"jest":"^29"}}`,
		"packages/own/package.json":     `{"name":"own","devDependencies":{"vitest":"^2"}}`,
		"packages/own/vitest.config.ts": "export default {}\n",
	})
	cfg, err := DetectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	has := func(name string) bool {
		for _, c := range cfg.Checks {
			if c.Name == name {
				return true
			}
		}
		return false
	}
	for _, n := range []string{"packages-plain-test", "packages-lint-test"} {
		if has(n) {
			t.Fatalf("%s should be dropped (covered by root runner)", n)
		}
	}
	for _, n := range []string{"packages-lint-typecheck", "packages-lint-lint", "packages-jestpkg-test", "packages-own-test"} {
		if !has(n) {
			t.Fatalf("expected %s kept: %+v", n, cfg.Checks)
		}
	}
}
