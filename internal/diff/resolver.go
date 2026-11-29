package diff

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/akhanatoon/quench/internal/config"
)

type ResolvedCheck struct {
	Command         string
	WorkingDir      string
	Skip            bool
	SkipReason      string
	FullSuite       bool
	FullSuiteReason string
	MatchedFiles    []string
	TargetPackages  []string
	TargetTests     []string
}

var globalCriticalFiles = map[string]bool{
	"quench.yaml":  true,
	".quench.yaml": true,
	"Dockerfile":   true,
}

var stackCriticalFiles = map[config.StackType]map[string]bool{
	config.StackGo: {
		"go.mod":         true,
		"go.sum":         true,
		".golangci.yml":  true,
		".golangci.yaml": true,
	},
	config.StackRust: {
		"Cargo.toml":          true,
		"Cargo.lock":          true,
		"rust-toolchain":      true,
		"rust-toolchain.toml": true,
		".cargo/config":       true,
		".cargo/config.toml":  true,
		"clippy.toml":         true,
		".clippy.toml":        true,
		"rustfmt.toml":        true,
		".rustfmt.toml":       true,
		"deny.toml":           true,
	},
	config.StackNode: {
		"package.json":        true,
		"package-lock.json":   true,
		"pnpm-lock.yaml":      true,
		"pnpm-workspace.yaml": true,
		"yarn.lock":           true,
		"bun.lock":            true,
		"bun.lockb":           true,
	},
	config.StackPython: {
		"pyproject.toml":   true,
		"requirements.txt": true,
		"uv.lock":          true,
		"poetry.lock":      true,
		"pytest.ini":       true,
		"tox.ini":          true,
		"setup.cfg":        true,
		"ruff.toml":        true,
		".ruff.toml":       true,
		"mypy.ini":         true,
	},
}

// nodeRootCriticalFile matches repository-root configuration that can affect
// every workspace package. It must receive a repository-relative path.
func nodeRootCriticalFile(f string) bool {
	if path.Dir(f) != "." {
		return false
	}
	for _, pattern := range []string{"eslint.config.*", ".eslintrc*", "vitest.workspace.*", "vitest.config.*", "jest.config.*", "babel.config.*"} {
		if matched, _ := path.Match(pattern, f); matched {
			return true
		}
	}
	switch f {
	case "turbo.json", "nx.json", ".npmrc", ".nvmrc", "tsconfig.json", "tsconfig.base.json":
		return true
	}
	return false
}

// nodeTSConfigFile matches tsconfig*.json and jsconfig*.json at any depth.
func nodeTSConfigFile(f string) bool {
	base := path.Base(f)
	for _, pattern := range []string{"tsconfig*.json", "jsconfig*.json"} {
		if matched, _ := path.Match(pattern, base); matched {
			return true
		}
	}
	return false
}

// CheckCriticalTrigger reports whether any changed file forces a full-suite verification run.
func CheckCriticalTrigger(stack config.StackType, changedFiles []string) (bool, string) {
	return checkCriticalTrigger(stack, changedFiles, true)
}

func checkCriticalTrigger(stack config.StackType, changedFiles []string, repoRelative bool) (bool, string) {
	stackMap := stackCriticalFiles[stack]
	for _, f := range changedFiles {
		base := path.Base(f)
		if globalCriticalFiles[f] || globalCriticalFiles[base] {
			return true, f
		}
		if repoRelative && stack == config.StackNode && nodeRootCriticalFile(f) {
			return true, f
		}
		if stackMap != nil && (stackMap[f] || stackMap[base]) {
			return true, f
		}
	}
	return false, ""
}

// ResolveFull expands a check to its full-suite command regardless of changed files.
func ResolveFull(repoDir string, check config.CheckConfig) ResolvedCheck {
	workDir := repoDir
	if check.WorkingDir != "" {
		workDir = filepath.Join(repoDir, filepath.FromSlash(check.WorkingDir))
	}
	return ResolvedCheck{Command: expandFullSuiteCommand(workDir, check.Command), WorkingDir: check.WorkingDir, FullSuite: true, FullSuiteReason: "audit: forced full suite"}
}

// Resolve builds the concrete command to execute (or marks Skip=true) for a check given changedFiles.
func Resolve(repoDir string, stack config.StackType, check config.CheckConfig, changedFiles []string) ResolvedCheck {
	return ResolveWithDeleted(repoDir, stack, check, changedFiles, nil)
}

