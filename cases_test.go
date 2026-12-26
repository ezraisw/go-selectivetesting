package selectivetesting

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
	"golang.org/x/tools/txtar"
)

// changeCases says which tests each edit of the modules in testdata/cases selects, as "path.Test" without "example.com/".
// Each module is a txtar archive. Files that start with "@name/" are the edit with that name.
//
// They were found by making the edit, running go test, and comparing the tests that fail with the ones selected.
var changeCases = map[string]map[string][]string{
	"assembly-header": {
		"field":    {"m/asm.TestOther", "m/asm.TestSecond", "m/user.TestU"},
		"constant": {"m/asm.TestOther", "m/asm.TestSecond", "m/user.TestU"},
		"indirect": {"m/asm.TestOther", "m/asm.TestSecond", "m/user.TestU"}, // The assembly names it in a header.
	},
	"cgo": {
		"header":   {"m/c.TestAdd", "m/c.TestNum", "m/c.TestParsed", "m/u.TestP", "m/u.TestU"},
		"cfile":    {"m/c.TestAdd", "m/c.TestNum", "m/c.TestParsed", "m/u.TestP", "m/u.TestU"},
		"gofile":   {"m/c.TestAdd", "m/u.TestU"},
		"line":     {"m/c.TestParsed", "m/u.TestP"}, // Below a //line comment.
		"preamble": {"m/c.TestAdd", "m/c.TestNum", "m/c.TestParsed", "m/u.TestP", "m/u.TestU"},
	},
	"cgo-flags":                           {"ldflags": {"m/c.TestOther", "m/c.TestTwice", "m/u.TestU"}},
	"changed-folder-in-unmatched-package": {"sub": {"m/gen/api.TestV"}},
	"changed-parent-folder":               {"parent": {"app/a.TestA"}},
	"changed-submodule-outside":           {"submodule": {"app/a.TestA"}},
	"embed-directive-after-blank-line":    {"blankline": {"m/p.TestHelp"}},
	"embed-in-replaced-module":            {"inside": {"app/a.TestIn"}, "outside": {"app/a.TestOut"}},
	"embed-in-workspace":                  {"sql": {"app/a.TestSchema"}},
	"embedded-twice":                      {"text": {"m/p.TestFirst", "m/p.TestSecond"}},
	"go-debug-directive":                  {"debug": {"m/p.TestPanicNil"}},
	"header-of-other-package":             {"header": {"m/user.TestValue"}},
	"initializers": {
		"unhashable": {"m/t.TestGet", "m/t.TestNothing", "m/t.TestTotal", "m/v.TestV"},
		"area":       {"m/t.TestTotal"},
	},
	"language": {
		"all": {"m/use.TestAll"}, "sum": {"m/use.TestSum"}, "do": {"m/use.TestDo"},
		"embed":  {"m/use.TestBound", "m/use.TestMethod", "m/use.TestName"},
		"shadow": {"m/use.TestBound", "m/use.TestMethod", "m/use.TestName"},
		"iota":   {"m/use.TestIota"}, "new": {"m/use.TestNew"},
		"stringer": {"m/use.TestConvert"}, "hidden": {"m/use.TestReveal"},
	},
	"linkname-in-other-file": {"directive": {"m/b.TestPull"}},
	"linkname-kinds": {
		"targets": {"m/b.TestDeep", "m/b.TestHidden", "m/b.TestLevel", "m/c.TestProvided"},
		"impl":    {"m/b.TestDeep", "m/b.TestHidden", "m/b.TestLevel", "m/c.TestProvided"},
	},
	"method-in-test-file": {"exporttest": {"m/store.TestN"}},
	"nested-modules": {
		"embed": {"m/p.TestV"}, "fixture": {"m/p.TestFixture", "m/p.TestV"},
		"libgomod": {"m/p.TestFixture", "m/p.TestV"}, "unused": {},
	},
	"pattern-all": {"r": {"m/r.TestR"}},
	"patterns-of-one-service": {
		"testdata": {}, "embedded": {}, "gofile": {}, // They belong to another service.
	},
	"patterns-of-two-modules": {
		"code": {"app/tools/gen.TestGen"}, "test": {"app/tools/gen.TestGen"}, "app": {"app/a.TestA"},
	},
	"patterns-of-two-modules-swapped": {"app": {"app/a.TestA"}},
	"shared-testdata": {
		"spec":    {"m/app.TestData", "m/app.TestSuite"},
		"fixture": {"m/app.TestData", "m/app.TestSuite"}, // The package next to testdata has no tests of its own.
	},
	"startup-code": {
		"newinit": {"m/q.TestNotExtra", "m/q.TestRegistered"},
		"newvar":  {"m/q.TestNotExtra", "m/q.TestRegistered"},
		"method":  {"m/q.TestNotExtra", "m/q.TestRegistered"},
		// Known exceptions, because the new code doesn't show what is gone. See "What to Expect" in the README.
		"stopsrunning": {}, "deletedinit": {},
	},
	"symlink-chain": {
		"chain":  {"m/p.TestChain", "m/p.TestDirect", "m/q.TestUp"},
		"direct": {"m/p.TestChain", "m/p.TestDirect", "m/q.TestUp"},
	},
	"symlink-to-module-folder": {
		"withlink": {"m/p.TestV", "m/q.TestQ"}, "nolink": {"m/p.TestV", "m/q.TestQ"}, // No rule knows the header.
	},
	"symlink-to-root-testdata": {"data": {"m.TestRoot", "m/p.TestData"}},
	"symlink-to-testdata":      {"data": {"m/p.TestData"}},
	"test-file-deleted-or-excluded": {
		"deleted": {"m/base.TestNew"}, "tagged": {"m/base.TestNew", "m/base.TestOld"},
	},
	"test-file-limits": { // Not q.TestQ, which is in another test binary.
		"method": {"m/p.TestHookThroughQ", "m/p.TestThroughQ"}, "hook": {"m/p.TestHookThroughQ", "m/p.TestThroughQ"},
	},
	"types-and-reflection": {
		"reset":  {"m/hold.TestJSON", "m/hold.TestMade", "m/hold.TestTree"},
		"text":   {"m/hold.TestJSON", "m/hold.TestMade", "m/hold.TestTree"},
		"prefix": {"m/hold.TestServe"}, "tree": {"m/hold.TestJSON", "m/hold.TestTree"}, "normal": {"m/hold.TestMode"},
	},
	"vendored-embed": {
		"md": {"m/p.TestDep", "m/p.TestHelp"}, "txt": {"m/p.TestDep", "m/p.TestHelp"}, "go": {"m/p.TestDep", "m/p.TestHelp"},
	},
	"workspace-go-mod": {"bump": {"app/a.TestA"}},
	"workspace-without-root-module": {
		"work": {"a.TestA", "a.TestData"}, "data": {"a.TestA", "a.TestData"}, "lib": {"a.TestA"},
	},
}

