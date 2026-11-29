package diff

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type pyImport struct {
	Module string
	Names  []string
	Level  int
}

// pythonTokens masks comments and strings before tokenizing, preserving logical lines.
func pythonTokens(src string) []string {
	var clean strings.Builder
	for i := 0; i < len(src); {
		c := src[i]
		if c == '#' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '\'' || c == '"' {
			q := c
			triple := i+2 < len(src) && src[i+1] == q && src[i+2] == q
			n := 1
			if triple {
				n = 3
			}
			i += n
			clean.WriteByte(' ')
			for i < len(src) {
				if src[i] == '\\' {
					i++
					if i < len(src) {
						if src[i] == '\n' {
							clean.WriteByte('\n')
						}
						i++
					}
					continue
				}
				if src[i] == q && (!triple || (i+2 < len(src) && src[i+1] == q && src[i+2] == q)) {
					i += n
					break
				}
				if src[i] == '\n' {
					clean.WriteByte('\n')
					if !triple {
						i++
						break
					}
				}
				i++
			}
			continue
		}
		if c == '\\' && i+1 < len(src) && src[i+1] == '\n' {
			clean.WriteByte(' ')
			i += 2
			continue
		}
		if c == '\\' && i+2 < len(src) && src[i+1] == '\r' && src[i+2] == '\n' {
			clean.WriteByte(' ')
			i += 3
			continue
		}
		clean.WriteByte(c)
		i++
	}
	s := clean.String()
	var tokens []string
	for i := 0; i < len(s); {
		c := s[i]
		if c == '\n' || c == ';' {
			tokens = append(tokens, "\n")
			i++
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\f' {
			i++
			continue
		}
		if c == '_' || unicode.IsLetter(rune(c)) {
			start := i
			i++
			for i < len(s) && (s[i] == '_' || unicode.IsLetter(rune(s[i])) || unicode.IsDigit(rune(s[i]))) {
				i++
			}
			tokens = append(tokens, s[start:i])
			continue
		}
		tokens = append(tokens, string(c))
		i++
	}
	return tokens
}

