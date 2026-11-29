package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akhanatoon/quench/internal/config"
)

func TestNewTeeWritersConcurrent(t *testing.T) {
	var stdout, stderr, combined bytes.Buffer
	ow, ew := newTeeWriters(&stdout, &stderr, &combined)
	var wg sync.WaitGroup
	for _, w := range []interface{ Write([]byte) (int, error) }{ow, ew} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				_, _ = w.Write([]byte("x"))
			}
		}()
	}
	wg.Wait()
	if stdout.Len() != 500 || stderr.Len() != 500 || combined.Len() != 1000 {
		t.Fatalf("got %d/%d/%d", stdout.Len(), stderr.Len(), combined.Len())
	}
}

// Drives the real docker exec path (execRawWithEnv) with a fake docker binary;
// it panicked with a nil mutex before newTeeWriters.
func TestExecRawWithEnvFakeDocker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake docker is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\necho out\necho err >&2\nexit 3\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	d := NewDocker(t.TempDir(), &config.Config{})
	res, err := d.execRawWithEnv(context.Background(), "true", nil, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || !strings.Contains(res.Stdout, "out") || !strings.Contains(res.Stderr, "err") ||
		!strings.Contains(res.Combined, "out") || !strings.Contains(res.Combined, "err") {
		t.Fatalf("unexpected result: %+v", res)
	}
}

type fakeDocker struct {
	calls   []string
	handler func(args []string) (string, error)
}

func (f *fakeDocker) install(t *testing.T) {
	old := dockerOutput
	dockerOutput = func(_ context.Context, _ time.Duration, args ...string) (string, error) {
		f.calls = append(f.calls, strings.Join(args, " "))
		return f.handler(args)
	}
	t.Cleanup(func() { dockerOutput = old })
}

func (f *fakeDocker) count(verb string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, verb+" ") || c == verb {
			n++
		}
	}
	return n
}

func inspectJSON(running bool, image string) string {
	r := "false"
	if running {
		r = "true"
	}
	return `[{"Id":"x","Config":{"Image":"` + image + `","Labels":{"quench.workspace_mode":"bind"}},"State":{"Running":` + r + `}}]`
}

func newEnsureSandbox(t *testing.T) *DockerSandbox {
	cfg := &config.Config{}
	return NewDockerWithImage(t.TempDir(), cfg, "img:1", "")
}

func TestEnsureContainerRunningIsReused(t *testing.T) {
	f := &fakeDocker{handler: func(a []string) (string, error) { return inspectJSON(true, "img:1"), nil }}
	f.install(t)
	if err := newEnsureSandbox(t).ensureContainer(context.Background(), "bind"); err != nil {
		t.Fatal(err)
	}
	if f.count("run") != 0 || f.count("start") != 0 {
		t.Fatalf("expected reuse, calls: %v", f.calls)
	}
}

func TestEnsureContainerStoppedIsStarted(t *testing.T) {
	f := &fakeDocker{handler: func(a []string) (string, error) {
		if a[0] == "inspect" {
			return inspectJSON(false, "img:1"), nil
		}
		return "", nil
	}}
	f.install(t)
	if err := newEnsureSandbox(t).ensureContainer(context.Background(), "bind"); err != nil {
		t.Fatal(err)
	}
	if f.count("start") != 1 || f.count("run") != 0 {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestEnsureContainerAbsentIsCreated(t *testing.T) {
	f := &fakeDocker{handler: func(a []string) (string, error) {
		if a[0] == "inspect" {
			return "", errors.New("Error: No such object: x")
		}
		return "", nil
	}}
	f.install(t)
	if err := newEnsureSandbox(t).ensureContainer(context.Background(), "bind"); err != nil {
		t.Fatal(err)
	}
	if f.count("run") != 1 {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestEnsureContainerNameConflictFallsBackToStart(t *testing.T) {
	inspects := 0
	f := &fakeDocker{}
	f.handler = func(a []string) (string, error) {
		switch a[0] {
		case "inspect":
			inspects++
			if inspects == 1 { // inspect missed it (race/transient)
				return "", errors.New("timeout")
			}
			return inspectJSON(false, "img:1"), nil
		case "run":
			return "", errors.New(`docker: Error response from daemon: Conflict. The container name "/quench-warm-2ca7b71a" is already in use by container "abc".`)
		}
		return "", nil
	}
	f.install(t)
	if err := newEnsureSandbox(t).ensureContainer(context.Background(), "bind"); err != nil {
		t.Fatal(err)
	}
	if f.count("run") != 1 || f.count("start") != 1 {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestEnsureContainerVanishesBeforeStartIsCreated(t *testing.T) {
	started := false
	f := &fakeDocker{}
	f.handler = func(a []string) (string, error) {
		switch a[0] {
		case "inspect":
			if !started {
				return inspectJSON(false, "img:1"), nil
			}
			return "", errors.New("Error: No such object")
		case "start":
			started = true
			return "", errors.New("Error response from daemon: No such container: quench-warm-x")
		}
		return "", nil
	}
	f.install(t)
	if err := newEnsureSandbox(t).ensureContainer(context.Background(), "bind"); err != nil {
		t.Fatal(err)
	}
	if f.count("run") != 1 {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestEnsureContainerImageChangeRecreates(t *testing.T) {
	removed := false
	f := &fakeDocker{}
	f.handler = func(a []string) (string, error) {
		switch a[0] {
		case "inspect":
			if removed {
				return "", errors.New("No such object")
			}
			return inspectJSON(true, "old:0"), nil
		case "rm":
			removed = true
		}
		return "", nil
	}
	f.install(t)
	if err := newEnsureSandbox(t).ensureContainer(context.Background(), "bind"); err != nil {
		t.Fatal(err)
	}
	if f.count("rm") != 1 || f.count("run") != 1 {
		t.Fatalf("calls: %v", f.calls)
	}
}
