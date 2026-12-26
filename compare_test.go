package selectivetesting

import (
	"errors"
	"go/build"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
)

// everyStartup are the tests in startup.txtar that depend on package p.
var everyStartup = []string{"m/p.TestFirst", "m/p.TestNumber", "m/p.TestThree", "m/p.TestTimeout", "m/u.TestNames"}

// everyCgo are the tests in cgo.txtar that depend on package c.
var everyCgo = []string{"m/c.TestCall", "m/c.TestOne", "m/c.TestPlain", "m/c.TestThrice", "m/c.TestTwice", "m/u.TestNames"}

// compareCases says which tests each edit of the modules in testdata/compare selects if the old content of the changed
// files is known. The format is the one of changeCases.
var compareCases = map[string]map[string][]string{
	"cgo": {
		"gopart": {"m/c.TestThrice"}, // The C part is the same.
		"cpart":  everyCgo, "init": everyCgo, "callback": everyCgo, "unexported": everyCgo, "withoutcgo": everyCgo,
	},
	"cgo-same-names": {
		"moved": {"m/c.TestOne", "m/c.TestValue"}, "added": {"m/c.TestOne", "m/c.TestValue"},
		"withoutc": {},
	},
	"compiler-errors": {"embedtype": {}}, // A known exception, see knownByComparing.
	"everyday": {
		"newimport":    {}, // It brings in a package, but no startup code.
		"othertouched": {"m/p.TestN"}, "alone": {"m/p.TestN"}, "renamedfile": {},
	},
	"package-named-test": {"removed": {"m/foo_test.TestLeast"}},
	"several-packages": {
		"blankmoved": {"m/p.TestCount", "m/u.TestNames"}, "inittotest": {"m/p.TestCount", "m/u.TestNames"},
		"flip":         {"m/p.TestCount", "m/u.TestNames"},
		"lostfaraway":  {"m/app.TestDrivers"},
		"lostprovider": {"m/linked.TestNothing", "m/linked.TestValue"},
	},
	"variable-order": {"body": {"m/p.TestLog", "m/u.TestOrder"}, "renamed": {"m/p.TestLog", "m/u.TestOrder"}},
	"directives": {
		"generate": {},
		"pattern":  {"m/embed.TestText"},
		"linkname": {"m/pull.TestNothing", "m/pull.TestValue"},
		// The test program of app may not link any more, so that all of its tests fail.
		"withfunction":  {"m/app.TestNothing", "m/app.TestProvided"},
		"onlydirective": {"m/app.TestNothing", "m/app.TestProvided"},
		"debug":         {"m/debug.TestNothing", "m/debug.TestPanicNil"},
		"output":        {"m/example.ExampleTwo"},
	},
	"packages": {
		"added":   {"m/n.TestN"},
		"renamed": {"m/a.TestName", "m/a.TestNothing", "m/u.TestU", "m/w.TestW"},
	},
	"constants": {
		"atend":       {},
		"inmiddle":    {"m/c.TestB", "m/c.TestC"},
		"aboveiota":   {"m/c.TestSize"},
		"expression":  {"m/c.TestA", "m/c.TestB", "m/c.TestC"},
		"repeated":    {"m/c.TestFirst", "m/c.TestSecond"},
		"withoutiota": {},
	},
	"constraints": {
		"excluded": {}, "othersystem": {}, "included": {},
		"tagged": {"m/p.TestTagged"}, "constraint": {"m/p.TestPlain"},
	},
	"constraints-race": {"race": {"m/p.TestMode"}, "norace": {}},
	"functions": {
		"changed":     {"m/p.TestTwice", "m/u.TestDouble"},
		"reformatted": {}, "moved": {}, "unused": {},
		"test":         {"m/p.TestLong"},
		"hidesbuiltin": {"m/p.TestLong"}, "newfile": {"m/p.TestLong"},
	},
	"imports": {
		"replaced": {"m/p.TestRender"}, "moved": {"m/p.TestRender"},
		"strings": {"m/p.TestUpper"}, "sha256": {"m/p.TestUpper"}, // sha256 is part of every test binary.
		"tls":      {"m/p.TestHashes", "m/p.TestRender", "m/p.TestUpper"},
		"httptest": {"m/p.TestHashes", "m/p.TestRender", "m/p.TestUpper"},
		"http":     {}, // It brings in nothing that crypto/tls doesn't.
		"png":      {"m/pic.TestGIF", "m/pic.TestPNG"},
		"gif":      {}, // Another file still imports it.
		"unloaded": {"m/web.TestOther", "m/web.TestVersion"},
		"local":    {"m/app.TestDrivers", "m/app.TestOther"}, "localagain": {},
		"intest": {"m/test.TestA"},
	},
	"init-order": {"import": {}}, // A known exception, see knownByComparing.
	"methods": {
		"marshal": {"m/p.TestMoney"}, "hiding": {"m/p.TestOuter"},
		"alias": {"m/p.TestT"}, "withalias": {"m/p.TestT"}, "pointeralias": {"m/p.TestU"},
		"totestfile": {"m/p.TestCounted", "m/user.TestCounted"},
		"withtype":   {},
	},
	"removed-links": {
		"variable": {"m/asm.TestGet", "m/asm.TestOther", "m/asm.TestSecond", "m/asmuser.TestU"},
		"field":    {"m/asm.TestGet", "m/asm.TestOther", "m/asm.TestSecond", "m/asmuser.TestU"},
		// A function without a body counts as using the whole package.
		"unrelated": {"m/asm.TestGet", "m/asm.TestSecond"},
		"unused":    {},
		"linkname":  {"m/b.TestOther", "m/b.TestValue", "m/c.TestC"},
		"notlinked": {},
	},
	"removed-names": {
		"builtin":       {"m/p.TestLeast", "m/u.TestU"},
		"deleted":       {"m/p.TestLeast", "m/u.TestU"},
		"excluded":      {"m/p.TestLeast", "m/u.TestU"},
		"builtinintest": {"m/p.TestMax"},
		"hiddenfromtest": {
			"m/p.TestCapacity", "m/p.TestExternal", "m/p.TestHello", "m/p.TestLeast", "m/p.TestLength", "m/p.TestMax",
		},
		"hiddenfromexternal": {"m/p.TestExternal"},
		"unused":             {}, "moved": {},
	},
	"test-main": {"removed": {"m/p.TestOther", "m/p.TestReady"}},
	"other-rules": {
		"embedded": {"m/e.TestDoc"},
		"testdata": {"m/parse.TestNothing", "m/parse.TestParse"},
	},
	"startup": {
		"removed": everyStartup, "changed": everyStartup, "movedfile": everyStartup, "swapped": everyStartup, "constant": everyStartup,
		"config": {"m/p.TestTimeout"}, "table": {"m/p.TestFirst"}, "check": {},
	},
	"startup-order": {
		"swapped": {"m/runs.TestOther", "m/runs.TestX"}, "movedfile": {"m/runs.TestOther", "m/runs.TestX"}, "safe": {},
		"testfile": {"m/intest.TestLog"}, // Not the package that imports this one.
	},
	"startup-rebound": {
		"builtin": {"m/p.TestA", "m/p.TestB", "m/u.TestKind", "m/u.TestMin"},
		"type":    {"m/p.TestA", "m/p.TestB", "m/u.TestKind", "m/u.TestMin"},
	},
	"symlinked-file": {
		// In q, the file is a symlink, which is not compared.
		"changed": {"m/p.TestTwo", "m/q.TestOne", "m/q.TestTwo", "m/u.TestU"},
	},
	"unreadable":           {"fixed": {"m/p.TestNothing", "m/p.TestValue", "m/u.TestU"}},
	"unreadable-test-file": {"fixed": {"m/p.TestValue"}},
}