func extractPythonImports(src string) []pyImport {
	t := pythonTokens(src)
	var out []pyImport
	for i := 0; i < len(t); i++ {
		if t[i] != "import" && t[i] != "from" {
			continue
		}
		// Ignore attribute accesses and the import token belonging to a from statement.
		if i > 0 && t[i-1] == "." {
			continue
		}
		if t[i] == "import" {
			j := i + 1
			for j < len(t) && t[j] != "\n" {
				if !pyIdent(t[j]) {
					break
				}
				mod := t[j]
				j++
				for j+1 < len(t) && t[j] == "." && pyIdent(t[j+1]) {
					mod += "." + t[j+1]
					j += 2
				}
				out = append(out, pyImport{Module: mod})
				if j < len(t) && t[j] == "as" {
					j += 2
				}
				if j >= len(t) || t[j] != "," {
					break
				}
				j++
			}
			i = j - 1
			continue
		}
		j := i + 1
		level := 0
		for j < len(t) && t[j] == "." {
			level++
			j++
		}
		mod := ""
		if j < len(t) && pyIdent(t[j]) && t[j] != "import" {
			mod = t[j]
			j++
			for j+1 < len(t) && t[j] == "." && pyIdent(t[j+1]) {
				mod += "." + t[j+1]
				j += 2
			}
		}
		if j >= len(t) || t[j] != "import" {
			continue
		}
		j++
		paren := false
		if j < len(t) && t[j] == "(" {
			paren = true
			j++
		}
		var names []string
		for j < len(t) {
			if t[j] == "\n" {
				if paren {
					j++
					continue
				}
				break
			}
			if t[j] == ")" {
				j++
				break
			}
			if t[j] == "," {
				j++
				continue
			}
			if !pyIdent(t[j]) && t[j] != "*" {
				break
			}
			names = append(names, t[j])
			j++
			if j < len(t) && t[j] == "as" {
				j += 2
			}
		}
		out = append(out, pyImport{Module: mod, Names: names, Level: level})
		i = j - 1
	}
	return out
}
func pyIdent(s string) bool {
	return len(s) > 0 && (s[0] == '_' || s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z')
}

type pyModuleIndex struct {
	modules map[string][]string
	files   map[string]bool
	tests   []string
	ok      bool
	roots   []string
}

func buildPythonModuleIndex(repoDir string, srcRoots []string) *pyModuleIndex {
	idx := &pyModuleIndex{modules: map[string][]string{}, files: map[string]bool{}, ok: true}
	idx.roots = append(idx.roots, srcRoots...)
	if len(srcRoots) == 0 {
		idx.roots = append(idx.roots, "src")
	}
	idx.roots = append(idx.roots, ".")
	skip := map[string]bool{"node_modules": true, "__pycache__": true, "site-packages": true, ".git": true, ".tox": true}
	conditional := map[string]bool{"build": true, "dist": true, "env": true, "venv": true, ".venv": true}
	rootDirs := map[string]bool{filepath.Clean(repoDir): true}
	for _, r := range idx.roots {
		rootDirs[filepath.Clean(filepath.Join(repoDir, filepath.FromSlash(r)))] = true
	}
	err := filepath.WalkDir(repoDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			idx.ok = false
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != repoDir {
				name := d.Name()
				if skip[name] {
					return filepath.SkipDir
				}
				if conditional[name] {
					if rootDirs[filepath.Dir(p)] {
						return filepath.SkipDir
					}
					if _, e := os.Stat(filepath.Join(p, "pyvenv.cfg")); e == nil {
						return filepath.SkipDir
					}
				} else if strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".py") {
			return nil
		}
		rel, e := filepath.Rel(repoDir, p)
		if e != nil {
			idx.ok = false
			return nil
		}
		rel = filepath.ToSlash(rel)
		idx.files[rel] = true
		if isPythonTestFile(d.Name()) {
			idx.tests = append(idx.tests, rel)
		}
		for _, root := range idx.roots {
			root = path.Clean(filepath.ToSlash(root))
			sub := rel
			if root != "." {
				if !strings.HasPrefix(rel, root+"/") {
					continue
				}
				sub = strings.TrimPrefix(rel, root+"/")
			}
			sub = strings.TrimSuffix(sub, ".py")
			if sub == "__init__" {
				continue
			}
			sub = strings.TrimSuffix(sub, "/__init__")
			module := strings.ReplaceAll(sub, "/", ".")
			if module != "" {
				idx.modules[module] = append(idx.modules[module], rel)
			}
		}
		return nil
	})
	if err != nil {
		idx.ok = false
	}
	sort.Strings(idx.tests)
	return idx
}
func (idx *pyModuleIndex) resolve(importerFile string, imp pyImport) []string {
	module := imp.Module
	if imp.Level > 0 {
		importerFile = filepath.ToSlash(importerFile)
		var relative string
		for _, root := range idx.roots {
			root = path.Clean(filepath.ToSlash(root))
			if root == "." {
				relative = importerFile
				break
			}
			if strings.HasPrefix(importerFile, root+"/") {
				relative = strings.TrimPrefix(importerFile, root+"/")
				break
			}
		}
		pkg := path.Dir(relative)
		if pkg == "." {
			pkg = ""
		}
		parts := []string{}
		if pkg != "" {
			parts = strings.Split(pkg, "/")
		}
		up := imp.Level - 1
		if up > len(parts) {
			return nil
		}
		parts = parts[:len(parts)-up]
		if module != "" {
			parts = append(parts, strings.Split(module, ".")...)
		}
		module = strings.Join(parts, ".")
	}
	seen := map[string]bool{}
	add := func(m string) {
		for _, f := range idx.modules[m] {
			seen[f] = true
		}
	}
	if module != "" {
		add(module)
	}
	for _, name := range imp.Names {
		if name != "*" {
			m := name
			if module != "" {
				m = module + "." + name
			}
			add(m)
		}
	}
	// Importing a submodule also executes each package initializer.
	if module != "" {
		parts := strings.Split(module, ".")
		for i := 1; i < len(parts); i++ {
			for _, f := range idx.modules[strings.Join(parts[:i], ".")] {
				if path.Base(f) == "__init__.py" {
					seen[f] = true
				}
			}
		}
	}
	var out []string
	for f := range seen {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}
func ExpandPythonReverseImporters(repoDir string, changed []string) []string {
	idx := buildPythonModuleIndex(repoDir, pythonSrcRoots(repoDir))
	return expandPythonReverseImporters(repoDir, changed, idx)
}
func expandPythonReverseImporters(repoDir string, changed []string, idx *pyModuleIndex) []string {
	return bfsPythonImporters(pythonReverseGraph(repoDir, idx), changed)
}

// pythonReverseGraph maps each repo file to the files that import it.
func pythonReverseGraph(repoDir string, idx *pyModuleIndex) map[string][]string {
	reverse := map[string][]string{}
	for f := range idx.files {
		data, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(f)))
		if err != nil {
			idx.ok = false
			continue
		}
		for _, imp := range extractPythonImports(string(data)) {
			for _, dep := range idx.resolve(f, imp) {
				reverse[dep] = append(reverse[dep], f)
			}
		}
	}
	return reverse
}

func bfsPythonImporters(reverse map[string][]string, changed []string) []string {
	seen := map[string]bool{}
	queue := []string{}
	for _, f := range changed {
		f = filepath.ToSlash(f)
		if !seen[f] {
			seen[f] = true
			queue = append(queue, f)
		}
	}
	var out []string
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		for _, next := range reverse[f] {
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
				out = append(out, next)
			}
		}
	}
	sort.Strings(out)
	return out
}
