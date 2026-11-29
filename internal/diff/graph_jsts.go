package diff

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	jsSkipDirs = map[string]struct{}{
		".git":         {},
		"node_modules": {},
		"dist":         {},
		"build":        {},
		".next":        {},
		"coverage":     {},
		"vendor":       {},
	}

	jsScanExts = map[string]struct{}{
		".ts":  {},
		".tsx": {},
		".js":  {},
		".jsx": {},
		".mts": {},
		".cts": {},
		".mjs": {},
		".cjs": {},
	}

	jsResolveExts = []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs"}

	jsIndexFiles = []string{
		"index.ts",
		"index.tsx",
		"index.js",
		"index.jsx",
		"index.mts",
		"index.mjs",
	}

	// Matches `import ... from '...'` and `export ... from '...'` (including multiline imports).
	jsFromRe = regexp.MustCompile(`\bfrom\s*['"]([^'"]+)['"]`)
	// Matches side-effect `import '...'`.
	jsSideEffectImportRe = regexp.MustCompile(`(?m)^\s*import\s+['"]([^'"]+)['"]`)
	// Matches CommonJS `require('...')`.
	jsRequireRe = regexp.MustCompile(`\brequire\s*\(\s*['"]([^'"]+)['"]\s*\)`)
	// Matches dynamic `import('...')`.
	jsDynamicImportRe = regexp.MustCompile(`\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)`)
)

type tsPathAlias struct {
	prefix  string
	suffix  string
	hasWild bool
	targets []string
}

type tsPathConfig struct {
	baseURL string
	aliases []tsPathAlias
}

type tsConfigFile struct {
	Extends         json.RawMessage `json:"extends"`
	CompilerOptions struct {
		BaseURL *string             `json:"baseUrl"`
		Paths   map[string][]string `json:"paths"`
	} `json:"compilerOptions"`
}

func loadTSPathConfig(repoDir string) *tsPathConfig {
	var configPath string
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		p := filepath.Join(repoDir, name)
		if _, err := os.Stat(p); err == nil {
			configPath = p
			break
		}
	}
	if configPath == "" {
		return nil
	}
	type pathEntry struct {
		targets []string
		dir     string
	}
	type state struct {
		base  string
		paths map[string]pathEntry
	}
	var read func(string, int, map[string]bool) state
	read = func(file string, depth int, active map[string]bool) state {
		file, _ = filepath.Abs(file)
		if depth > 5 || active[file] {
			return state{}
		}
		active[file] = true
		defer delete(active, file)
		data, err := os.ReadFile(file)
		if err != nil {
			return state{}
		}
		var cfg tsConfigFile
		if json.Unmarshal([]byte(stripJSONC(string(data))), &cfg) != nil {
			return state{}
		}
		var parents []string
		var one string
		if json.Unmarshal(cfg.Extends, &one) == nil {
			parents = []string{one}
		} else {
			_ = json.Unmarshal(cfg.Extends, &parents)
		}
		var result state
		for _, parent := range parents {
			if !strings.HasPrefix(parent, "./") && !strings.HasPrefix(parent, "../") {
				continue
			}
			f := filepath.Join(filepath.Dir(file), filepath.FromSlash(parent))
			if _, err := os.Stat(f); err != nil && !strings.HasSuffix(f, ".json") {
				f += ".json"
			}
			v := read(f, depth+1, active)
			if v.base != "" {
				result.base = v.base
			}
			if v.paths != nil {
				if result.paths == nil {
					result.paths = map[string]pathEntry{}
				}
				for k, targets := range v.paths {
					result.paths[k] = targets
				}
			}
		}
		if cfg.CompilerOptions.BaseURL != nil {
			result.base = filepath.Clean(filepath.Join(filepath.Dir(file), filepath.FromSlash(*cfg.CompilerOptions.BaseURL)))
		}
		if cfg.CompilerOptions.Paths != nil {
			if result.paths == nil {
				result.paths = map[string]pathEntry{}
			}
			for k, targets := range cfg.CompilerOptions.Paths {
				result.paths[k] = pathEntry{targets: targets, dir: filepath.Dir(file)}
			}
		}
		return result
	}
	v := read(configPath, 0, map[string]bool{})
	if len(v.paths) == 0 {
		return nil
	}
	aliases := make([]tsPathAlias, 0, len(v.paths))
	for pattern, entry := range v.paths {
		targets := entry.targets
		if pattern == "" || len(targets) == 0 {
			continue
		}
		a := tsPathAlias{prefix: pattern}
		if idx := strings.IndexByte(pattern, '*'); idx >= 0 {
			a.prefix = pattern[:idx]
			a.suffix = pattern[idx+1:]
			a.hasWild = true
		}
		for _, t := range targets {
			if strings.TrimSpace(t) != "" {
				base := v.base
				if base == "" {
					base = entry.dir
				}
				rel, err := filepath.Rel(repoDir, filepath.Join(base, filepath.FromSlash(t)))
				if err == nil {
					a.targets = append(a.targets, filepath.ToSlash(rel))
				}
			}
		}
		if len(a.targets) > 0 {
			aliases = append(aliases, a)
		}
	}
	sort.Slice(aliases, func(i, j int) bool {
		if aliases[i].hasWild != aliases[j].hasWild {
			return !aliases[i].hasWild
		}
		li, lj := len(aliases[i].prefix)+len(aliases[i].suffix), len(aliases[j].prefix)+len(aliases[j].suffix)
		if li != lj {
			return li > lj
		}
		if aliases[i].prefix != aliases[j].prefix {
			return aliases[i].prefix < aliases[j].prefix
		}
		return aliases[i].suffix < aliases[j].suffix
	})
	return &tsPathConfig{aliases: aliases}
}

