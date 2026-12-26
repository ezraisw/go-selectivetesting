package selectivetesting

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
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

// bodies returns how many functions of a package have a body, and how many statements are directly in them.
func bodies(pkg *packages.Package) (functions, statements int) {
	for _, file := range pkg.Syntax {
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				functions++
				statements += len(fn.Body.List)
			}
		}
	}
	return functions, statements
}

// Without knowing where the standard library is, nothing can be left out.
func TestLoad_UnknownStandardLibrary(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{"m.go": "package m\n\nimport _ \"errors\"\n"})
	for what, answer := range map[string]func() (*build.Context, error){
		"an error":  func() (*build.Context, error) { return nil, errors.New("unknown") },
		"no GOROOT": func() (*build.Context, error) { return &build.Context{}, nil },
	} {
		fa := NewFileAnalyzer(tempPkg, nil, WithModuleDir(dir))
		fa.buildContext = answer
		l, err := fa.loadPackages(false)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if functions, statements := bodies(l.byPath["errors"][0]); statements <= functions {
			t.Errorf("%s: %d statements in %d functions, want the code to be complete", what, statements, functions)
		}
	}
}

// The form of a pattern doesn't always show that it matches the standard library, for example for a folder inside of it. If
// a package was followed without its code, everything has to be loaded again.
func TestLoad_FollowedStandardLibrary(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{"m.go": "package m\n"})
	l, err := NewFileAnalyzer(tempPkg, nil, WithModuleDir(dir), WithPatterns("./...", "errors")).loadPackages(false)
	if err != nil {
		t.Fatal(err)
	}
	if functions, statements := bodies(l.byPath["errors"][0]); statements <= functions {
		t.Errorf("%d statements in %d functions, want the code to be complete", statements, functions)
	}
}

func TestCanBeStandard(t *testing.T) {
	t.Parallel()
	for pattern, want := range map[string]bool{
		"all": true, "std": true, "fmt": true, "net/...": true, "go/ast": true,
		".": false, "./...": false, "../other/...": false, "/abs/path": false, "example.com/m/...": false, "example.com/other/x": false,
		"shop": false, "shop/...": false, "shop/cart": false, "shopping": true,
	} {
		if got := NewFileAnalyzer("shop", nil).canBeStandard(filepath.FromSlash(pattern)); got != want {
			t.Errorf("canBeStandard(%q) = %v, want %v", pattern, got, want)
		}
	}
}

// The code in the functions of the standard library is left out. Everything else that is known about it has to stay the same.
func TestLoad_StandardLibrary(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"m.go": "package m\n\nimport (\n\t_ \"image/png\"\n\t_ \"net/http\"\n)\n\nfunc F() int { return 1 }\n",
	})
	fa := NewFileAnalyzer(tempPkg, nil, WithModuleDir(dir))
	complete, err := fa.loadPackages(true)
	if err != nil {
		t.Fatal(err)
	}
	reduced, err := fa.loadPackages(false)
	if err != nil {
		t.Fatal(err)
	}

	for path, pkgs := range complete.byPath {
		if len(reduced.byPath[path]) != len(pkgs) {
			t.Errorf("%s: loaded %d times, want %d", path, len(reduced.byPath[path]), len(pkgs))
			continue
		}
		pkg, other := pkgs[0], reduced.byPath[path][0]
		assertEqual(t, path+": names", other.Types.Scope().Names(), pkg.Types.Scope().Names())
		if got, want := reduced.hasStartupCode(other), complete.hasStartupCode(pkg); got != want {
			t.Errorf("%s: has startup code = %v, want %v", path, got, want)
		}
		if got, want := fmt.Sprint(linknames(other)), fmt.Sprint(linknames(pkg)); got != want {
			t.Errorf("%s: linknames = %s, want %s", path, got, want)
		}
		functions, _ := bodies(pkg)
		if got, _ := bodies(other); got != functions {
			t.Errorf("%s: %d functions have a body, want %d", path, got, functions)
		}
	}

	if functions, count := bodies(reduced.byPath["net/http"][0]); count != functions {
		t.Errorf("net/http: %d statements in %d functions, want one in each", count, functions)
	}
	if got := reduced.byPath[tempPkg][0].Syntax[0].Decls[1].(*ast.FuncDecl).Body.List; len(got) != 1 {
		t.Errorf("the function of the module has %d statements, want one", len(got))
	} else if _, ok := got[0].(*ast.ReturnStmt); !ok {
		t.Errorf("the function of the module has another statement than before: %T", got[0])
	}
}

// A downloaded module can call a local one that replaces another. Then it has to be followed like the code of the user. The
// module comes from a proxy in a folder. This changes the environment, so it can't run in parallel.
func TestLoad_DownloadedModule(t *testing.T) {
	const goMod = "module example.com/middle\n\ngo 1.22\n\nrequire example.com/base v1.0.0\n"
	var module bytes.Buffer
	w := zip.NewWriter(&module)
	for name, content := range map[string]string{
		"go.mod": goMod,
		"m.go":   "package middle\n\nimport \"example.com/base\"\n\nfunc Call() int { return base.Value() }\n\nfunc Other() int { return 1 }\n",
	} {
		f, err := w.Create("example.com/middle@v1.0.0/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	proxy := writeModule(t, map[string]string{
		"example.com/middle/@v/v1.0.0.info": `{"Version":"v1.0.0"}`,
		"example.com/middle/@v/v1.0.0.mod":  goMod,
		"example.com/middle/@v/v1.0.0.zip":  module.String(),
	})
	t.Setenv("GOPROXY", "file://"+filepath.ToSlash(proxy))
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOFLAGS", "-mod=mod -modcacherw")

	dir := writeModule(t, map[string]string{
		"go.mod": "module " + tempPkg + "\n\ngo 1.22\n\nrequire (\n\texample.com/base v1.0.0\n\texample.com/middle v1.0.0\n)\n\n" +
			"replace example.com/base => ./base\n",
		"base/go.mod": "module example.com/base\n\ngo 1.22\n",
		"base/b.go":   "package base\n\nfunc Value() int { return 1 }\n",
		"p/p_test.go": "package p\n\nimport (\n\t\"testing\"\n\n\t\"example.com/middle\"\n)\n\n" +
			"func TestCall(t *testing.T) { middle.Call() }\n\nfunc TestOther(t *testing.T) { middle.Other() }\n",
	})
	selected := selectPaths(loadModule(t, dir), filepath.Join(dir, "base", "b.go"))
	assertEqual(t, "selected tests", sortedIDs(selected), []string{tempPkg + "/p.TestCall"})
}

// With only p as pattern, r is loaded just once, as the variant that go test builds for the external tests of p.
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

// The graph has every package that the user can change, whether or not it matches a pattern. These are the ones of the
// module and of a local replace.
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
