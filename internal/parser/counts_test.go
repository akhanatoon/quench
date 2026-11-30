package parser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCountTests(t *testing.T) {
	goJSONNormal := `{"Action":"start","Package":"ex/calc"}
{"Action":"run","Package":"ex/calc","Test":"TestAdd"}
{"Action":"output","Package":"ex/calc","Test":"TestAdd","Output":"--- PASS: TestAdd (0.00s)\n"}
{"Action":"pass","Package":"ex/calc","Test":"TestAdd","Elapsed":0}
{"Action":"run","Package":"ex/calc","Test":"TestSub"}
{"Action":"run","Package":"ex/calc","Test":"TestSub/neg"}
{"Action":"pass","Package":"ex/calc","Test":"TestSub/neg","Elapsed":0}
{"Action":"pass","Package":"ex/calc","Test":"TestSub","Elapsed":0}
{"Action":"pass","Package":"ex/calc","Elapsed":0.01}
`
	goJSONSkip := `{"Action":"run","Package":"ex/calc","Test":"TestNeedsEnv"}
{"Action":"output","Package":"ex/calc","Test":"TestNeedsEnv","Output":"    calc_test.go:9: FOO not set\n"}
{"Action":"skip","Package":"ex/calc","Test":"TestNeedsEnv","Elapsed":0}
{"Action":"run","Package":"ex/calc","Test":"TestOK"}
{"Action":"pass","Package":"ex/calc","Test":"TestOK","Elapsed":0}
{"Action":"pass","Package":"ex/calc","Elapsed":0.01}
`
	goJSONAllSkipped := `{"Action":"run","Package":"ex/calc","Test":"TestNeedsEnv"}
{"Action":"skip","Package":"ex/calc","Test":"TestNeedsEnv","Elapsed":0}
{"Action":"pass","Package":"ex/calc","Elapsed":0.01}
`
	goJSONNoTestFiles := `{"Action":"start","Package":"ex/docs"}
{"Action":"output","Package":"ex/docs","Output":"?   \tex/docs\t[no test files]\n"}
{"Action":"skip","Package":"ex/docs","Elapsed":0}
`
	goJSONNoMatch := `{"Action":"start","Package":"ex/calc"}
{"Action":"output","Package":"ex/calc","Output":"testing: warning: no tests to run\n"}
{"Action":"output","Package":"ex/calc","Output":"PASS\n"}
{"Action":"pass","Package":"ex/calc","Elapsed":0.01}
`

	vitestNormal := " Test Files  2 passed (2)\n      Tests  12 passed | 2 skipped (14)\n   Duration  1.2s\n"
	vitestZero := " RUN  v1.6.0 /repo\n\nNo test files found, exiting with code 0\n"
	vitestAllSkipped := " Test Files  1 skipped (1)\n      Tests  3 skipped (3)\n"

	jestNormal := "Test Suites: 1 passed, 1 total\nTests:       1 skipped, 8 passed, 9 total\nSnapshots:   0 total\n"
	jestZero := "No tests found, exiting with code 0\n"

	pytestNormal := "..s.                                                                     [100%]\n3 passed, 1 skipped in 0.04s\n"
	pytestZero := "\nno tests ran in 0.01s\n"
	pytestFail := "=========== 1 failed, 2 passed, 1 warning in 0.12s ===========\n"

	cargoNormal := "running 3 tests\ntest a ... ok\n\ntest result: ok. 2 passed; 0 failed; 1 ignored; 0 measured; 0 filtered out; finished in 0.00s\n\nrunning 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s\n"
	cargoZero := "running 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s\n\n   Doc-tests foo\n\nrunning 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s\n"

	nextestNormal := "------------\n     Summary [   0.012s] 5 tests run: 5 passed, 1 skipped\n"
	nextestZero := "error: no tests to run\n"

	tapNormal := "TAP version 13\nok 1 - a\nok 2 - b\n# tests 2\n# pass 2\n# fail 0\n# skipped 0\n"
	tapZero := "TAP version 13\n# tests 0\n# pass 0\n# fail 0\n# skipped 0\n"

	tests := []struct {
		name    string
		parser  string
		command string
		output  string
		want    TestCounts
	}{
		{"go normal", "go-test", "", goJSONNormal, TestCounts{Run: 2, Known: true}},
		{"go skip", "go-test", "", goJSONSkip, TestCounts{Run: 1, Skipped: 1, Known: true}},
		{"go all skipped", "go-test", "", goJSONAllSkipped, TestCounts{Run: 0, Skipped: 1, Known: true}},
		{"go no test files", "go-test", "", goJSONNoTestFiles, TestCounts{Known: true}},
		{"go no match", "go-test", "", goJSONNoMatch, TestCounts{Known: true}},
		{"go plain output unknown", "go-test", "", "ok  \tex/calc\t0.01s\n", TestCounts{}},
		{"vitest normal", "vitest", "", vitestNormal, TestCounts{Run: 12, Skipped: 2, Known: true}},
		{"vitest zero", "vitest", "", vitestZero, TestCounts{Known: true}},
		{"vitest all skipped", "vitest", "", vitestAllSkipped, TestCounts{Skipped: 3, Known: true}},
		{"vitest unknown", "vitest", "", "something unrelated\n", TestCounts{}},
		{"jest normal", "jest", "", jestNormal, TestCounts{Run: 8, Skipped: 1, Known: true}},
		{"jest zero", "jest", "", jestZero, TestCounts{Known: true}},
		{"pytest normal", "pytest", "", pytestNormal, TestCounts{Run: 3, Skipped: 1, Known: true}},
		{"pytest zero", "pytest", "", pytestZero, TestCounts{Known: true}},
		{"pytest failures", "pytest", "", pytestFail, TestCounts{Run: 3, Known: true}},
		{"cargo normal", "rust-test", "", cargoNormal, TestCounts{Run: 2, Skipped: 1, Known: true}},
		{"cargo zero", "rust-test", "", cargoZero, TestCounts{Known: true}},
		{"cargo build output unknown", "rust-test", "", "   Compiling foo v0.1.0\n", TestCounts{}},
		{"nextest normal", "nextest", "", nextestNormal, TestCounts{Run: 5, Skipped: 1, Known: true}},
		{"nextest zero", "nextest", "", nextestZero, TestCounts{Known: true}},
		{"node test normal", "node-test", "", tapNormal, TestCounts{Run: 2, Known: true}},
		{"node test zero", "node-test", "", tapZero, TestCounts{Known: true}},
		{"command-detected go test", "", "go test -json ./...", goJSONNormal, TestCounts{Run: 2, Known: true}},
		{"tsc never counts", "tsc", "", "Tests  3 passed (3)\n", TestCounts{}},
		{"eslint never counts", "eslint", "", jestNormal, TestCounts{}},
		{"go vet never counts", "go-vet", "", goJSONNormal, TestCounts{}},
		{"ruff never counts", "ruff", "", pytestNormal, TestCounts{}},
		{"clippy never counts", "clippy", "", cargoNormal, TestCounts{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CountTests(tc.parser, tc.command, tc.output)
			if got != tc.want {
				t.Fatalf("CountTests = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestCountTestsLiveOutput runs against output captured from vitest 2.1.9, jest 29 and
// pytest 9.2 (Linux, Node 20), including FORCE_COLOR/--color=yes variants.
func TestCountTestsLiveOutput(t *testing.T) {
	tests := []struct {
		file   string
		parser string
		want   TestCounts
	}{
		{"vitest_none.txt", "vitest", TestCounts{Known: true}},
		{"vitest_none_pwnt.txt", "vitest", TestCounts{Known: true}},
		{"vitest_normal.txt", "vitest", TestCounts{Run: 2, Known: true}},
		{"vitest_skip.txt", "vitest", TestCounts{Run: 1, Skipped: 1, Known: true}},
		{"vitest_skip_color.txt", "vitest", TestCounts{Run: 1, Skipped: 1, Known: true}},
		{"jest_none.txt", "jest", TestCounts{Known: true}},
		{"jest_normal.txt", "jest", TestCounts{Run: 1, Skipped: 1, Known: true}},
		{"jest_normal_color.txt", "jest", TestCounts{Run: 1, Skipped: 1, Known: true}},
		{"pytest_none.txt", "pytest", TestCounts{Known: true}},
		{"pytest_none_nodir.txt", "pytest", TestCounts{Known: true}},
		{"pytest_normal.txt", "pytest", TestCounts{Run: 2, Known: true}},
		{"pytest_skip.txt", "pytest", TestCounts{Run: 1, Skipped: 1, Known: true}},
		{"pytest_skip_color.txt", "pytest", TestCounts{Run: 1, Skipped: 1, Known: true}},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "counts", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if got := CountTests(tc.parser, "", string(data)); got != tc.want {
				t.Fatalf("CountTests = %+v, want %+v", got, tc.want)
			}
		})
	}
}
