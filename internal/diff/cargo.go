package diff

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type cargoCrate struct {
	Name, Dir string
	Deps      []string
}
type cargoWorkspace struct {
	Crates []cargoCrate
	// FullReason, when set, means the manifests use a construct that cannot be
	// mapped safely; any non-doc change must run the full suite.
	FullReason string
}
type cargoDep struct {
	path      string
	pkg       string // `package = "..."` rename target, empty when the alias is the package name
	workspace bool
}
type cargoManifest struct {
	workspace        bool
	name             string
	members, exclude []string
	deps             map[string]cargoDep
	patches          map[string]string // patched dependency name -> root-relative path
	patchUnparsed    bool
}

var cargoFieldRE = regexp.MustCompile(`(?:^|[,\s{])(?:"([^"]+)"|'([^']+)'|([\w-]+))\s*=\s*("[^"\\]*"|'[^'\\]*'|true|false)`)

func cargoUnquote(s string) string { return strings.Trim(s, `"'`) }
func cargoFields(s string) map[string]string {
	out := map[string]string{}
	for _, m := range cargoFieldRE.FindAllStringSubmatch(s, -1) {
		k := m[1]
		if k == "" {
			k = m[2]
		}
		if k == "" {
			k = m[3]
		}
		out[k] = cargoUnquote(m[4])
	}
	return out
}
func cargoStrings(s string) []string {
	var out []string
	for _, m := range tomlQuotedStringRe.FindAllStringSubmatch(s, -1) {
		v := m[1]
		if v == "" {
			v = m[2]
		}
		out = append(out, v)
	}
	return out
}
func cargoDepSection(s string) (string, bool) {
	// The last dependency table name is outside target selector quotes.
	for _, kind := range []string{"dependencies", "dev-dependencies", "build-dependencies"} {
		if s == kind || strings.HasSuffix(s, "."+kind) {
			return "", true
		}
		if i := strings.LastIndex(s, "."+kind+"."); i >= 0 {
			return cargoUnquote(strings.TrimSpace(s[i+len(kind)+2:])), true
		}
		if strings.HasPrefix(s, kind+".") {
			return cargoUnquote(strings.TrimSpace(s[len(kind)+1:])), true
		}
	}
	return "", false
}

// cargoDottedKey splits an unquoted dotted TOML key ("alias.path") into name and field.
func cargoDottedKey(k string) (string, string) {
	if k != "" && (k[0] == '"' || k[0] == '\'') {
		if end := strings.IndexByte(k[1:], k[0]); end >= 0 {
			if rest := strings.TrimSpace(k[end+2:]); strings.HasPrefix(rest, ".") {
				return k[1 : end+1], strings.TrimSpace(rest[1:])
			}
		}
	} else {
		if i := strings.LastIndex(k, "."); i >= 0 {
			return cargoUnquote(strings.TrimSpace(k[:i])), strings.TrimSpace(k[i+1:])
		}
	}
	return cargoUnquote(k), ""
}

// consumePatch records [patch.<registry>] entries that point at local paths.
// Anything it cannot interpret sets patchUnparsed so callers can over-select.
func consumePatch(m *cargoManifest, section, k, v string) {
	rest := strings.TrimPrefix(strings.TrimPrefix(section, "patch"), ".")
	if rest == "" {
		m.patchUnparsed = true
		return
	}
	// Strip the registry name (possibly a quoted URL) to see whether a crate sub-table follows.
	after := ""
	if rest[0] == '"' || rest[0] == '\'' {
		end := strings.IndexByte(rest[1:], rest[0])
		if end < 0 {
			m.patchUnparsed = true
			return
		}
		after = rest[end+2:]
	} else if i := strings.Index(rest, "."); i >= 0 {
		after = rest[i:]
	}
	if after != "" {
		if !strings.HasPrefix(after, ".") {
			m.patchUnparsed = true
			return
		}
		if k == "path" {
			m.patches[cargoUnquote(strings.TrimSpace(after[1:]))] = cargoUnquote(v)
		}
		return
	}
	key, field := cargoDottedKey(k)
	switch {
	case field == "path":
		m.patches[key] = cargoUnquote(v)
	case field != "":
	case cargoFields(v)["path"] != "":
		m.patches[key] = cargoFields(v)["path"]
	case !strings.Contains(v, "="):
		m.patchUnparsed = true
	}
}

