package selectivetesting

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

const tempPkg = "example.com/m"

// writeModule writes files to a temporary folder. Unless files has one, it adds a go.mod for the module example.com/m.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := files["go.mod"]; !ok {
		write("go.mod", "module "+tempPkg+"\n\ngo 1.22\n")
	}
	for name, content := range files {
		write(name, content)
	}
	return dir
}

func loadModule(t *testing.T, dir string, options ...Option) *FileAnalyzer {
	t.Helper()
	fa := NewFileAnalyzer(tempPkg, nil, append([]Option{WithModuleDir(dir)}, options...)...)
	if err := fa.Load(); err != nil {
		t.Fatal(err)
	}
	return fa
}

func declNames(decls []*decl) []string {
	names := []string{}
	for _, d := range decls {
		names = append(names, d.name)
	}
	return names
}

// userNames returns the declarations that use d, as "file: name".
func userNames(d *decl) []string {
	names := []string{}
	for user := range d.usedBy {
		names = append(names, filepath.Base(user.id.file)+": "+user.name)
	}
	sort.Strings(names)
	return names
}

func assertEqual(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func TestGraph_SeveralInits(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"a.go":   "package m\n\nfunc init() { one() }\n",
		"b.go":   "package m\n\nfunc init() { two() }\n",
		"one.go": "package m\n\nfunc one() {}\n",
		"two.go": "package m\n\nfunc two() {}\n",
	})
	fa := loadModule(t, dir)
	for file, want := range map[string]string{"one.go": "a.go: init", "two.go": "b.go: init"} {
		decls := fa.graph.declsIn(filepath.Join(dir, file))
		if len(decls) != 1 {
			t.Fatalf("%s declares %q, want one function", file, declNames(decls))
		}
		assertEqual(t, "users of "+decls[0].name, userNames(decls[0]), []string{want})
	}
}

func TestGraph_SameNameInDifferentPlaces(t *testing.T) {
	t.Parallel()
	const (
		source = "\n\nfunc Close(v any) {\n\tif c, ok := v.(interface{ Close() error }); ok {\n\t\t_ = c.Close()\n\t}\n}\n"
		test   = "\n\nimport \"testing\"\n\nfunc TestClose(t *testing.T) { Close(nil) }\n"
	)
	dir := writeModule(t, map[string]string{
		"p/p.go": "package p" + source, "p/p_test.go": "package p" + test,
		"q/q.go": "package q" + source, "q/q_test.go": "package q" + test,
	})
	fa := loadModule(t, dir)
	for _, pkg := range []string{"p", "q"} {
		selected := selectPaths(fa, filepath.Join(dir, pkg, pkg+".go"))
		assertEqual(t, "tests selected for "+pkg, sortedIDs(selected), []string{tempPkg + "/" + pkg + ".TestClose"})
	}
}

// If the external tests of p import r, and r imports p, then go test builds r a second time, against p with its tests.
// That variant of r matches no pattern, but the tests use its declarations.
func TestGraph_PackageRebuiltForTests(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"p/p.go":           "package p\n\nfunc P() int { return 1 }\n",
		"p/p_test.go":      "package p\n\nimport \"testing\"\n\nfunc TestInternal(t *testing.T) {}\n",
		"p/x_test.go":      "package p_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/r\"\n)\n\nfunc TestExternal(t *testing.T) { r.R() }\n",
		"r/r.go":           "package r\n\nimport \"example.com/m/p\"\n\nfunc R() int { return p.P() }\n",
		"unrelated/u.go":   "package unrelated\n\nfunc U() {}\n",
		"unrelated/doc.go": "// Package unrelated is not used by any test.\npackage unrelated\n",
	})
	fa := loadModule(t, dir)
	for _, file := range []string{"r/r.go", "p/p.go"} {
		selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(file)))
		assertEqual(t, "tests selected for "+file, sortedIDs(selected), []string{tempPkg + "/p.TestExternal"})
	}
}

