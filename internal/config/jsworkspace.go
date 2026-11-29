package config

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DiscoverJSWorkspaceDirs returns package directories declared by npm or pnpm workspaces.
func DiscoverJSWorkspaceDirs(root string) []string {
	dirs, _ := DiscoverJSWorkspaceDirsWithWatchDirs(root)
	return dirs
}

// DiscoverJSWorkspaceDirsWithWatchDirs also returns directories whose changes may affect discovery.
func DiscoverJSWorkspaceDirsWithWatchDirs(root string) (dirs, watchDirs []string) {
	var patterns []string
	rootPackage := false
	if data, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
		var pkg struct {
			Workspaces           json.RawMessage            `json:"workspaces"`
			Name                 string                     `json:"name"`
			Dependencies         map[string]json.RawMessage `json:"dependencies"`
			DevDependencies      map[string]json.RawMessage `json:"devDependencies"`
			PeerDependencies     map[string]json.RawMessage `json:"peerDependencies"`
			OptionalDependencies map[string]json.RawMessage `json:"optionalDependencies"`
		}
		if json.Unmarshal(data, &pkg) == nil {
			rootPackage = pkg.Name != "" || len(pkg.Dependencies)+len(pkg.DevDependencies)+len(pkg.PeerDependencies)+len(pkg.OptionalDependencies) > 0
			if json.Unmarshal(pkg.Workspaces, &patterns) != nil {
				var ws struct {
					Packages []string `json:"packages"`
				}
				if json.Unmarshal(pkg.Workspaces, &ws) == nil {
					patterns = append(patterns, ws.Packages...)
				}
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml")); err == nil {
		var ws struct {
			Packages []string `yaml:"packages"`
		}
		if yaml.Unmarshal(data, &ws) == nil {
			patterns = append(patterns, ws.Packages...)
		}
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, nil
	}
	var includes, excludes [][]string
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(filepath.ToSlash(pattern))
		negative := strings.HasPrefix(pattern, "!")
		pattern = strings.TrimPrefix(pattern, "!")
		for strings.HasPrefix(pattern, "./") {
			pattern = strings.TrimPrefix(pattern, "./")
		}
		pattern = strings.TrimSuffix(pattern, "/")
		if pattern == "" || strings.HasPrefix(pattern, "/") || filepath.IsAbs(filepath.FromSlash(pattern)) {
			continue
		}
		for _, expanded := range expandWorkspaceBraces(pattern) {
			parts := strings.Split(expanded, "/")
			valid := true
			for _, part := range parts {
				if part == "" || part == "." || part == ".." {
					valid = false
					break
				}
				if part != "**" {
					if _, err := path.Match(part, ""); err != nil {
						valid = false
						break
					}
				}
			}
			if !valid {
				continue
			}
			if negative {
				excludes = append(excludes, parts)
			} else {
				includes = append(includes, parts)
			}
		}
	}
	if len(includes) == 0 {
		return nil, []string{absoluteRoot}
	}
	if rootPackage {
		dirs = append(dirs, "")
	}
	_ = filepath.WalkDir(absoluteRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d == nil || !d.IsDir() {
			return nil
		}
		if p != absoluteRoot && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(absoluteRoot, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		var parts []string
		if rel != "." {
			parts = strings.Split(rel, "/")
		}
		viable := false
		for _, pattern := range includes {
			if canMatchWorkspaceDescendant(pattern, parts) {
				viable = true
				break
			}
		}
		if !viable {
			return filepath.SkipDir
		}
		watchDirs = append(watchDirs, p)
		if p == absoluteRoot || !fileExists(filepath.Join(p, "package.json")) {
			return nil
		}
		matches := func(patterns [][]string) bool {
			for _, pattern := range patterns {
				if matchWorkspaceSegments(pattern, parts) {
					return true
				}
			}
			return false
		}
		if matches(includes) && !matches(excludes) {
			dirs = append(dirs, rel)
		}
		return nil
	})
	// The root must be watched even when it does not exist or cannot be read.
	if len(watchDirs) == 0 {
		watchDirs = append(watchDirs, absoluteRoot)
	}
	sort.Strings(dirs)
	sort.Strings(watchDirs)
	return dirs, watchDirs
}

// canMatchWorkspaceDescendant reports whether parts is a prefix of a match.
func canMatchWorkspaceDescendant(pattern, parts []string) bool {
	if len(parts) == 0 {
		return true
	}
	if len(pattern) == 0 {
		return false
	}
	if pattern[0] == "**" {
		return canMatchWorkspaceDescendant(pattern[1:], parts) || canMatchWorkspaceDescendant(pattern, parts[1:])
	}
	matched, err := path.Match(pattern[0], parts[0])
	return err == nil && matched && canMatchWorkspaceDescendant(pattern[1:], parts[1:])
}

func matchWorkspaceSegments(pattern, parts []string) bool {
	if len(pattern) == 0 {
		return len(parts) == 0
	}
	if pattern[0] == "**" {
		return matchWorkspaceSegments(pattern[1:], parts) || (len(parts) > 0 && matchWorkspaceSegments(pattern, parts[1:]))
	}
	if len(parts) == 0 {
		return false
	}
	matched, err := path.Match(pattern[0], parts[0])
	return err == nil && matched && matchWorkspaceSegments(pattern[1:], parts[1:])
}

// expandWorkspaceBraces expands a single non-nested brace expression.
func expandWorkspaceBraces(pattern string) []string {
	start := strings.IndexByte(pattern, '{')
	if start < 0 {
		return []string{pattern}
	}
	end := strings.IndexByte(pattern[start+1:], '}')
	if end < 0 {
		return nil
	}
	end += start + 1
	if strings.ContainsAny(pattern[start+1:end], "{}") || strings.ContainsAny(pattern[end+1:], "{}") {
		return nil
	}
	choices := strings.Split(pattern[start+1:end], ",")
	if len(choices) < 2 {
		return nil
	}
	result := make([]string, 0, len(choices))
	for _, choice := range choices {
		result = append(result, pattern[:start]+choice+pattern[end+1:])
	}
	return result
}
