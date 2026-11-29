package parser

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "parser", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(b)
}

type want struct {
	file, symbol, msg string
	line              int
}

func assertFailures(t *testing.T, got []Failure, wants []want) {
	t.Helper()
	if len(got) != len(wants) {
		t.Fatalf("expected %d failures, got %d: %+v", len(wants), len(got), got)
	}
	for i, w := range wants {
		g := got[i]
		if g.File != w.file || g.Line != w.line || g.Symbol != w.symbol || g.Message != w.msg {
			t.Errorf("failure %d mismatch:\n got  file=%q line=%d symbol=%q msg=%q\n want file=%q line=%d symbol=%q msg=%q",
				i, g.File, g.Line, g.Symbol, g.Message, w.file, w.line, w.symbol, w.msg)
		}
	}
}

func TestResolveParserKind(t *testing.T) {
	cases := []struct{ explicit, cmd, want string }{
		{"", "go test ./...", "go-test"},
		{"", "go vet ./...", "go-vet"},
		{"", "golangci-lint run ./...", "golangci-lint"},
		{"", "npx tsc --noEmit", "tsc"},
		{"", "pnpm exec vue-tsc --noEmit", "tsc"},
		{"", "./node_modules/.bin/tsc -p .", "tsc"},
		{"", "npm ci && npx vitest run", "vitest"},
		{"", "NODE_ENV=test pnpm exec jest --ci", "jest"},
		{"", "npm exec -- eslint .", "eslint"},
		{"", "yarn eslint src", "eslint"},
		{"", "bunx biome check src", "biome"},
		{"", "biome format .", "generic"},
		{"", "oxlint --format json", "oxlint"},
		{"", "node --test test/", "node-test"},
		{"", "node server.js", "generic"},
		{"", "bun test", "bun-test"},
		{"", "uv run ruff check .", "ruff"},
		{"", "poetry run mypy app", "mypy"},
		{"", "python -m pyright --outputjson", "pyright"},
		{"", "python3 -m pytest -x", "pytest"},
		{"", "basedpyright .", "pyright"},
		{"", "cargo nextest run", "nextest"},
		{"", "cargo +nightly test", "rust-test"},
		{"", "cargo clippy --all-targets", "rust-cargo"},
		{"", "./gradlew test", "junit-xml"},
		{"", "mvn -q test", "junit-xml"},
		{"", "dotnet test", "junit-xml"},
		{"", "time go run github.com/golangci/golangci-lint/cmd/golangci-lint@v1.60.0 run", "golangci-lint"},
		{"", `sh -c "echo a" && FOO=bar tsc --noEmit`, "tsc"},
		{"", "pytest tests || echo done", "pytest"},
		{"", "/opt/tscripts/run.sh", "generic"},
		{"", "echo tsc is great", "generic"},
		{"", `echo "go test"`, "generic"},
		{"", "make jester", "generic"},
		{"", `bash -c "pytest -q"`, "pytest"},
		{"", `sh -c 'go test ./...'`, "go-test"},
		{"", `cmd /c "npx tsc --noEmit"`, "tsc"},
		{"", `pwsh -Command "go vet ./..."`, "go-vet"},
		{"", "docker run img pytest", "pytest"},
		{"", "docker exec -it ctr go test ./...", "go-test"},
		{"", "yarn run vitest", "vitest"},
		{"", "npm run test", "generic"},
		{"", "pnpm run build", "generic"},
		{"", "pnpm --filter web exec tsc", "tsc"},
		{"", "pnpm -C apps/web exec tsc --noEmit", "tsc"},
		{"", "npm --prefix web exec -- tsc", "tsc"},
		{"", "npx -p typescript tsc --noEmit", "tsc"},
		{"", "go run ./cmd/tool", "generic"},
		{"", `bash -c "echo tsc"`, "generic"},
		{"mypy", "pyright .", "mypy"},
		{"auto", "go test ./...", "go-test"},
	}
	for _, c := range cases {
		if got := resolveParserKind(c.explicit, c.cmd); got != c.want {
			t.Errorf("resolveParserKind(%q, %q) = %q, want %q", c.explicit, c.cmd, got, c.want)
		}
	}
}

