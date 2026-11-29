package diff

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestPythonGraphFixtureSelection(t *testing.T) {
	fixture, err := filepath.Abs(filepath.Join("..", "..", "testdata", "py-graph"))
	if err != nil {
		t.Fatal(err)
	}
	check := config.CheckConfig{Name: "test", Command: "pytest -q {{tests}}", Scope: config.ScopeMappedTests, Extensions: []string{".py"}}
	for _, tc := range []struct {
		name, changed, command string
		tests                  []string
		full                   bool
	}{
		{"transitive imports and package reexport", "src/app/util.py", "pytest -q tests/test_cli.py tests/test_core.py", []string{"tests/test_cli.py", "tests/test_core.py"}, false},
		{"nested conftest", "tests/unit/conftest.py", "pytest -q tests/unit/test_misc.py", []string{"tests/unit/test_misc.py"}, false},
		{"root conftest", "conftest.py", "pytest -q tests", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(fixture, config.StackPython, check, []string{tc.changed})
			if got.Skip || got.FullSuite != tc.full || got.Command != tc.command || (!tc.full && !reflect.DeepEqual(got.TargetTests, tc.tests)) {
				t.Fatalf("Resolve(%q) = %+v; want full=%v, command=%q, tests=%v", tc.changed, got, tc.full, tc.command, tc.tests)
			}
		})
	}
}

func TestPythonGraphParentRelativeImport(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "pyproject.toml", "[tool.setuptools.packages.find]\nwhere = [\"src\"]\n")
	writeTestFile(t, root, "src/app/__init__.py", "")
	writeTestFile(t, root, "src/app/util.py", "x = 42\n")
	writeTestFile(t, root, "src/app/nested/__init__.py", "")
	writeTestFile(t, root, "src/app/nested/consumer.py", "from ..util import x\n")
	writeTestFile(t, root, "tests/test_parent.py", "from app.nested.consumer import x\n")
	writeTestFile(t, root, "tests/test_other.py", "import json\n")
	check := config.CheckConfig{Name: "test", Command: "pytest -q {{tests}}", Scope: config.ScopeMappedTests, Extensions: []string{".py"}}
	got := Resolve(root, config.StackPython, check, []string{"src/app/util.py"})
	if got.Skip || got.FullSuite || !reflect.DeepEqual(got.TargetTests, []string{"tests/test_parent.py"}) {
		t.Fatalf("parent-relative dependency selection = %+v", got)
	}
	// Confirm the fixture files exist without requiring a Python installation.
	if _, err := os.Stat(filepath.Join(root, "src", "app", "nested", "consumer.py")); err != nil {
		t.Fatal(err)
	}
}
