package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func checkByName(t *testing.T, cfg *Config, name string) CheckConfig {
	t.Helper()
	for _, c := range cfg.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, cfg.Checks)
	return CheckConfig{}
}

func TestDetectConfigReturnsErrorWhenNoManifestExists(t *testing.T) {
	_, err := DetectConfig(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "could not auto-detect stack") {
		t.Fatalf("expected auto-detect error, got %v", err)
	}
}

func TestDetectGoUsesDefaultImageAndTimeouts(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module x\n"})
	cfg, err := DetectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stack != StackGo || cfg.Mode != ModeDocker || cfg.Sandbox.Image != "golang:1.24-alpine" {
		t.Fatalf("unexpected go config: %+v", cfg)
	}
	if got := checkByName(t, cfg, "vet").Timeout; got != "45s" {
		t.Fatalf("vet timeout = %s", got)
	}
	if got := checkByName(t, cfg, "test").Timeout; got != "120s" {
		t.Fatalf("test timeout = %s", got)
	}
	if err := Validate(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestDetectGoReadsVersionFromGoMod(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module x\n\ngo 1.22\n"})
	// the go directive is a minimum: never pick an image below the default
	if got := detectGo(dir).Sandbox.Image; got != "golang:1.24-alpine" {
		t.Fatalf("image = %s", got)
	}
}

func TestDetectGoImageIsMaxOfDirectiveToolchainAndDefault(t *testing.T) {
	cases := [][2]string{
		{"module x\n\ngo 1.15\n", "golang:1.24-alpine"},
		{"module x\n\ngo 1.25\n", "golang:1.25-alpine"},
		{"module x\n\ngo 1.21\n\ntoolchain go1.26.1\n", "golang:1.26-alpine"},
		{"module x\n\ngo 1.25\n\ntoolchain go1.23.2\n", "golang:1.25-alpine"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"go.mod": c[0]})
		if got := detectGo(dir).Sandbox.Image; got != c[1] {
			t.Errorf("%q: image = %s, want %s", c[0], got, c[1])
		}
	}
}

func TestDetectGoAddsGolangciLintCheckFirstWhenConfigPresent(t *testing.T) {
	for _, name := range []string{".golangci.yml", ".golangci.yaml"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"go.mod": "module x\n", name: ""})
			cfg := detectGo(dir)
			if len(cfg.Checks) != 3 || cfg.Checks[0].Name != "lint" || cfg.Checks[0].Timeout != "60s" {
				t.Fatalf("unexpected checks: %+v", cfg.Checks)
			}
		})
	}
}

func TestDetectNodeDefaultsToNode22AndNpx(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"package.json": `{"devDependencies":{"eslint":"9"}}`})
	cfg := detectNode(dir)
	if cfg.Sandbox.Image != "node:22-alpine" {
		t.Fatalf("image = %s", cfg.Sandbox.Image)
	}
	lint := checkByName(t, cfg, "lint")
	if lint.Command != "npx --no-install eslint {{files}}" || lint.Timeout != "45s" {
		t.Fatalf("unexpected lint: %+v", lint)
	}
}

func TestDetectNodeVersionPrecedenceNvmrcOverEngines(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"package.json": `{"engines":{"node":">=18"},"dependencies":{"x":"1"}}`,
		".nvmrc":       "v20.1.0\n",
	})
	if got := detectNode(dir).Sandbox.Image; got != "node:20-alpine" {
		t.Fatalf("image = %s", got)
	}
}

func TestDetectNodeUsesEnginesWhenNoVersionFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"package.json": `{"engines":{"node":">=18"},"dependencies":{"x":"1"}}`})
	if got := detectNode(dir).Sandbox.Image; got != "node:18-alpine" {
		t.Fatalf("image = %s", got)
	}
}

func TestDetectNodePicksRunnerFromLockfile(t *testing.T) {
	for lock, prefix := range map[string]string{
		"pnpm-lock.yaml": "pnpm exec",
		"yarn.lock":      "yarn",
		"bun.lockb":      "bunx",
		"bun.lock":       "bunx",
	} {
		t.Run(lock, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"package.json": `{"devDependencies":{"typescript":"5"}}`,
				lock:           "",
			})
			tc := checkByName(t, detectNode(dir), "typecheck")
			if tc.Command != prefix+" tsc --noEmit" || tc.Timeout != "90s" {
				t.Fatalf("unexpected typecheck: %+v", tc)
			}
		})
	}
}

