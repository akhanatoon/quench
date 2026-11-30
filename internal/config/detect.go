package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	goToolchainRe   = regexp.MustCompile(`(?m)^toolchain\s+go(1\.\d+)`)
	goVersionRe     = regexp.MustCompile(`(?m)^go\s+(1\.\d+)`)
	nodeMajorRe     = regexp.MustCompile(`(\d{2})`)
	pythonVersionRe = regexp.MustCompile(`(3\.\d{1,2})`)
	rustVersionRe   = regexp.MustCompile(`(?m)^rust-version\s*=\s*"(1\.\d+)`)
	rustWorkspaceRe = regexp.MustCompile(`(?m)^[\t ]*\[[\t ]*workspace[\t ]*\][\t ]*(?:#[^\r\n]*)?\r?$`)
)

// WorkspaceInfo describes a detected stack rooted at RelDir ("" for repository root).
type WorkspaceInfo struct {
	RelDir string
	Config *Config
}

// DetectConfig builds a zero-config profile by inspecting projectDir and common monorepo subdirectories.
func DetectConfig(projectDir string) (*Config, error) {
	workspaces := DetectWorkspaces(projectDir)
	if len(workspaces) == 0 {
		return nil, fmt.Errorf("could not auto-detect stack in %s (no go.mod, package.json, pyproject.toml, or Cargo.toml found; run 'quench init' or add quench.yaml)", projectDir)
	}
	if len(workspaces) == 1 && workspaces[0].RelDir == "" {
		return workspaces[0].Config, nil
	}

	// Merge multi-workspace / polyglot checks with explicit working_dir
	primary := workspaces[0].Config
	stackSet := make(map[StackType]bool)
	var mergedChecks []CheckConfig
	cacheSeen := make(map[string]bool)
	var mergedCache []string

	for _, ws := range workspaces {
		stackSet[ws.Config.Stack] = true
		for _, cp := range ws.Config.Sandbox.CachePaths {
			if !cacheSeen[cp] {
				cacheSeen[cp] = true
				mergedCache = append(mergedCache, cp)
			}
		}
		prefix := ""
		if ws.RelDir != "" {
			prefix = strings.ReplaceAll(ws.RelDir, "/", "-") + "-"
		}
		for _, ch := range ws.Config.Checks {
			ch.WorkingDir = ws.RelDir
			ch.Stack = ws.Config.Stack
			ch.Image = ws.Config.Sandbox.Image
			if prefix != "" {
				ch.Name = prefix + ch.Name
			}
			mergedChecks = append(mergedChecks, ch)
		}
	}

	stack := primary.Stack
	if len(stackSet) > 1 {
		stack = StackPolyglot
	}

	syncDeps := true
	return &Config{
		Version: 1,
		Mode:    ModeDocker,
		Stack:   stack,
		Sandbox: SandboxConfig{
			Image:       primary.Sandbox.Image,
			IdleTimeout: "30m",
			Network:     "bridge",
			SyncDeps:    &syncDeps,
			CachePaths:  mergedCache,
		},
		Checks: mergedChecks,
	}, nil
}