// Generators such as goyacc write //line comments that point to the grammar file.
func TestGraph_LineComments(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"parser.go": "package m\n\nfunc First() {}\n\n//line grammar.y:42\nfunc Second() {}\n",
	})
	graph := loadModule(t, dir).graph
	assertEqual(t, "parser.go", declNames(graph.declsIn(filepath.Join(dir, "parser.go"))), []string{"First", "Second"})
	assertEqual(t, "grammar.y", declNames(graph.declsIn(filepath.Join(dir, "grammar.y"))), []string{})
}

// The loader places the declarations of cgo files in generated files.
func TestGraph_Cgo(t *testing.T) {
	t.Parallel()
	if !runsHere(t, "native/c/twice.go") {
		t.Skip("cgo is not available")
	}
	decls := loadPlayground(t).graph.declsIn(playgroundPath(t, "native", "c", "twice.go"))
	assertEqual(t, "native/c/twice.go", declNames(decls), []string{"Twice"})
	if len(decls) == 1 {
		assertEqual(t, "users of Twice", userNames(decls[0]), []string{"twice_test.go: TestTwice"})
	}
}

// A constant without a value repeats the expression above it.
func TestGraph_RepeatedConstants(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"unit.go": "package m\n\nconst unit = 1\n",
		"size.go": "package m\n\nconst (\n\tKB = unit << (10 * (iota + 1))\n\tMB\n\tGB\n)\n\nconst Other = 1\n",
		"size_test.go": "package m\n\nimport \"testing\"\n\nfunc TestGB(t *testing.T) { _ = GB }\n\n" +
			"func TestOther(t *testing.T) { _ = Other }\n",
	})
	selected := selectPaths(loadModule(t, dir), filepath.Join(dir, "unit.go"))
	assertEqual(t, "tests selected for unit.go", sortedIDs(selected), []string{tempPkg + ".TestGB"})
}

// Everything that go test runs by default is a test.
func TestGraph_TestKinds(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"m.go": "package m\n\nfunc TestInOrdinaryFile() {}\n",
		"m_test.go": `package m

import (
	"fmt"
	"testing"
)

type T struct{}

func TestA(t *testing.T) {}

func Test(t *testing.T) {}

func Test1(*testing.T) {}

func FuzzB(f *testing.F) { f.Fuzz(func(t *testing.T, s string) {}) }

func ExampleT() {
	fmt.Println("x")
	// Output: x
}

func ExampleT_empty() {
	// Output:
}

func ExampleT_noOutput() { fmt.Println("x") }

func BenchmarkG(b *testing.B) {}

func Testdata(t *testing.T) {}

func (T) TestE(t *testing.T) {}
`,
		"main/main.go":      "package main\n\nfunc main() {}\n",
		"main/main_test.go": "package main\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) {}\n",
	})
	fa := loadModule(t, dir)
	for pkg, want := range map[string][]string{
		tempPkg:           {"ExampleT", "ExampleT_empty", "FuzzB", "Test", "Test1", "TestA"},
		tempPkg + "/main": {"TestMain"}, // An ordinary test, because it takes a *testing.T.
	} {
		got := fa.testNames[pkg].ToSlice()
		sort.Strings(got)
		assertEqual(t, "tests of "+pkg, got, want)
	}
}

func TestGraph_Names(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"m.go": "package m\n\nvar a, b = 1, 2\n\ntype T[K any] struct{}\n\nfunc (t *T[K]) Save() {}\n\nfunc (T[K]) Load() {}\n\n" +
			"type Store interface{ Find() }\n\nfunc F() {}\n",
	})
	graph := loadModule(t, dir).graph
	assertEqual(t, "m.go", declNames(graph.declsIn(filepath.Join(dir, "m.go"))),
		[]string{"a, b", "T", "T.Save", "T.Load", "Store", "F"})

	for name, want := range map[string][]string{
		"b": {"a, b"}, "T": {"T"}, "Save": {"T.Save"}, "T.Save": {"T.Save"}, "Find": {"Store"}, "unknown": {},
	} {
		assertEqual(t, "declarations named "+name, declNames(graph.named(tempPkg, name)), want)
	}
}
