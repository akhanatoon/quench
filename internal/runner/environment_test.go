package runner

import (
	"strings"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
	"github.com/akhanatoon/quench/internal/sandbox"
)

func TestEnvironmentalSignatures(t *testing.T) {
	for _, tc := range []struct {
		code   int
		output string
		want   bool
	}{
		{127, "", true}, {9009, "", true},
		{1, "'npm' is not recognized as an internal or external command", true},
		{1, "sh: 1: vitest: not found", true},
		{1, "Error: Cannot find module '/repo/node_modules/.bin/jest'", true},
		{1, `Cannot find module node_modules\.bin\jest`, true},
		{1, "-race requires cgo", true},
		{1, "executable file not found in $PATH", true},
		{1, "npm ERR! missing script", false}, {1, "npm error missing script", false},
		{1, "could not determine executable to run", true},
		{1, `cgo: C compiler "clang" not found`, true},
		{1, "ModuleNotFoundError: No module named 'pytest'", true},
		{1, "Cannot find module './foo' from 'src/a.test.ts'", false},
		{1, "404: not found", false}, {1, "open /tmp/x: no such file or directory", false},
		{1, "command not found", false}, {1, "foo: not found", false},
		{1, "\n\x1b[31msh: 1: vitest: not found\x1b[0m", true},
		{1, "1\n2\n3\n4\n5\nsh: 1: vitest: not found", false},
		{1, "1\r2\r3\r4\r5\rsh: 1: vitest: not found", false},
		{1, "1\n\n2\n3\n4\nsh: 1: vitest: not found", true},
		{1, "npm ERROR Cannot find module npm-tool", false},
		{1, "ModuleNotFoundError: No module named pytest", true},
	} {
		if got := IsEnvironmental(tc.code, tc.output, "npm"); got != tc.want {
			t.Errorf("%+v got %v", tc, got)
		}
	}
}

func TestAuditEnvironmentalAndReason(t *testing.T) {
	full := &RunReport{Checks: []CheckResult{{Name: "z", Status: StatusFailed, Environmental: true}, {Name: "a", Status: StatusFailed, Environmental: true}, {Name: "real", Status: StatusFailed}}}
	audit := CompareAudit(&RunReport{}, full)
	if len(audit.EnvFailures) != 2 || audit.EnvFailures[0] != "a" || audit.EnvFailures[1] != "z" || len(audit.FalseNegatives) != 1 || audit.FalseNegatives[0].NarrowReason != "not present in narrow run" {
		t.Fatalf("%+v", audit)
	}
	audit = CompareAudit(&RunReport{Checks: []CheckResult{{Name: "real", Status: StatusPassed}}}, full)
	if audit.FalseNegatives[0].NarrowReason == "" {
		t.Fatal("missing reason")
	}
}

func TestRunnerEnvironmentalFailureRemainsFailed(t *testing.T) {
	check, _, report := runRetry(t, config.CheckConfig{Kind: config.KindTest}, 0, nil, sandbox.ExecResult{ExitCode: 127, Combined: "command not found"})
	if !check.Environmental || check.Status != StatusFailed || report.Status != StatusFailed || report.Summary.Failed != 1 {
		t.Fatalf("check=%+v report=%+v", check, report)
	}
}

func TestEnvironmentalHintPreservesEarlyDiagnostic(t *testing.T) {
	check, _, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest}, 0, nil, sandbox.ExecResult{ExitCode: 1, Combined: "Cannot find module node_modules/.bin/jest\n" + strings.Repeat("x", 300)})
	if !check.Environmental || check.EnvironmentalHint != "run npm ci" {
		t.Fatalf("%+v", check)
	}
}

func TestEnvironmentalHintMatchesRule(t *testing.T) {
	for _, tc := range []struct {
		code                  int
		command, output, want string
	}{
		{127, "go test", "-race requires cgo", "tool missing: go"},
		{1, "CGO_ENABLED=0 go test -race", "-race requires cgo", "install a C compiler or drop -race"},
		{1, "npx jest", "could not determine executable to run", "tool missing: jest"},
		{1, "npx jest", "npm ERROR Cannot find module npm-tool", ""},
		{9009, "A='x y' \"C:\\Program Files\\tool.exe\" --flag", "", ""},
	} {
		if got := environmentalHintForOutput(tc.code, tc.command, tc.output); got != tc.want {
			t.Errorf("code %d, output %q: got %q, want %q", tc.code, tc.output, got, tc.want)
		}
	}
}

