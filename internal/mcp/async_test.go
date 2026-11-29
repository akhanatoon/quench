package mcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akhanatoon/quench/internal/mcp"
	"github.com/akhanatoon/quench/internal/runner"
)

var sleeperBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "quench-sleeper-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdir temp:", err)
		os.Exit(1)
	}
	name := "sleeper"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	sleeperBin = filepath.Join(dir, name)
	if out, err := exec.Command("go", "build", "-o", sleeperBin, "./testdata/sleeper").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build sleeper: %v\n%s", err, out)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// shq double-quotes a path for sh -c. Windows runs "cmd /C", where Go's argument escaping
// breaks embedded double quotes, so paths are passed verbatim there (asyncRepo skips on spaces).
func shq(p string) string {
	if runtime.GOOS == "windows" {
		return p
	}
	return `"` + p + `"`
}

// asyncRepo creates a git repo with a quench.yaml (local mode, generic stack) whose checks
// are the given name -> command pairs, plus an uncommitted change so checks are not skipped.
func asyncRepo(t *testing.T, checks [][2]string) string {
	t.Helper()
	if runtime.GOOS == "windows" && strings.Contains(sleeperBin+t.TempDir(), " ") {
		t.Skip("cmd /C cannot run quoted paths with spaces on Windows")
	}
	t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
	dir := t.TempDir()
	var cfg strings.Builder
	cfg.WriteString("version: 1\nstack: generic\nmode: local\nchecks:\n")
	for _, c := range checks {
		fmt.Fprintf(&cfg, "  - name: %s\n    command: '%s'\n    scope: project\n    parser: generic\n", c[0], c[1])
	}
	if err := os.WriteFile(filepath.Join(dir, "quench.yaml"), []byte(cfg.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init"}, {"add", "."}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

type mcpClient struct {
	t      *testing.T
	in     io.WriteCloser
	msgs   chan map[string]any
	done   chan error
	cancel context.CancelFunc
}

func startClient(t *testing.T, repo string) *mcpClient {
	t.Helper()
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	c := &mcpClient{t: t, in: clientOut, msgs: make(chan map[string]any, 256), done: make(chan error, 1), cancel: cancel}
	srv := mcp.NewServerWithAllowedRoots(repo, "test", []string{repo})
	go func() {
		err := srv.Serve(ctx, serverIn, serverOut)
		_ = serverOut.Close()
		c.done <- err
	}()
	go func() {
		sc := bufio.NewScanner(clientIn)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("non-JSON output %q: %v", sc.Text(), err)
				continue
			}
			c.msgs <- m
		}
		close(c.msgs)
	}()
	t.Cleanup(func() {
		cancel()
		_ = clientOut.Close()
		select {
		case <-c.done:
		case <-time.After(10 * time.Second):
			t.Error("server did not stop after cancel")
		}
	})
	return c
}

func (c *mcpClient) send(m map[string]any) {
	c.t.Helper()
	raw, _ := json.Marshal(m)
	if _, err := c.in.Write(append(raw, '\n')); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *mcpClient) call(id int, name string, args map[string]any, meta map[string]any) {
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
}

// next returns the next message or fails after timeout.
func (c *mcpClient) next(timeout time.Duration) map[string]any {
	c.t.Helper()
	select {
	case m, ok := <-c.msgs:
		if !ok {
			c.t.Fatal("server output closed")
		}
		return m
	case <-time.After(timeout):
		c.t.Fatalf("no message within %s", timeout)
		return nil
	}
}

// waitResponse returns messages until the response with the given id, in order.
func (c *mcpClient) waitResponse(id int, timeout time.Duration) (resp map[string]any, before []map[string]any) {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		m := c.next(time.Until(deadline))
		if got, ok := m["id"].(float64); ok && int(got) == id {
			return m, before
		}
		before = append(before, m)
	}
}

func toolResultText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %+v", resp)
	}
	content := res["content"].([]any)
	isErr, _ := res["isError"].(bool)
	return content[0].(map[string]any)["text"].(string), isErr
}