// DetectWorkspaces scans the repository root and common workspace subdirectories for supported stacks.
func DetectWorkspaces(projectDir string) []WorkspaceInfo {
	var found []WorkspaceInfo
	seenDirs := make(map[string]bool)

	tryDir := func(rel string) {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "." {
			rel = ""
		}
		if seenDirs[rel] {
			return
		}
		full := projectDir
		if rel != "" {
			full = filepath.Join(projectDir, filepath.FromSlash(rel))
		}
		info, err := os.Stat(full)
		if err != nil || !info.IsDir() {
			return
		}
		if cfg := detectSingleDir(full); cfg != nil {
			seenDirs[rel] = true
			found = append(found, WorkspaceInfo{RelDir: rel, Config: cfg})
		}
	}

	// 1. Repository root
	tryDir("")

	// A go.work root without a go.mod: one workspace per `use` module, so every
	// module gets its own checks (otherwise only names like "api" are found).
	for _, dir := range goWorkUseDirs(projectDir) {
		tryDir(dir)
	}

	for _, dir := range DiscoverJSWorkspaceDirs(projectDir) {
		tryDir(dir)
	}

	// 2. Common direct sub-projects
	directNames := []string{
		"backend", "frontend", "web", "api", "core", "server", "client", "src-tauri", "cli",
	}
	for _, name := range directNames {
		tryDir(name)
	}

	// 3. Monorepo container folders (1 level inside apps/, services/, packages/)
	for _, group := range []string{"apps", "services", "packages"} {
		entries, err := os.ReadDir(filepath.Join(projectDir, group))
		if err != nil {
			continue
		}
		var subNames []string
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				subNames = append(subNames, e.Name())
			}
		}
		sort.Strings(subNames)
		for _, name := range subNames {
			tryDir(group + "/" + name)
		}
	}

	return dropCoveredNodeWorkspaces(projectDir, found)
}

// dropCoveredNodeWorkspaces removes a per-package Node TEST check when the repository root
// declares JS workspaces and its root-level vitest/jest runner already covers that package:
// same runner, no own runner config, inside the declared workspaces and not excluded by the
// root vitest config. Every other per-package check (typecheck, lint, build) is kept, as are
// packages of other stacks.
func dropCoveredNodeWorkspaces(projectDir string, found []WorkspaceInfo) []WorkspaceInfo {
	if len(found) < 2 || found[0].RelDir != "" || found[0].Config.Stack != StackNode {
		return found
	}
	declared := make(map[string]bool)
	for _, d := range DiscoverJSWorkspaceDirs(projectDir) {
		declared[d] = true
	}
	if len(declared) == 0 {
		return found
	}
	rootRunner := nodeTestRunner(found[0].Config)
	if rootRunner == "" {
		return found
	}
	var rootCfgText string
	if rootRunner == "vitest" {
		for _, pat := range []string{"vitest.config.*", "vitest.workspace.*"} {
			matches, _ := filepath.Glob(filepath.Join(projectDir, pat))
			for _, m := range matches {
				if data, err := os.ReadFile(m); err == nil {
					rootCfgText += string(data) + "\n"
				}
			}
		}
	}
	rootCfgLower := strings.ToLower(rootCfgText)
	rootCfgRestricts := strings.Contains(rootCfgLower, "exclude") ||
		strings.Contains(rootCfgLower, "projects") || strings.Contains(rootCfgLower, "workspace")

	out := make([]WorkspaceInfo, 0, len(found))
	for _, ws := range found {
		if ws.RelDir == "" || ws.Config.Stack != StackNode || !declared[ws.RelDir] {
			out = append(out, ws)
			continue
		}
		pkgDir := filepath.Join(projectDir, filepath.FromSlash(ws.RelDir))
		covered := packageTestRunner(pkgDir, ws.Config) == rootRunner &&
			!hasAnyGlob(pkgDir, "vitest.config.*", "vitest.workspace.*", "jest.config.*") &&
			!packageHasJestKey(pkgDir) &&
			!(rootCfgRestricts && strings.Contains(rootCfgText, filepath.Base(ws.RelDir)))
		if !covered {
			out = append(out, ws)
			continue
		}
		kept := make([]CheckConfig, 0, len(ws.Config.Checks))
		for _, ch := range ws.Config.Checks {
			if ch.Kind != KindTest {
				kept = append(kept, ch)
			}
		}
		if len(kept) == 0 {
			continue
		}
		cfg := *ws.Config
		cfg.Checks = kept
		ws.Config = &cfg
		out = append(out, ws)
	}
	return out
}

// nodeTestRunner reports "vitest" or "jest" for the test check of a detected Node config, else "".
func nodeTestRunner(cfg *Config) string {
	for _, ch := range cfg.Checks {
		if ch.Kind != KindTest {
			continue
		}
		switch {
		case strings.Contains(ch.Command, "vitest"):
			return "vitest"
		case strings.Contains(ch.Command, "jest"):
			return "jest"
		}
	}
	return ""
}

