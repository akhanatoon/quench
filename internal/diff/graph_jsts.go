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
	workDirRel = normalizeRepoRel(workDirRel)
	workDir := filepath.Join(repoRoot, filepath.FromSlash(workDirRel))
	cfg := loadTSPathConfig(workDir)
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
		return nil
	}
	names := make([]string, 0, len(changedPackages))
	for name := range changedPackages {
		names = append(names, name)
	}
	affected := ws.transitiveDependents(names)
	graph := map[string]map[string]bool{}
	extra := map[string]bool{}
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
			if ws != nil && !isRelativeJSSpecifier(spec) && !cfg.matches(spec) {
				pkg, _ := ws.specPackage(spec)
				owner := ws.packageOf(importer)
				if pkg != nil && owner != nil && pkg != owner && affected[pkg.key()] && affected[owner.key()] {
					extra[importer] = true
				}
			}
		}
		return nil
	})
	queue := make([]string, 0, len(seeds)+len(extra))
	for f := range seeds {
		queue = append(queue, f)
	}
	for f := range extra {
		if !seeds[f] {
			seeds[f] = true
			queue = append(queue, f)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for imp := range graph[cur] {
			if !seeds[imp] {
				seeds[imp] = true
				queue = append(queue, imp)
			}
		}
	}
	var out []string
	for f := range seeds {
		if workDirRel != "" {
			if !strings.HasPrefix(f, workDirRel+"/") {
				continue
			}
			f = strings.TrimPrefix(f, workDirRel+"/")
		}
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// jsExternalImporterSeeds maps shared sources outside packages to their direct
// workspace importers, so those packages participate in dependency propagation.
func jsExternalImporterSeeds(repoRoot string, ws *jsWorkspace, files []string) []string {
	if ws == nil {
		return nil
	}
	outside := map[string]bool{}
	missing := map[string]bool{}
	for _, file := range files {
		file = normalizeRepoRel(file)
		if _, ok := jsScanExts[strings.ToLower(path.Ext(file))]; ok && ws.packageOf(file) == nil && file != ".." && !strings.HasPrefix(file, "../") {
			outside[file] = true
			if !isRegularRepoFile(repoRoot, file) {
				missing[file] = true
			}
		}
	}
	if len(outside) == 0 {
		return nil
	}
	var seeds []string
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
		importer := normalizeRepoRel(rel)
		if ws.packageOf(importer) == nil {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, spec := range extractJSRelativeSpecifiers(string(data)) {
			target := resolveJSSpecifier(repoRoot, path.Dir(importer), spec)
			if !outside[target] && len(missing) > 0 {
				// Deleted sources cannot resolve on disk. Use the same candidate
				// order against missing paths, even if another extension now resolves.
				if idx := strings.IndexAny(spec, "?#"); idx >= 0 {
					spec = spec[:idx]
				}
				base := path.Clean(path.Join(path.Dir(importer), spec))
				target = resolveJSBasePathWithExists(base, func(candidate string) bool { return missing[candidate] })
			}
			if outside[target] {
				seeds = append(seeds, importer)
				break
			}
		}
		return nil
	})
	sort.Strings(seeds)
	return seeds
}

func extractJSRelativeSpecifiers(src string) []string {
	return extractJSSpecifiers(src, nil)
}

func extractJSSpecifiers(src string, pathCfg *tsPathConfig) []string {
	return extractJSSpecifiersWS(src, pathCfg, nil)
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

func resolveJSSpecifier(repoDir, importerDirRel, spec string) string {
	return resolveJSSpecifierWithPaths(repoDir, importerDirRel, spec, nil)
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
				if base != pkg.Dir && strings.HasPrefix(base, pkg.Dir+"/") {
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