func readCargoManifest(filename string) cargoManifest {
	m := cargoManifest{deps: map[string]cargoDep{}, patches: map[string]string{}}
	data, err := os.ReadFile(filename)
	if err != nil {
		return m
	}
	section := ""
	pendingKey, pendingValue := "", ""
	consume := func(k, v string) {
		if section == "workspace" {
			if k == "members" {
				m.members = append(m.members, cargoStrings(v)...)
			}
			if k == "exclude" {
				m.exclude = append(m.exclude, cargoStrings(v)...)
			}
			return
		}
		if section == "package" && k == "name" {
			vals := cargoStrings(v)
			if len(vals) > 0 {
				m.name = vals[0]
			}
			return
		}
		if section == "workspace.dependencies" {
			key, field := cargoDottedKey(k)
			d := m.deps["workspace:"+key]
			if field == "path" {
				d.path = cargoUnquote(v)
			} else if field == "package" {
				d.pkg = cargoUnquote(v)
			} else if field == "" {
				f := cargoFields(v)
				d.path = f["path"]
				d.pkg = f["package"]
			}
			m.deps["workspace:"+key] = d
			return
		}
		if section == "patch" || strings.HasPrefix(section, "patch.") {
			consumePatch(&m, section, k, v)
			return
		}
		if strings.HasPrefix(section, "workspace.dependencies.") {
			alias := cargoUnquote(strings.TrimSpace(strings.TrimPrefix(section, "workspace.dependencies.")))
			d := m.deps["workspace:"+alias]
			switch k {
			case "path":
				d.path = cargoUnquote(v)
			case "package":
				d.pkg = cargoUnquote(v)
			}
			m.deps["workspace:"+alias] = d
			return
		}
		sub, ok := cargoDepSection(section)
		if !ok {
			return
		}
		if sub != "" {
			d := m.deps[sub]
			switch k {
			case "path":
				d.path = cargoUnquote(v)
			case "package":
				d.pkg = cargoUnquote(v)
			case "workspace":
				d.workspace = strings.TrimSpace(v) == "true"
			}
			m.deps[sub] = d
			return
		}
		// Dotted dependency keys and inline tables use the same representation.
		key, field := cargoDottedKey(k)
		d := m.deps[key]
		fields := cargoFields(v)
		if field == "path" {
			d.path = cargoUnquote(v)
		} else if field == "package" {
			d.pkg = cargoUnquote(v)
		} else if field == "workspace" {
			d.workspace = strings.TrimSpace(v) == "true"
		} else {
			if fields["path"] != "" {
				d.path = fields["path"]
			}
			if fields["package"] != "" {
				d.pkg = fields["package"]
			}
			if fields["workspace"] == "true" {
				d.workspace = true
			}
		}
		m.deps[key] = d
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(stripTOMLComment(line))
		if line == "" {
			continue
		}
		if pendingKey != "" {
			pendingValue += " " + line
			if strings.Count(pendingValue, "[") <= strings.Count(pendingValue, "]") && strings.Count(pendingValue, "{") <= strings.Count(pendingValue, "}") {
				consume(pendingKey, pendingValue)
				pendingKey, pendingValue = "", ""
			}
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			if section == "workspace" {
				m.workspace = true
			}
			continue
		}
		i := strings.Index(line, "=")
		if i < 0 {
			continue
		}
		k, v := strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
		if strings.Count(v, "[") > strings.Count(v, "]") || strings.Count(v, "{") > strings.Count(v, "}") {
			pendingKey, pendingValue = k, v
			continue
		}
		consume(k, v)
	}
	return m
}
func loadCargoWorkspace(workDir string) *cargoWorkspace {
	root := readCargoManifest(filepath.Join(workDir, "Cargo.toml"))
	if !root.workspace {
		return nil
	}
	ws := &cargoWorkspace{}
	if root.patchUnparsed {
		ws.FullReason = "unparsed [patch] section in Cargo.toml"
	}
	excluded := map[string]bool{}
	tooDeep := false
	expand := func(pattern string) []string {
		if strings.Contains(pattern, "**") {
			out, truncated := cargoDoublestar(workDir, pattern)
			tooDeep = tooDeep || truncated
			return out
		}
		matches, _ := filepath.Glob(filepath.Join(workDir, filepath.FromSlash(pattern)))
		if len(matches) == 0 && !strings.ContainsAny(pattern, "*?[") {
			matches = []string{filepath.Join(workDir, filepath.FromSlash(pattern))}
		}
		return matches
	}
	for _, pattern := range root.exclude {
		for _, p := range expand(pattern) {
			rel, e := filepath.Rel(workDir, p)
			if e == nil {
				excluded[filepath.ToSlash(rel)] = true
			}
		}
	}
	dirs := map[string]bool{}
	if root.name != "" {
		dirs["."] = true
	}
	for _, pattern := range root.members {
		for _, p := range expand(pattern) {
			rel, e := filepath.Rel(workDir, p)
			if e == nil {
				dir := filepath.ToSlash(rel)
				if dir != ".." && !strings.HasPrefix(dir, "../") && !excluded[dir] {
					dirs[dir] = true
				}
			}
		}
	}
	if tooDeep && ws.FullReason == "" {
		ws.FullReason = "workspace glob too deep"
	}
	manifests := map[string]cargoManifest{}
	var sorted []string
	for dir := range dirs {
		sorted = append(sorted, dir)
	}
	sort.Strings(sorted)
	for _, dir := range sorted {
		m := readCargoManifest(filepath.Join(workDir, filepath.FromSlash(dir), "Cargo.toml"))
		if m.name != "" {
			manifests[dir] = m
			ws.Crates = append(ws.Crates, cargoCrate{Name: m.name, Dir: dir})
		}
	}
	byDir := map[string]string{}
	byName := map[string]bool{}
	for _, c := range ws.Crates {
		byDir[c.Dir] = c.Name
		byName[c.Name] = true
	}
	for i := range ws.Crates {
		c := &ws.Crates[i]
		seen := map[string]bool{}
		for key, d := range manifests[c.Dir].deps {
			if strings.HasPrefix(key, "workspace:") {
				continue
			}
			base := c.Dir
			if d.workspace {
				d = root.deps["workspace:"+key]
				pkgName := key
				if d.pkg != "" {
					pkgName = d.pkg
				}
				if d.path == "" && byName[pkgName] && pkgName != c.Name && !seen[pkgName] {
					seen[pkgName] = true
					c.Deps = append(c.Deps, pkgName)
				}
				base = "."
			}
			if d.path == "" {
				continue
			}
			dir := path.Clean(path.Join(base, filepath.ToSlash(d.path)))
			if name := byDir[dir]; name != "" && name != c.Name && !seen[name] {
				seen[name] = true
				c.Deps = append(c.Deps, name)
			}
		}
		// [patch.*] redirects a registry dependency to a local member.
		for key, d := range manifests[c.Dir].deps {
			if strings.HasPrefix(key, "workspace:") {
				continue
			}
			// Patches name the package, not the local alias of a renamed dependency.
			pkgName := key
			if d.workspace {
				d = root.deps["workspace:"+key]
			}
			if d.pkg != "" {
				pkgName = d.pkg
			}
			p, ok := root.patches[pkgName]
			if !ok {
				continue
			}
			if name := byDir[path.Clean(filepath.ToSlash(p))]; name != "" && name != c.Name && !seen[name] {
				seen[name] = true
				c.Deps = append(c.Deps, name)
			}
		}
		sort.Strings(c.Deps)
	}
	return ws
}
func (w *cargoWorkspace) crateOf(fileRel string) *cargoCrate {
	fileRel = path.Clean(strings.ReplaceAll(fileRel, `\`, `/`))
	var best *cargoCrate
	for i := range w.Crates {
		c := &w.Crates[i]
		if (c.Dir == "." && cargoRootOwns(fileRel)) || (c.Dir != "." && (fileRel == c.Dir || strings.HasPrefix(fileRel, c.Dir+"/"))) {
			if best == nil || len(c.Dir) > len(best.Dir) {
				best = c
			}
		}
	}
	return best
}
func (w *cargoWorkspace) transitiveDependents(names []string) []string {
	seen := map[string]bool{}
	queue := append([]string(nil), names...)
	for _, n := range queue {
		seen[n] = true
	}
	var out []string
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, c := range w.Crates {
			if seen[c.Name] {
				continue
			}
			for _, d := range c.Deps {
				if d == n {
					seen[c.Name] = true
					queue = append(queue, c.Name)
					out = append(out, c.Name)
					break
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// cargoRootOwns reports whether a root-package crate owns the path; other files
// below the workspace root belong to no member.
func cargoRootOwns(fileRel string) bool {
	if fileRel == "build.rs" || fileRel == "Cargo.toml" {
		return true
	}
	if i := strings.Index(fileRel, "/"); i >= 0 {
		switch fileRel[:i] {
		case "src", "tests", "benches", "examples":
			return true
		}
		return false
	}
	// Root READMEs are commonly pulled in with include_str!/#![doc = ...].
	return strings.HasPrefix(strings.ToUpper(fileRel), "README")
}

var cargoGlobMaxDepth = 8

// cargoDoublestar expands a pattern containing "**" (zero or more directories)
// by walking workDir. It returns absolute directory paths, and true when the
// depth limit cut off directories that were not examined.
func cargoDoublestar(workDir, pattern string) ([]string, bool) {
	segs := strings.Split(path.Clean(filepath.ToSlash(pattern)), "/")
	var out []string
	truncated := false
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		var relSegs []string
		if rel != "" {
			relSegs = strings.Split(rel, "/")
		}
		if cargoSegsMatch(segs, relSegs) {
			out = append(out, filepath.Join(workDir, filepath.FromSlash(rel)))
		}
		entries, err := os.ReadDir(filepath.Join(workDir, filepath.FromSlash(rel)))
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || name == "target" || name == "node_modules" || strings.HasPrefix(name, ".") {
				continue
			}
			if depth >= cargoGlobMaxDepth {
				truncated = true
				return
			}
			walk(path.Join(rel, name), depth+1)
		}
	}
	walk("", 0)
	return out, truncated
}

func cargoSegsMatch(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if cargoSegsMatch(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], segs[0])
	return err == nil && ok && cargoSegsMatch(pat[1:], segs[1:])
}
