package sandbox

import (
	"io"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/akhanatoon/quench/internal/config"
)

type LocalSandbox struct {
	projectDir string
	stack      config.StackType
}

func NewLocal(projectDir string, stack config.StackType) *LocalSandbox {
	return &LocalSandbox{
		projectDir: projectDir,
		stack:      stack,
	}
}

func (l *LocalSandbox) ModeName() string {
	return "local"
}

func (l *LocalSandbox) EnsureWarm(ctx context.Context) error {
	return nil
}

func (l *LocalSandbox) Exec(ctx context.Context, workingDir string, command string, timeout time.Duration) (ExecResult, error) {
	return l.ExecWithEnv(ctx, workingDir, "", command, nil, timeout)
}

func (l *LocalSandbox) ExecWithEnv(ctx context.Context, workingDir string, _ string, command string, env map[string]string, timeout time.Duration) (ExecResult, error) {
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	inline, command := SplitLeadingEnv(command)
	if len(inline) > 0 {
		mergedEnv := make(map[string]string, len(env)+len(inline))
		for k, v := range env {
			mergedEnv[k] = v
		}
		for k, v := range inline {
			mergedEnv[k] = v
		}
		env = mergedEnv
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(tctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(tctx, "sh", "-c", command)
	}
	cmd.Dir = l.projectDir
	if workingDir != "" {
		cmd.Dir = filepath.Join(l.projectDir, filepath.FromSlash(workingDir))
	}
	if len(env) > 0 {
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		merged := append([]string{}, os.Environ()...)
		for _, k := range keys {
			merged = append(merged, k+"="+env[k])
		}
		cmd.Env = merged
	}
	killProcessTree(cmd)
	cmd.WaitDelay = 2 * time.Second

	var stdout, stderr, combined bytes.Buffer
	cmd.Stdout, cmd.Stderr = newTeeWriters(&stdout, &stderr, &combined)

	err := cmd.Run()
	if errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return ExecResult{
			ExitCode: 124,
			Stdout:   stdout.String(),
			Stderr:   stderr.String(),
			Combined: combined.String(),
			TimedOut: true,
		}, nil
	}

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return ExecResult{}, err
		}
	}

	return ExecResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Combined: combined.String(),
	}, nil
}

func (l *LocalSandbox) Status(ctx context.Context) (StatusInfo, error) {
	return StatusInfo{
		Mode:       "local",
		State:      "host",
		ProjectDir: l.projectDir,
		Stack:      string(l.stack),
		DepsSynced: true,
	}, nil
}

func (l *LocalSandbox) Reset(ctx context.Context, purgeCache bool) error {
	return nil
}

func (l *LocalSandbox) Teardown(ctx context.Context) error {
	return nil
}

// multiWriter tees into a per-stream buffer and the shared combined buffer.
// stdout and stderr are copied by separate goroutines, so writes share a mutex.
type multiWriter struct {
	mu *sync.Mutex
	a  *bytes.Buffer
	b  *bytes.Buffer
}

// newTeeWriters returns the stdout and stderr writers for a command run. Both
// tee into the shared combined buffer under one mutex. It is the only way
// multiWriters are built (local and docker exec), so a nil mutex cannot recur.
func newTeeWriters(stdout, stderr, combined *bytes.Buffer) (io.Writer, io.Writer) {
	mu := &sync.Mutex{}
	return &multiWriter{mu: mu, a: stdout, b: combined}, &multiWriter{mu: mu, a: stderr, b: combined}
}

func (m *multiWriter) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = m.a.Write(p)
	return m.b.Write(p)
}

// SplitLeadingEnv extracts simple leading assignments for Windows commands.
func SplitLeadingEnv(command string) (map[string]string, string) {
	return splitLeadingEnv(command, runtime.GOOS)
}

func splitLeadingEnv(command, goos string) (map[string]string, string) {
	if goos != "windows" {
		return nil, command
	}
	var vars map[string]string
	rest := strings.TrimSpace(command)
	for len(rest) > 0 {
		i := 0
		for i < len(rest) && (rest[i] == '_' || rest[i] >= 'A' && rest[i] <= 'Z' || rest[i] >= 'a' && rest[i] <= 'z' || i > 0 && rest[i] >= '0' && rest[i] <= '9') {
			i++
		}
		if i == 0 || i >= len(rest) || rest[i] != '=' {
			break
		}
		name := rest[:i]
		i++
		start := i
		value := ""
		if i < len(rest) && (rest[i] == '\'' || rest[i] == '"') {
			quote := rest[i]
			i++
			start = i
			for i < len(rest) && rest[i] != quote {
				if quote == '"' && strings.ContainsRune("$`\\", rune(rest[i])) {
					return nil, command
				}
				i++
			}
			if i == len(rest) {
				return nil, command
			}
			value = rest[start:i]
			i++
		} else {
			for i < len(rest) {
				r, size := utf8.DecodeRuneInString(rest[i:])
				if unicode.IsSpace(r) {
					break
				}
				if strings.ContainsRune("&|;<>()$`\\'\"", r) {
					return nil, command
				}
				i += size
			}
			value = rest[start:i]
		}
		if i < len(rest) {
			r, _ := utf8.DecodeRuneInString(rest[i:])
			if !unicode.IsSpace(r) {
				return nil, command
			}
		}
		if vars == nil {
			vars = make(map[string]string)
		}
		vars[name] = value
		rest = strings.TrimSpace(rest[i:])
	}
	if len(vars) == 0 || len(rest) == 0 || strings.ContainsRune("&|;<>)", rune(rest[0])) {
		return nil, command
	}
	return vars, rest
}
