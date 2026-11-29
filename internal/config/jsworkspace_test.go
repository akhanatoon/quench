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