func packageHasJestKey(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return false
	}
	_, ok := raw["jest"]
	return ok
}

func detectSingleDir(dir string) *Config {
	switch {
	case fileExists(filepath.Join(dir, "go.mod")):
		return detectGo(dir)
	case fileExists(filepath.Join(dir, "Cargo.toml")):
		return detectRust(dir)
	case fileExists(filepath.Join(dir, "package.json")):
		return detectNode(dir)
	case fileExists(filepath.Join(dir, "pyproject.toml")) ||
		fileExists(filepath.Join(dir, "requirements.txt")) ||
		fileExists(filepath.Join(dir, "setup.py")):
		return detectPython(dir)
	default:
		return nil
	}
}

const defaultGoImageVersion = "1.24"

// maxMinorVersion returns the larger of two "1.N" versions (unparsable b is ignored).
func maxMinorVersion(a, b string) string {
	an, aerr := minorOf(a)
	bn, berr := minorOf(b)
	if aerr != nil || (berr == nil && bn > an) {
		return b
	}
	return a
}

func minorOf(v string) (int, error) {
	_, rest, ok := strings.Cut(v, ".")
	if !ok {
		return 0, fmt.Errorf("bad version %q", v)
	}
	return strconv.Atoi(rest)
}

func detectGo(projectDir string) *Config {
	ver := "1.24"
	if data, err := os.ReadFile(filepath.Join(projectDir, "go.mod")); err == nil {
		if m := goVersionRe.FindSubmatch(data); len(m) == 2 {
			ver = string(m[1])
		}
		// A `toolchain go1.X.Y` line names the toolchain the module wants.
		if m := goToolchainRe.FindSubmatch(data); len(m) == 2 {
			ver = maxMinorVersion(ver, string(m[1]))
		}
	}
	// The go directive is a minimum, not a build requirement: current
	// dependencies often need a newer compiler, so never pick below the default.
	ver = maxMinorVersion(ver, defaultGoImageVersion)
	syncDeps := true
	checks := []CheckConfig{
		{
			Name:       "vet",
			Kind:       KindLint,
			Command:    "go vet {{packages}}",
			FixCommand: "gofmt -w {{files}}",
			Scope:      ScopeChangedPackages,
			Stack:      StackGo,
			Parser:     "go-vet",
			Timeout:    "45s",
			Extensions: []string{".go"},
		},
		{
			Name:       "test",
			Kind:       KindTest,
			Command:    "go test -json {{packages}}",
			Scope:      ScopeChangedPackages,
			Stack:      StackGo,
			Parser:     "go-test",
			Timeout:    "120s",
			Extensions: []string{".go"},
		},
	}
	if fileExists(filepath.Join(projectDir, ".golangci.yml")) || fileExists(filepath.Join(projectDir, ".golangci.yaml")) {
		checks = append([]CheckConfig{{
			Name:       "lint",
			Kind:       KindLint,
			Command:    "golangci-lint run {{packages}}",
			FixCommand: "golangci-lint run --fix {{packages}}",
			Scope:      ScopeChangedPackages,
			Stack:      StackGo,
			Parser:     "golangci-lint",
			Timeout:    "60s",
			Extensions: []string{".go"},
		}}, checks...)
	}

	return &Config{
		Version: 1,
		Mode:    ModeDocker,
		Stack:   StackGo,
		Sandbox: SandboxConfig{
			Image:       fmt.Sprintf("golang:%s-alpine", ver),
			IdleTimeout: "30m",
			Network:     "bridge",
			SyncDeps:    &syncDeps,
			CachePaths: []string{
				"/go/pkg/mod",
				"/root/.cache/go-build",
			},
		},
		Checks: checks,
	}
}