func (c *tsPathConfig) matches(spec string) bool {
	if c == nil || spec == "" {
		return false
	}
	if idx := strings.IndexAny(spec, "?#"); idx >= 0 {
		spec = spec[:idx]
	}
	for _, a := range c.aliases {
		if a.matches(spec) {
			return true
		}
	}
	return false
}

func (a tsPathAlias) matches(spec string) bool {
	if !a.hasWild {
		return spec == a.prefix
	}
	return len(spec) >= len(a.prefix)+len(a.suffix) &&
		strings.HasPrefix(spec, a.prefix) &&
		strings.HasSuffix(spec, a.suffix)
}

func (c *tsPathConfig) resolveCandidates(spec string) []string {
	if c == nil || spec == "" {
		return nil
	}
	var candidates []string
	for _, a := range c.aliases {
		if !a.matches(spec) {
			continue
		}
		mid := ""
		if a.hasWild {
			mid = spec[len(a.prefix) : len(spec)-len(a.suffix)]
		}
		for _, target := range a.targets {
			expanded := target
			if a.hasWild && strings.Contains(target, "*") {
				expanded = strings.Replace(target, "*", mid, 1)
			}
			var joined string
			if c.baseURL != "" {
				joined = path.Clean(path.Join(c.baseURL, expanded))
			} else {
				joined = path.Clean(expanded)
			}
			joined = strings.TrimPrefix(joined, "./")
			candidates = append(candidates, joined)
		}
	}
	return candidates
}

// stripJSONC removes // line comments, /* ... */ block comments, and trailing
// commas before '}' or ']' while preserving JSON string literals verbatim.
func stripJSONC(src string) string {
	noComments := stripJSONCComments(src)
	return stripJSONCTrailingCommas(noComments)
}

func stripJSONCComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	inString := false
	escaped := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inString {
			b.WriteByte(ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}

		if ch == '"' {
			inString = true
			b.WriteByte(ch)
			continue
		}

		if ch == '/' && i+1 < len(src) {
			next := src[i+1]
			if next == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) && src[i] == '\n' {
					b.WriteByte('\n')
				}
				continue
			}
			if next == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					if src[i] == '\n' {
						b.WriteByte('\n')
					}
					i++
				}
				i++ // skip closing '/'
				continue
			}
		}

		b.WriteByte(ch)
	}
	return b.String()
}

func stripJSONCTrailingCommas(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	inString := false
	escaped := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inString {
			b.WriteByte(ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}

		if ch == '"' {
			inString = true
			b.WriteByte(ch)
			continue
		}

		if ch == ',' {
			j := i + 1
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue
			}
		}

		b.WriteByte(ch)
	}
	return b.String()
}

func isRelativeJSSpecifier(spec string) bool {
	return spec == "." || spec == ".." ||
		strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../")
}

// ExpandJSReverseImporters scans JS/TS source files in repoDir, extracts relative
// and tsconfig/jsconfig path-alias import/export/require specifiers, resolves them
// to on-disk paths, and returns the sorted, deduplicated transitive closure of
// changedFiles plus all JS/TS importers.
func ExpandJSReverseImporters(repoDir string, changedFiles []string) []string {
	return ExpandJSReverseImportersWS(repoDir, "", nil, changedFiles)
}

