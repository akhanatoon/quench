package diff

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/akhanatoon/quench/internal/config"
)

type jsPackage struct {
	Name, Dir, Entry string
	Deps             []string
}
type jsWorkspace struct {
	byName map[string]*jsPackage
	byDir  map[string]*jsPackage
}

func buildJSWorkspace(root string, dirs []string) *jsWorkspace {
	w := &jsWorkspace{byName: map[string]*jsPackage{}, byDir: map[string]*jsPackage{}}
	deps := map[string][]string{}
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), "package.json"))
		if err != nil {
			continue
		}
		var m struct {
			Name         string                     `json:"name"`
			Exports      json.RawMessage            `json:"exports"`
			Module       string                     `json:"module"`
			Main         string                     `json:"main"`
			Dependencies map[string]json.RawMessage `json:"dependencies"`
			Dev          map[string]json.RawMessage `json:"devDependencies"`
			Peer         map[string]json.RawMessage `json:"peerDependencies"`
			Optional     map[string]json.RawMessage `json:"optionalDependencies"`
		}
		if json.Unmarshal(data, &m) != nil || (m.Name != "" && w.byName[m.Name] != nil) {
			continue
		}
		p := &jsPackage{Name: m.Name, Dir: normalizeRepoRel(dir)}
		var ex any
		_ = json.Unmarshal(m.Exports, &ex)
		if obj, ok := ex.(map[string]any); ok {
			if dot, exists := obj["."]; exists {
				ex = dot
			}
		}
		var candidates []string
		if s, ok := ex.(string); ok {
			candidates = append(candidates, s)
		} else if obj, ok := ex.(map[string]any); ok {
			for _, k := range []string{"import", "default", "require", "types"} {
				if s, ok := obj[k].(string); ok {
					candidates = append(candidates, s)
				}
			}
		}
		candidates = append(candidates, m.Module, m.Main)
		for _, c := range candidates {
			if c == "" {
				continue
			}
			base := path.Clean(path.Join(p.Dir, c))
			if base != p.Dir && !strings.HasPrefix(base, p.Dir+"/") {
				continue
			}
			if p.Entry = resolveJSBasePath(root, base); p.Entry != "" {
				break
			}
		}
		if p.Entry == "" {
			for _, file := range []string{
				"src/index.ts", "src/index.tsx", "src/index.js", "src/index.jsx", "src/index.mjs",
				"index.ts", "index.tsx", "index.js", "index.jsx", "index.mjs",
			} {
				if candidate := path.Join(p.Dir, file); isRegularRepoFile(root, candidate) {
					p.Entry = candidate
					break
				}
			}
		}
		for _, group := range []map[string]json.RawMessage{m.Dependencies, m.Dev, m.Peer, m.Optional} {
			for name := range group {
				deps[p.Dir] = append(deps[p.Dir], name)
			}
		}
		if p.Name != "" {
			w.byName[p.Name] = p
		}
		w.byDir[p.Dir] = p
	}
	if len(w.byDir) == 0 {
		return nil
	}
	for dir, names := range deps {
		p := w.byDir[dir]
		seen := map[string]bool{}
		for _, dep := range names {
			if dep != p.Name && w.byName[dep] != nil && !seen[dep] {
				p.Deps = append(p.Deps, dep)
				seen[dep] = true
			}
		}
		sort.Strings(p.Deps)
	}
	return w
}

// Unnamed packages still need an identity for ownership and dependency traversal.
func (p *jsPackage) key() string {
	if p.Name == "" {
		return "\x00" + p.Dir
	}
	return p.Name
}

func (w *jsWorkspace) packageOf(file string) *jsPackage {
	if w == nil {
		return nil
	}
	file = normalizeRepoRel(file)
	var best *jsPackage
	for dir, p := range w.byDir {
		if (file == dir || strings.HasPrefix(file, dir+"/")) && (best == nil || len(dir) > len(best.Dir)) {
			best = p
		}
	}
	return best
}