func detectRust(projectDir string) *Config {
	ver := "1.85"
	scope := ScopeProject
	crateArgs := ""
	if data, err := os.ReadFile(filepath.Join(projectDir, "Cargo.toml")); err == nil {
		if m := rustVersionRe.FindSubmatch(data); len(m) == 2 {
			ver = string(m[1])
		}
		if rustWorkspaceRe.Match(data) {
			scope = ScopeChangedCrates
			crateArgs = " {{crates}}"
		}
	}
	syncDeps := true
	return &Config{
		Version: 1,
		Mode:    ModeDocker,
		Stack:   StackRust,
		Sandbox: SandboxConfig{
			Image:       fmt.Sprintf("rust:%s-slim", ver),
			IdleTimeout: "30m",
			Network:     "bridge",
			SyncDeps:    &syncDeps,
			CachePaths: []string{
				"/usr/local/cargo/registry",
				"/workspace/target",
			},
		},
		Checks: []CheckConfig{
			{
				Name:       "check",
				Command:    "cargo check --message-format=json" + crateArgs,
				Scope:      scope,
				Stack:      StackRust,
				Parser:     "rust-cargo",
				Timeout:    "120s",
				Extensions: []string{".rs", ".toml"},
			},
			{
				Name:       "test",
				Command:    "cargo test --no-fail-fast" + crateArgs,
				Scope:      scope,
				Stack:      StackRust,
				Parser:     "rust-test",
				Timeout:    "180s",
				Extensions: []string{".rs", ".toml"},
			},
		},
	}
}

type packageJSON struct {
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	Engines         struct {
		Node string `json:"node"`
	} `json:"engines"`
}

func (p packageJSON) hasDep(name string) bool {
	if _, ok := p.Dependencies[name]; ok {
		return true
	}
	if _, ok := p.DevDependencies[name]; ok {
		return true
	}
	return false
}