func ExpandJSReverseImportersWS(repoRoot, workDirRel string, ws *jsWorkspace, changedRepoRel []string) []string {
	changedRepoRel = append(append([]string(nil), changedRepoRel...), jsExternalImporterSeeds(repoRoot, ws, changedRepoRel)...)
	return scanJSReverseImporters(repoRoot, workDirRel, ws, changedRepoRel, false).files
}

type jsReverseImporters struct {
	files           []string
	aliasDependency string
	affectedSetup   bool
}

func scanJSReverseImporters(repoRoot, workDirRel string, ws *jsWorkspace, changedRepoRel []string, requirePathConfig bool) jsReverseImporters {
	workDirRel = normalizeRepoRel(workDirRel)
	workDir := filepath.Join(repoRoot, filepath.FromSlash(workDirRel))
	cfg := loadTSPathConfig(workDir)
	if requirePathConfig && cfg == nil {
		return jsReverseImporters{}
	}
	if cfg != nil {
		cfg.baseURL = path.Clean(path.Join(workDirRel, cfg.baseURL))
	}
	seeds := map[string]bool{}
	changedPackages := map[string]bool{}
	for _, f := range changedRepoRel {
		f = normalizeRepoRel(f)
		if f == "" || f == ".." || strings.HasPrefix(f, "../") {
			continue
		}
		seeds[f] = true
		if p := ws.packageOf(f); p != nil {
			changedPackages[p.key()] = true
		}
	}
	if len(seeds) == 0 {
		return jsReverseImporters{}
	}
	names := make([]string, 0, len(changedPackages))
	for name := range changedPackages {
		names = append(names, name)
	}
	affected := ws.transitiveDependents(names)
	graph := map[string]map[string]bool{}
	var result jsReverseImporters
	_ = filepath.WalkDir(workDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != workDir {
				if _, ok := jsSkipDirs[d.Name()]; ok {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if _, ok := jsScanExts[strings.ToLower(filepath.Ext(d.Name()))]; !ok {
			return nil
		}
		rel, e := filepath.Rel(repoRoot, p)
		if e != nil {
			return nil
		}
		importer := normalizeRepoRel(rel)
		data, e := os.ReadFile(p)
		if e != nil {
			return nil
		}
		for _, spec := range extractJSSpecifiersWS(string(data), cfg, ws) {
			target := resolveJSSpecifierWithPaths(repoRoot, path.Dir(importer), spec, cfg, ws)
			if target != "" && target != importer {
				if graph[target] == nil {
					graph[target] = map[string]bool{}
				}
				graph[target][importer] = true
			}
			if ws != nil && !isRelativeJSSpecifier(spec) {
				importerPkg := ws.packageOf(importer)
				if cfg.matches(spec) {
					if pkg := ws.packageOf(target); target != "" && pkg != nil && pkg != importerPkg && affected[pkg.key()] {
						seeds[importer] = true
						if label := pkg.label(); result.aliasDependency == "" || label < result.aliasDependency {
							result.aliasDependency = label
						}
					}
				} else if pkg, _ := ws.specPackage(spec); pkg != nil && importerPkg != nil && pkg != importerPkg && affected[pkg.key()] && affected[importerPkg.key()] {
					seeds[importer] = true
				}
			}
		}
		return nil
	})
	expandJSImporterSet(graph, seeds)
	for f := range seeds {
		if workDirRel != "" {
			if !strings.HasPrefix(f, workDirRel+"/") {
				continue
			}
		}
		result.affectedSetup = result.affectedSetup || (!IsTestFile(f) && isJSTestSetup(f))
		result.files = append(result.files, strings.TrimPrefix(f, workDirRel+"/"))
	}
	sort.Strings(result.files)
	return result
}

func expandJSImporterSet(graph map[string]map[string]bool, files map[string]bool) {
	queue := make([]string, 0, len(files))
	for file := range files {
		queue = append(queue, file)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for importer := range graph[cur] {
			if !files[importer] {
				files[importer] = true
				queue = append(queue, importer)
			}
		}
	}
}

func isJSTestSetup(file string) bool {
	base := strings.ToLower(path.Base(file))
	switch path.Ext(base) {
	case ".ts", ".js", ".mjs", ".cjs", ".mts", ".cts", ".jsx", ".tsx":
	default:
		return false
	}
	return strings.HasPrefix(base, "vitest.config.") || strings.HasPrefix(base, "jest.config.") ||
		strings.HasPrefix(base, "vitest.workspace.") || strings.HasPrefix(base, "playwright.config.") ||
		strings.Contains(base, "setup") || strings.Contains(base, "test-env") || strings.Contains(base, "testenv")
}

type jsExternalChanges struct {
	seeds            []string
	escapingPackages map[*jsPackage]bool
	unresolved       []string
}

func (changes jsExternalChanges) sharedFileReason(ws *jsWorkspace, workDirRel string) string {
	if len(changes.unresolved) == 0 {
		return ""
	}
	if changes.escapingPackages[ws.packageOf(workDirRel)] {
		return "shared file changed: " + changes.unresolved[0]
	}
	return ""
}

func jsExternalImporterSeeds(repoRoot string, ws *jsWorkspace, files []string) []string {
	return analyzeJSExternalChanges(repoRoot, ws, files).seeds
}

// analyzeJSExternalChanges follows reverse relative imports through shared files.
func analyzeJSExternalChanges(repoRoot string, ws *jsWorkspace, files []string) jsExternalChanges {
	if ws == nil {
		return jsExternalChanges{}
	}
	seeds, missing, candidates := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range files {
		f = normalizeRepoRel(f)
		owner := ws.packageOf(f)
		if f == ".." || strings.HasPrefix(f, "../") || (owner != nil && owner.Dir != "") {
			continue
		}
		ext := strings.ToLower(path.Ext(f))
		if _, ok := jsScanExts[ext]; ok {
			seeds[f] = true
		} else if ext != "" && ext != ".md" {
			seeds[f] = true
			candidates[f] = true
		}
		if seeds[f] && !isRegularRepoFile(repoRoot, f) {
			missing[f] = true
		}
	}
	if len(seeds) == 0 {
		return jsExternalChanges{}
	}
	result := jsExternalChanges{escapingPackages: map[*jsPackage]bool{}}
	graph := map[string][]string{}
	configs := map[*jsPackage]*tsPathConfig{}
	jsWalkExternalSources(repoRoot, func(importer, source string) {
		owner := ws.packageOf(importer)
		var cfg *tsPathConfig
		var specWorkspace *jsWorkspace
		if len(candidates) > 0 && owner != nil {
			specWorkspace = ws
			var loaded bool
			if cfg, loaded = configs[owner]; !loaded {
				cfg = loadTSPathConfig(filepath.Join(repoRoot, filepath.FromSlash(owner.Dir)))
				if cfg != nil {
					cfg.baseURL = path.Clean(path.Join(owner.Dir, cfg.baseURL))
				}
				configs[owner] = cfg
			}
		}
		for _, spec := range extractJSSpecifiersWS(source, cfg, specWorkspace) {
			clean := spec
			if i := strings.IndexAny(clean, "?#"); i >= 0 {
				clean = clean[:i]
			}
			relative := isRelativeJSSpecifier(clean)
			base := path.Clean(path.Join(path.Dir(importer), clean))
			if relative && owner != nil && owner.Dir != "" && !owner.contains(base) {
				result.escapingPackages[owner] = true
			}
			target := resolveJSSpecifierWithPaths(repoRoot, path.Dir(importer), spec, cfg, specWorkspace)
			if target != "" {
				graph[target] = append(graph[target], importer)
			}
			if len(missing) > 0 {
				bases := []string{}
				if relative {
					bases = append(bases, base)
				} else if cfg != nil {
					bases = cfg.resolveCandidates(clean)
				}
				for _, candidate := range bases {
					deleted := resolveJSBasePathWithExists(candidate, func(f string) bool { return missing[f] })
					if deleted != "" && deleted != target {
						graph[deleted] = append(graph[deleted], importer)
					}
				}
			}
		}
	})
	output := map[string]bool{}
	for seed := range seeds {
		seen := map[string]bool{seed: true}
		queue := []string{seed}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, importer := range graph[cur] {
				if seen[importer] {
					continue
				}
				seen[importer] = true
				owner := ws.packageOf(importer)
				if owner != nil && owner.Dir != "" {
					output[importer] = true
					delete(candidates, seed)
				} else {
					queue = append(queue, importer)
				}
			}
		}
	}
	for importer := range output {
		result.seeds = append(result.seeds, importer)
	}
	sort.Strings(result.seeds)
	for _, f := range files {
		f = normalizeRepoRel(f)
		if candidates[f] {
			result.unresolved = append(result.unresolved, f)
			delete(candidates, f)
		}
	}

	return result
}

