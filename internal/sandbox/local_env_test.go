package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

var envHelper string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "quench-env-helper-")
	if err != nil {
		panic(err)
	}
	source := filepath.Join(dir, "main.go")
	if err := os.WriteFile(source, []byte("package main\nimport (\"fmt\"; \"os\")\nfunc main(){fmt.Print(os.Getenv(\"QUENCH_INLINE_TEST\"))}\n"), 0600); err != nil {
		panic(err)
	}
	envHelper = filepath.Join(dir, "helper")
	if runtime.GOOS == "windows" {
		envHelper += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", envHelper, source)
	if out, err := cmd.CombinedOutput(); err != nil {
		panic(string(out) + err.Error())
	}
	// Fake-docker tests expect root defaults; CI runners are non-root Linux users.
	// Live Docker tests keep the real host ids.
	if os.Getenv("QUENCH_LIVE_DOCKER") != "1" {
		hostIDs = func() (int, int, bool) { return 0, 0, false }
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
func TestSplitLeadingEnv(t *testing.T) {
	for _, tc := range []struct {
		input, rest string
		vars        map[string]string
	}{
		{`A=1&&cmd`, `A=1&&cmd`, nil},
		{`A=1;false`, `A=1;false`, nil},
		{`FOO=$(echo a b) cmd`, `FOO=$(echo a b) cmd`, nil},
		{`X=$HOME cmd`, `X=$HOME cmd`, nil},
		{`A=1`, `A=1`, nil},
		{"A=1 \u00a0", "A=1 \u00a0", nil},
		{"A=1 \u00a0; false", "A=1 \u00a0; false", nil},
		{"A=1\u00a0cmd", "cmd", map[string]string{"A": "1"}},
		{`A="x$HOME" cmd`, `A="x$HOME" cmd`, nil},
		{`A=1 B='x y' go test ./...`, `go test ./...`, map[string]string{"A": "1", "B": "x y"}},
		{`CGO_ENABLED=1 go test -race ./...`, `go test -race ./...`, map[string]string{"CGO_ENABLED": "1"}},
		{`--flag=x cmd`, `--flag=x cmd`, nil},
		{`C:\x=y cmd`, `C:\x=y cmd`, nil},
		{`A=1 B=$HOME cmd`, `A=1 B=$HOME cmd`, nil},
		{`A=1 & cmd`, `A=1 & cmd`, nil},
		{`A="hello world" cmd`, `cmd`, map[string]string{"A": "hello world"}},
	} {
		vars, rest := splitLeadingEnv(tc.input, "windows")
		if rest != tc.rest || !reflect.DeepEqual(vars, tc.vars) {
			t.Errorf("windows %q: %v %q", tc.input, vars, rest)
		}
		vars, rest = splitLeadingEnv(tc.input, "linux")
		if rest != tc.input || len(vars) != 0 {
			t.Errorf("linux %q: %v %q", tc.input, vars, rest)
		}
	}
}
func TestLocalInlineEnv(t *testing.T) {
	sb := NewLocal(filepath.Dir(envHelper), "")
	result, err := sb.ExecWithEnv(context.Background(), "", "", `QUENCH_INLINE_TEST="inline value" .`+string(os.PathSeparator)+filepath.Base(envHelper), map[string]string{"QUENCH_INLINE_TEST": "map value"}, time.Minute)
	if err != nil || result.ExitCode != 0 || result.Stdout != "inline value" {
		t.Fatalf("result %+v, err %v", result, err)
	}
}

func TestLocalCheckEnvOverridesInherited(t *testing.T) {
	t.Setenv("QUENCH_INLINE_TEST", "inherited")
	sb := NewLocal(filepath.Dir(envHelper), "")
	run := func(env map[string]string) string {
		result, err := sb.ExecWithEnv(context.Background(), "", "", `.`+string(os.PathSeparator)+filepath.Base(envHelper), env, time.Minute)
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("result %+v, err %v", result, err)
		}
		return result.Stdout
	}
	if got := run(nil); got != "inherited" {
		t.Fatalf("no env: %q", got)
	}
	if got := run(map[string]string{"QUENCH_INLINE_TEST": "from check"}); got != "from check" {
		t.Fatalf("check env: %q", got)
	}
}
