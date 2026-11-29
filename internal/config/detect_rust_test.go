package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectRustWorkspaceScopes(t *testing.T) {
	for _, tc := range []struct {
		name, manifest string
		workspace      bool
	}{
		{"workspace", "[workspace]\nmembers = [\"crates/*\"]\n", true},
		{"comments and whitespace", "# [package]\r\n [ workspace ] # members\r\nmembers = []\r\n", true},
		{"single crate", "[package]\nname = 'app'\nrust-version = \"1.84\"\n", false},
		{"commented workspace", "# [workspace]\n[package]\nname = '[workspace]'\n", false},
		{"workspace dependencies only", "[package]\nname = 'app'\n[workspace.dependencies]\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte(tc.manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg := detectRust(dir)
			wantScope, suffix := ScopeProject, ""
			if tc.workspace {
				wantScope, suffix = ScopeChangedCrates, " {{crates}}"
			}
			commands := []string{"cargo check --message-format=json", "cargo test --no-fail-fast"}
			for i, check := range cfg.Checks {
				if check.Scope != wantScope || check.Command != commands[i]+suffix {
					t.Fatalf("unexpected Rust check: %+v", check)
				}
			}
			if err := Validate(cfg); err != nil {
				t.Fatalf("detected scope must validate: %v", err)
			}
			wantImage := "rust:1.85-slim"
			if tc.name == "single crate" {
				wantImage = "rust:1.84-slim"
			}
			if cfg.Sandbox.Image != wantImage {
				t.Fatalf("image = %q, want %q", cfg.Sandbox.Image, wantImage)
			}
		})
	}
}