func jsWalkExternalSources(repoRoot string, visit func(string, string)) {
	_ = filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != repoRoot {
				if _, skip := jsSkipDirs[d.Name()]; skip || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if _, ok := jsScanExts[strings.ToLower(filepath.Ext(p))]; !ok {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return nil
		}
		data, err := os.ReadFile(p)
		if err == nil {
			visit(normalizeRepoRel(rel), string(data))
		}
		return nil
	})
}

func extractJSSpecifiersWS(src string, pathCfg *tsPathConfig, ws *jsWorkspace) []string {
	seen := make(map[string]struct{})
	var specs []string
	for _, re := range []*regexp.Regexp{jsFromRe, jsSideEffectImportRe, jsRequireRe, jsDynamicImportRe} {
		for _, m := range re.FindAllStringSubmatch(src, -1) {
			if len(m) < 2 {
				continue
			}
			spec := m[1]
			if pkg, _ := ws.specPackage(spec); !isRelativeJSSpecifier(spec) && !pathCfg.matches(spec) && pkg == nil {
				continue
			}
			if _, ok := seen[spec]; ok {
				continue
			}
			seen[spec] = struct{}{}
			specs = append(specs, spec)
		}
	}
	return specs
}

func resolveJSSpecifierWithPaths(repoDir, importerDirRel, spec string, pathCfg *tsPathConfig, workspaces ...*jsWorkspace) string {
	// Strip query or hash fragments if present (e.g. ./foo.js?raw).
	if idx := strings.IndexAny(spec, "?#"); idx >= 0 {
		spec = spec[:idx]
	}
	if spec == "" {
		return ""
	}

	if isRelativeJSSpecifier(spec) {
		base := path.Clean(path.Join(importerDirRel, spec))
		base = strings.TrimPrefix(base, "./")
		if base == ".." || strings.HasPrefix(base, "../") {
			return ""
		}
		return resolveJSBasePath(repoDir, base)
	}

	if pathCfg != nil {
		for _, base := range pathCfg.resolveCandidates(spec) {
			if base == ".." || strings.HasPrefix(base, "../") || path.IsAbs(base) {
				continue
			}
			if resolved := resolveJSBasePath(repoDir, base); resolved != "" {
				return resolved
			}
		}
	}

	if pathCfg.matches(spec) {
		return ""
	}
	if len(workspaces) > 0 && workspaces[0] != nil {
		pkg, sub := workspaces[0].specPackage(spec)
		if pkg != nil {
			if sub == "" {
				return pkg.Entry
			}
			for _, base := range []string{path.Join(pkg.Dir, sub), path.Join(pkg.Dir, "src", sub)} {
				if base != pkg.Dir && pkg.contains(base) {
					if result := resolveJSBasePath(repoDir, base); result != "" {
						return result
					}
				}
			}
		}
	}
	return ""
}