// ResolveWithDeleted builds the concrete command to execute (or marks Skip=true) for a check
// given both existing changedFiles and deletedFiles.
func ResolveWithDeleted(repoDir string, stack config.StackType, check config.CheckConfig, changedFiles []string, deletedFiles []string) ResolvedCheck {
	if len(changedFiles) == 0 && len(deletedFiles) == 0 {
		return ResolvedCheck{
			WorkingDir: check.WorkingDir,
			Skip:       true,
			SkipReason: "no changed files in working tree",
		}
	}

	effectiveStack := stack
	if check.Stack != "" {
		effectiveStack = check.Stack
	}
	var workspace *jsWorkspace
	var external jsExternalChanges
	if effectiveStack == config.StackNode {
		workspace = loadJSWorkspace(repoDir)
		allChanged := append(append([]string(nil), changedFiles...), deletedFiles...)
		external = analyzeJSExternalChanges(repoDir, workspace, allChanged)
		changedFiles = append(append([]string(nil), changedFiles...), external.seeds...)
	}
	if effectiveStack == config.StackNode {
		for _, entry := range []struct {
			files []string
			verb  string
		}{{changedFiles, "modified"}, {deletedFiles, "deleted"}} {
			for _, f := range entry.files {
				if nodeRootCriticalFile(f) {
					workDir := filepath.Join(repoDir, filepath.FromSlash(check.WorkingDir))
					return ResolvedCheck{Command: expandFullSuiteCommand(workDir, check.Command), WorkingDir: check.WorkingDir, FullSuite: true, FullSuiteReason: "critical file " + entry.verb + ": " + f}
				}
			}
		}
	}

	workDir := repoDir
	scopedFiles := changedFiles
	scopedDeleted := deletedFiles
	var crossPkgs []string
	var crossFull bool
	var crossTrigger string
	if check.WorkingDir != "" {
		workDir = filepath.Join(repoDir, filepath.FromSlash(check.WorkingDir))
		scopedFiles = filterToWorkingDir(changedFiles, check.WorkingDir)
		scopedDeleted = filterToWorkingDir(deletedFiles, check.WorkingDir)
		if effectiveStack == config.StackGo {
			crossPkgs, crossFull, crossTrigger = goCrossModulePackages(repoDir, workDir, changedFiles, deletedFiles)
		}
		// Also check if root quench.yaml changed or was deleted
		for _, f := range changedFiles {
			if globalCriticalFiles[f] || (effectiveStack == config.StackNode && path.Dir(f) == "." && stackCriticalFiles[config.StackNode][f]) {
				return ResolvedCheck{
					Command:         expandFullSuiteCommand(workDir, check.Command),
					WorkingDir:      check.WorkingDir,
					FullSuite:       true,
					FullSuiteReason: "critical file modified: " + f,
					MatchedFiles:    filterByExtensions(scopedFiles, check.Extensions),
				}
			}
		}
		for _, f := range deletedFiles {
			if globalCriticalFiles[f] || (effectiveStack == config.StackNode && path.Dir(f) == "." && stackCriticalFiles[config.StackNode][f]) {
				return ResolvedCheck{
					Command:         expandFullSuiteCommand(workDir, check.Command),
					WorkingDir:      check.WorkingDir,
					FullSuite:       true,
					FullSuiteReason: "critical file deleted: " + f,
					MatchedFiles:    filterByExtensions(scopedFiles, check.Extensions),
				}
			}
		}
		if effectiveStack == config.StackNode {
			for _, entry := range []struct {
				files []string
				verb  string
			}{{scopedFiles, "modified"}, {scopedDeleted, "deleted"}} {
				for _, f := range entry.files {
					if nodeTSConfigFile(f) {
						return ResolvedCheck{
							Command:         expandFullSuiteCommand(workDir, check.Command),
							WorkingDir:      check.WorkingDir,
							FullSuite:       true,
							FullSuiteReason: "critical file " + entry.verb + ": " + f,
							MatchedFiles:    filterByExtensions(scopedFiles, check.Extensions),
						}
					}
				}
			}
		}
		if effectiveStack != config.StackNode && len(scopedFiles) == 0 && len(scopedDeleted) == 0 && len(crossPkgs) == 0 && !crossFull {
			return ResolvedCheck{
				WorkingDir: check.WorkingDir,
				Skip:       true,
				SkipReason: "no changed files under " + check.WorkingDir,
			}
		}
	}

	if effectiveStack == config.StackRust && check.Scope == config.ScopeChangedCrates {
		return resolveChangedCrates(workDir, check, scopedFiles, scopedDeleted)
	}

	matched := filterByExtensions(scopedFiles, check.Extensions)
	matchedDeleted := filterByExtensions(scopedDeleted, check.Extensions)

	if fullSuite, reason := checkCriticalTrigger(effectiveStack, scopedFiles, check.WorkingDir == ""); fullSuite {
		cmd := expandFullSuiteCommand(workDir, check.Command)
		return ResolvedCheck{
			Command:         cmd,
			WorkingDir:      check.WorkingDir,
			FullSuite:       true,
			FullSuiteReason: "critical file modified: " + reason,
			MatchedFiles:    matched,
		}
	}
	if fullSuite, reason := checkCriticalTrigger(effectiveStack, scopedDeleted, check.WorkingDir == ""); fullSuite {
		cmd := expandFullSuiteCommand(workDir, check.Command)
		return ResolvedCheck{
			Command:         cmd,
			WorkingDir:      check.WorkingDir,
			FullSuite:       true,
			FullSuiteReason: "critical file deleted: " + reason,
			MatchedFiles:    matched,
		}
	}
	if effectiveStack == config.StackNode {
		if reason := external.sharedFileReason(workspace, check.WorkingDir); reason != "" {
			return jsFullSuite(check, workDir, reason)
		}
		related := isJSRelatedCommand(check.Command)
		noLocalChanges := len(matched) == 0 && len(matchedDeleted) == 0
		if check.WorkingDir == "" {
			// Root-owned changes are local; changes owned by nested workspace
			// packages are dependencies of the root package.
			rootOwner := workspace.packageOf("")
			noLocalChanges = rootOwner != nil && len(workspace.filesOwnedBy(matched, rootOwner)) == 0 && len(workspace.filesOwnedBy(matchedDeleted, rootOwner)) == 0
		}
		if related || noLocalChanges || (check.Kind == config.KindLint && !check.SkipOnDependencyChange) {
			if resolved, ok := resolveJSWorkspaceDependency(repoDir, workDir, workspace, check, changedFiles, deletedFiles); ok {
				return resolved
			}
		}
		if related {
			owner := workspace.packageOf(check.WorkingDir)
			for _, seed := range external.seeds {
				if owner != nil && workspace.packageOf(seed) == owner {
					return jsFullSuite(check, workDir, "workspace dependency changed: "+owner.label()+" (related-tests command)")
				}
			}
		}
		if check.WorkingDir != "" && len(scopedFiles) == 0 && len(scopedDeleted) == 0 {
			return ResolvedCheck{WorkingDir: check.WorkingDir, Skip: true, SkipReason: "no changed files under " + check.WorkingDir}
		}
	}

	if effectiveStack == config.StackGo && goCheckCoversGo(check) {
		for _, f := range append(append([]string(nil), scopedFiles...), scopedDeleted...) {
			if goNonGoSource(f) {
				return ResolvedCheck{
					Command:         expandFullSuiteCommand(workDir, check.Command),
					WorkingDir:      check.WorkingDir,
					FullSuite:       true,
					FullSuiteReason: "non-Go source changed: " + f,
					MatchedFiles:    matched,
				}
			}
		}
	}

	var deletedConftests []string
	if effectiveStack == config.StackPython {
		srcRoots := pythonSrcRoots(workDir)
		for _, entry := range []struct {
			files []string
			verb  string
		}{{scopedFiles, "modified"}, {scopedDeleted, "deleted"}} {
			for _, f := range entry.files {
				if path.Base(f) == "conftest.py" && stripPythonSrcRoot(path.Dir(f), srcRoots) == "." {
					return ResolvedCheck{
						Command:         expandFullSuiteCommand(workDir, check.Command),
						WorkingDir:      check.WorkingDir,
						FullSuite:       true,
						FullSuiteReason: "critical file " + entry.verb + ": " + f,
						MatchedFiles:    matched,
					}
				}
			}
		}
		// A deleted nested conftest.py scopes to the tests below it, like a modified one.
		var remaining []string
		for _, f := range matchedDeleted {
			if path.Base(f) == "conftest.py" {
				deletedConftests = append(deletedConftests, f)
			} else {
				remaining = append(remaining, f)
			}
		}
		matchedDeleted = remaining
	}

	if len(matched) == 0 && len(matchedDeleted) == 0 && (len(crossPkgs) > 0 || crossFull) {
		return resolveGoCrossModuleOnly(workDir, check, crossPkgs, crossFull, crossTrigger)
	}

	if len(matched) == 0 && len(matchedDeleted) == 0 && len(deletedConftests) == 0 {
		return ResolvedCheck{
			WorkingDir: check.WorkingDir,
			Skip:       true,
			SkipReason: "no matching changed files for check extensions",
		}
	}

	switch check.Scope {
	case config.ScopeProject:
		if len(matched) == 0 && (len(matchedDeleted) > 0 || len(deletedConftests) > 0) {
			reason := "deleted source file: "
			if len(matchedDeleted) > 0 {
				reason += matchedDeleted[0]
			} else {
				reason += deletedConftests[0]
			}
			return ResolvedCheck{
				Command:         expandFullSuiteCommand(workDir, check.Command),
				WorkingDir:      check.WorkingDir,
				FullSuite:       true,
				FullSuiteReason: reason,
				MatchedFiles:    matched,
			}
		}
		cmd := replacePlaceholders(check.Command, quoteArgs(matched), goFullPackages(workDir), ".")
		return ResolvedCheck{
			Command:      cmd,
			WorkingDir:   check.WorkingDir,
			MatchedFiles: matched,
		}

	case config.ScopeChangedPackages:
		for _, f := range matchedDeleted {
			if !strings.HasSuffix(strings.ToLower(f), ".go") {
				continue
			}
			dir := path.Dir(f)
			fullDir := filepath.Join(workDir, filepath.FromSlash(dir))
			if !dirHasGoFiles(fullDir) {
				return ResolvedCheck{
					Command:         expandFullSuiteCommand(workDir, check.Command),
					WorkingDir:      check.WorkingDir,
					FullSuite:       true,
					FullSuiteReason: "deleted Go file: " + f,
					MatchedFiles:    matched,
				}
			}
		}
		allGoFiles := make([]string, 0, len(matched)+len(matchedDeleted))
		allGoFiles = append(allGoFiles, matched...)
		allGoFiles = append(allGoFiles, matchedDeleted...)
		pkgs := resolveGoPackages(workDir, allGoFiles)
		if crossFull {
			return ResolvedCheck{Command: expandFullSuiteCommand(workDir, check.Command), WorkingDir: check.WorkingDir, FullSuite: true, FullSuiteReason: "go.work workspace unreadable; changed outside module: " + crossTrigger, MatchedFiles: matched}
		}
		pkgs = unionSorted(pkgs, crossPkgs)
		if len(pkgs) == 0 {
			if len(matchedDeleted) > 0 {
				return ResolvedCheck{
					Command:         expandFullSuiteCommand(workDir, check.Command),
					WorkingDir:      check.WorkingDir,
					FullSuite:       true,
					FullSuiteReason: "deleted source file: " + matchedDeleted[0],
					MatchedFiles:    matched,
				}
			}
			return ResolvedCheck{
				WorkingDir: check.WorkingDir,
				Skip:       true,
				SkipReason: "no valid Go packages in changed paths",
			}
		}
		// Expand transitive Go importers so breaking exported signatures is caught
		pkgs = ExpandGoReverseImporters(workDir, pkgs)
		cmd := replacePlaceholders(check.Command, quoteArgs(matched), strings.Join(quoteArgs(pkgs), " "), strings.Join(quoteArgs(pkgs), " "))
		return ResolvedCheck{
			Command:        cmd,
			WorkingDir:     check.WorkingDir,
			MatchedFiles:   matched,
			TargetPackages: pkgs,
		}

	case config.ScopeMappedTests:
		if len(matchedDeleted) > 0 {
			return ResolvedCheck{
				Command:         expandFullSuiteCommand(workDir, check.Command),
				WorkingDir:      check.WorkingDir,
				FullSuite:       true,
				FullSuiteReason: "deleted source file: " + matchedDeleted[0],
				MatchedFiles:    matched,
			}
		}
		if effectiveStack == config.StackNode && isJSTestCheck(check) {
			targets := jsCheckTargets(repoDir, workDir, workspace, check, changedFiles, deletedFiles, matched)
			return resolvedJSTargets(check, targets)
		}
		tests, graphDecided := resolvePythonTests(workDir, append(append([]string(nil), matched...), deletedConftests...))
		if len(tests) == 0 && !graphDecided {
			tests = pythonDirectoryFallback(workDir)
			if len(tests) == 0 {
				return ResolvedCheck{Command: expandFullSuiteCommand(workDir, check.Command), WorkingDir: check.WorkingDir, FullSuite: true, FullSuiteReason: "no mapped tests found", MatchedFiles: matched}
			}
		}
		if len(tests) == 0 {
			reason := "no mapped tests found for changed files"
			if graphDecided {
				reason = "no tests import the changed modules"
			}
			return ResolvedCheck{
				WorkingDir: check.WorkingDir,
				Skip:       true,
				SkipReason: reason,
			}
		}
		cmd := replacePlaceholders(check.Command, quoteArgs(matched), ".", strings.Join(quoteArgs(tests), " "))
		return ResolvedCheck{
			Command:      cmd,
			WorkingDir:   check.WorkingDir,
			MatchedFiles: matched,
			TargetTests:  tests,
		}

	case config.ScopeChangedFiles:
		fallthrough
	default:
		if len(matchedDeleted) > 0 {
			return ResolvedCheck{
				Command:         expandFullSuiteCommand(workDir, check.Command),
				WorkingDir:      check.WorkingDir,
				FullSuite:       true,
				FullSuiteReason: "deleted source file: " + matchedDeleted[0],
				MatchedFiles:    matched,
			}
		}
		targets := matched
		if effectiveStack == config.StackNode && isJSTestCheck(check) {
			targets = jsCheckTargets(repoDir, workDir, workspace, check, changedFiles, deletedFiles, matched)
		}
		if effectiveStack == config.StackPython {
			targets = pythonConftestTargets(workDir, matched, deletedConftests)
		}
		filesArg := strings.Join(quoteArgs(targets), " ")
		cmd := replacePlaceholders(check.Command, quoteArgs(targets), goFullPackages(workDir), filesArg)
		return ResolvedCheck{
			Command:      cmd,
			WorkingDir:   check.WorkingDir,
			MatchedFiles: targets,
		}
	}
}