func TestParsedFailureTakesPrecedence(t *testing.T) {
	output := `{"Action":"output","Package":"example","Test":"TestX","Output":"test failed\n"}` + "\n" + `{"Action":"fail","Package":"example","Test":"TestX"}` + "\nfoo is not recognized as an internal or external command"
	check, _, _ := runRetry(t, config.CheckConfig{Kind: config.KindTest, Parser: "go-test"}, 0, nil, sandbox.ExecResult{ExitCode: 1, Combined: output})
	if check.Environmental || len(check.Failures) == 0 {
		t.Fatalf("%+v", check)
	}
}

func TestPlatformBinaryErrorsAreEnvironmental(t *testing.T) {
	for _, out := range []string{
		"Error: Cannot find module @rollup/rollup-linux-x64-musl. npm has a bug related to optional dependencies (https://github.com/npm/cli/issues/4828).",
		"Error: Cannot find module '@rollup/rollup-linux-x64-gnu'\nRequire stack:\n- /w/node_modules/rollup/dist/native.js",
		"Error: You installed esbuild for another platform than the one you're currently using.\nThis won't work because esbuild is written with native code",
		"Error: Cannot find module '@esbuild/linux-x64'",
		"Error: Failed to load native binding\n at Object.<anonymous> (/w/node_modules/@swc/core/binding.js:333:11)",
		"Error: Cannot find module '@swc/core-linux-x64-gnu'",
		"Failed to load SWC binary for linux/x64, see more info here: https://nextjs.org/docs/messages/failed-loading-swc\nError: Cannot find module '@next/swc-linux-x64-gnu'",
		"Error: Cannot find module '../lightningcss.linux-x64-gnu.node'\nRequire stack:\n- /w/node_modules/lightningcss/node/index.js",
		"Error: Could not load the \"sharp\" module using the linux-x64 runtime\nCannot find module '@img/sharp-linux-x64/sharp.node'",
	} {
		if !IsEnvironmental(1, out, "npx vitest run") {
			t.Errorf("not environmental: %q", out)
		}
		if h := environmentalHintForOutput(1, "npx vitest run", out); !strings.Contains(h, "sandbox.node_modules: volume") || !strings.Contains(h, "--local") {
			t.Errorf("hint %q for %q", h, out)
		}
		failures := []Failure{{Message: "Error", RawExcerpt: out}}
		if h := EnvironmentalHint("npx vitest run", failures); h != PlatformBinaryHint {
			t.Errorf("saved-report hint %q", h)
		}
	}
	for _, out := range []string{
		"Error: Cannot find module './foo' from 'src/a.test.ts'",
		"AssertionError: expected 1 to be 2",
		"rollup: 1 warning",
	} {
		if IsPlatformBinaryError(out) {
			t.Errorf("false positive: %q", out)
		}
	}
}

// A vitest run that parses as a test failure (the rollup error is wrapped in
// FAIL lines far from the first output lines) must still be classified ENV.
func TestPlatformBinaryErrorBeatsParsedFailure(t *testing.T) {
	out := strings.Repeat("noise line\n", 20) + " FAIL  src/a.test.ts [ src/a.test.ts ]\nError: Cannot find module @rollup/rollup-linux-x64-musl\n"
	if !IsEnvironmental(1, out, "npx vitest run") {
		t.Fatal("deep platform error must be environmental")
	}
}

func TestPlatformBinaryErrorNeedsProximity(t *testing.T) {
	// A real missing-module code error must stay a failure even when the
	// project's toolchain (swc, esbuild) shows up elsewhere in the output.
	codeErr := "FAIL src/app.test.ts\nError: Cannot find module './utils' from 'src/app.ts'\n    at Resolver.resolveModule (node_modules/jest-resolve/build/resolver.js:324:11)\n    at Object.<anonymous> (src/app.ts:1:1)\n    at Runtime._execModule (node_modules/jest-runtime/build/index.js:1439:24)\n    at Runtime.requireModule (node_modules/jest-runtime/build/index.js:882:12)\n    at Object.transform (node_modules/@swc/jest/index.js:70:12)\n"
	if IsPlatformBinaryError(codeErr) {
		t.Fatal("code error far from the swc frame was classified as a platform-binary error")
	}
	for _, out := range []string{
		"Error: Cannot find module @rollup/rollup-linux-x64-musl. npm has a bug related to optional dependencies",
		"Error: You installed esbuild for another platform than the one you're currently using.",
		"Error: Failed to load native binding\n    at Object.<anonymous> (/workspace/node_modules/@swc/core/binding.js:333:11)",
		"Error: Could not load the \"sharp\" module using the linux-x64 runtime",
	} {
		if !IsPlatformBinaryError(out) {
			t.Errorf("not classified: %q", out)
		}
	}
}
