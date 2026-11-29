package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DiscoverJSWorkspaceDirs returns package directories declared by npm or pnpm workspaces.
func DiscoverJSWorkspaceDirs(root string) []string {
	var patterns []string
	if data, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
		var pkg struct {
			Workspaces json.RawMessage `json:"workspaces"`
		}
		if json.Unmarshal(data, &pkg) == nil {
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
	included, excluded := map[string]bool{}, map[string]bool{}
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(filepath.ToSlash(pattern))
		negative := strings.HasPrefix(pattern, "!")
		if negative {
			pattern = strings.TrimPrefix(pattern, "!")
		}
		pattern = strings.TrimSuffix(pattern, "/")
		recursive := strings.HasSuffix(pattern, "/**")
		wildcard := strings.HasSuffix(pattern, "/*") && !recursive
		base := pattern
		if recursive {
			base = strings.TrimSuffix(base, "/**")
		} else if wildcard {
			base = strings.TrimSuffix(base, "/*")
		}
		base = filepath.ToSlash(filepath.Clean(base))
		if base == ".." || strings.HasPrefix(base, "../") || filepath.IsAbs(base) || strings.ContainsAny(base, "*?[]") {
			continue
		}
		invalid := false
		for _, part := range strings.Split(base, "/") {
			if part == "node_modules" || (part != "." && strings.HasPrefix(part, ".")) {
				invalid = true
				break
			}
		}
		if invalid {
			continue
		}
		target := included
		if negative {
			target = excluded
		}
		add := func(path string) {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return
			}
			rel = filepath.ToSlash(rel)
			if rel != "." && fileExists(filepath.Join(path, "package.json")) {
				target[rel] = true
			}
		}
		path := filepath.Join(root, filepath.FromSlash(base))
		if recursive {
			_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if !d.IsDir() {
					return nil
				}
				if p != path && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				add(p)
				return nil
			})
		} else if wildcard {
			entries, _ := os.ReadDir(path)
			for _, entry := range entries {
				if entry.IsDir() && entry.Name() != "node_modules" && !strings.HasPrefix(entry.Name(), ".") {
					add(filepath.Join(path, entry.Name()))
				}
			}
		} else {
			add(path)
		}
	}
	var dirs []string
	for dir := range included {
		if !excluded[dir] {
			dirs = append(dirs, dir)
		}
	}
	sort.Strings(dirs)
	return dirs
}
