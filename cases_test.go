package selectivetesting

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"
)

// changeCases says which tests each edit of the modules in testdata/cases selects, as "path.Test" without "example.com/".
// Each module is a txtar archive. Files that start with "@name/" are the edit with that name.
//
// They were found by making the edit, running go test, and comparing the tests that fail with the ones selected.
var changeCases = map[string]map[string][]string{
	"cgo": {
		"header":   {"m/c.TestAdd", "m/c.TestNum", "m/c.TestParsed", "m/u.TestP", "m/u.TestU"},
		"cfile":    {"m/c.TestAdd", "m/c.TestNum", "m/c.TestParsed", "m/u.TestP", "m/u.TestU"},
		"gofile":   {"m/c.TestAdd", "m/u.TestU"},
		"line":     {"m/c.TestParsed", "m/u.TestP"}, // Below a //line comment.
		"preamble": {"m/c.TestAdd", "m/c.TestNum", "m/c.TestParsed", "m/u.TestP", "m/u.TestU"},
	},
	"changed-parent-folder":            {"parent": {"app/a.TestA"}},
	"changed-submodule-outside":        {"submodule": {"app/a.TestA"}},
	"embed-directive-after-blank-line": {"blankline": {"m/p.TestHelp"}},
	"embed-in-replaced-module":         {"inside": {"app/a.TestIn"}, "outside": {"app/a.TestOut"}},
	"embed-in-workspace":               {"sql": {"app/a.TestSchema"}},
	"go-debug-directive":               {"debug": {"m/p.TestPanicNil"}},
	"header-of-other-package":          {"header": {"m/user.TestValue"}},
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
	"method-in-test-file":    {"exporttest": {"m/store.TestN"}},
	"pattern-all":            {"r": {"m/r.TestR"}},
	"patterns-of-one-service": {
		"testdata": {}, "embedded": {}, "gofile": {}, // They belong to another service.
	},
	"patterns-of-two-modules": {
		"code": {"app/tools/gen.TestGen"}, "test": {"app/tools/gen.TestGen"}, "app": {"app/a.TestA"},
	},
	"patterns-of-two-modules-swapped": {"app": {"app/a.TestA"}},
	"several-reasons":                 {"both": {"m/a.TestA"}},
	"shared-testdata": {
		"spec":    {"m/app.TestData", "m/app.TestSuite"},
		"fixture": {"m/app.TestData", "m/app.TestSuite"}, // The package next to testdata has no tests of its own.
	},
	"startup-code": {
		"newinit": {"m/q.TestNotExtra", "m/q.TestRegistered"},
		"newvar":  {"m/q.TestNotExtra", "m/q.TestRegistered"},
		"method":  {"m/q.TestNotExtra", "m/q.TestRegistered"},
		// Known exceptions, see "What to Expect" in the README: the new code doesn't show what is gone.
		"stopsrunning": {}, "deletedinit": {},
	},
	"symlink-to-root-testdata": {"data": {"m.TestRoot", "m/p.TestData"}},
	"symlink-to-testdata":      {"data": {"m/p.TestData"}},
	"test-file-deleted-or-excluded": {
		"deleted": {"m/base.TestNew"}, "tagged": {"m/base.TestNew", "m/base.TestOld"},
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
}

// changeCase is a module from testdata/cases with one of its edits applied.
type changeCase struct {
	dir     string
	options []Option
	changed []string
}

func applyCase(t *testing.T, name, edit string) changeCase {
	t.Helper()
	archive, err := txtar.ParseFile(filepath.Join("testdata", "cases", name+".txtar"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	c := changeCase{dir: root}

	var changed []string // Given in the header, relative to the folder of the module.
	links := make(map[string]string)
	for _, line := range strings.Split(string(archive.Comment), "\n") {
		key, value, _ := strings.Cut(line, ":")
		fields := strings.Fields(value)
		switch key {
		case "dir":
			c.dir = filepath.Join(root, fields[0])
		case "args":
			patterns, ok := strings.CutPrefix(fields[0], "-patterns=")
			if !ok {
				t.Fatalf("unknown argument %s", fields[0])
			}
			c.options = append(c.options, WithPatterns(strings.Split(patterns, ",")...))
		case "link":
			links[fields[0]] = fields[1]
		case "changed":
			if fields[0] == edit {
				changed = fields[1:]
			}
		}
	}

	write := func(name string, data []byte) string {
		path := filepath.Join(root, filepath.FromSlash(name))
		if strings.TrimSpace(string(data)) == "DELETE" {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return path
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, file := range archive.Files {
		if !strings.HasPrefix(file.Name, "@") {
			write(file.Name, file.Data)
		}
	}
	for link, target := range links {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Skip(err)
		}
	}
	for _, file := range archive.Files {
		if name, ok := strings.CutPrefix(file.Name, "@"+edit+"/"); ok {
			c.changed = append(c.changed, write(name, file.Data))
		}
	}
	if len(c.changed) == 0 {
		t.Fatalf("%s has no edit %q", name, edit)
	}
	if changed != nil {
		c.changed = nil
		for _, path := range changed {
			c.changed = append(c.changed, filepath.Join(c.dir, filepath.FromSlash(path)))
		}
	}
	return c
}

func (c changeCase) load(t *testing.T) *FileAnalyzer {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	module := strings.Fields(string(data))[1]
	fa := NewFileAnalyzer(module, c.changed, append([]Option{WithModuleDir(c.dir)}, c.options...)...)
	if err := fa.Load(); err != nil {
		t.Fatal(err)
	}
	return fa
}

func TestCases(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("testdata", "cases", "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(changeCases) {
		t.Errorf("testdata/cases has %d modules, but %d have expectations", len(files), len(changeCases))
	}
	hasCgo := runsHere(t, "native/c/")

	for name, edits := range changeCases {
		for edit, want := range edits {
			t.Run(name+"/"+edit, func(t *testing.T) {
				t.Parallel()
				if !hasCgo && (name == "cgo" || name == "header-of-other-package") {
					t.Skip("cgo is not available")
				}
				c := applyCase(t, name, edit)
				fa := c.load(t)

				got := []string{}
				for id := range selectPaths(fa, c.changed...) {
					got = append(got, strings.TrimPrefix(id.String(), "example.com/"))
				}
				sort.Strings(got)
				assertEqual(t, "selected tests", got, want)
			})
		}
	}
}

// The reasons to select everything don't depend on the order in which they are found.
func TestNotes_SeveralReasons(t *testing.T) {
	t.Parallel()
	c := applyCase(t, "several-reasons", "both")
	fa := c.load(t)
	fa.DetermineTests()
	assertEqual(t, "notes", fa.Notes(), []string{
		"everything selected: go:linkname in a/a.go",
		"everything selected: go:linkname in b/b.go",
	})
}