func readBeat(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func waitFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for readBeat(path) == "" {
		if time.Now().After(deadline) {
			t.Fatalf("%s never written", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPingAndCancelWhileVerifyRuns(t *testing.T) {
	beat := filepath.Join(t.TempDir(), "beat")
	repo := asyncRepo(t, [][2]string{{"slow", fmt.Sprintf(`%s 30000 %s`, shq(sleeperBin), shq(beat))}})
	c := startClient(t, repo)

	c.call(10, "verify_changes", map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}, nil)
	waitFile(t, beat, 10*time.Second)

	start := time.Now()
	c.send(map[string]any{"jsonrpc": "2.0", "id": 11, "method": "ping"})
	resp, _ := c.waitResponse(11, 2*time.Second)
	if resp["error"] != nil {
		t.Fatalf("ping error: %+v", resp)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("ping took %s while verify was running", d)
	}

	// Cancel: the child process tree must die and no response may be sent for id 10.
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 10, "reason": "test"}})
	cancelAt := time.Now()
	last, lastChange := readBeat(beat), time.Now()
	for {
		if time.Since(cancelAt) > 1500*time.Millisecond {
			t.Fatal("child process still running 1.5s after cancellation")
		}
		time.Sleep(50 * time.Millisecond)
		if cur := readBeat(beat); cur != "" && cur != last {
			last, lastChange = cur, time.Now()
		}
		if time.Since(lastChange) >= 400*time.Millisecond {
			break
		}
	}

	// A later ping proves ordering: anything the server would send for id 10 precedes it.
	c.send(map[string]any{"jsonrpc": "2.0", "id": 12, "method": "ping"})
	_, before := c.waitResponse(12, 3*time.Second)
	for _, m := range before {
		if id, ok := m["id"].(float64); ok && int(id) == 10 {
			t.Fatalf("response sent for cancelled request: %+v", m)
		}
	}
	// Still dead.
	again := readBeat(beat)
	time.Sleep(300 * time.Millisecond)
	if readBeat(beat) != again {
		t.Fatal("child process resumed after cancellation")
	}
}

func TestProgressNotificationsOrdered(t *testing.T) {
	repo := asyncRepo(t, [][2]string{
		{"a", shq(sleeperBin) + " 100"},
		{"b", shq(sleeperBin) + " 600"},
		{"c", shq(sleeperBin) + " 1100"},
	})
	c := startClient(t, repo)
	c.call(20, "verify_changes", map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}, map[string]any{"progressToken": "tok-1"})
	resp, before := c.waitResponse(20, 30*time.Second)
	if text, isErr := toolResultText(t, resp); isErr {
		t.Fatalf("verify error: %s", text)
	}
	if len(before) != 3 {
		t.Fatalf("expected 3 progress notifications before the response, got %d: %+v", len(before), before)
	}
	prev := 0.0
	for _, m := range before {
		if m["method"] != "notifications/progress" || m["id"] != nil {
			t.Fatalf("unexpected message before response: %+v", m)
		}
		p := m["params"].(map[string]any)
		if p["progressToken"] != "tok-1" || p["total"].(float64) != 3 {
			t.Fatalf("bad progress params: %+v", p)
		}
		if cur := p["progress"].(float64); cur <= prev {
			t.Fatalf("progress not increasing: %v after %v", cur, prev)
		} else {
			prev = cur
		}
		if msg, _ := p["message"].(string); !strings.Contains(msg, ": passed (") {
			t.Fatalf("unexpected progress message %q", msg)
		}
	}
	// Nothing may follow the final response.
	c.send(map[string]any{"jsonrpc": "2.0", "id": 21, "method": "ping"})
	next := c.next(2 * time.Second)
	if id, _ := next["id"].(float64); int(id) != 21 {
		t.Fatalf("message after final response: %+v", next)
	}
}

func TestExplainScopeDoesNotExecute(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	repo := asyncRepo(t, [][2]string{{"never", fmt.Sprintf("%s mark %s", shq(sleeperBin), shq(marker))}})
	c := startClient(t, repo)
	c.call(30, "explain_scope", map[string]any{"project_dir": repo}, nil)
	resp, _ := c.waitResponse(30, 10*time.Second)
	text, isErr := toolResultText(t, resp)
	if isErr {
		t.Fatalf("explain_scope error: %s", text)
	}
	var exp runner.ScopeExplanation
	if err := json.Unmarshal([]byte(text), &exp); err != nil {
		t.Fatal(err)
	}
	if len(exp.Checks) != 1 || exp.Checks[0].Name != "never" || exp.Checks[0].Scope == "" || exp.Checks[0].Command == "" {
		t.Fatalf("unexpected explanation: %+v", exp)
	}
	if exp.ChangedFilesCount != 1 {
		t.Fatalf("expected 1 changed file, got %d", exp.ChangedFilesCount)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("explain_scope executed the check")
	}

	// The same check really runs under verify_changes (guards the marker assertion).
	c.call(31, "verify_changes", map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}, nil)
	c.waitResponse(31, 30*time.Second)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("verify_changes did not run the check: %v", err)
	}
}