func (w *jsWorkspace) transitiveDependents(names []string) map[string]bool {
	seen := map[string]bool{}
	var queue []string
	if w == nil {
		return seen
	}
	for _, name := range names {
		if !seen[name] {
			seen[name] = true
			queue = append(queue, name)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, p := range w.byDir {
			n := p.key()
			for _, d := range p.Deps {
				if d == cur && !seen[n] {
					seen[n] = true
					queue = append(queue, n)
				}
			}
		}
	}
	return seen
}

func (w *jsWorkspace) specPackage(spec string) (*jsPackage, string) {
	if w == nil {
		return nil, ""
	}
	if idx := strings.IndexAny(spec, "?#"); idx >= 0 {
		spec = spec[:idx]
	}
	parts := strings.Split(spec, "/")
	n := 1
	if strings.HasPrefix(spec, "@") {
		n = 2
	}
	if len(parts) < n {
		return nil, ""
	}
	name := strings.Join(parts[:n], "/")
	return w.byName[name], strings.Join(parts[n:], "/")
}

func isJSTestCheck(check config.CheckConfig) bool {
	return check.Kind == config.KindTest || (check.Kind == "" && strings.Contains(strings.ToLower(check.Name), "test"))
}

func jsCheckTargets(repoRoot, workDir string, ws *jsWorkspace, check config.CheckConfig, changedRepoRel, deletedRepoRel, matched []string) []string {
	if isJSRelatedCommand(check.Command) {
		return matched
	}
	if ws != nil {
		seeds := append(append([]string(nil), changedRepoRel...), deletedRepoRel...)
		return filterByExtensions(ExpandJSReverseImportersWS(repoRoot, check.WorkingDir, ws, seeds), check.Extensions)
	}
	return filterByExtensions(ExpandJSReverseImporters(workDir, matched), check.Extensions)
}

func isJSRelatedCommand(command string) bool {
	return strings.Contains(command, "vitest related") || strings.Contains(command, "--findRelatedTests")
}

func resolvedJSTargets(check config.CheckConfig, targets []string) ResolvedCheck {
	res := ResolvedCheck{
		Command:      replacePlaceholders(check.Command, quoteArgs(targets), "./...", strings.Join(quoteArgs(targets), " ")),
		WorkingDir:   check.WorkingDir,
		MatchedFiles: targets,
	}
	if check.Scope == config.ScopeMappedTests {
		res.TargetTests = targets
	}
	return res
}

// resolveJSWorkspaceDependency handles checks with no matching local source changes.
func resolveJSWorkspaceDependency(repoRoot, workDir string, ws *jsWorkspace, check config.CheckConfig, changed, deleted []string) (ResolvedCheck, bool) {
	owner := ws.packageOf(check.WorkingDir)
	if owner == nil {
		return ResolvedCheck{}, false
	}
	changedNames := map[string]bool{}
	for _, files := range [][]string{changed, deleted} {
		for _, file := range files {
			if pkg := ws.packageOf(file); pkg != nil && pkg != owner {
				changedNames[pkg.key()] = true
			}
		}
	}
	var dependencies []string
	for name := range changedNames {
		if ws.transitiveDependents([]string{name})[owner.key()] {
			dependencies = append(dependencies, name)
		}
	}
	if len(dependencies) == 0 {
		return ResolvedCheck{}, false
	}
	sort.Strings(dependencies)
	res := ResolvedCheck{WorkingDir: check.WorkingDir}
	reason := "workspace dependency changed: " + dependencies[0]
	if isJSRelatedCommand(check.Command) {
		res.FullSuite = true
		res.FullSuiteReason = reason + " (related-tests command)"
		res.Command = expandFullSuiteCommand(workDir, check.Command)
		return res, true
	}
	if check.Kind == config.KindLint {
		res.Skip = true
		res.SkipReason = "only workspace dependencies changed"
		return res, true
	}
	if check.Kind != config.KindTypecheck && check.Kind != config.KindBuild &&
		check.Scope != config.ScopeProject && check.Scope != config.ScopeChangedPackages && isJSTestCheck(check) {
		allChanged := append(append([]string(nil), changed...), deleted...)
		targets := filterByExtensions(ExpandJSReverseImportersWS(repoRoot, check.WorkingDir, ws, allChanged), check.Extensions)
		if len(targets) > 0 {
			return resolvedJSTargets(check, targets), true
		}
		reason += " (no direct importers found)"
	}
	res.FullSuite = true
	res.FullSuiteReason = reason
	res.Command = expandFullSuiteCommand(workDir, check.Command)
	return res, true
}