func TestCompare(t *testing.T) {
	t.Parallel()
	eachCase(t, "compare", compareCases, func(t *testing.T, c changeCase, want []string) {
		fa := c.load(t)
		assertEqual(t, "selected tests", shortIDs(fa.follow(fa.classify(c.changed))), want)
	})
}

// The loader leaves out files that import "C" if cgo is off, although no build constraint says so.
func TestCompare_CgoOff(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	dir := writeModule(t, map[string]string{
		"p/c.go":      "package p\n\nimport \"C\"\n\nfunc init() { new() }\n",
		"p/p.go":      "package p\n",
		"p/p_test.go": "package p" + emptyTest,
	})
	changed := changes.File{
		Path:   filepath.Join(dir, "p", "c.go"),
		Old:    []byte("package p\n\nimport \"C\"\n\nfunc init() { old() }\n"),
		Origin: changes.Compared,
	}
	fa := loadModule(t, dir)
	assertEqual(t, "selected tests", sortedIDs(fa.follow(fa.classify([]changes.File{changed}))), []string{})
}

// The other rules see a file that is compared too, although nothing changed in its declarations.
func TestCompare_MiscUsages(t *testing.T) {
	t.Parallel()
	const old = "package p\n\n// Limit is one.\nconst Limit = 1\n"
	dir := writeModule(t, map[string]string{
		"p/p.go":      "package p\n\n// Limit is the first of all numbers.\nconst Limit = 1\n",
		"p/p_test.go": "package p" + emptyTest,
		"q/q_test.go": "package q" + emptyTest,
	})
	changed := []changes.File{{Path: filepath.Join(dir, "p", "p.go"), Old: []byte(old), Origin: changes.Compared}}
	assertEqual(t, "without the setting", sortedIDs(func() map[testID]struct{} {
		fa := loadModule(t, dir)
		return fa.follow(fa.classify(changed))
	}()), []string{})

	fa := loadModule(t, dir, WithMiscUsages(MiscUsage{
		Regexp: regexp.MustCompile(`p\.go$`), UsedBy: []MiscUser{{PkgPath: tempPkg + "/q", All: true}},
	}))
	assertEqual(t, "with the setting", sortedIDs(fa.follow(fa.classify(changed))), []string{tempPkg + "/q.TestIt"})
}