func TestGetLastReport(t *testing.T) {
	repo := asyncRepo(t, [][2]string{{"quick", shq(sleeperBin) + " 10"}})
	c := startClient(t, repo)

	c.call(40, "get_last_report", map[string]any{"project_dir": repo}, nil)
	resp, _ := c.waitResponse(40, 5*time.Second)
	if text, isErr := toolResultText(t, resp); !isErr {
		t.Fatalf("expected error before any verify, got %s", text)
	}

	c.call(41, "verify_changes", map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}, nil)
	verifyResp, _ := c.waitResponse(41, 30*time.Second)
	verifyText, _ := toolResultText(t, verifyResp)
	var verified runner.RunReport
	if err := json.Unmarshal([]byte(verifyText), &verified); err != nil {
		t.Fatal(err)
	}

	c.call(42, "get_last_report", map[string]any{"project_dir": repo}, nil)
	resp, _ = c.waitResponse(42, 5*time.Second)
	text, isErr := toolResultText(t, resp)
	if isErr {
		t.Fatalf("get_last_report error: %s", text)
	}
	var last runner.RunReport
	if err := json.Unmarshal([]byte(text), &last); err != nil {
		t.Fatal(err)
	}
	if last.Status != verified.Status || last.Summary != verified.Summary || len(last.Checks) != 1 {
		t.Fatalf("last report %+v does not match verify report %+v", last, verified)
	}
}

func TestDuplicateInFlightIDRejected(t *testing.T) {
	beat := filepath.Join(t.TempDir(), "beat")
	repo := asyncRepo(t, [][2]string{{"slow", fmt.Sprintf(`%s 30000 %s`, shq(sleeperBin), shq(beat))}})
	c := startClient(t, repo)
	args := map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}

	c.call(7, "verify_changes", args, nil)
	waitFile(t, beat, 10*time.Second)
	c.call(7, "verify_changes", args, nil)
	resp, _ := c.waitResponse(7, 5*time.Second)
	errObj, ok := resp["error"].(map[string]any)
	if !ok || int(errObj["code"].(float64)) != -32600 || errObj["message"] != "duplicate request id in flight" {
		t.Fatalf("want -32600 duplicate error, got %+v", resp)
	}

	// The original request must still be cancellable (map entry not overwritten).
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 7}})
}

func TestEOFDrainCapCancelsInFlight(t *testing.T) {
	defer mcp.SetDrainTimeout(300 * time.Millisecond)()
	beat := filepath.Join(t.TempDir(), "beat")
	repo := asyncRepo(t, [][2]string{{"slow", fmt.Sprintf(`%s 30000 %s`, shq(sleeperBin), shq(beat))}})
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": "verify_changes", "arguments": map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}}})
	srv := mcp.NewServerWithAllowedRoots(repo, "test", []string{repo})
	var out strings.Builder
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(context.Background(), strings.NewReader(string(req)+"\n"), &out)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Serve did not return after the drain cap")
	}
	if strings.Contains(out.String(), `"id":1`) {
		t.Fatalf("cancelled request must not get a response: %s", out.String())
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestWriteErrorCancelsInFlight(t *testing.T) {
	beat := filepath.Join(t.TempDir(), "beat")
	repo := asyncRepo(t, [][2]string{{"slow", fmt.Sprintf(`%s 30000 %s`, shq(sleeperBin), shq(beat))}})
	call, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": "verify_changes", "arguments": map[string]any{"project_dir": repo, "mode": "local", "no_cache": true}}})
	// Feed the call, wait for the check to start, then send garbage so a (failing) write happens.
	pr, pw := io.Pipe()
	srv := mcp.NewServerWithAllowedRoots(repo, "test", []string{repo})
	done := make(chan error, 1)
	go func() { done <- srv.Serve(context.Background(), pr, failWriter{}) }()
	_, _ = pw.Write(append(call, '\n'))
	waitFile(t, beat, 10*time.Second)
	_, _ = pw.Write([]byte("not json\n"))
	// EOF now: without cancel-on-write-error Serve would wait out the 30s drain cap.
	_ = pw.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("in-flight work not cancelled after write error")
	}
}