func TestDetectNodeTestRunnerSelection(t *testing.T) {
	cases := []struct {
		name, pkg string
		wantCmd   string
		wantScope string
	}{
		{"jest", `{"devDependencies":{"jest":"29"}}`, "npx --no-install jest --findRelatedTests {{files}} --passWithNoTests", ScopeChangedFiles},
		{"vitest wins over jest", `{"devDependencies":{"jest":"29","vitest":"1"}}`, "npx --no-install vitest related --run {{files}}", ScopeChangedFiles},
		{"custom npm test script", `{"scripts":{"test":"mocha"},"dependencies":{"mocha":"1"}}`, "npm test", ScopeProject},
		{"placeholder test script falls back to npm test", `{"scripts":{"test":"echo no test specified"},"dependencies":{"x":"1"}}`, "npm test", ScopeProject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"package.json": tc.pkg})
			got := checkByName(t, detectNode(dir), "test")
			if got.Command != tc.wantCmd || string(got.Scope) != tc.wantScope {
				t.Fatalf("unexpected test check: %+v", got)
			}
		})
	}
}

func TestDetectNodeAddsTypecheckWhenTsconfigPresent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"package.json": `{"dependencies":{"x":"1"}}`, "tsconfig.json": "{}"})
	checkByName(t, detectNode(dir), "typecheck")
}

func TestDetectPythonDefaultsAndMypy(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"requirements.txt": "pytest\n"})
	cfg := detectPython(dir)
	if cfg.Sandbox.Image != "python:3.12-slim" {
		t.Fatalf("image = %s", cfg.Sandbox.Image)
	}
	if len(cfg.Checks) != 2 || cfg.Checks[0].Name != "lint" || cfg.Checks[0].Timeout != "30s" {
		t.Fatalf("unexpected checks: %+v", cfg.Checks)
	}
	if got := checkByName(t, cfg, "test"); got.Scope != ScopeMappedTests || got.Timeout != "90s" {
		t.Fatalf("unexpected test check: %+v", got)
	}

	writeFiles(t, dir, map[string]string{"mypy.ini": ""})
	if mypy := checkByName(t, detectPython(dir), "typecheck"); mypy.Timeout != "60s" {
		t.Fatalf("unexpected mypy: %+v", mypy)
	}
}

func TestDetectPythonVersionFilePrecedesPyproject(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".python-version": "3.10.4\n",
		"pyproject.toml":  "[project]\nrequires-python = \">=3.9\"\n",
	})
	if got := detectPython(dir).Sandbox.Image; got != "python:3.10-slim" {
		t.Fatalf("image = %s", got)
	}
}

func TestDetectPythonReadsRequiresPythonFromPyproject(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.11\"\n[tool.mypy]\n"})
	cfg := detectPython(dir)
	if cfg.Sandbox.Image != "python:3.11-slim" {
		t.Fatalf("image = %s", cfg.Sandbox.Image)
	}
	checkByName(t, cfg, "typecheck")
}

func TestDetectRustSingleCrateTimeoutsAndImage(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Cargo.toml": "[package]\nname='a'\nrust-version = \"1.80\"\n"})
	cfg := detectRust(dir)
	if cfg.Sandbox.Image != "rust:1.80-slim" {
		t.Fatalf("image = %s", cfg.Sandbox.Image)
	}
	if checkByName(t, cfg, "check").Timeout != "120s" || checkByName(t, cfg, "test").Timeout != "180s" {
		t.Fatalf("unexpected timeouts: %+v", cfg.Checks)
	}
}

func TestDetectWorkspacesPrefersGoOverOtherManifestsInSameDir(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module x\n", "Cargo.toml": "[package]\n", "package.json": "{}", "pyproject.toml": "",
	})
	ws := DetectWorkspaces(dir)
	if len(ws) != 1 || ws[0].RelDir != "" || ws[0].Config.Stack != StackGo {
		t.Fatalf("unexpected workspaces: %+v", ws)
	}
}

func TestDetectWorkspacesPrefersRustOverNode(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Cargo.toml": "[package]\n", "package.json": "{}"})
	if got := DetectWorkspaces(dir)[0].Config.Stack; got != StackRust {
		t.Fatalf("got %s", got)
	}
}

func TestDetectWorkspacesPrefersNodeOverPython(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"package.json": "{}", "requirements.txt": ""})
	if got := DetectWorkspaces(dir)[0].Config.Stack; got != StackNode {
		t.Fatalf("got %s", got)
	}
}

