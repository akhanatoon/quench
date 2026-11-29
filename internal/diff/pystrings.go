package diff

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// pythonDynamicallyLoaded reports files that are typically reached by name or
// configuration rather than by an import statement.
func pythonDynamicallyLoaded(f string) bool {
	f = cleanSlash(f)
	base := path.Base(f)
	if strings.HasPrefix(base, "settings") {
		return true
	}
	switch base {
	case "urls.py", "wsgi.py", "asgi.py", "apps.py", "setup.py", "manage.py", "noxfile.py", "fabfile.py", "tasks.py", "celery.py":
		return true
	}
	for _, s := range strings.Split(path.Dir(f), "/") {
		if s == "migrations" {
			return true
		}
		if (s == "tests" || s == "test") && !isPythonTestFile(base) {
			return true
		}
	}
	return false
}

// pythonStringLiterals returns the contents of the string literals in src.
func pythonStringLiterals(src string) []string {
	var out []string
	for i := 0; i < len(src); {
		c := src[i]
		if c == '#' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c != '\'' && c != '"' {
			i++
			continue
		}
		triple := i+2 < len(src) && src[i+1] == c && src[i+2] == c
		n := 1
		if triple {
			n = 3
		}
		i += n
		start := i
		for i < len(src) {
			if src[i] == '\\' {
				i += 2
				continue
			}
			if src[i] == c && (!triple || (i+2 < len(src) && src[i+1] == c && src[i+2] == c)) {
				break
			}
			if src[i] == '\n' && !triple {
				break
			}
			i++
		}
		end := i
		if end > len(src) {
			end = len(src)
		}
		if start <= end {
			out = append(out, src[start:end])
		}
		i += n
	}
	return out
}

func pyIsIDByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// pyStringMentions reports whether s contains dotted as a whole dotted name
// (optionally followed by more segments). Single-segment names must start s
// so ordinary words do not match.
func pyStringMentions(s, dotted string) bool {
	for off := 0; off < len(s); {
		k := strings.Index(s[off:], dotted)
		if k < 0 {
			return false
		}
		a := off + k
		b := a + len(dotted)
		off = a + 1
		if a > 0 && (pyIsIDByte(s[a-1]) || s[a-1] == '.') {
			continue
		}
		if b < len(s) && pyIsIDByte(s[b]) {
			continue
		}
		if !strings.Contains(dotted, ".") && a != 0 {
			continue
		}
		return true
	}
	return false
}

// pythonStringScan finds test and conftest files that name a module inside a
// string literal, and detects repos that load code by name or configuration.
type pythonStringScan struct {
	repoDir  string
	files    []string
	literals map[string][]string
	dynamic  int
}

func newPythonStringScan(repoDir string, idx *pyModuleIndex) *pythonStringScan {
	s := &pythonStringScan{repoDir: repoDir, literals: map[string][]string{}}
	for f := range idx.files {
		s.files = append(s.files, f)
	}
	sort.Strings(s.files)
	return s
}

func (s *pythonStringScan) read(f string) []string {
	if lits, ok := s.literals[f]; ok {
		return lits
	}
	var lits []string
	if b, err := os.ReadFile(filepath.Join(s.repoDir, filepath.FromSlash(f))); err == nil {
		lits = pythonStringLiterals(string(b))
	}
	s.literals[f] = lits
	return lits
}

// dynamicRepo reports pytest_plugins / DJANGO_SETTINGS_MODULE usage (cached).
func (s *pythonStringScan) dynamicRepo() bool {
	if s.dynamic != 0 {
		return s.dynamic > 0
	}
	s.dynamic = -1
	cfgs := []string{"pytest.ini", "pyproject.toml", "setup.cfg", "tox.ini"}
	for _, f := range s.files {
		if path.Base(f) == "conftest.py" {
			cfgs = append(cfgs, f)
		}
	}
	for _, f := range cfgs {
		b, err := os.ReadFile(filepath.Join(s.repoDir, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		if strings.Contains(string(b), "pytest_plugins") || strings.Contains(string(b), "DJANGO_SETTINGS_MODULE") || strings.Contains(string(b), "entry-points") || strings.Contains(string(b), "entry_points") {
			s.dynamic = 1
			break
		}
	}
	return s.dynamic > 0
}

// refs lists test/conftest files with a string literal naming module file f.
func (s *pythonStringScan) refs(idx *pyModuleIndex, f string) []string {
	f = cleanSlash(f)
	var names []string
	paths := []string{f}
	for _, root := range idx.roots {
		root = path.Clean(filepath.ToSlash(root))
		sub := f
		if root != "." {
			if !strings.HasPrefix(f, root+"/") {
				continue
			}
			sub = strings.TrimPrefix(f, root+"/")
		}
		paths = append(paths, sub)
		sub = strings.TrimSuffix(sub, ".py")
		sub = strings.TrimSuffix(sub, "/__init__")
		if sub == "" || sub == "__init__" {
			continue
		}
		names = append(names, strings.ReplaceAll(sub, "/", "."))
	}
	var out []string
	for _, tf := range s.files {
		if tf == f {
			continue
		}
	lits:
		for _, lit := range s.read(tf) {
			for _, p := range paths {
				if strings.Contains(lit, p) {
					out = append(out, tf)
					break lits
				}
			}
			for _, n := range names {
				if isPythonTestFile(path.Base(tf)) && !strings.Contains(n, ".") && strings.Contains(lit, "-m "+n) {
					out = append(out, tf)
					break lits
				}
				if pyStringMentions(lit, n) {
					out = append(out, tf)
					break lits
				}
			}
		}
	}
	return out
}
