package selectivetesting

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDependents(t *testing.T) {
	t.Parallel()
	l := loadPlayground(t).loaded
	assertEqual(t, "dependents of pricing", l.dependents(playgroundPkg+"/pricing"),
		[]string{playgroundPkg + "/httpapi", playgroundPkg + "/order", playgroundPkg + "/pricing"})
	assertEqual(t, "dependents of shipping", l.dependents(playgroundPkg+"/shipping"), []string{playgroundPkg + "/shipping"})
	assertEqual(t, "dependents of an unknown package", l.dependents("example.com/unknown"), []string{})

	// The root package only uses money through the plugin, which is in another module.
	if got := l.dependents(playgroundPkg + "/money"); !slices.Contains(got, playgroundPkg) {
		t.Errorf("dependents of money = %q, want them to include %s", got, playgroundPkg)
	}
}

const emptyTest = "\n\nimport \"testing\"\n\nfunc TestIt(t *testing.T) {}\n"

// A test import doesn't affect the packages that import the tested package.
func TestDependents_TestOnlyImport(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"p/p.go": "package p\n\nfunc P() {}\n", "p/p_test.go": "package p" + emptyTest,
		"q/q.go": "package q\n\nfunc Q() {}\n", "q/q_test.go": "package q\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/p\"\n)\n\nfunc TestQ(t *testing.T) { p.P() }\n",
		"r/r.go": "package r\n\nimport \"example.com/m/q\"\n\nfunc R() { q.Q() }\n", "r/r_test.go": "package r" + emptyTest,
	})
	l := loadModule(t, dir).loaded
	assertEqual(t, "dependents of p", l.dependents(tempPkg+"/p"), []string{tempPkg + "/p", tempPkg + "/q"})
	assertEqual(t, "dependents of q", l.dependents(tempPkg+"/q"), []string{tempPkg + "/q", tempPkg + "/r"})
}

// The type checker accepts a function without a body, but the compiler only does if something else can provide it.
func TestLoad_MissingBody(t *testing.T) {
	t.Parallel()
	const declared = "package p\n\nimport _ \"unsafe\"\n\nfunc f() int\n"
	for name, files := range map[string]map[string]string{
		"assembly":              {"p/p.go": declared, "p/p.s": ""},
		"linkname":              {"p/p.go": declared, "p/link.go": "package p\n\nimport _ \"unsafe\"\n\n//go:linkname f runtime.f\n"},
		"linkname without name": {"p/p.go": strings.Replace(declared, "func f", "//go:linkname f\nfunc f", 1)},
		"wasmimport":            {"p/p.go": strings.Replace(declared, "func f() int", "//go:wasmimport a b\nfunc f()", 1)},
	} {
		if err := NewFileAnalyzer(tempPkg, nil, WithModuleDir(writeModule(t, files))).Load(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for name, files := range map[string]map[string]string{
		"nothing":       {"p/p.go": declared},
		"only a header": {"p/p.go": declared, "p/p.h": ""},
		"in a test":     {"p/p.go": "package p\n", "p/p_test.go": strings.Replace(declared, "package p", "package p_test", 1)},
	} {
		err := NewFileAnalyzer(tempPkg, nil, WithModuleDir(writeModule(t, files))).Load()
		if err == nil || strings.Count(err.Error(), "missing function body") != 1 || !strings.Contains(err.Error(), ":5:6: ") {
			t.Errorf("%s: error %q, want one about the missing body with its place", name, err)
		}
	}
}

// With only p as pattern, r is loaded just once: the variant that go test builds for the external tests of p.
func TestLoad_OnlyRebuiltVariant(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"p/p.go":      "package p\n\nfunc P() int { return 1 }\n",
		"p/p_test.go": "package p" + emptyTest,
		"p/x_test.go": "package p_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/r\"\n)\n\nfunc TestExternal(t *testing.T) { r.R() }\n",
		"r/r.go":      "package r\n\nimport \"example.com/m/p\"\n\nfunc R() int { return p.P() }\n",
	})
	fa := loadModule(t, dir, WithPatterns("./p"))
	for _, file := range []string{"p/p.go", "r/r.go"} {
		selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(file)))
		assertEqual(t, "tests selected for "+file, sortedIDs(selected), []string{tempPkg + "/p.TestExternal"})
	}
}

// The graph has every package that the user can change, whether or not it matches a pattern: those of the module, and
// those of a local replace.
func TestLoad_PackagesInGraph(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"go.mod":         "module example.com/m\n\ngo 1.22\n\nrequire example.com/m/sub v0.0.0\n\nreplace example.com/m/sub => ./sub\n",
		"m.go":           "package m\n\nimport \"example.com/m/sub\"\n\nfunc M() { sub.Sub() }\n",
		"sub/go.mod":     "module example.com/m/sub\n\ngo 1.22\n",
		"sub/sub.go":     "package sub\n\nfunc Sub() {}\n",
		"inner/i.go":     "package inner\n\nfunc I() {}\n",
		"user/user.go":   "package user\n\nimport \"example.com/m/inner\"\n\nfunc U() { inner.I() }\n",
		"user/doc.go":    "package user\n",
		"m_test.go":      "package m" + emptyTest,
		"user/u_test.go": "package user" + emptyTest,
	})
	l := loadModule(t, dir, WithPatterns(".", "./user")).loaded
	var paths []string
	for _, pkg := range l.graph {
		if !slices.Contains(paths, pkg.PkgPath) {
			paths = append(paths, pkg.PkgPath)
		}
	}
	slices.Sort(paths)
	assertEqual(t, "packages in the graph", paths, []string{tempPkg, tempPkg + "/inner", tempPkg + "/sub", tempPkg + "/user"})
}
