package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadCheckYAML(t *testing.T, body string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), []byte("version: 1\nmode: docker\nchecks:\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(dir)
	return cfg, err
}

func TestCheckModeAndEnvParse(t *testing.T) {
	cfg, err := loadCheckYAML(t, `  - name: race
    command: go test -race ./...
    mode: local
    env:
      CGO_ENABLED: "1"
      COUNT: 2
  - name: other
    command: go vet ./...
`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Checks[0].Mode != ModeLocal || cfg.Checks[0].Env["CGO_ENABLED"] != "1" || cfg.Checks[0].Env["COUNT"] != "2" {
		t.Fatalf("parsed %+v", cfg.Checks[0])
	}
	if cfg.Checks[1].Mode != "" {
		t.Fatalf("default mode %q", cfg.Checks[1].Mode)
	}
}

func TestCheckModeValidation(t *testing.T) {
	for _, mode := range []string{"auto", "local", "docker"} {
		if _, err := loadCheckYAML(t, "  - name: a\n    command: x\n    mode: "+mode+"\n"); err != nil {
			t.Errorf("mode %s: %v", mode, err)
		}
	}
	_, err := loadCheckYAML(t, "  - name: a\n    command: x\n    mode: vm\n")
	if err == nil || !strings.Contains(err.Error(), `invalid mode "vm"`) {
		t.Fatalf("err %v", err)
	}
}

func TestCheckEnvValidation(t *testing.T) {
	if _, err := loadCheckYAML(t, "  - name: a\n    command: x\n    env:\n      BAD-NAME: \"1\"\n"); err == nil || !strings.Contains(err.Error(), "invalid env variable name") {
		t.Fatalf("bad name err %v", err)
	}
	if _, err := loadCheckYAML(t, "  - name: a\n    command: x\n    env:\n      A: [1, 2]\n"); err == nil {
		t.Fatal("non-string env value accepted")
	}
	if _, err := loadCheckYAML(t, "  - name: a\n    command: x\n    env:\n      A:\n        b: c\n"); err == nil {
		t.Fatal("nested env value accepted")
	}
}
