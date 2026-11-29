package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/history"
	"github.com/akhanatoon/quench/internal/mcp"
	"github.com/akhanatoon/quench/internal/runner"
)

func auditRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "quench.yaml"), []byte("version: 1\nstack: generic\nmode: local\nchecks:\n  - name: hidden\n    command: exit 1\n    scope: project\n    parser: generic\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

func auditRequest(t *testing.T, repo, method string, params any) map[string]any {
	t.Helper()
	request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := mcp.NewServerWithAllowedRoots(repo, "test", []string{repo}).Serve(context.Background(), bytes.NewReader(append(request, '\n')), &out); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatalf("invalid response: %v: %s", err, out.String())
	}
	if response["error"] != nil {
		t.Fatalf("RPC error: %+v", response)
	}
	return response["result"].(map[string]any)
}

func TestVerifyChangesAuditCleanTree(t *testing.T) {
	for _, setting := range []string{"true", "false", "omitted", "baseline_disabled"} {
		t.Run(setting, func(t *testing.T) {
			t.Setenv("QUENCH_HISTORY_DIR", t.TempDir())
			repo := auditRepo(t)
			args := map[string]any{"project_dir": repo, "mode": "local"}
			auditEnabled := setting == "true" || setting == "baseline_disabled"
			if setting != "omitted" {
				args["audit"] = auditEnabled
			}
			if setting == "baseline_disabled" {
				args["audit_baseline"] = false
			}
			result := auditRequest(t, repo, "tools/call", map[string]any{"name": "verify_changes", "arguments": args})
			if result["isError"] == true {
				t.Fatalf("tool error: %+v", result)
			}
			content := result["content"].([]any)[0].(map[string]any)["text"].(string)
			var report runner.RunReport
			if err := json.Unmarshal([]byte(content), &report); err != nil {
				t.Fatal(err)
			}
			if report.Status != runner.StatusPassed || report.Summary.Skipped != 1 || len(report.Checks) != 0 {
				t.Fatalf("unexpected default compact narrow report: %+v", report)
			}
			recs, err := history.Load(repo, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(recs) != 1 {
				t.Fatalf("expected one history entry, got %d", len(recs))
			}
			if auditEnabled {
				if report.Audit == nil || report.Audit.FullStatus != runner.StatusFailed {
					t.Fatalf("missing audit failure: %+v", report.Audit)
				}
				findings := report.Audit.PreexistingFailures
				expectedMisses := 0
				if setting == "baseline_disabled" {
					findings = report.Audit.FalseNegatives
					expectedMisses = 1
					if report.Audit.Baseline != "disabled" || len(report.Audit.PreexistingFailures) != 0 {
						t.Fatalf("unexpected disabled baseline: %+v", report.Audit)
					}
				} else if report.Audit.Baseline != "verified" || len(report.Audit.FalseNegatives) != 0 {
					t.Fatalf("unexpected verified baseline: %+v", report.Audit)
				}
				if len(findings) != 1 {
					t.Fatalf("expected one finding: %+v", report.Audit)
				}
				finding := findings[0]
				if finding.Check != "hidden" || finding.NarrowScope != runner.ScopeSkipped || finding.NarrowReason == "" {
					t.Fatalf("incomplete finding: %+v", finding)
				}
				if recs[0].Audit == nil || recs[0].Audit.FalseNegatives != expectedMisses || recs[0].Audit.PreexistingFailures != len(report.Audit.PreexistingFailures) ||
					len(recs[0].Checks) != 1 || recs[0].Checks[0].Scope != runner.ScopeSkipped || recs[0].Checks[0].ScopeReason == "" {
					t.Fatalf("incomplete history: %+v", recs[0])
				}
			} else {
				var raw map[string]json.RawMessage
				if err := json.Unmarshal([]byte(content), &raw); err != nil {
					t.Fatal(err)
				}
				if _, exists := raw["audit"]; exists || recs[0].Audit != nil {
					t.Fatalf("disabled audit present: %s / %+v", content, recs[0])
				}
			}
		})
	}
}

func TestVerifyChangesAuditSchema(t *testing.T) {
	result := auditRequest(t, t.TempDir(), "tools/list", nil)
	for _, tool := range result["tools"].([]any) {
		entry := tool.(map[string]any)
		if entry["name"] != "verify_changes" {
			continue
		}
		schema := entry["inputSchema"].(map[string]any)
		properties := schema["properties"].(map[string]any)
		audit, ok := properties["audit"].(map[string]any)
		if !ok || audit["type"] != "boolean" || audit["default"] != false || !strings.Contains(audit["description"].(string), "full suite") {
			t.Fatalf("unexpected audit schema: %+v", audit)
		}
		baseline, ok := properties["audit_baseline"].(map[string]any)
		if !ok || baseline["type"] != "boolean" || baseline["default"] != true {
			t.Fatalf("unexpected audit_baseline schema: %+v", baseline)
		}
		if required, ok := schema["required"].([]any); ok {
			for _, name := range required {
				if name == "audit" || name == "audit_baseline" {
					t.Fatalf("%s must be optional", name)
				}
			}
		}
		return
	}
	t.Fatal("verify_changes missing")
}
