package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/runner"
	"github.com/akhanatoon/quench/internal/sandbox"
)

const DefaultProtocolVersion = "2024-11-05"

type Server struct {
	defaultDir   string
	allowedRoots []string
	version      string
	writeMu      sync.Mutex

	lastMu     sync.Mutex
	lastReport map[string]*runner.RunReport // most recent verify_changes report per project dir
}

// maxConcurrentToolCalls bounds simultaneously executing tools/call requests.
const maxConcurrentToolCalls = 4

func NewServer(defaultDir string, version string) *Server {
	return NewServerWithAllowedRoots(defaultDir, version, nil)
}

func NewServerWithAllowedRoots(defaultDir string, version string, allowedRoots []string) *Server {
	if version == "" {
		version = "0.1.0"
	}
	if strings.TrimSpace(defaultDir) == "" {
		defaultDir = "."
	}
	roots := make([]string, 0, len(allowedRoots)+1)
	seen := make(map[string]struct{}, len(allowedRoots)+1)
	addRoot := func(r string) {
		r = strings.TrimSpace(r)
		if r == "" {
			return
		}
		canon, err := canonicalPath(r)
		if err != nil {
			return
		}
		if _, ok := seen[canon]; !ok {
			seen[canon] = struct{}{}
			roots = append(roots, canon)
		}
	}
	addRoot(defaultDir)
	for _, r := range allowedRoots {
		addRoot(r)
	}
	return &Server{
		defaultDir:   defaultDir,
		allowedRoots: roots,
		version:      version,
		lastReport:   make(map[string]*runner.RunReport),
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Meta      struct {
		ProgressToken json.RawMessage `json:"progressToken,omitempty"`
	} `json:"_meta"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// inflightRequest tracks one concurrently handled request. mu serializes its progress
// notifications against its final response, so nothing is written after the response.
type inflightRequest struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	done   bool
}

// notify writes a notification unless the request already finished or was cancelled.
func (r *inflightRequest) notify(s *Server, out io.Writer, v any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done || r.ctx.Err() != nil {
		return
	}
	_ = s.writeJSON(out, v)
}

// finish writes the final response, or drops it when the request was cancelled
// (MCP: a cancelled request must not receive a response).
func (r *inflightRequest) finish(s *Server, out io.Writer, resp rpcResponse) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	if r.ctx.Err() != nil {
		return nil
	}
	return s.writeJSON(out, resp)
}

// requestIDKey normalizes a raw JSON-RPC id for map lookups.
func requestIDKey(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

// drainTimeout caps how long Serve waits for in-flight requests after stdin EOF.
var drainTimeout = 30 * time.Second

// Serve runs the JSON-RPC 2.0 MCP loop over in/out until EOF or ctx cancellation.
//
// tools/call requests run concurrently (bounded by maxConcurrentToolCalls) so ping and
// notifications/cancelled stay responsive. On EOF, in-flight requests are drained
// (so piped batches still get answers); on ctx cancellation they are cancelled.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	lines := make(chan string)
	stop := make(chan struct{})
	defer close(stop)
	var scanErr error // written before close(lines), read after receiving the close
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-stop:
				return
			}
		}
		scanErr = scanner.Err()
	}()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards inflight and writeErr
		inflight = make(map[string]*inflightRequest)
		writeErr error
		sem      = make(chan struct{}, maxConcurrentToolCalls)
	)
	cancelAll := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range inflight {
			r.cancel()
		}
	}
	setWriteErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		first := writeErr == nil
		if first {
			writeErr = err
		}
		mu.Unlock()
		if first {
			// The client is gone: stop doing work nobody can receive.
			cancelAll()
		}
	}
	// drain waits for in-flight requests, cancelling them if they outlast the cap.
	drain := func() {
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(drainTimeout):
			cancelAll()
			<-done
		}
	}

	for {
		var raw string
		select {
		case <-ctx.Done():
			cancelAll()
			wg.Wait()
			return ctx.Err()
		case l, ok := <-lines:
			if !ok {
				drain()
				mu.Lock()
				defer mu.Unlock()
				if writeErr != nil {
					return writeErr
				}
				return scanErr
			}
			raw = l
		}

		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			setWriteErr(s.writeResponse(out, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			}))
			continue
		}

		// JSON-RPC notifications have no id and must not receive a response
		if len(req.ID) == 0 || strings.HasPrefix(req.Method, "notifications/") {
			if req.Method == "notifications/cancelled" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				if json.Unmarshal(req.Params, &p) == nil && len(p.RequestID) > 0 {
					mu.Lock()
					if r, ok := inflight[requestIDKey(p.RequestID)]; ok {
						r.cancel()
					}
					mu.Unlock()
				}
			}
			continue
		}

		if req.Method != "tools/call" {
			// initialize, ping, tools/list and unknown methods are cheap: answer inline.
			if err := s.writeResponse(out, s.handleRequest(ctx, req)); err != nil {
				cancelAll()
				wg.Wait()
				return err
			}
			continue
		}

		rctx, cancel := context.WithCancel(ctx)
		inf := &inflightRequest{ctx: rctx, cancel: cancel}
		key := requestIDKey(req.ID)
		mu.Lock()
		if _, dup := inflight[key]; dup {
			mu.Unlock()
			cancel()
			setWriteErr(s.writeResponse(out, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32600, Message: "duplicate request id in flight"},
			}))
			continue
		}
		inflight[key] = inf
		mu.Unlock()

		wg.Add(1)
		go func(req rpcRequest) {
			defer wg.Done()
			defer func() {
				mu.Lock()
				if inflight[key] == inf {
					delete(inflight, key)
				}
				mu.Unlock()
				inf.cancel()
			}()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-rctx.Done():
				setWriteErr(inf.finish(s, out, rpcResponse{}))
				return
			}
			resp := s.handleToolsCall(rctx, req, func(v any) { inf.notify(s, out, v) })
			setWriteErr(inf.finish(s, out, resp))
		}(req)
	}
}

func (s *Server) writeResponse(out io.Writer, resp rpcResponse) error {
	return s.writeJSON(out, resp)
}

// writeJSON writes one newline-delimited JSON message; all output goes through writeMu.
func (s *Server) writeJSON(out io.Writer, v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", raw)
	return err
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		proto := DefaultProtocolVersion
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &initParams) == nil && initParams.ProtocolVersion != "" {
			proto = initParams.ProtocolVersion
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "quench",
					"version": s.version,
				},
			},
		}

	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(),
			},
		}

	case "tools/call":
		return s.handleToolsCall(ctx, req, nil)

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}
	}
}

// handleToolsCall runs a tools/call request. emit, when non-nil, receives
// notifications/progress messages if the request carries _meta.progressToken.
func (s *Server) handleToolsCall(ctx context.Context, req rpcRequest, emit func(any)) rpcResponse {
	var p callToolParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()},
		}
	}
	var onCheck func(runner.CheckResult, int, int)
	if emit != nil && len(p.Meta.ProgressToken) > 0 && string(p.Meta.ProgressToken) != "null" {
		token := p.Meta.ProgressToken
		onCheck = func(r runner.CheckResult, done, total int) {
			msg := fmt.Sprintf("%s: %s", r.Name, r.Status)
			if r.Status != runner.StatusSkipped {
				msg += fmt.Sprintf(" (%.1fs)", float64(r.DurationMs)/1000)
			}
			emit(map[string]any{
				"jsonrpc": "2.0",
				"method":  "notifications/progress",
				"params": map[string]any{
					"progressToken": token,
					"progress":      done,
					"total":         total,
					"message":       msg,
				},
			})
		}
	}
	toolRes, rpcErr := s.dispatchToolProgress(ctx, p, onCheck)
	if rpcErr != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
	}
	return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: toolRes}
}

func (s *Server) dispatchTool(ctx context.Context, p callToolParams) (*callToolResult, *rpcError) {
	return s.dispatchToolProgress(ctx, p, nil)
}

// projectConfig resolves project_dir against the allowed roots, applies an optional
// per-check timeout override, and loads the config. Shared by verify_changes and explain_scope.
func (s *Server) projectConfig(projectDir, configSpec, timeout string) (string, *config.Config, *callToolResult) {
	projDir, err := s.resolveDir(projectDir)
	if err != nil {
		return "", nil, errorToolResult(err.Error())
	}
	var timeoutOverride time.Duration
	if strings.TrimSpace(timeout) != "" {
		d, parseErr := time.ParseDuration(strings.TrimSpace(timeout))
		if parseErr != nil || d <= 0 {
			return "", nil, errorToolResult(fmt.Sprintf("invalid timeout %q (expected positive duration e.g. 5m)", timeout))
		}
		timeoutOverride = d
	}
	cfg, _, err := config.LoadFrom(projDir, configSpec)
	if err != nil {
		return "", nil, errorToolResult(err.Error())
	}
	if timeoutOverride > 0 {
		for i := range cfg.Checks {
			cfg.Checks[i].Timeout = timeoutOverride.String()
		}
	}
	return projDir, cfg, nil
}

func (s *Server) dispatchToolProgress(ctx context.Context, p callToolParams, onCheck func(runner.CheckResult, int, int)) (*callToolResult, *rpcError) {
	switch p.Name {
	case "verify_changes":
		var args struct {
			ProjectDir       string   `json:"project_dir"`
			BaseRef          string   `json:"base_ref"`
			Config           string   `json:"config"`
			Timeout          string   `json:"timeout"`
			Checks           []string `json:"checks"`
			Mode             string   `json:"mode"`
			FailFast         bool     `json:"fail_fast"`
			ChangedLinesOnly bool     `json:"changed_lines_only"`
			NoCache          bool     `json:"no_cache"`
			Fix              bool     `json:"fix"`
			Compact          *bool    `json:"compact"`
			Audit            bool     `json:"audit"`
			AuditBaseline    *bool    `json:"audit_baseline"`
		}
		if len(p.Arguments) > 0 {
			if err := json.Unmarshal(p.Arguments, &args); err != nil {
				return errorToolResult("invalid arguments: " + err.Error()), nil
			}
		}

		projDir, cfg, errRes := s.projectConfig(args.ProjectDir, args.Config, args.Timeout)
		if errRes != nil {
			return errRes, nil
		}

		mode := cfg.Mode
		explicitDocker := false
		if args.Mode != "" {
			if args.Mode != config.ModeDocker && args.Mode != config.ModeLocal {
				return errorToolResult(fmt.Sprintf("invalid mode %q (expected 'docker' or 'local')", args.Mode)), nil
			}
			mode = args.Mode
			explicitDocker = args.Mode == config.ModeDocker
		}

		var sb sandbox.Sandbox
		if mode == config.ModeLocal {
			sb = sandbox.NewLocal(projDir, cfg.Stack)
		} else {
			if !explicitDocker && sandbox.CheckDaemon(ctx) != nil {
				// Graceful auto-fallback to local mode when Docker daemon is offline and docker wasn't explicitly forced
				sb = sandbox.NewLocal(projDir, cfg.Stack)
			} else {
				sb = sandbox.NewDockerPool(projDir, cfg)
				sandbox.BestEffortGC()
			}
		}

		compact := true
		if args.Compact != nil {
			compact = *args.Compact
		}

		opts := runner.Options{
			ProjectDir:       projDir,
			BaseRef:          args.BaseRef,
			OnlyChecks:       args.Checks,
			FailFast:         args.FailFast,
			ChangedLinesOnly: args.ChangedLinesOnly,
			NoCache:          args.NoCache,
			Fix:              args.Fix,
			OnCheckDone:      onCheck,
		}
		report, err := runner.Run(ctx, cfg, sb, opts)
		if err != nil {
			var daemonErr *sandbox.DaemonUnavailableError
			if errors.As(err, &daemonErr) {
				return errorToolResult(daemonErr.Error()), nil
			}
			return errorToolResult(err.Error()), nil
		}
		if args.Audit {
			fullOpts := opts
			fullOpts.ForceFull = true
			fullOpts.Fix = false
			fullOpts.OnCheckDone = nil
			full, fullErr := runner.Run(ctx, cfg, sb, fullOpts)
			if fullErr != nil {
				return errorToolResult(fullErr.Error()), nil
			}
			report.Audit = runner.CompareAudit(report, full)
			if len(report.Audit.FalseNegatives) > 0 {
				switch {
				case args.AuditBaseline != nil && !*args.AuditBaseline:
					report.Audit.Baseline = "disabled"
				case sb.ModeName() == config.ModeDocker:
					report.Audit.Baseline = "skipped: docker sandbox (use --local)"
				default:
					runner.VerifyAuditBaseline(ctx, projDir, args.BaseRef, report.Audit, func(ctx context.Context, dir string, checks []string) (*runner.RunReport, error) {
						local := sandbox.NewLocal(dir, cfg.Stack)
						return runner.Run(ctx, cfg, local, runner.Options{
							ProjectDir:      dir,
							OnlyChecks:      checks,
							ExactOnlyChecks: true,
							ForceFull:       true,
							NoCache:         true,
							Fix:             false,
						})
					})
				}
			}
		}
		if ctx.Err() != nil {
			// Cancelled mid-run: the report is partial; do not record or expose it.
			return errorToolResult("request cancelled"), nil
		}
		_ = history.Append(projDir, history.FromReport("mcp", report))
		stored := *report
		stored.Checks = make([]runner.CheckResult, 0, len(report.Checks))
		for _, ch := range report.Checks {
			if ch.Status != runner.StatusSkipped {
				stored.Checks = append(stored.Checks, ch)
			}
		}
		s.lastMu.Lock()
		s.lastReport[projDir] = &stored
		s.lastMu.Unlock()
		if compact {
			checks := report.Checks[:0]
			for _, ch := range report.Checks {
				if ch.Status != runner.StatusSkipped {
					checks = append(checks, ch)
				}
			}
			report.Checks = checks
		}
		return jsonToolResult(report)

	case "explain_scope":
		var args struct {
			ProjectDir string   `json:"project_dir"`
			BaseRef    string   `json:"base_ref"`
			Config     string   `json:"config"`
			Checks     []string `json:"checks"`
		}
		if len(p.Arguments) > 0 {
			if err := json.Unmarshal(p.Arguments, &args); err != nil {
				return errorToolResult("invalid arguments: " + err.Error()), nil
			}
		}
		projDir, cfg, errRes := s.projectConfig(args.ProjectDir, args.Config, "")
		if errRes != nil {
			return errRes, nil
		}
		exp, err := runner.Explain(ctx, cfg, runner.Options{ProjectDir: projDir, BaseRef: args.BaseRef, OnlyChecks: args.Checks})
		if err != nil {
			return errorToolResult(err.Error()), nil
		}
		return jsonToolResult(exp)

	case "get_last_report":
		var args struct {
			ProjectDir string `json:"project_dir"`
		}
		if len(p.Arguments) > 0 {
			_ = json.Unmarshal(p.Arguments, &args)
		}
		projDir, err := s.resolveDir(args.ProjectDir)
		if err != nil {
			return errorToolResult(err.Error()), nil
		}
		s.lastMu.Lock()
		rep := s.lastReport[projDir]
		s.lastMu.Unlock()
		if rep == nil {
			return errorToolResult("no verify_changes report recorded by this server for " + filepath.ToSlash(projDir)), nil
		}
		return jsonToolResult(rep)

	case "sandbox_status":
		var args struct {
			ProjectDir string `json:"project_dir"`
		}
		if len(p.Arguments) > 0 {
			_ = json.Unmarshal(p.Arguments, &args)
		}
		projDir, err := s.resolveDir(args.ProjectDir)
		if err != nil {
			return errorToolResult(err.Error()), nil
		}
		cfg, _, err := config.Load(projDir)
		if err != nil {
			return errorToolResult(err.Error()), nil
		}
		var sb sandbox.Sandbox
		if cfg.Mode == config.ModeLocal {
			sb = sandbox.NewLocal(projDir, cfg.Stack)
		} else {
			sb = sandbox.NewDockerPool(projDir, cfg)
		}
		st, stErr := sb.Status(ctx)
		out := map[string]any{
			"status": st,
		}
		if stErr != nil {
			out["warning"] = stErr.Error()
		}
		return jsonToolResult(out)

	case "sandbox_reset":
		var args struct {
			ProjectDir string `json:"project_dir"`
			PurgeCache bool   `json:"purge_cache"`
		}
		if len(p.Arguments) > 0 {
			_ = json.Unmarshal(p.Arguments, &args)
		}
		projDir, err := s.resolveDir(args.ProjectDir)
		if err != nil {
			return errorToolResult(err.Error()), nil
		}
		cfg, _, err := config.Load(projDir)
		if err != nil {
			return errorToolResult(err.Error()), nil
		}
		sb := sandbox.NewDockerPool(projDir, cfg)
		if err := sb.Reset(ctx, args.PurgeCache); err != nil {
			return errorToolResult(err.Error()), nil
		}
		return jsonToolResult(map[string]any{
			"reset":          true,
			"container_name": sb.ContainerName(),
			"purged_cache":   args.PurgeCache,
			"project_dir":    filepath.ToSlash(projDir),
		})

	default:
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", p.Name)}
	}
}

func (s *Server) resolveDir(override string) (string, error) {
	target := strings.TrimSpace(override)
	if target == "" {
		target = s.defaultDir
	}
	if target == "" {
		target = "."
	}
	cand, err := canonicalPath(target)
	if err != nil {
		return "", err
	}

	roots := s.allowedRoots
	if len(roots) == 0 {
		def := s.defaultDir
		if strings.TrimSpace(def) == "" {
			def = "."
		}
		if canonDef, cErr := canonicalPath(def); cErr == nil {
			roots = []string{canonDef}
		}
	}

	for _, root := range roots {
		canonRoot, rErr := canonicalPath(root)
		if rErr != nil {
			continue
		}
		if isWithinRoot(cand, canonRoot) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("project_dir %q is outside allowed MCP workspace roots", target)
}

func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	// Resolve symlinks on the nearest existing ancestor when target doesn't exist yet.
	curr := abs
	var tail []string
	for {
		parent := filepath.Dir(curr)
		if parent == curr {
			break
		}
		tail = append(tail, filepath.Base(curr))
		curr = parent
		if resolved, err := filepath.EvalSymlinks(curr); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...)), nil
		}
	}
	return filepath.Clean(abs), nil
}

func isWithinRoot(candidate, root string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

func jsonToolResult(v any) (*callToolResult, *rpcError) {
	raw, err := json.Marshal(v)
	if err != nil {
		return errorToolResult("marshal result: " + err.Error()), nil
	}
	return &callToolResult{
		Content: []toolContent{
			{Type: "text", Text: string(raw)},
		},
	}, nil
}

func errorToolResult(msg string) *callToolResult {
	payload, _ := json.Marshal(map[string]string{"error": msg})
	return &callToolResult{
		Content: []toolContent{
			{Type: "text", Text: string(payload)},
		},
		IsError: true,
	}
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "verify_changes",
			"description": "Run fast, diff-aware lint, typecheck, and test verification on changed git files in a warm Docker sandbox or locally. Returns a token-lean JSON report. Optionally audit against a full suite to report missed failures; status remains that of the diff-scoped run.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_dir": map[string]any{
						"type":        "string",
						"description": "Optional path to target git repository. Defaults to server working directory.",
					},
					"base_ref": map[string]any{
						"type":        "string",
						"description": "Optional git ref to compare against (e.g. 'main' or 'HEAD~1').",
					},
					"config": map[string]any{
						"type":        "string",
						"description": "Optional config file path or git ref spec (e.g. 'origin/main:quench.yaml').",
					},
					"timeout": map[string]any{
						"type":        "string",
						"description": "Optional per-check timeout override as a positive Go duration (e.g. '180s', '5m').",
					},
					"checks": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional subset of check names to run (e.g. ['lint', 'test']).",
					},
					"mode": map[string]any{
						"type":        "string",
						"enum":        []string{"docker", "local"},
						"description": "Optional execution mode override ('docker' warm sandbox or 'local' host).",
					},
					"fail_fast": map[string]any{
						"type":        "boolean",
						"description": "Cancel remaining checks immediately on the first failure.",
					},
					"changed_lines_only": map[string]any{
						"type":        "boolean",
						"description": "Filter non-test linter/typecheck diagnostics to lines modified in git diff.",
					},
					"no_cache": map[string]any{
						"type":        "boolean",
						"description": "Bypass memoization cache and force re-execution.",
					},
					"fix": map[string]any{
						"type":        "boolean",
						"description": "Run configured auto-fix commands before verification.",
					},
					"compact": map[string]any{
						"type":        "boolean",
						"description": "Omit skipped checks from the checks array while preserving summary.skipped (default: true).",
					},
					"audit": map[string]any{
						"type":        "boolean",
						"default":     false,
						"description": "Also run the full suite without memoization and report checks the diff-scoped run missed.",
					},
					"audit_baseline": map[string]any{
						"type":        "boolean",
						"default":     true,
						"description": "When auditing locally, rerun missed checks at the git baseline to identify pre-existing failures.",
					},
				},
			},
		},
		{
			"name":        "explain_scope",
			"description": "Dry-run the diff-aware resolver without executing anything: per check returns scope (targeted/full/skipped), scope_reason, resolved command, matched_files_count and up to 20 target_tests, plus changed/deleted file counts.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_dir": map[string]any{
						"type":        "string",
						"description": "Optional path to target git repository. Defaults to server working directory.",
					},
					"base_ref": map[string]any{
						"type":        "string",
						"description": "Optional git ref to compare against (e.g. 'main' or 'HEAD~1').",
					},
					"checks": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional subset of check names to explain.",
					},
					"config": map[string]any{
						"type":        "string",
						"description": "Optional config file path or git ref spec (e.g. 'origin/main:quench.yaml').",
					},
				},
			},
		},
		{
			"name":        "get_last_report",
			"description": "Return the most recent verify_changes report (compact form) produced by this server process for a project, without re-running. Errors if none exists.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_dir": map[string]any{
						"type":        "string",
						"description": "Optional path to target git repository.",
					},
				},
			},
		},
		{
			"name":        "sandbox_status",
			"description": "Inspect the warm Docker sandbox container status, image, uptime, dependency sync state, and cache volumes for a project.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_dir": map[string]any{
						"type":        "string",
						"description": "Optional path to target git repository.",
					},
				},
			},
		},
		{
			"name":        "sandbox_reset",
			"description": "Reset the warm Docker sandbox container (and optionally purge named dependency cache volumes) after major toolchain or dependency changes.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_dir": map[string]any{
						"type":        "string",
						"description": "Optional path to target git repository.",
					},
					"purge_cache": map[string]any{
						"type":        "boolean",
						"description": "If true, also remove cached dependency volumes (go mod, node_modules, pip).",
					},
				},
			},
		},
	}
}