func TestParsePyrightJSON(t *testing.T) {
	got, _ := Parse("", "pyright --outputjson", "", fixture(t, "pyright/out.json"))
	assertFailures(t, got, []want{
		{"app/models.py", "reportArgumentType", `Argument of type "str" cannot be assigned to parameter "count" of type "int" in function "repeat" "str" is not assignable to "int"`, 12},
		{"app/views.py", "reportAttributeAccessIssue", `"load" is not a known attribute of module "json"`, 42},
	})
	if got[0].Column != 5 {
		t.Errorf("column = %d, want 5", got[0].Column)
	}
	if f := parsePyright(fixture(t, "pyright/pass.txt"), ""); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParsePyrightText(t *testing.T) {
	got, _ := Parse("pyright", "", "", fixture(t, "pyright/out.txt"))
	assertFailures(t, got, []want{
		{"app/models.py", "reportArgumentType", `Argument of type "str" cannot be assigned to parameter "count" of type "int" in function "repeat" "str" is not assignable to "int"`, 12},
		{"app/views.py", "reportAttributeAccessIssue", `"load" is not a known attribute of module "json"`, 42},
	})
}

func TestParseBiome(t *testing.T) {
	wants := []want{
		{"src/index.ts", "lint/suspicious/noDoubleEquals", "Use === instead of ==.", 3},
		{"src/util.ts", "lint/style/noVar", "Use let or const instead of var.", 3},
	}
	got, _ := Parse("", "npx biome lint --reporter=json", "", fixture(t, "biome/lint.json"))
	assertFailures(t, got, wants)
	if got[0].Column != 7 {
		t.Errorf("json column = %d, want 7", got[0].Column)
	}
	got, _ = Parse("biome", "", "", fixture(t, "biome/lint.txt"))
	assertFailures(t, got, wants)
	if f := parseBiome(fixture(t, "biome/pass.txt"), ""); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParseOxlint(t *testing.T) {
	wants := []want{
		{"src/app.js", "eslint(no-debugger)", "`debugger` statement is not allowed", 2},
		{"src/lib/util.ts", "eslint(eqeqeq)", "Expected === and instead saw ==", 10},
	}
	got, _ := Parse("", "oxlint .", "", fixture(t, "oxlint/lint.txt"))
	assertFailures(t, got, wants)
	if got[1].Column != 9 {
		t.Errorf("column = %d, want 9", got[1].Column)
	}
	got, _ = Parse("oxlint", "", "", fixture(t, "oxlint/lint.json"))
	assertFailures(t, got, wants)
	if f := parseOxlint(fixture(t, "oxlint/pass.txt"), ""); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParseNextest(t *testing.T) {
	got, _ := Parse("", "cargo nextest run", "", fixture(t, "nextest/fail.txt"))
	assertFailures(t, got, []want{
		{"src/lib.rs", "tests::subtracts", "assertion `left == right` failed", 12},
		{"src/parser.rs", "parser::tests::rejects_empty", "called `Result::unwrap()` on an `Err` value: Empty", 40},
	})
	if f := parseNextest(fixture(t, "nextest/pass.txt")); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParseNodeTest(t *testing.T) {
	got, _ := Parse("", "node --test test/", "", fixture(t, "node-test/fail.tap"))
	assertFailures(t, got, []want{
		{"test/math.test.js", "subtracts", "Expected values to be strictly equal: 1 !== 2", 10},
		{"test/parse.test.js", "parses empty input", "Missing expected exception.", 3},
	})
	if f := parseNodeTest(fixture(t, "node-test/pass.tap")); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParseBunTest(t *testing.T) {
	got, _ := Parse("", "bun test", "", fixture(t, "bun-test/fail.txt"))
	assertFailures(t, got, []want{
		{"test/math.test.ts", "math > adds", "expect(received).toBe(expected) Expected: 4 Received: 3", 5},
		{"test/parse.test.ts", "parse > rejects empty input", "expect(received).toThrow()", 12},
	})
	if f := parseBunTest(fixture(t, "bun-test/pass.txt")); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParseJUnitFromOutput(t *testing.T) {
	got, _ := Parse("", "mvn test", "", "[INFO] running\n"+fixture(t, "junit-xml/surefire.xml")+"\n[ERROR] BUILD FAILURE\n")
	assertFailures(t, got, []want{
		{"CalcTest.java", "com.acme.CalcTest.subtracts", "expected:<2> but was:<1>", 21},
		{"CalcTest.java", "com.acme.CalcTest.divides", "/ by zero", 30},
	})
	got, _ = Parse("junit-xml", "", "", fixture(t, "junit-xml/suites.xml"))
	assertFailures(t, got, []want{
		{"src/math.test.js", "math subtracts.math subtracts", "Expected 2, received 1", 14},
		{"src/io.test.js", "io reads.io reads", "Error: ENOENT: no such file", 7},
	})
	if f := parseJUnit(fixture(t, "junit-xml/pass.xml"), ""); len(f) != 0 {
		t.Errorf("expected no failures, got %+v", f)
	}
}

func TestParseJUnitScansReportFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string, age time.Duration) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	report := fixture(t, "junit-xml/surefire.xml")
	write("target/surefire-reports/TEST-com.acme.CalcTest.xml", report, time.Minute)
	write("node_modules/x/junit.xml", report, time.Minute)
	write("build/test-results/test/old.xml", report, time.Hour)
	write("a/b/c/d/e/f/g/junit.xml", report, time.Minute)

	got := parseJUnit("BUILD FAILED in 3s", dir)
	if len(got) != 2 || got[0].Symbol != "com.acme.CalcTest.subtracts" {
		t.Fatalf("expected 2 failures from the fresh surefire report only, got %+v", got)
	}
}

func writeReport(t *testing.T, dir, rel string, content []byte) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseJUnitSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := writeReport(t, t.TempDir(), "real.xml", []byte(fixture(t, "junit-xml/surefire.xml")))
	link := filepath.Join(dir, "target", "surefire-reports", "TEST-link.xml")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlink creation failed: " + err.Error())
	}
	if got := parseJUnit("BUILD FAILED", dir); len(got) != 0 {
		t.Fatalf("symlinked report must be skipped, got %+v", got)
	}
}

func TestParseJUnitSizeCap(t *testing.T) {
	dir := t.TempDir()
	big := []byte(fixture(t, "junit-xml/surefire.xml") + strings.Repeat(" ", junitMaxBytes))
	writeReport(t, dir, "target/surefire-reports/TEST-big.xml", big)
	if got := parseJUnit("BUILD FAILED", dir); len(got) != 0 {
		t.Fatalf("oversized report must be skipped, got %+v", got)
	}
}

func TestParseOnlyScansReportsForJUnitKind(t *testing.T) {
	dir := t.TempDir()
	writeReport(t, dir, "target/surefire-reports/TEST-a.xml", []byte(fixture(t, "junit-xml/surefire.xml")))
	if got, _ := Parse("", "mvn test", dir, "BUILD FAILED"); len(got) == 0 {
		t.Fatal("junit kind should scan report files")
	}
	for _, cmd := range []string{"pytest -q", "go test ./...", "make test"} {
		if got, _ := Parse("", cmd, dir, "something failed"); len(got) != 1 || got[0].File == "TEST-a.xml" || got[0].Symbol != "" {
			t.Errorf("%q must not scan reports, got %+v", cmd, got)
		}
	}
	if got, _ := Parse("junit-xml", "pytest -q", dir, "something failed"); len(got) != 1 || got[0].Symbol != "" {
		t.Errorf("explicit junit-xml with a non-junit command must not scan, got %+v", got)
	}
}

func TestParseFixturesLineEndingIndependent(t *testing.T) {
	cases := []struct{ parser, fixture string }{
		{"biome", "biome/lint.json"}, {"biome", "biome/lint.txt"}, {"biome", "biome/pass.txt"},
		{"bun-test", "bun-test/fail.txt"}, {"bun-test", "bun-test/pass.txt"},
		{"junit-xml", "junit-xml/pass.xml"}, {"junit-xml", "junit-xml/suites.xml"}, {"junit-xml", "junit-xml/surefire.xml"},
		{"nextest", "nextest/fail.txt"}, {"nextest", "nextest/pass.txt"},
		{"node-test", "node-test/fail.tap"}, {"node-test", "node-test/pass.tap"},
		{"oxlint", "oxlint/lint.json"}, {"oxlint", "oxlint/lint.txt"}, {"oxlint", "oxlint/pass.txt"},
		{"pyright", "pyright/out.json"}, {"pyright", "pyright/out.txt"}, {"pyright", "pyright/pass.txt"},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			lf := strings.ReplaceAll(strings.ReplaceAll(fixture(t, c.fixture), "\r\n", "\n"), "\r", "\n")
			crlf := strings.ReplaceAll(lf, "\n", "\r\n")
			dir := t.TempDir()
			gotLF, nLF := Parse(c.parser, "", dir, lf)
			gotCRLF, nCRLF := Parse(c.parser, "", dir, crlf)
			if nLF != nCRLF || !reflect.DeepEqual(gotLF, gotCRLF) {
				t.Errorf("LF/CRLF mismatch:\n LF   %+v (%d)\n CRLF %+v (%d)", gotLF, nLF, gotCRLF, nCRLF)
			}
		})
	}
}
