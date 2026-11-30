package sandbox

import (
	"os"
	"path/filepath"
	"errors"
	"context"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func fakeHost(t *testing.T, uid, gid int, ok bool) {
	old := hostIDs
	hostIDs = func() (int, int, bool) { return uid, gid, ok }
	t.Cleanup(func() { hostIDs = old })
}

func joined(a []string) string { return " " + strings.Join(a, " ") + " " }

func TestRunUserDefaultsToHostIDsOnLinuxBind(t *testing.T) {
	fakeHost(t, 1000, 1001, true)
	cfg := &config.Config{Sandbox: config.SandboxConfig{CachePaths: []string{"/go/pkg/mod"}}}
	d := NewDockerWithImage(t.TempDir(), cfg, "img:1", "")
	a := joined(d.buildRunArgs(config.WorkspaceModeBind))
	for _, want := range []string{" --user 1000:1001 ", " --cap-drop ALL ", " HOME=/tmp ", " GOMODCACHE=/tmp/quench-gomod ", " quench.user=1000:1001 "} {
		if !strings.Contains(a, want) {
			t.Errorf("missing %q in %s", want, a)
		}
	}
}

func TestRunUserKeepsRootWhenNotApplicable(t *testing.T) {
	d := NewDockerWithImage(t.TempDir(), &config.Config{}, "img:1", "")
	fakeHost(t, 1000, 1000, false) // macOS / Windows
	if u := d.runUser(config.WorkspaceModeBind); u != "" {
		t.Errorf("non-linux host: user = %q", u)
	}
	fakeHost(t, 0, 0, true) // already root
	if u := d.runUser(config.WorkspaceModeBind); u != "" {
		t.Errorf("root host: user = %q", u)
	}
	fakeHost(t, 1000, 1000, true)
	if u := d.runUser(config.WorkspaceModeCopy); u != "" {
		t.Errorf("copy mode: user = %q", u)
	}
	if strings.Contains(joined(d.buildRunArgs(config.WorkspaceModeCopy)), " --user ") {
		t.Error("copy mode must not pass --user")
	}
}

func TestRunUserExplicitWins(t *testing.T) {
	fakeHost(t, 1000, 1000, true)
	cfg := &config.Config{Sandbox: config.SandboxConfig{User: "nonroot"}}
	d := NewDockerWithImage(t.TempDir(), cfg, "img:1", "")
	if !strings.Contains(joined(d.buildRunArgs(config.WorkspaceModeBind)), " --user 65532:65532 ") {
		t.Fatal("explicit nonroot user not applied")
	}
}

func TestEnsureContainerRecreatesWhenUserChanged(t *testing.T) {
	fakeHost(t, 1000, 1000, true)
	removed := false
	f := &fakeDocker{}
	f.handler = func(a []string) (string, error) {
		switch a[0] {
		case "inspect":
			if removed {
				return "", errors.New("No such object")
			}
			return inspectJSON(true, "img:1"), nil // no quench.user label => was root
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

func TestChownCacheVolumesRunsRootHelperWithoutCapDrop(t *testing.T) {
	fakeHost(t, 1000, 1000, true)
	f := &fakeDocker{handler: func(a []string) (string, error) { return "", nil }}
	f.install(t)
	cfg := &config.Config{Sandbox: config.SandboxConfig{CachePaths: []string{"/go/pkg/mod", "/workspace/node_modules"}}}
	d := NewDockerWithImage(t.TempDir(), cfg, "img:1", "")
	d.chownCacheVolumes(context.Background(), "1000:1000", "img:1", nil)
	if len(f.calls) != 1 {
		t.Fatalf("calls: %v", f.calls)
	}
	c := " " + f.calls[0] + " "
	for _, want := range []string{" --user 0 ", " --entrypoint chown ", " -R 1000:1000 ", " /quench-cache/0 /quench-cache/1"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q in %s", want, c)
		}
	}
	if strings.Contains(c, "cap-drop") {
		t.Error("helper must keep CAP_CHOWN")
	}
}

func TestPnpmSetupDoesNotNeedRootBinDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := defaultSetupCommand(dir, config.StackNode)
	if !strings.Contains(cmd, "--install-directory /tmp/quench-bin") {
		t.Fatalf("corepack shims must go to a user-writable dir: %s", cmd)
	}
}