func resolveJSBasePath(repoDir, base string) string {
	return resolveJSBasePathWithExists(base, func(candidate string) bool { return isRegularRepoFile(repoDir, candidate) })
}

func resolveJSBasePathWithExists(base string, exists func(string) bool) string {
	// 1. Exact file match on disk.
	if base != "" && base != "." && exists(base) {
		return base
	}

	// 2. TypeScript ESM extension remapping (e.g. import './foo.js' -> foo.ts / foo.tsx).
	if ext := strings.ToLower(path.Ext(base)); ext != "" {
		stem := strings.TrimSuffix(base, path.Ext(base))
		var tsAlts []string
		switch ext {
		case ".js":
			tsAlts = []string{".ts", ".tsx", ".mts", ".cts"}
		case ".jsx":
			tsAlts = []string{".tsx"}
		case ".mjs":
			tsAlts = []string{".mts"}
		case ".cjs":
			tsAlts = []string{".cts"}
		}
		for _, alt := range tsAlts {
			cand := stem + alt
			if exists(cand) {
				return cand
			}
		}
	}

	// 3. Extensionless file candidates (+ .ts/.tsx/.js/.jsx/.mts/.cts/.mjs/.cjs).
	if base != "" && base != "." {
		for _, ext := range jsResolveExts {
			cand := base + ext
			if exists(cand) {
				return cand
			}
		}
	}

	// 4. Directory barrel index files (/index.ts, /index.tsx, /index.js, /index.jsx, ...).
	for _, idxFile := range jsIndexFiles {
		cand := idxFile
		if base != "" && base != "." {
			cand = path.Join(base, idxFile)
		}
		if exists(cand) {
			return cand
		}
	}

	return ""
}

func isRegularRepoFile(repoDir, relSlash string) bool {
	info, err := os.Stat(filepath.Join(repoDir, filepath.FromSlash(relSlash)))
	return err == nil && !info.IsDir()
}

func normalizeRepoRel(p string) string {
	s := strings.TrimSpace(filepath.ToSlash(p))
	if s == "" {
		return ""
	}
	s = path.Clean(s)
	s = strings.TrimPrefix(s, "./")
	if s == "." {
		return ""
	}
	return s
}