// An unreadable file selects what it does in a list of files, and whatever it may have lost.
func TestCompare_Unreadable(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"p/gen.go":     "package p\n\nfunc Used() {}\n",
		"p/p.go":       "package p\n",
		"p/p_test.go":  "package p" + emptyTest,
		"u/u.go":       "package u\n\nimport _ \"example.com/m/p\"\n",
		"u/u_test.go":  "package u" + emptyTest,
		"v/v_test.go":  "package v" + emptyTest,
		"vendored.txt": "",
	})
	fa := loadModule(t, dir)
	all := []string{tempPkg + "/p.TestIt", tempPkg + "/u.TestIt"}
	for name, want := range map[string][]string{
		"p/gen.go":       all,
		"p/gone.go":      all,
		"p/p_test.go":    all[:1],
		"p/gone_test.go": all[:1],
	} {
		file := changes.File{Path: filepath.Join(dir, filepath.FromSlash(name)), Origin: changes.Unreadable}
		assertEqual(t, name, sortedIDs(fa.follow(fa.classify([]changes.File{file}))), want)
	}
}

func TestBuildContext(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{"m.go": "package m\n"})
	ctx, err := loadModule(t, dir, WithBuildFlags("-tags=one,two")).buildContext()
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "tags", ctx.BuildTags, []string{"one", "two"})
	if ctx.GOOS == "" || ctx.GOARCH == "" || ctx.Compiler == "" || len(ctx.ReleaseTags) == 0 {
		t.Errorf("incomplete: %+v", ctx)
	}

	// If the settings are unknown, nothing is compared.
	if err := os.WriteFile(filepath.Join(dir, "m_test.go"), []byte("package m"+emptyTest), 0o644); err != nil {
		t.Fatal(err)
	}
	fa := loadModule(t, dir)
	fa.buildContext = func() (*build.Context, error) { return nil, errors.New("unknown") }
	file := changes.File{Path: filepath.Join(dir, "m.go"), Old: []byte("package m\n"), Origin: changes.Compared}
	assertEqual(t, "without settings", sortedIDs(fa.follow(fa.classify([]changes.File{file}))), []string{tempPkg + ".TestIt"})
}