// resolveChangedCrates maps both existing and deleted paths using workspace membership,
// then includes every crate that transitively depends on a changed crate.
func resolveChangedCrates(workDir string, check config.CheckConfig, changed, deleted []string) ResolvedCheck {
	// Any file under a workspace member maps to that crate (data files used via
	// include_str!, test fixtures, .proto/.sql, doc-test .md). Files outside every
	// member are relevant unless they are docs/CI (README.md, .github/**, docs/**);
	// shared inputs such as .sql/.proto/config files force a full run. Critical files
	// still force a full run.
	// This runs before the generic extension filter, so detectRust's Extensions never drop them.
	workspace := loadCargoWorkspace(workDir)
	critical := func(f string) bool {
		return globalCriticalFiles[f] || globalCriticalFiles[path.Base(f)] || stackCriticalFiles[config.StackRust][f]
	}
	var included map[string]bool
	referenced := func(f string) bool {
		if included == nil {
			included = cargoIncludedBasenames(workDir, workspace)
		}
		return included[path.Base(f)]
	}
	relevant := func(files []string) []string {
		var out []string
		for _, f := range files {
			if strings.HasSuffix(strings.ToLower(f), ".rs") || path.Base(f) == "Cargo.toml" ||
				(workspace != nil && (workspace.crateOf(f) != nil || !(critical(f) || (cargoDocOrCIFile(f) && !referenced(f))))) {
				out = append(out, f)
			}
		}
		return out
	}
	matched := relevant(changed)
	full := func(reason string) ResolvedCheck {
		return ResolvedCheck{Command: expandFullSuiteCommand(workDir, check.Command), WorkingDir: check.WorkingDir, FullSuite: true, FullSuiteReason: reason, MatchedFiles: matched}
	}
	for _, f := range changed {
		if critical(f) {
			return full("critical file modified: " + f)
		}
	}
	for _, f := range deleted {
		if critical(f) {
			return full("critical file deleted: " + f)
		}
	}
	all := append(append([]string{}, matched...), relevant(deleted)...)
	if len(all) == 0 {
		return ResolvedCheck{WorkingDir: check.WorkingDir, Skip: true, SkipReason: "no matching changed files for check extensions"}
	}
	if workspace == nil {
		return full("single crate (no cargo workspace)")
	}
	if workspace.FullReason != "" {
		return full(workspace.FullReason)
	}
	var names []string
	for _, f := range all {
		crate := workspace.crateOf(f)
		if crate == nil {
			if cargoDocOrCIFile(f) {
				return full("shared file changed: " + f)
			}
			return full("file outside workspace members: " + f)
		}
		names = append(names, crate.Name)
	}
	names = append(names, workspace.transitiveDependents(names)...)
	seen := make(map[string]bool, len(names))
	unique := names[:0]
	for _, name := range names {
		if !seen[name] {
			seen[name] = true
			unique = append(unique, name)
		}
	}
	names = unique
	sort.Strings(names)
	args := make([]string, len(names))
	for i, name := range names {
		quoted := shellQuote(name)
		if !strings.HasPrefix(quoted, "'") {
			quoted = "'" + quoted + "'"
		}
		args[i] = "-p " + quoted
	}
	cmd := strings.ReplaceAll(check.Command, "{{crates}}", strings.Join(args, " "))
	cmd = replacePlaceholders(cmd, quoteArgs(matched), "./...", ".")
	return ResolvedCheck{Command: cmd, WorkingDir: check.WorkingDir, MatchedFiles: matched, TargetPackages: names}
}