// moreByComparing are the tests that an edit selects if both versions are compared, but not with a list of files. Both
// edits remove startup code, see knownByList.
var moreByComparing = map[string][]string{
	"startup-code/deletedinit":  {"m/q.TestNotExtra", "m/q.TestRegistered"},
	"startup-code/stopsrunning": {"m/q.TestNotExtra", "m/q.TestRegistered"},
}

// changeCase is a module from testdata/cases or testdata/compare with one of its edits applied.
type changeCase struct {
	dir        string
	basePkg    string // The module in dir, unless the case says otherwise.
	patterns   []string
	buildFlags []string
	testArgs   []string       // What go test needs to run the module.
	changed    []changes.File // With their old content.
	usesCgo    bool           // Or something that needs it.
}

// paths returns the changed files without their old content.
func (c changeCase) paths() []string {
	var paths []string
	for _, file := range c.changed {
		paths = append(paths, file.Path)
	}
	return paths
}

// writeChange writes a file, or removes it if the new content is DELETE. It returns the file with its old content.
func writeChange(t *testing.T, root, name string, data []byte) changes.File {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	old, err := os.ReadFile(path)
	if err != nil {
		old = nil
	}
	file := changes.File{Path: path, Old: old, Origin: changes.Compared}
	if strings.TrimSpace(string(data)) == "DELETE" {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		return file
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// applyCase writes the module of an archive to a temporary folder, and then makes the edit. If edit is "", it doesn't.
func applyCase(t *testing.T, folder, name, edit string) changeCase {
	t.Helper()
	archive, err := txtar.ParseFile(filepath.Join("testdata", folder, name+".txtar"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	c := changeCase{dir: root, patterns: []string{"./..."}}

	var changed []string // Given in the header, relative to the folder of the module.
	links := make(map[string]string)
	for _, line := range strings.Split(string(archive.Comment), "\n") {
		key, value, _ := strings.Cut(line, ":")
		fields := strings.Fields(value)
		switch key {
		case "dir":
			c.dir = filepath.Join(root, fields[0])
		case "args":
			for _, arg := range fields {
				name, value, _ := strings.Cut(arg, "=")
				switch name {
				case "-patterns":
					c.patterns = strings.Split(value, ",")
				case "-basepkg":
					c.basePkg = value
				case "-buildflags":
					c.buildFlags = append(c.buildFlags, value)
					c.usesCgo = c.usesCgo || value == "-race"
				default:
					t.Fatalf("unknown argument %s", arg)
				}
			}
		case "testargs":
			c.testArgs = fields
		case "link":
			links[fields[0]] = fields[1]
		case "changed":
			if fields[0] == edit {
				changed = fields[1:]
			}
		}
	}

	for _, file := range archive.Files {
		if !strings.HasPrefix(file.Name, "@") {
			writeChange(t, root, file.Name, file.Data)
		}
		if strings.HasSuffix(file.Name, "_amd64.s") && runtime.GOARCH != "amd64" {
			t.Skip("the assembly is for amd64")
		}
		c.usesCgo = c.usesCgo || strings.Contains(string(file.Data), `import "C"`)
	}
	for link, target := range links {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Skip(err)
		}
	}
	if edit == "" {
		return c
	}
	for _, file := range archive.Files {
		if name, ok := strings.CutPrefix(file.Name, "@"+edit+"/"); ok {
			c.changed = append(c.changed, writeChange(t, root, name, file.Data))
		}
	}
	if len(c.changed) == 0 {
		t.Fatalf("%s has no edit %q", name, edit)
	}
	if changed != nil {
		c.changed = nil
		for _, path := range changed {
			c.changed = append(c.changed, changes.File{Path: filepath.Join(c.dir, filepath.FromSlash(path)), Origin: changes.Compared})
		}
	}
	return c
}

func (c changeCase) load(t *testing.T) *FileAnalyzer {
	t.Helper()
	if c.basePkg == "" {
		data, err := os.ReadFile(filepath.Join(c.dir, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		c.basePkg = strings.Fields(string(data))[1]
	}
	fa := NewFileAnalyzer(c.basePkg, c.paths(), WithModuleDir(c.dir), WithPatterns(c.patterns...), WithBuildFlags(c.buildFlags...))
	if err := fa.Load(); err != nil {
		t.Fatal(err)
	}
	return fa
}

// shortIDs returns the tests in the form of changeCases, sorted.
func shortIDs(tests map[testID]struct{}) []string {
	ids := []string{}
	for id := range tests {
		ids = append(ids, strings.TrimPrefix(id.String(), "example.com/"))
	}
	sort.Strings(ids)
	return ids
}

// eachCase calls run for each edit of the modules in a folder of testdata, in parallel.
func eachCase(t *testing.T, folder string, cases map[string]map[string][]string, run func(t *testing.T, c changeCase, want []string)) {
	files, err := filepath.Glob(filepath.Join("testdata", folder, "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(cases) {
		t.Errorf("testdata/%s has %d modules, but %d have expectations", folder, len(files), len(cases))
	}
	hasCgo := runsHere(t, "native/c/")

	for name, edits := range cases {
		for edit, want := range edits {
			t.Run(name+"/"+edit, func(t *testing.T) {
				t.Parallel()
				c := applyCase(t, folder, name, edit)
				if c.usesCgo && !hasCgo {
					t.Skip("cgo is not available")
				}
				run(t, c, want)
			})
		}
	}
}

func TestCases(t *testing.T) {
	t.Parallel()
	eachCase(t, "cases", changeCases, func(t *testing.T, c changeCase, want []string) {
		fa := c.load(t)
		assertEqual(t, "selected tests", shortIDs(selectPaths(fa, c.paths()...)), want)

		// Knowing the old version, too, can only leave out tests, unless something is gone.
		more := []string{}
		for _, test := range shortIDs(fa.follow(fa.classify(c.changed))) {
			if !slices.Contains(want, test) {
				more = append(more, test)
			}
		}
		edit := strings.TrimPrefix(t.Name(), "TestCases/")
		assertEqual(t, "tests that only comparing selects", more, append([]string{}, moreByComparing[edit]...))
	})
}

// Finding out whether a folder holds a package that matches no pattern reads the folder, so it must not happen for each
// file again.
func TestClassify_ManyUnknownFiles(t *testing.T) {
	t.Parallel()
	files := map[string]string{"m.go": "package m\n", "m_test.go": "package m" + emptyTest}
	for i := range 5000 {
		files[fmt.Sprintf("assets/%d.txt", i)] = ""
	}
	dir := writeModule(t, files)
	fa := loadModule(t, dir)

	var changed []string
	for i := range 3000 {
		changed = append(changed, filepath.Join(dir, "assets", fmt.Sprintf("%d.txt", i)))
	}
	start := time.Now()
	if im := fa.classify(changes.FromList(changed)); len(im.everything) != len(changed) {
		t.Errorf("%d reasons to select everything, want %d", len(im.everything), len(changed))
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("classifying %d files took %v, want less than a second", len(changed), elapsed)
	}
}