func detectNode(projectDir string) *Config {
	var pkg packageJSON
	if data, err := os.ReadFile(filepath.Join(projectDir, "package.json")); err == nil {
		_ = json.Unmarshal(data, &pkg)
	}

	nodeMajor := "22"
	for _, vf := range []string{".nvmrc", ".node-version"} {
		if raw, err := os.ReadFile(filepath.Join(projectDir, vf)); err == nil {
			if m := nodeMajorRe.FindStringSubmatch(strings.TrimSpace(string(raw))); len(m) == 2 {
				nodeMajor = m[1]
				break
			}
		}
	}
	if nodeMajor == "22" && pkg.Engines.Node != "" {
		if m := nodeMajorRe.FindStringSubmatch(pkg.Engines.Node); len(m) == 2 {
			nodeMajor = m[1]
		}
	}

	runner := "npx --no-install"
	switch {
	case fileExists(filepath.Join(projectDir, "pnpm-lock.yaml")):
		runner = "pnpm exec"
	case fileExists(filepath.Join(projectDir, "yarn.lock")):
		runner = "yarn"
	case fileExists(filepath.Join(projectDir, "bun.lock")) || fileExists(filepath.Join(projectDir, "bun.lockb")):
		runner = "bunx"
	}

	hasTS := fileExists(filepath.Join(projectDir, "tsconfig.json")) || pkg.hasDep("typescript")
	jsExts := []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs"}
	var checks []CheckConfig

	if hasTS {
		checks = append(checks, CheckConfig{
			Name:       "typecheck",
			Kind:       KindTypecheck,
			Command:    runner + " tsc --noEmit",
			Scope:      ScopeProject,
			Stack:      StackNode,
			Parser:     "tsc",
			Timeout:    "90s",
			Extensions: []string{".ts", ".tsx", ".mts", ".cts"},
		})
	}

	hasESLintCfg := hasAnyGlob(projectDir, "eslint.config.*", ".eslintrc*")
	if pkg.hasDep("eslint") || hasESLintCfg || (len(pkg.Dependencies) == 0 && len(pkg.DevDependencies) == 0) {
		checks = append(checks, CheckConfig{
			Name:       "lint",
			Kind:       KindLint,
			Command:    runner + " eslint {{files}}",
			FixCommand: runner + " eslint --fix {{files}}",
			Scope:      ScopeChangedFiles,
			Stack:      StackNode,
			Parser:     "eslint",
			Timeout:    "45s",
			Extensions: jsExts,
		})
	}

	useJest := pkg.hasDep("jest") || hasAnyGlob(projectDir, "jest.config.*")
	useVitest := pkg.hasDep("vitest") || hasAnyGlob(projectDir, "vitest.config.*", "vitest.workspace.*")
	testScript := strings.TrimSpace(pkg.Scripts["test"])
	hasCustomTestScript := testScript != "" && !strings.Contains(strings.ToLower(testScript), "no test specified")
	switch {
	case useJest && !useVitest:
		checks = append(checks, CheckConfig{
			Name:       "test",
			Kind:       KindTest,
			Command:    runner + " jest --findRelatedTests {{files}} --passWithNoTests",
			Scope:      ScopeChangedFiles,
			Stack:      StackNode,
			Parser:     "jest",
			Timeout:    "90s",
			Extensions: jsExts,
		})
	case useVitest:
		checks = append(checks, CheckConfig{
			Name:       "test",
			Kind:       KindTest,
			Command:    runner + " vitest related --run {{files}}",
			Scope:      ScopeChangedFiles,
			Stack:      StackNode,
			Parser:     "vitest",
			Timeout:    "90s",
			Extensions: jsExts,
		})
	case hasCustomTestScript:
		checks = append(checks, CheckConfig{
			Name:       "test",
			Kind:       KindTest,
			Command:    "npm test",
			Scope:      ScopeProject,
			Stack:      StackNode,
			Parser:     "generic",
			Timeout:    "90s",
			Extensions: jsExts,
		})
	case len(pkg.Dependencies) == 0 && len(pkg.DevDependencies) == 0 && !hasTS:
		checks = append(checks, CheckConfig{
			Name:       "test",
			Kind:       KindTest,
			Command:    runner + " vitest related --run {{files}}",
			Scope:      ScopeChangedFiles,
			Stack:      StackNode,
			Parser:     "vitest",
			Timeout:    "90s",
			Extensions: jsExts,
		})
	}

	if len(checks) == 0 {
		checks = append(checks, CheckConfig{
			Name:       "test",
			Kind:       KindTest,
			Command:    "npm test",
			Scope:      ScopeProject,
			Stack:      StackNode,
			Parser:     "generic",
			Timeout:    "90s",
			Extensions: jsExts,
		})
	}

	syncDeps := true
	return &Config{
		Version: 1,
		Mode:    ModeDocker,
		Stack:   StackNode,
		Sandbox: SandboxConfig{
			Image:       fmt.Sprintf("node:%s-alpine", nodeMajor),
			IdleTimeout: "30m",
			Network:     "bridge",
			SyncDeps:    &syncDeps,
			CachePaths: []string{
				"/root/.npm",
				"/workspace/node_modules",
			},
		},
		Checks: checks,
	}
}

