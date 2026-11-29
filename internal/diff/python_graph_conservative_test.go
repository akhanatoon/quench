package diff

import (
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestPythonGraphConservative(t *testing.T) {
	check := config.CheckConfig{Name: "test", Command: "pytest -q {{tests}}", Scope: config.ScopeMappedTests, Extensions: []string{".py"}}
	base := map[string]string{
		"pyproject.toml":                     "[tool.setuptools.packages.find]\nwhere = [\"src\"]\n",
		"src/app/__init__.py":                "",
		"src/app/x.py":                       "v = 1\n",
		"src/app/util.py":                    "def helper(): pass\n",
		"src/app/other.py":                   "o = 1\n",
		"src/app/settings.py":                "S = 1\n",
		"src/app/migrations/0001_initial.py": "m = 1\n",
		"tests/test_none.py":                 "import json\n",
	}
	for _, tc := range []struct {
		name    string
		extra   map[string]string
		changed string
		skip    bool
		tests   []string
	}{
		{"unreferenced module skips", nil, "src/app/other.py", true, nil},
		{"migration falls back", nil, "src/app/migrations/0001_initial.py", false, []string{"tests"}},
		{"settings falls back", nil, "src/app/settings.py", false, []string{"tests"}},
		{"import_module string", map[string]string{"tests/test_dyn.py": "import importlib\nimportlib.import_module(\"app.x\")\n"}, "src/app/x.py", false, []string{"tests/test_dyn.py"}},
		{"mock.patch string", map[string]string{"tests/test_patch.py": "from unittest import mock\n\ndef test_a():\n    mock.patch(\"app.util.helper\")\n"}, "src/app/util.py", false, []string{"tests/test_patch.py"}},
		{"pytest_plugins disables skip", map[string]string{"tests/conftest.py": "pytest_plugins = [\"tests.fixtures\"]\n"}, "src/app/other.py", false, []string{"tests"}},
		{"tests/env dir is walked", map[string]string{"tests/env/test_x.py": "from app.other import o\n"}, "src/app/other.py", false, []string{"tests/env/test_x.py"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for p, c := range base {
				writeTestFile(t, root, p, c)
			}
			for p, c := range tc.extra {
				writeTestFile(t, root, p, c)
			}
			got := Resolve(root, config.StackPython, check, []string{tc.changed})
			if got.Skip != tc.skip {
				t.Fatalf("Skip = %v, want %v (%+v)", got.Skip, tc.skip, got)
			}
			if !tc.skip && tc.tests != nil && !reflect.DeepEqual(got.TargetTests, tc.tests) {
				t.Fatalf("TargetTests = %v, want %v (%+v)", got.TargetTests, tc.tests, got)
			}
		})
	}
}
