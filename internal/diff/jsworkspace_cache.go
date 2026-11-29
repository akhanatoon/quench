package diff

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/akhanatoon/quench/internal/config"
)

type jsWorkspaceStamp struct {
	path    string
	size    int64
	modTime time.Time
}

type jsWorkspaceCacheEntry struct {
	workspace *jsWorkspace
	signature []jsWorkspaceStamp
}

var jsWorkspaceCache = struct {
	sync.Mutex
	entries map[string]jsWorkspaceCacheEntry
}{entries: map[string]jsWorkspaceCacheEntry{}}

func jsWorkspaceSignature(paths []string) []jsWorkspaceStamp {
	signature := make([]jsWorkspaceStamp, 0, len(paths))
	for _, path := range paths {
		stamp := jsWorkspaceStamp{path: path, size: -1}
		if info, err := os.Stat(path); err == nil {
			stamp.size = info.Size()
			stamp.modTime = info.ModTime()
		}
		signature = append(signature, stamp)
	}
	return signature
}

func loadJSWorkspace(root string) *jsWorkspace {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	jsWorkspaceCache.Lock()
	defer jsWorkspaceCache.Unlock()
	if cached, ok := jsWorkspaceCache.entries[root]; ok {
		paths := make([]string, len(cached.signature))
		for i, stamp := range cached.signature {
			paths[i] = stamp.path
		}
		if slices.Equal(cached.signature, jsWorkspaceSignature(paths)) {
			return cached.workspace
		}
	}
	dirs, watchDirs := config.DiscoverJSWorkspaceDirsWithWatchDirs(root)
	paths := append([]string{filepath.Join(root, "package.json"), filepath.Join(root, "pnpm-workspace.yaml")}, watchDirs...)
	for _, dir := range dirs {
		paths = append(paths, filepath.Join(root, filepath.FromSlash(dir), "package.json"))
	}
	sort.Strings(paths)
	paths = slices.Compact(paths)
	workspace := buildJSWorkspace(root, dirs)
	jsWorkspaceCache.entries[root] = jsWorkspaceCacheEntry{workspace: workspace, signature: jsWorkspaceSignature(paths)}
	return workspace
}
