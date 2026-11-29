package diff

import (
	"reflect"
	"testing"

	"github.com/akhanatoon/quench/internal/config"
)

func TestExtractPythonImports(t *testing.T) {
	src := "\"\"\"Doc.\nimport os\n\"\"\"\n" +
		"# import sys\n" +
		"s = 'import json'\n" +
		"import a\n" +
		"import a.b as c, d\n" +
		"from a.b import c, d\n" +
		"from a import (c,\n    d as e,\n)\n" +
		"from . import x\n" +
		"from ..pkg.mod import y\n" +
		"from a.b import " + "\\" + "\n    z\n" +
		"if TYPE_CHECKING:\n    from typing_mod import T\n" +
		"def f():\n    import lazy\n"
	want := []pyImport{
		{Module: "a"},
		{Module: "a.b"},
		{Module: "d"},
		{Module: "a.b", Names: []string{"c", "d"}},
		{Module: "a", Names: []string{"c", "d"}},
		{Module: "", Names: []string{"x"}, Level: 1},
		{Module: "pkg.mod", Names: []string{"y"}, Level: 2},
		{Module: "a.b", Names: []string{"z"}},
		{Module: "typing_mod", Names: []string{"T"}},
		{Module: "lazy"},
	}
	got := extractPythonImports(src)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestPythonNoTestsImportChangedModule(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "src/app/__init__.py", "")
	writeTestFile(t, root, "src/app/orphan.py", "x = 1\n")
	writeTestFile(t, root, "tests/test_a.py", "import json\n")
	tests, decided := resolvePythonTests(root, []string{"src/app/orphan.py"})
	if len(tests) != 0 || !decided {
		t.Fatalf("tests=%v decided=%v", tests, decided)
	}
}

func TestPythonDeletedNestedConftestScopesToDir(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "tests/unit/test_a.py", "x = 1\n")
	writeTestFile(t, root, "tests/test_b.py", "x = 1\n")
	check := config.CheckConfig{Name: "test", Command: "pytest -q {{tests}}", Scope: config.ScopeMappedTests, Extensions: []string{".py"}}
	got := ResolveWithDeleted(root, config.StackPython, check, nil, []string{"tests/unit/conftest.py"})
	if got.FullSuite || got.Skip || !reflect.DeepEqual(got.TargetTests, []string{"tests/unit/test_a.py"}) {
		t.Fatalf("%+v", got)
	}
}