func TestDetectWorkspacesFindsNestedContainerDirsInSortedOrder(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"apps/web/package.json":       "{}",
		"apps/api/go.mod":             "module api\n",
		"services/worker/Cargo.toml":  "[package]\n",
		"packages/lib/pyproject.toml": "",
		"apps/.hidden/go.mod":         "module h\n",
		"apps/empty/README.md":        "",
	})
	var rels []string
	for _, w := range DetectWorkspaces(dir) {
		rels = append(rels, w.RelDir)
	}
	want := "apps/api,apps/web,services/worker,packages/lib"
	if strings.Join(rels, ",") != want {
		t.Fatalf("rel dirs = %v, want %s", rels, want)
	}
}

func TestDetectWorkspacesFindsDirectSubprojectNames(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"backend/go.mod": "module b\n", "frontend/package.json": "{}"})
	ws := DetectWorkspaces(dir)
	if len(ws) != 2 || ws[0].RelDir != "backend" || ws[1].RelDir != "frontend" {
		t.Fatalf("unexpected workspaces: %+v", ws)
	}
}

func relDirSet(dir string) map[string]bool {
	got := map[string]bool{}
	for _, w := range DetectWorkspaces(dir) {
		got[w.RelDir] = true
	}
	return got
}

func TestDetectWorkspacesExpandsPnpmWorkspaceGlobs(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"package.json":            "{}",
		"pnpm-workspace.yaml":     "packages:\n  - \"tools/*\"\n",
		"tools/lint/package.json": "{}",
		"tools/fmt/package.json":  "{}",
	})
	got := relDirSet(dir)
	for _, want := range []string{"", "tools/lint", "tools/fmt"} {
		if !got[want] {
			t.Fatalf("missing workspace %q in %v", want, got)
		}
	}
}

func TestDetectWorkspacesExpandsNpmWorkspaceGlobs(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"package.json":        `{"workspaces":["libs/*"]}`,
		"libs/a/package.json": "{}",
	})
	got := relDirSet(dir)
	if !got["libs/a"] || !got[""] {
		t.Fatalf("unexpected workspaces: %v", got)
	}
}

func TestDetectConfigMergesMonorepoChecksWithPrefixAndWorkingDir(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"apps/api/go.mod":       "module api\n",
		"apps/web/package.json": `{"devDependencies":{"jest":"29"}}`,
	})
	cfg, err := DetectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stack != StackPolyglot || cfg.Mode != ModeDocker || cfg.Sandbox.IdleTimeout != "30m" {
		t.Fatalf("unexpected merged config: %+v", cfg)
	}
	vet := checkByName(t, cfg, "apps-api-vet")
	if vet.WorkingDir != "apps/api" || vet.Stack != StackGo || vet.Image != "golang:1.24-alpine" {
		t.Fatalf("unexpected merged vet: %+v", vet)
	}
	if checkByName(t, cfg, "apps-web-test").WorkingDir != "apps/web" {
		t.Fatal("web test missing working dir")
	}
	if cfg.Sandbox.Image != "golang:1.24-alpine" {
		t.Fatalf("primary image = %s", cfg.Sandbox.Image)
	}
}

func TestDetectConfigKeepsSingleStackAndDeduplicatesCachePaths(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"apps/a/go.mod": "module a\n", "apps/b/go.mod": "module b\n"})
	cfg, err := DetectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stack != StackGo {
		t.Fatalf("same-stack monorepo should stay %s, got %s", StackGo, cfg.Stack)
	}
	if len(cfg.Sandbox.CachePaths) != 2 {
		t.Fatalf("cache paths = %v", cfg.Sandbox.CachePaths)
	}
}

func TestDetectWorkspacesGoWorkWithoutRootModCoversEveryUseModule(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.work":           "go 1.23\nuse (\n\t./api\n\t./cmd/config\n\t./kustomize // c\n\t./kyaml\n)\n",
		"api/go.mod":        "module example.com/api\n\ngo 1.23\n",
		"cmd/config/go.mod": "module example.com/cmd/config\n\ngo 1.23\n",
		"kustomize/go.mod":  "module example.com/kustomize\n\ngo 1.23\n",
		"kyaml/go.mod":      "module example.com/kyaml\n\ngo 1.23\n",
	})
	cfg, err := DetectConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, c := range cfg.Checks {
		have[c.WorkingDir+"|"+c.Name] = true
	}
	for _, dir := range []string{"api", "cmd/config", "kustomize", "kyaml"} {
		if !have[dir+"|"+strings.ReplaceAll(dir, "/", "-")+"-test"] {
			t.Errorf("missing test check for %s: %v", dir, have)
		}
	}
}
