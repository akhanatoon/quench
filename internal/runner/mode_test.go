package runner

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/sandbox"
)

// modeSandbox records which commands ran on it, the env they received, and EnsureWarm calls.
type modeSandbox struct {
	mu    sync.Mutex
	mode  string
	warms int
	ran   []string
	envs  map[string]map[string]string
}

func newModeSandbox(mode string) *modeSandbox {
	return &modeSandbox{mode: mode, envs: map[string]map[string]string{}}
}

func (s *modeSandbox) ModeName() string { return s.mode }
func (s *modeSandbox) EnsureWarm(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warms++
	return nil
}
func (s *modeSandbox) Teardown(context.Context) error    { return nil }
func (s *modeSandbox) Reset(context.Context, bool) error { return nil }
func (s *modeSandbox) Status(context.Context) (sandbox.StatusInfo, error) {
	return sandbox.StatusInfo{Mode: s.mode}, nil
}
func (s *modeSandbox) Exec(ctx context.Context, wd, cmd string, to time.Duration) (sandbox.ExecResult, error) {
	return s.ExecWithEnv(ctx, wd, "", cmd, nil, to)
}
func (s *modeSandbox) ExecWithEnv(_ context.Context, _ string, _ string, cmd string, env map[string]string, _ time.Duration) (sandbox.ExecResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ran = append(s.ran, cmd)
	s.envs[cmd] = env
	return sandbox.ExecResult{}, nil
}

func modeCfg(runMode string, checks ...config.CheckConfig) *config.Config {
	for i := range checks {
		checks[i].Scope = config.ScopeProject
		checks[i].Timeout = "10s"
	}
	return &config.Config{Version: 1, Mode: runMode, Checks: checks}
}

func runModes(t *testing.T, cfg *config.Config, dockerSB, localSB *modeSandbox, sbMode string) *RunReport {
	t.Helper()
	old := memoDir
	memoDir = t.TempDir()
	t.Cleanup(func() { memoDir = old })
	primary := dockerSB
	if sbMode == config.ModeLocal {
		primary = localSB
	}
	rep, err := Run(context.Background(), cfg, primary, Options{ProjectDir: retryRepo(t), LocalSandbox: localSB, NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestModeRoutingPerCheck(t *testing.T) {
	dockerSB, localSB := newModeSandbox("docker"), newModeSandbox("local")
	cfg := modeCfg(config.ModeDocker,
		config.CheckConfig{Name: "auto", Command: "c-auto"},
		config.CheckConfig{Name: "loc", Command: "c-loc", Mode: config.ModeLocal},
		config.CheckConfig{Name: "dock", Command: "c-dock", Mode: config.ModeDocker},
		config.CheckConfig{Name: "explicit-auto", Command: "c-ea", Mode: config.CheckModeAuto},
	)
	rep := runModes(t, cfg, dockerSB, localSB, config.ModeDocker)
	if len(localSB.ran) != 1 || localSB.ran[0] != "c-loc" {
		t.Fatalf("local ran %v", localSB.ran)
	}
	if len(dockerSB.ran) != 3 {
		t.Fatalf("docker ran %v", dockerSB.ran)
	}
	if dockerSB.warms != 1 {
		t.Fatalf("docker warmed %d times", dockerSB.warms)
	}
	for _, c := range rep.Checks {
		want := ""
		if c.Name == "loc" {
			want = "local"
		}
		if c.Sandbox != want || c.Note != "" {
			t.Errorf("%s: sandbox %q note %q", c.Name, c.Sandbox, c.Note)
		}
	}
}

func TestModeAllLocalDoesNotStartDocker(t *testing.T) {
	dockerSB, localSB := newModeSandbox("docker"), newModeSandbox("local")
	cfg := modeCfg(config.ModeDocker,
		config.CheckConfig{Name: "a", Command: "c-a", Mode: config.ModeLocal},
		config.CheckConfig{Name: "b", Command: "c-b", Mode: config.ModeLocal},
	)
	runModes(t, cfg, dockerSB, localSB, config.ModeDocker)
	if dockerSB.warms != 0 || len(dockerSB.ran) != 0 {
		t.Fatalf("docker used: warms %d ran %v", dockerSB.warms, dockerSB.ran)
	}
	if len(localSB.ran) != 2 {
		t.Fatalf("local ran %v", localSB.ran)
	}
}

func TestModeDockerUnderLocalRunIsReported(t *testing.T) {
	dockerSB, localSB := newModeSandbox("docker"), newModeSandbox("local")
	cfg := modeCfg(config.ModeLocal,
		config.CheckConfig{Name: "dock", Command: "c-dock", Mode: config.ModeDocker},
		config.CheckConfig{Name: "plain", Command: "c-plain"},
	)
	rep := runModes(t, cfg, dockerSB, localSB, config.ModeLocal)
	if len(dockerSB.ran) != 0 || dockerSB.warms != 0 || len(localSB.ran) != 2 {
		t.Fatalf("docker %v/%d local %v", dockerSB.ran, dockerSB.warms, localSB.ran)
	}
	if rep.Checks[0].Note == "" || rep.Checks[0].Sandbox != "" {
		t.Errorf("dock: note %q sandbox %q", rep.Checks[0].Note, rep.Checks[0].Sandbox)
	}
	if rep.Checks[1].Note != "" {
		t.Errorf("plain: unexpected note %q", rep.Checks[1].Note)
	}
}

func TestCheckEnvReachesSandboxAndStaysOutOfReport(t *testing.T) {
	dockerSB, localSB := newModeSandbox("docker"), newModeSandbox("local")
	cfg := modeCfg(config.ModeDocker,
		config.CheckConfig{Name: "d", Command: "c-d", Env: map[string]string{"CGO_ENABLED": "1", "TOKEN": "s3cret-value"}},
		config.CheckConfig{Name: "l", Command: "c-l", Mode: config.ModeLocal, Env: map[string]string{"CGO_ENABLED": "1"}},
	)
	rep := runModes(t, cfg, dockerSB, localSB, config.ModeDocker)
	if dockerSB.envs["c-d"]["CGO_ENABLED"] != "1" || dockerSB.envs["c-d"]["TOKEN"] != "s3cret-value" {
		t.Fatalf("docker env %v", dockerSB.envs["c-d"])
	}
	if localSB.envs["c-l"]["CGO_ENABLED"] != "1" {
		t.Fatalf("local env %v", localSB.envs["c-l"])
	}
	for _, c := range rep.Checks {
		if c.Note != "" || len(c.Failures) != 0 {
			t.Errorf("%s: %+v", c.Name, c)
		}
	}
}

func TestMemoInvalidatedByEnvAndMode(t *testing.T) {
	old := memoDir
	memoDir = t.TempDir()
	t.Cleanup(func() { memoDir = old })
	dir := retryRepo(t)
	run := func(ch config.CheckConfig) *RunReport {
		cfg := modeCfg(config.ModeLocal, ch)
		rep, err := Run(context.Background(), cfg, newModeSandbox("local"), Options{ProjectDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	base := config.CheckConfig{Name: "t", Command: "c", Env: map[string]string{"A": "1"}}
	if run(base).Cached {
		t.Fatal("first run cached")
	}
	if !run(base).Cached {
		t.Fatal("identical rerun not cached")
	}
	changedEnv := base
	changedEnv.Env = map[string]string{"A": "2"}
	if run(changedEnv).Cached {
		t.Fatal("env change must invalidate the memo")
	}
	changedMode := base
	changedMode.Mode = config.ModeLocal
	if run(changedMode).Cached {
		t.Fatal("mode change must invalidate the memo")
	}
}
