package diff

import (
	"github.com/akhanatoon/quench/internal/config"
	"strings"
	"testing"
)

func TestAuditPythonFallback(t *testing.T) {
	for _, tc := range []struct {
		name, changed string
		files         map[string]string
	}{
		{"dynamic convention", "app/settings.py", map[string]string{"app/settings.py": "", "tests/test_settings.py": "", "tests/test_views.py": ""}},
		{"init sibling suites", "app/__init__.py", map[string]string{"app/__init__.py": "", "tests/app/test_a.py": "", "test/test_b.py": ""}},
		{"singular test directory", "app/settings.py", map[string]string{"app/settings.py": "", "test/test_other.py": ""}},
		{"no tests", "app/settings.py", map[string]string{"app/settings.py": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for f, s := range tc.files {
				writeTestFile(t, root, f, s)
			}
			check := config.CheckConfig{Command: "pytest {{tests}}", Scope: config.ScopeMappedTests, Extensions: []string{".py"}}
			got := Resolve(root, config.StackPython, check, []string{tc.changed})
			if got.Skip {
				t.Fatalf("fallback required: %+v", got)
			}
			for file := range tc.files {
				if !strings.HasPrefix(file, "test/") && !strings.HasPrefix(file, "tests/") {
					continue
				}
				covered := got.FullSuite
				for _, target := range got.TargetTests {
					if target == file || strings.HasPrefix(file, target+"/") {
						covered = true
					}
				}
				if !covered {
					t.Errorf("%s not covered: %+v", file, got)
				}
			}

		})
	}
}
func TestAuditPythonStringEdges(t *testing.T) {
	for _, tc := range []struct {
		name, changed string
		files         map[string]string
	}{
		{"non-test loader", "app/plugins/x.py", map[string]string{"app/plugins/x.py": "", "app/loader.py": `x = importlib.import_module("app.plugins.x")`, "tests/test_use.py": "import app.loader"}},
		{"string importer", "app/a.py", map[string]string{"app/a.py": "", "app/b.py": "import app.a", "tests/test_use.py": `x = "app.b"`}},
		{"slash path", "pkg/cli.py", map[string]string{"pkg/cli.py": "", "tests/test_use.py": `x = "pkg/cli.py"`}},
		{"python module", "cli.py", map[string]string{"cli.py": "", "tests/test_use.py": `x = "python -m cli"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for f, s := range tc.files {
				writeTestFile(t, root, f, s)
			}
			got, _ := resolvePythonTests(root, []string{tc.changed})
			for _, target := range got {
				if target != "tests/test_use.py" {
					t.Errorf("unexpected target %s", target)
				}
			}
			if !strings.Contains(strings.Join(got, " "), "tests/test_use.py") {
				t.Fatalf("got %v", got)
			}
		})
	}
}
func TestAuditPythonEntryPoints(t *testing.T) {
	for _, cfg := range []string{"entry-points = {}", "entry_points = {}", "[project.entry-points.pytest11]", "[options.entry_points]"} {
		t.Run(cfg, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "pyproject.toml", cfg)
			idx := buildPythonModuleIndex(root, nil)
			if !newPythonStringScan(root, idx).dynamicRepo() {
				t.Fatal("entry point not detected")
			}
		})
	}
}