var cargoIncludeRE = regexp.MustCompile(`\binclude(?:_str|_bytes)?\s*!\s*\(([^)]*)\)`)

// cargoIncludedBasenames collects the basenames of files named by include!,
// include_str! or include_bytes! in the .rs files of the workspace members.
func cargoIncludedBasenames(workDir string, ws *cargoWorkspace) map[string]bool {
	out := map[string]bool{}
	if ws == nil {
		return out
	}
	scanned := map[string]bool{}
	for _, c := range ws.Crates {
		root := filepath.Join(workDir, filepath.FromSlash(c.Dir))
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); n == "target" || n == "node_modules" || n == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if scanned[p] || !strings.HasSuffix(d.Name(), ".rs") {
				return nil
			}
			scanned[p] = true
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return nil
			}
			for _, m := range cargoIncludeRE.FindAllStringSubmatch(string(data), -1) {
				for _, lit := range cargoStrings(m[1]) {
					out[path.Base(strings.ReplaceAll(lit, `\`, "/"))] = true
				}
			}
			return nil
		})
	}
	return out
}

// cargoDocOrCIFile reports files that cannot influence a Rust build or test.
func cargoDocOrCIFile(f string) bool {
	f = path.Clean(f)
	base := path.Base(f)
	return strings.HasSuffix(strings.ToLower(base), ".md") || strings.HasPrefix(f, "docs/") ||
		strings.HasPrefix(f, ".github/") || strings.HasPrefix(base, "LICENSE") ||
		base == ".gitignore" || base == ".editorconfig"
}

// goCheckCoversGo reports whether the check's extension filter includes Go files.
func goCheckCoversGo(check config.CheckConfig) bool {
	if len(check.Extensions) == 0 {
		return true
	}
	for _, e := range check.Extensions {
		if strings.EqualFold(strings.TrimPrefix(e, "."), "go") {
			return true
		}
	}
	return false
}

// goNonGoSource matches cgo/assembly inputs that change Go builds without being .go files.
func goNonGoSource(f string) bool {
	switch path.Ext(f) {
	case ".c", ".h", ".cc", ".cpp", ".s", ".S", ".syso", ".m",
		".cxx", ".sx", ".hh", ".hpp", ".hxx", ".f", ".F", ".for", ".f90", ".swig", ".swigcxx":
		return true
	}
	return false
}

func filterToWorkingDir(files []string, workingDir string) []string {
	prefix := strings.TrimSuffix(filepath.ToSlash(workingDir), "/") + "/"
	var out []string
	for _, f := range files {
		if strings.HasPrefix(f, prefix) {
			out = append(out, strings.TrimPrefix(f, prefix))
		}
	}
	return out
}

func filterByExtensions(files []string, exts []string) []string {
	if len(exts) == 0 {
		out := make([]string, len(files))
		copy(out, files)
		return out
	}
	extSet := make(map[string]bool, len(exts))
	for _, e := range exts {
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		extSet[strings.ToLower(e)] = true
	}
	var out []string
	for _, f := range files {
		if extSet[strings.ToLower(path.Ext(f))] {
			out = append(out, f)
		}
	}
	return out
}

func resolveGoPackages(repoDir string, goFiles []string) []string {
	seen := make(map[string]struct{})
	for _, f := range goFiles {
		if !strings.HasSuffix(strings.ToLower(f), ".go") {
			continue
		}
		dir := path.Dir(f)
		fullDir := filepath.Join(repoDir, filepath.FromSlash(dir))
		if !dirHasGoFiles(fullDir) {
			continue
		}
		pkg := "./" + dir
		if dir == "." || dir == "" {
			pkg = "."
		}
		seen[pkg] = struct{}{}
	}
	pkgs := make([]string, 0, len(seen))
	for p := range seen {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs
}

func dirHasGoFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".go") {
			return true
		}
	}
	return false
}

var tomlQuotedStringRe = regexp.MustCompile(`"([^"\\]*)"|'([^'\\]*)'`)

// stripTOMLComment cuts a TOML line at the first # outside a quoted
// string, so comment text never looks like a value. A # inside single
// or double quotes is kept, as is a backslash escape inside a double
// quoted string.
func stripTOMLComment(line string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\' && inDouble:
			i++ // skip the escaped character
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case c == '#' && !inSingle && !inDouble:
			return line[:i]
		}
	}
	return line
}

// pythonSrcRoots returns the Python source roots declared in the repo's
// pyproject.toml, e.g. ["src"] for a setuptools packages.find
// where = ["src"], or ["src"] for hatch wheel
// packages = ["src/mypkg"]. It returns nil when there is no
// pyproject.toml or it declares no source root; callers then keep the
// historical "src/" behaviour.
//
// The file is scanned with a small targeted parser rather than a TOML
// dependency: only the keys below are read, and multi-line arrays are
// supported by accumulating lines until the brackets balance. Comment
// text is stripped before parsing, so a commented-out line or an inline
// comment never yields a root. For [tool.setuptools.package-dir] the
// empty key ("" = "src") is a root itself, while a named mapping
// (mypkg = "lib/mypkg") contributes its parent directory, "lib".
func pythonSrcRoots(repoDir string) []string {
	data, err := os.ReadFile(filepath.Join(repoDir, "pyproject.toml"))
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var roots []string
	add := func(root string) {
		root = strings.Trim(path.Clean("/"+root), "/")
		if root == "" || root == "." {
			return
		}
		if _, ok := seen[root]; ok {
			return
		}
		seen[root] = struct{}{}
		roots = append(roots, root)
	}
	section := ""
	key := "" // key whose array value is being accumulated
	var buf strings.Builder
	flush := func() {
		if key == "" {
			return
		}
		for _, m := range tomlQuotedStringRe.FindAllStringSubmatch(buf.String(), -1) {
			val := m[1]
			if val == "" {
				val = m[2]
			}
			switch {
			case section == "tool.setuptools.packages.find" && key == "where":
				add(val)
			case section == "tool.setuptools.package-dir":
				if key == `""` || key == `''` {
					add(val)
				} else {
					// Named mapping: the value is the package
					// directory itself, so its parent is the
					// source root, like Hatch packages.
					add(path.Dir(val))
				}
			case section == "tool.hatch.build.targets.wheel" && key == "packages":
				val = strings.TrimRight(val, "/")
				if i := strings.LastIndex(val, "/"); i > 0 {
					add(val[:i])
				}
			}
		}
		key = ""
		buf.Reset()
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = stripTOMLComment(line)
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") && !strings.HasPrefix(trimmed, "[[") {
			flush()
			section = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]"))
			continue
		}
		if key != "" {
			buf.WriteString(line)
			if strings.Count(buf.String(), "[") <= strings.Count(buf.String(), "]") {
				flush()
			}
			continue
		}
		if eq := strings.Index(trimmed, "="); eq > 0 {
			k := strings.TrimSpace(trimmed[:eq])
			v := strings.TrimSpace(trimmed[eq+1:])
			want := (section == "tool.setuptools.packages.find" && k == "where") ||
				(section == "tool.setuptools.package-dir") ||
				(section == "tool.hatch.build.targets.wheel" && k == "packages")
			if !want {
				continue
			}
			if strings.HasPrefix(v, "[") && strings.Count(v, "[") > strings.Count(v, "]") {
				key = k
				buf.WriteString(v)
				continue
			}
			key = k
			buf.WriteString(v)
			flush()
		}
	}
	flush()
	// Longest root first, so a nested root wins over a shorter prefix.
	sort.Slice(roots, func(i, j int) bool { return len(roots[i]) > len(roots[j]) })
	return roots
}

// stripPythonSrcRoot removes the leading source-root segment from a
// repo-relative slash path. roots are the source roots declared in
// pyproject.toml; when none are declared it keeps the historical
// behaviour of stripping a leading "src/". A path equal to a root
// itself maps to ".".
func stripPythonSrcRoot(dir string, roots []string) string {
	if len(roots) == 0 {
		roots = []string{"src"}
	}
	for _, root := range roots {
		if dir == root {
			return "."
		}
		if stripped, ok := strings.CutPrefix(dir, root+"/"); ok {
			return stripped
		}
	}
	return dir
}

// resolvePythonTests maps changed .py files to their matching test files, transitive
// importing tests, or test directories. The bool reports that the import graph proved
// some changed module has no importing tests and no directory fallback was used.
func resolvePythonTests(repoDir string, pyFiles []string) ([]string, bool) {
	seen := make(map[string]struct{})
	srcRoots := pythonSrcRoots(repoDir)
	idx := buildPythonModuleIndex(repoDir, srcRoots)
	reverse := pythonReverseGraph(repoDir, idx)
	graphDecided := false
	strs := newPythonStringScan(repoDir, idx)
	for f := range idx.files {
		reverse[f] = append(reverse[f], strs.refs(idx, f)...)
	}
	addConftestTests := func(f string) {
		for _, t := range pythonTestsUnder(repoDir, path.Dir(f)) {
			seen[t] = struct{}{}
		}
	}
	for _, f := range pyFiles {
		if path.Base(f) == "__init__.py" || pythonDynamicallyLoaded(f) || strs.dynamicRepo() || !idx.ok {
			return nil, false
		}
	}
	for _, f := range pyFiles {
		base := path.Base(f)
		importers := bfsPythonImporters(reverse, []string{f})
		testImporters, conftestHit := 0, false
		for _, imp := range importers {
			if isPythonTestFile(path.Base(imp)) {
				seen[imp] = struct{}{}
				testImporters++
			} else if path.Base(imp) == "conftest.py" {
				addConftestTests(imp)
				conftestHit = true
			}
		}
		if base == "conftest.py" {
			addConftestTests(f)
			continue
		}
		if isPythonTestFile(base) {
			if relFileExists(repoDir, f) {
				seen[f] = struct{}{}
			}
			continue
		}

		stem := strings.TrimSuffix(base, path.Ext(base))
		dir := path.Dir(f)
		strippedDir := stripPythonSrcRoot(dir, srcRoots)

		candidates := []string{
			cleanSlash(path.Join(dir, "test_"+stem+".py")),
			cleanSlash(path.Join(dir, stem+"_test.py")),
			cleanSlash(path.Join("tests", strippedDir, "test_"+stem+".py")),
			cleanSlash(path.Join("tests", strippedDir, stem+"_test.py")),
			cleanSlash(path.Join("tests", "test_"+stem+".py")),
			cleanSlash(path.Join("tests", stem+"_test.py")),
		}

		matchedAny := testImporters > 0
		for _, cand := range candidates {
			if relFileExists(repoDir, cand) {
				seen[cand] = struct{}{}
				matchedAny = true
			}
		}
		if matchedAny {
			continue
		}
		// An importing conftest.py already selected the tests below it.
		if conftestHit {
			continue
		}

		// The import graph is authoritative only when it indexed the whole repo and
		// the repo has tests; otherwise keep the directory fallback.
		if idx.ok && idx.files[cleanSlash(f)] && len(idx.tests) > 0 && !strs.dynamicRepo() && !pythonDynamicallyLoaded(f) {
			graphDecided = true
			continue
		}

		dirCandidates := []string{
			cleanSlash(path.Join("tests", strippedDir)),
			cleanSlash(path.Join("test", strippedDir)),
			cleanSlash(dir),
			"tests",
			"test",
		}
		for _, dc := range dirCandidates {
			if relDirHasPyTests(repoDir, dc) {
				seen[dc] = struct{}{}
				break
			}
		}
	}

	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, graphDecided && len(out) == 0
}

// pythonDirectoryFallback selects every indexed test directory when mapping is uncertain.
func pythonDirectoryFallback(repoDir string) []string {
	tests := pythonTestsUnder(repoDir, ".")
	if len(tests) == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, f := range tests {
		switch {
		case strings.HasPrefix(f, "tests/"):
			seen["tests"] = true
		case strings.HasPrefix(f, "test/"):
			seen["test"] = true
		default:
			seen[f] = true
		}
	}
	out := make([]string, 0, len(seen))
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// pythonTestsUnder lists test files below a repo-relative directory.
func pythonTestsUnder(repoDir, rel string) []string {
	var out []string
	root := filepath.Join(repoDir, filepath.FromSlash(rel))
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if isPythonTestFile(d.Name()) {
			if r, e := filepath.Rel(repoDir, p); e == nil {
				out = append(out, filepath.ToSlash(r))
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// pythonConftestTargets replaces each changed or deleted nested conftest.py with the
// test files below its directory, keeping the other changed files.
func pythonConftestTargets(repoDir string, matched, deletedConftests []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(f string) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	conftests := append([]string(nil), deletedConftests...)
	for _, f := range matched {
		if path.Base(f) == "conftest.py" {
			conftests = append(conftests, f)
		} else {
			add(f)
		}
	}
	for _, c := range conftests {
		for _, t := range pythonTestsUnder(repoDir, path.Dir(c)) {
			add(t)
		}
	}
	return out
}

func isPythonTestFile(base string) bool {
	lower := strings.ToLower(base)
	return (strings.HasPrefix(lower, "test_") && strings.HasSuffix(lower, ".py")) ||
		strings.HasSuffix(lower, "_test.py")
}

func relFileExists(repoDir, rel string) bool {
	info, err := os.Stat(filepath.Join(repoDir, filepath.FromSlash(rel)))
	return err == nil && !info.IsDir()
}

func relDirHasPyTests(repoDir, rel string) bool {
	full := filepath.Join(repoDir, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil || !info.IsDir() {
		return false
	}
	var found bool
	_ = filepath.WalkDir(full, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || found {
			return walkErr
		}
		if !d.IsDir() && isPythonTestFile(d.Name()) {
			found = true
		}
		return nil
	})
	return found
}

func cleanSlash(p string) string {
	p = path.Clean(p)
	p = strings.TrimPrefix(p, "./")
	return p
}

func expandFullSuiteCommand(repoDir string, cmd string) string {
	cmd = strings.ReplaceAll(cmd, "{{crates}}", "")
	if strings.Contains(cmd, "vitest related") {
		cmd = strings.Replace(cmd, "vitest related", "vitest", 1)
		cmd = strings.ReplaceAll(cmd, "{{files}}", "")
		return strings.TrimSpace(cmd)
	}
	if strings.Contains(cmd, "--findRelatedTests") {
		cmd = strings.Replace(cmd, "--findRelatedTests", "", 1)
		cmd = strings.ReplaceAll(cmd, "{{files}}", "")
		return strings.Join(strings.Fields(cmd), " ")
	}
	testTarget := "."
	if info, err := os.Stat(filepath.Join(repoDir, "tests")); err == nil && info.IsDir() {
		testTarget = "tests"
	}
	out := strings.ReplaceAll(cmd, "{{packages}}", goFullPackages(repoDir))
	out = strings.ReplaceAll(out, "{{files}}", ".")
	out = strings.ReplaceAll(out, "{{tests}}", testTarget)
	return strings.TrimSpace(out)
}

// goFullPackages is the {{packages}} expansion for a full-scope Go run. At a
// go.work root without a go.mod, "./..." fails ("directory prefix . does not
// contain modules listed in go.work"), so each existing `use` module directory
// is listed instead, in sorted order.
func goFullPackages(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, "go.work")); err != nil {
		return "./..."
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		return "./..."
	}
	var rels []string
	for _, m := range goWorkspaceModules(dir) {
		rel, err := filepath.Rel(dir, m.dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		rels = append(rels, "./"+filepath.ToSlash(rel)+"/...")
	}
	if len(rels) == 0 {
		return "./..."
	}
	sort.Strings(rels)
	return strings.Join(rels, " ")
}

func replacePlaceholders(cmd string, quotedFiles []string, pkgStr string, testsStr string) string {
	filesStr := strings.Join(quotedFiles, " ")
	out := strings.ReplaceAll(cmd, "{{files}}", filesStr)
	out = strings.ReplaceAll(out, "{{packages}}", pkgStr)
	out = strings.ReplaceAll(out, "{{tests}}", testsStr)
	return strings.TrimSpace(out)
}

var safeShellArgRe = regexp.MustCompile(`^[a-zA-Z0-9_./:@+-]+$`)

// shellQuote safely quotes an argument for POSIX shells, stripping NUL/CR/LF
// and single-quoting any value that contains characters outside safe ASCII path chars.
func shellQuote(s string) string {
	s = strings.NewReplacer("\x00", "", "\r", "", "\n", "").Replace(s)
	if safeShellArgRe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteArgs(items []string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = shellQuote(s)
	}
	return out
}
