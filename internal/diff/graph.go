package diff

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var goModPathRe = regexp.MustCompile(`(?m)^module\s+(\S+)`)
var goWorkTokenRe = regexp.MustCompile(`"(?:\\.|[^"\\])*"|` + "`[^`]*`" + `|//[^\n]*|[()]|[^\s()]+`)

type goWorkspaceModule struct {
	dir        string
	importPath string
}

// stripGoWorkComments removes line comments while preserving quoted paths.
func stripGoWorkComments(text string) string {
	var out strings.Builder
	var quote byte
	escaped := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quote != 0 {
			out.WriteByte(c)
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '`' {
			quote = c
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(text) && text[i+1] == '/' {
			for i < len(text) && text[i] != '\n' {
				i++
			}
			if i < len(text) {
				out.WriteByte('\n')
			}
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// goWorkspaceModules reads only the workspace rooted at dir. A go.mod at dir
// remains the fallback when no go.work is present.
func goWorkspaceModules(dir string) []goWorkspaceModule {
	data, err := os.ReadFile(filepath.Join(dir, "go.work"))
	if err != nil {
		if mod := readGoModPath(dir); mod != "" {
			return []goWorkspaceModule{{dir, mod}}
		}
		return nil
	}
	tokens := goWorkTokenRe.FindAllString(stripGoWorkComments(string(data)), -1)
	var modules []goWorkspaceModule
	inUse, block := false, false
	for _, tok := range tokens {
		if strings.HasPrefix(tok, "//") {
			continue
		}
		if !inUse {
			if tok == "use" {
				inUse = true
			}
			continue
		}
		if tok == "(" {
			block = true
			continue
		}
		if tok == ")" {
			inUse, block = false, false
			continue
		}
		if strings.HasPrefix(tok, `"`) || strings.HasPrefix(tok, "`") {
			unquoted, err := strconv.Unquote(tok)
			if err != nil {
				continue
			}
			tok = unquoted
		}
		moduleDir := tok
		if !filepath.IsAbs(moduleDir) {
			moduleDir = filepath.Join(dir, filepath.FromSlash(moduleDir))
		}
		moduleDir = filepath.Clean(moduleDir)
		if mod := readGoModPath(moduleDir); mod != "" {
			modules = append(modules, goWorkspaceModule{moduleDir, mod})
		}
		if !block {
			inUse = false
		}
	}
	// Longer module paths take precedence when module paths overlap.
	sort.SliceStable(modules, func(i, j int) bool { return len(modules[i].importPath) > len(modules[j].importPath) })
	return modules
}

// ExpandGoReverseImporters scans Go imports in repoDir using go/parser (ImportsOnly)
// and computes the full transitive reverse-importer closure of the changed packages via BFS.
func ExpandGoReverseImporters(repoDir string, changedPkgs []string) []string {
	if len(changedPkgs) == 0 {
		return nil
	}
	modules := goWorkspaceModules(repoDir)
	if len(modules) == 0 {
		return changedPkgs
	}
	replaced := goLocalReplaceModules(repoDir, modules)
	modules = append(modules, replaced...)
	// Longer module paths take precedence when module paths overlap.
	sort.SliceStable(modules, func(i, j int) bool { return len(modules[i].importPath) > len(modules[j].importPath) })

	// Map: imported pkg ("./internal/config") -> set of importer pkgs ("./internal/runner")
	revGraph := make(map[string]map[string]struct{})
	fset := token.NewFileSet()

	for _, module := range modules {
		_ = filepath.WalkDir(module.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if p != module.dir {
					if info, err := os.Stat(filepath.Join(p, "go.mod")); err == nil && !info.IsDir() {
						return filepath.SkipDir
					}
				}
				name := d.Name()
				if name == ".git" || name == "vendor" || name == "node_modules" || name == "testdata" || strings.HasPrefix(name, ".") && name != "." {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".go") {
				return nil
			}

			fileAST, parseErr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if parseErr != nil {
				return nil
			}
			relDir, relErr := filepath.Rel(repoDir, filepath.Dir(p))
			if relErr != nil {
				return nil
			}
			importerPkg := toGoPkgPath(filepath.ToSlash(relDir))

			for _, imp := range fileAST.Imports {
				impPath, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					continue
				}
				for _, target := range modules {
					if impPath != target.importPath && !strings.HasPrefix(impPath, target.importPath+"/") {
						continue
					}
					targetRel := strings.TrimPrefix(strings.TrimPrefix(impPath, target.importPath), "/")
					targetDir := filepath.Join(target.dir, filepath.FromSlash(targetRel))
					rel, err := filepath.Rel(repoDir, targetDir)
					if err != nil {
						break
					}
					targetPkg := toGoPkgPath(filepath.ToSlash(rel))
					if targetPkg != importerPkg {
						if revGraph[targetPkg] == nil {
							revGraph[targetPkg] = make(map[string]struct{})
						}
						revGraph[targetPkg][importerPkg] = struct{}{}
					}
					break
				}
			}
			return nil
		})
	}

	visited := make(map[string]struct{}, len(changedPkgs))
	queue := make([]string, 0, len(changedPkgs))
	for _, pkg := range changedPkgs {
		if _, ok := visited[pkg]; !ok {
			visited[pkg] = struct{}{}
			queue = append(queue, pkg)
		}
	}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for importer := range revGraph[curr] {
			if _, ok := visited[importer]; !ok {
				visited[importer] = struct{}{}
				queue = append(queue, importer)
			}
		}
	}

	// A module mapped only through `replace` is nested without a go.work entry, so
	// `go test` from the root cannot run its packages; its importers cover it. If
	// nothing else remains, keep the packages rather than select no target at all.
	inReplaced := func(pkg string) bool {
		for _, m := range replaced {
			rel, err := filepath.Rel(repoDir, m.dir)
			if err != nil {
				continue
			}
			if r := toGoPkgPath(filepath.ToSlash(rel)); pkg == r || strings.HasPrefix(pkg, r+"/") {
				return true
			}
		}
		return false
	}
	out := make([]string, 0, len(visited))
	var runnable []string
	for pkg := range visited {
		out = append(out, pkg)
		if !inReplaced(pkg) {
			runnable = append(runnable, pkg)
		}
	}
	if len(runnable) > 0 {
		out = runnable
	}
	sort.Strings(out)
	return out
}

var goReplaceRe = regexp.MustCompile(`^(?:replace\s+)?("[^"]+"|\S+)(?:\s+\S+)?\s*=>\s*("[^"]+"|\S+)`)

// goLocalReplaceModules maps `replace X => ./dir` directives (go.mod of each module and
// go.work) to modules rooted at dir, so importers of X are found from edits inside dir.
func goLocalReplaceModules(repoDir string, modules []goWorkspaceModule) []goWorkspaceModule {
	known := map[string]bool{}
	for _, m := range modules {
		known[m.dir] = true
	}
	files := []string{filepath.Join(repoDir, "go.work")}
	for _, m := range modules {
		files = append(files, filepath.Join(m.dir, "go.mod"))
	}
	var out []goWorkspaceModule
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		base := filepath.Dir(file)
		inBlock := false
		for _, line := range strings.Split(stripGoWorkComments(string(data)), "\n") {
			line = strings.TrimSpace(line)
			if inBlock && line == ")" {
				inBlock = false
				continue
			}
			if line == "replace (" || line == "replace(" {
				inBlock = true
				continue
			}
			if !inBlock && !strings.HasPrefix(line, "replace ") {
				continue
			}
			m := goReplaceRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			from, to := m[1], m[2]
			if u, err := strconv.Unquote(from); err == nil {
				from = u
			}
			if u, err := strconv.Unquote(to); err == nil {
				to = u
			} else {
				to = strings.Trim(to, `"`)
			}
			to = strings.ReplaceAll(to, `\`, "/")
			if !strings.HasPrefix(to, "./") && !strings.HasPrefix(to, "../") && to != "." && !filepath.IsAbs(to) {
				continue
			}
			dir := to
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(base, filepath.FromSlash(dir))
			}
			dir = filepath.Clean(dir)
			if rel, err := filepath.Rel(repoDir, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || known[dir] {
				continue
			}
			known[dir] = true
			out = append(out, goWorkspaceModule{dir, from})
		}
	}
	return out
}

func readGoModPath(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return ""
	}
	if m := goModPathRe.FindSubmatch(data); len(m) == 2 {
		modulePath := strings.TrimSpace(string(m[1]))
		if unquoted, err := strconv.Unquote(modulePath); err == nil {
			return unquoted
		}
		return modulePath
	}
	return ""
}

func toGoPkgPath(relSlash string) string {
	relSlash = strings.TrimPrefix(path.Clean(relSlash), "./")
	if relSlash == "" || relSlash == "." {
		return "."
	}
	return "./" + relSlash
}

// FindPythonReverseTests returns transitive Python test importers of changed files.
func FindPythonReverseTests(repoDir string, changedPyFiles []string) []string {
	var tests []string
	for _, f := range ExpandPythonReverseImporters(repoDir, changedPyFiles) {
		if isPythonTestFile(path.Base(f)) {
			tests = append(tests, f)
		}
	}
	return tests
}