func detectPython(projectDir string) *Config {
	pyVer := "3.12"
	if raw, err := os.ReadFile(filepath.Join(projectDir, ".python-version")); err == nil {
		if m := pythonVersionRe.FindStringSubmatch(strings.TrimSpace(string(raw))); len(m) == 2 {
			pyVer = m[1]
		}
	}
	pyprojectRaw, _ := os.ReadFile(filepath.Join(projectDir, "pyproject.toml"))
	pyprojectText := string(pyprojectRaw)
	if pyVer == "3.12" && pyprojectText != "" {
		for _, line := range strings.Split(pyprojectText, "\n") {
			if strings.Contains(line, "requires-python") {
				if m := pythonVersionRe.FindStringSubmatch(line); len(m) == 2 {
					pyVer = m[1]
					break
				}
			}
		}
	}

	checks := []CheckConfig{
		{
			Name:       "lint",
			Kind:       KindLint,
			Command:    "ruff check {{files}}",
			FixCommand: "ruff check --fix {{files}}",
			Scope:      ScopeChangedFiles,
			Stack:      StackPython,
			Parser:     "ruff",
			Timeout:    "30s",
			Extensions: []string{".py"},
		},
	}
	if strings.Contains(pyprojectText, "[tool.mypy]") || fileExists(filepath.Join(projectDir, "mypy.ini")) {
		checks = append(checks, CheckConfig{
			Name:       "typecheck",
			Kind:       KindTypecheck,
			Command:    "mypy {{files}}",
			Scope:      ScopeChangedFiles,
			Stack:      StackPython,
			Parser:     "mypy",
			Timeout:    "60s",
			Extensions: []string{".py"},
		})
	}
	checks = append(checks, CheckConfig{
		Name:       "test",
		Kind:       KindTest,
		Command:    "pytest -q {{tests}}",
		Scope:      ScopeMappedTests,
		Stack:      StackPython,
		Parser:     "pytest",
		Timeout:    "90s",
		Extensions: []string{".py"},
	})

	syncDeps := true
	return &Config{
		Version: 1,
		Mode:    ModeDocker,
		Stack:   StackPython,
		Sandbox: SandboxConfig{
			Image:       fmt.Sprintf("python:%s-slim", pyVer),
			IdleTimeout: "30m",
			Network:     "bridge",
			SyncDeps:    &syncDeps,
			CachePaths: []string{
				"/root/.cache/pip",
				"/root/.cache/uv",
			},
		},
		Checks: checks,
	}
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func hasAnyGlob(dir string, patterns ...string) bool {
	for _, pat := range patterns {
		matches, err := filepath.Glob(filepath.Join(dir, pat))
		if err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

// packageTestRunner is nodeTestRunner, falling back to the package.json test script
// when detection produced a generic "npm test" check.
func packageTestRunner(pkgDir string, cfg *Config) string {
	if r := nodeTestRunner(cfg); r != "" {
		return r
	}
	var pkg packageJSON
	if data, err := os.ReadFile(filepath.Join(pkgDir, "package.json")); err == nil {
		_ = json.Unmarshal(data, &pkg)
	}
	script := strings.ToLower(pkg.Scripts["test"])
	switch {
	case strings.Contains(script, "vitest"):
		return "vitest"
	case strings.Contains(script, "jest"):
		return "jest"
	}
	return ""
}

var goWorkTokenRe = regexp.MustCompile(`"[^"]*"|`+"`"+`[^`+"`"+`]*`+"`"+`|[()]|[^[:space:]()"`+"`"+`]+`)

// goWorkUseDirs lists the relative `use` directories of a go.work at projectDir
// when the root has no go.mod of its own. Only directories under projectDir
// that contain a go.mod are returned, in file order.
func goWorkUseDirs(projectDir string) []string {
	if fileExists(filepath.Join(projectDir, "go.mod")) {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(projectDir, "go.work"))
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if i := strings.Index(l, "//"); i >= 0 {
			l = l[:i]
		}
		lines = append(lines, l)
	}
	var out []string
	inUse, block := false, false
	for _, tok := range goWorkTokenRe.FindAllString(strings.Join(lines, "\n"), -1) {
		if !inUse {
			if tok == "use" {
				inUse = true
			}
			continue
		}
		switch tok {
		case "(":
			block = true
			continue
		case ")":
			inUse, block = false, false
			continue
		}
		dir := strings.Trim(tok, "\"`")
		if !block {
			inUse = false
		}
		dir = filepath.ToSlash(filepath.Clean(filepath.FromSlash(dir)))
		if dir == "." || filepath.IsAbs(dir) || strings.HasPrefix(dir, "..") {
			continue
		}
		if fileExists(filepath.Join(projectDir, filepath.FromSlash(dir), "go.mod")) {
			out = append(out, dir)
		}
	}
	return out
}
