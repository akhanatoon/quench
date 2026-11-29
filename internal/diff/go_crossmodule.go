package diff

import (
	"github.com/akhanatoon/quench/internal/config"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// findGoWorkRoot walks up from workDir (never above repoDir) looking for a go.work.
func findGoWorkRoot(repoDir, workDir string) string {
	repoDir = filepath.Clean(repoDir)
	dir := filepath.Clean(workDir)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		if dir == repoDir {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		rel, err := filepath.Rel(repoDir, parent)
		if err != nil || strings.HasPrefix(rel, "..") {
			return ""
		}
		dir = parent
	}
}

// goCrossModulePackages returns the packages under workDir (relative to workDir,
// "./x" or ".") that transitively import packages changed in OTHER modules of
// the go.work workspace that contains workDir. needFull is true when the
// workspace could not be understood, so the caller must over-select.
func goCrossModulePackages(repoDir, workDir string, changed, deleted []string) (pkgs []string, needFull bool, trigger string) {
	wsRoot := findGoWorkRoot(repoDir, workDir)
	if wsRoot == "" {
		return nil, false, ""
	}
	relWork, err := filepath.Rel(wsRoot, workDir)
	if err != nil {
		return nil, false, ""
	}
	relWork = toGoPkgPath(filepath.ToSlash(relWork))
	var seeds []string
	seen := map[string]bool{}
	for _, list := range [][]string{changed, deleted} {
		for _, f := range list {
			if !strings.HasSuffix(strings.ToLower(f), ".go") {
				continue
			}
			abs := filepath.Join(repoDir, filepath.FromSlash(f))
			rel, err := filepath.Rel(wsRoot, abs)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			pkg := toGoPkgPath(path.Dir(filepath.ToSlash(rel)))
			if pkg == relWork || relWork == "." || strings.HasPrefix(pkg, relWork+"/") {
				continue // inside this check's own module scope
			}
			if !seen[pkg] {
				seen[pkg] = true
				seeds = append(seeds, pkg)
				if trigger == "" {
					trigger = f
				}
			}
		}
	}
	if len(seeds) == 0 {
		return nil, false, ""
	}
	if len(goWorkspaceModules(wsRoot)) == 0 {
		return nil, true, trigger // go.work present but unreadable: never skip silently
	}
	sort.Strings(seeds)
	for _, p := range ExpandGoReverseImporters(wsRoot, seeds) {
		if seen[p] {
			continue
		}
		switch {
		case p == relWork:
			pkgs = append(pkgs, ".")
		case strings.HasPrefix(p, relWork+"/"):
			pkgs = append(pkgs, "./"+strings.TrimPrefix(p, relWork+"/"))
		}
	}
	sort.Strings(pkgs)
	return pkgs, false, trigger
}

func unionSorted(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	set := map[string]bool{}
	var out []string
	for _, l := range [][]string{a, b} {
		for _, p := range l {
			if !set[p] {
				set[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// resolveGoCrossModuleOnly resolves a Go check whose own files are untouched but
// whose packages import code changed in another workspace module.
func resolveGoCrossModuleOnly(workDir string, check config.CheckConfig, pkgs []string, needFull bool, trigger string) ResolvedCheck {
	if needFull || check.Scope != config.ScopeChangedPackages {
		reason := "changed in another go.work module: " + trigger
		return ResolvedCheck{Command: expandFullSuiteCommand(workDir, check.Command), WorkingDir: check.WorkingDir, FullSuite: true, FullSuiteReason: reason}
	}
	args := strings.Join(quoteArgs(pkgs), " ")
	return ResolvedCheck{
		Command:        replacePlaceholders(check.Command, nil, args, args),
		WorkingDir:     check.WorkingDir,
		TargetPackages: pkgs,
	}
}
