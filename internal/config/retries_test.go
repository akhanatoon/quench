package config

import (
	"strings"
	"testing"
)

func TestValidateRetries(t *testing.T) {
	mk := func(def, per int) *Config {
		return &Config{
			Mode:           ModeLocal,
			DefaultRetries: def,
			Checks:         []CheckConfig{{Name: "test", Kind: KindTest, Command: "go test ./...", Scope: ScopeProject, Retries: per}},
		}
	}
	for _, ok := range [][2]int{{0, 0}, {3, 0}, {0, 3}, {1, 2}} {
		if err := Validate(mk(ok[0], ok[1])); err != nil {
			t.Fatalf("default=%d retries=%d: unexpected error %v", ok[0], ok[1], err)
		}
	}
	if err := Validate(mk(4, 0)); err == nil || !strings.Contains(err.Error(), "default_retries") {
		t.Fatalf("expected default_retries error, got %v", err)
	}
	if err := Validate(mk(-1, 0)); err == nil || !strings.Contains(err.Error(), "default_retries") {
		t.Fatalf("expected default_retries error, got %v", err)
	}
	if err := Validate(mk(0, 4)); err == nil || !strings.Contains(err.Error(), "retries") {
		t.Fatalf("expected retries error, got %v", err)
	}
	if err := Validate(mk(0, -2)); err == nil || !strings.Contains(err.Error(), "retries") {
		t.Fatalf("expected retries error, got %v", err)
	}
}
