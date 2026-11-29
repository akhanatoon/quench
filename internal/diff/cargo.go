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
type cargoWorkspace struct{ Crates []cargoCrate }
type cargoDep struct {
	path      string
	workspace bool
}
type cargoManifest struct {
	workspace        bool
	name             string
	members, exclude []string
	deps             map[string]cargoDep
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
func readCargoManifest(filename string) cargoManifest {
	m := cargoManifest{deps: map[string]cargoDep{}}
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
			fields := cargoFields(v)
			m.deps["workspace:"+cargoUnquote(k)] = cargoDep{path: fields["path"]}
			return
		}
		if strings.HasPrefix(section, "workspace.dependencies.") {
			alias := cargoUnquote(strings.TrimSpace(strings.TrimPrefix(section, "workspace.dependencies.")))
			if k == "path" {
				m.deps["workspace:"+alias] = cargoDep{path: cargoUnquote(v)}
			}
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
			case "workspace":
				d.workspace = strings.TrimSpace(v) == "true"
			}
			m.deps[sub] = d
			return
		}
		// Dotted dependency keys and inline tables use the same representation.
		key := cargoUnquote(k)
		field := ""
		if i := strings.LastIndex(k, "."); i >= 0 {
			key = cargoUnquote(strings.TrimSpace(k[:i]))
			field = strings.TrimSpace(k[i+1:])
		}
		d := m.deps[key]
		fields := cargoFields(v)
		if field == "path" {
			d.path = cargoUnquote(v)
		} else if field == "workspace" {
			d.workspace = strings.TrimSpace(v) == "true"
		} else {
			if fields["path"] != "" {
				d.path = fields["path"]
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
	excluded := map[string]bool{}
	expand := func(pattern string) []string {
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
				if d.path == "" && byName[key] && key != c.Name && !seen[key] {
					seen[key] = true
					c.Deps = append(c.Deps, key)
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
		sort.Strings(c.Deps)
	}
	return ws
}
func (w *cargoWorkspace) crateOf(fileRel string) *cargoCrate {
	fileRel = path.Clean(strings.ReplaceAll(fileRel, `\`, `/`))
	var best *cargoCrate
	for i := range w.Crates {
		c := &w.Crates[i]
		if c.Dir == "." || fileRel == c.Dir || strings.HasPrefix(fileRel, c.Dir+"/") {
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
