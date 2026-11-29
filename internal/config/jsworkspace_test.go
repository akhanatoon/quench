package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDiscoverJSWorkspaceDirs(t *testing.T) {
	for _, tc := range []struct{ name, manifest, pnpm string }{
		{"array", `{"workspaces":["modules/*","deep/**","!deep/excluded/**"]}`, ""},
		{"object", `{"workspaces":{"packages":["modules/*","deep/**","!deep/excluded/**"]}}`, ""},
		{"pnpm", `{}`, "packages:\n  - 'modules/*'\n  - 'deep/**'\n  - '!deep/excluded/**'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, content string) {
				t.Helper()
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			write("package.json", tc.manifest)
			if tc.pnpm != "" {
				write("pnpm-workspace.yaml", tc.pnpm)
			}
			for _, dir := range []string{"modules/a", "modules/b", "deep/a/nested", "deep/excluded/a", "deep/node_modules/bad", "deep/.hidden/bad"} {
				write(dir+"/package.json", `{}`)
			}
			want := []string{"deep/a/nested", "modules/a", "modules/b"}
			if got := DiscoverJSWorkspaceDirs(root); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
			workspaces := DetectWorkspaces(root)
			if len(workspaces) != 4 {
				t.Fatalf("detected %d workspaces, want 4", len(workspaces))
			}
			for _, ws := range workspaces {
				for _, check := range ws.Config.Checks {
					if check.Kind == "" {
						t.Fatalf("%s: %s has no kind", ws.RelDir, check.Name)
					}
				}
			}
		})
	}
}

func TestCheckKindValidation(t *testing.T) {
	cfg := &Config{Mode: ModeLocal, Checks: []CheckConfig{{Name: "check", Command: "true", Scope: ScopeProject}}}
	for _, kind := range []string{"", KindTest, KindLint, KindTypecheck, KindBuild} {
		cfg.Checks[0].Kind = kind
		if err := Validate(cfg); err != nil {
			t.Fatalf("kind %q: %v", kind, err)
		}
	}
	cfg.Checks[0].Kind = "invalid"
	if err := Validate(cfg); err == nil {
		t.Fatal("expected invalid kind error")
	}
}

func TestDiscoverJSWorkspacePatterns(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"workspaces":["!groups/excluded","literal","groups/*","missing","literal"]}`)
	write("pnpm-workspace.yaml", "packages:\n  - literal\n  - 'groups/*'\n")
	for _, dir := range []string{"literal", "groups/one", "groups/one/nested", "groups/excluded"} {
		write(dir+"/package.json", `{}`)
	}
	if err := os.MkdirAll(filepath.Join(root, "missing"), 0755); err != nil {
		t.Fatal(err)
	}
	want := []string{"groups/one", "literal"}
	if got := DiscoverJSWorkspaceDirs(root); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDiscoverJSWorkspaceGeneralPatternsAndWatchDirs(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"workspaces":["apps/*/packages/?at", "libs/**/pkg[12]", "{tools,extras}/**/unit", "!libs/**/pkg2"]}`)
	for _, dir := range []string{"apps/a/packages/cat", "apps/b/packages/bat", "apps/b/packages/long", "libs/pkg1", "libs/a/b/pkg1", "libs/a/pkg2", "tools/unit", "extras/a/unit", "tools/.hidden/unit", "tools/node_modules/unit"} {
		write(dir+"/package.json", `{}`)
	}
	dirs, watches := DiscoverJSWorkspaceDirsWithWatchDirs(root)
	want := []string{"apps/a/packages/cat", "apps/b/packages/bat", "extras/a/unit", "libs/a/b/pkg1", "libs/pkg1", "tools/unit"}
	if !reflect.DeepEqual(dirs, want) {
		t.Fatalf("dirs = %v, want %v", dirs, want)
	}
	seen := map[string]bool{}
	for _, dir := range watches {
		seen[dir] = true
	}
	for _, dir := range []string{root, filepath.Join(root, "apps", "a"), filepath.Join(root, "libs", "a", "b")} {
		if !seen[dir] {
			t.Errorf("missing watch directory %s", dir)
		}
	}
	for _, dir := range []string{filepath.Join(root, "tools", ".hidden"), filepath.Join(root, "tools", "node_modules")} {
		if seen[dir] {
			t.Errorf("unexpected watch directory %s", dir)
		}
	}
}

func TestDiscoverJSWorkspacePrefixPruning(t *testing.T) {
	for _, tc := range []struct {
		name, patterns         string
		want, watched, omitted []string
	}{
		{"bare wildcard", `["*"]`, []string{"pkg", "top"}, []string{"top"}, []string{"top/nested"}},
		{"nested wildcard", `["./packages/*/plugins/*","!./packages/a/plugins/test"]`, []string{"packages/a/plugins/good"}, []string{"packages", "packages/a", "packages/a/plugins"}, []string{"other", "packages/a/unrelated"}},
		{"recursive exclusion", `["**/pkg","!**/test/**"]`, []string{"other/pkg", "pkg"}, []string{"other", "test"}, nil},
		{"no includes", `["!**/test/**"]`, nil, nil, []string{"packages", "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, content string) {
				t.Helper()
				p := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			write("package.json", `{"workspaces":`+tc.patterns+`}`)
			for _, dir := range []string{"top", "top/nested", "packages/a/plugins/good", "packages/a/plugins/test", "packages/a/unrelated", "pkg", "other/pkg", "test/pkg"} {
				write(dir+"/package.json", `{}`)
			}
			got, watches := DiscoverJSWorkspaceDirsWithWatchDirs(root)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("dirs = %v, want %v", got, tc.want)
			}
			seen := map[string]bool{}
			for _, p := range watches {
				seen[p] = true
			}
			if !seen[root] {
				t.Error("root is not watched")
			}
			for _, p := range tc.watched {
				if !seen[filepath.Join(root, filepath.FromSlash(p))] {
					t.Errorf("missing watch %s", p)
				}
			}
			for _, p := range tc.omitted {
				if seen[filepath.Join(root, filepath.FromSlash(p))] {
					t.Errorf("unexpected watch %s", p)
				}
			}
		})
	}
}
