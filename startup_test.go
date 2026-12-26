package selectivetesting

import (
	"go/ast"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
)

// oldInitializers returns which variables of the old version of p/p.go could run code. Its other files, and those of
// other packages, are what they were, apart from the ones in changed.
func oldInitializers(t *testing.T, fa *FileAnalyzer, old string, changed ...string) map[string]bool {
	t.Helper()
	dir := fa.moduleDir
	file := filepath.Join(dir, "p", "p.go")
	files := []changes.File{{Path: file, Old: []byte(old), Origin: changes.Compared}}
	for _, name := range changed {
		files = append(files, changes.File{Path: filepath.Join(dir, filepath.FromSlash(name)), Origin: changes.Unreadable})
	}
	source, err := readSource(file, []byte(old), fa.loaded.packageName)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := fa.index.folders[filepath.Dir(resolveFile(file))]
	o := &oldPackage{files: []*sourceFile{source}, pkg: pkgs[0], changed: changedPaths(files), loaded: fa.loaded}

	runs := make(map[string]bool)
	for i := range source.decls {
		if spec, ok := source.decls[i].node.(*ast.ValueSpec); ok && len(spec.Values) > 0 {
			runs[source.decls[i].names[0]] = o.couldRunCode(&source.decls[i])
		}
	}
	return runs
}

// Without types, everything that runs code has to be recognised as well. The other way around, it also works for all
// initializers that are known to be safe.
func TestCouldRunCode(t *testing.T) {
	t.Parallel()
	src := strings.Replace(initializers, "package m", "package p", 1)
	checked := 0
	fa := loadModule(t, writeModule(t, map[string]string{"p/p.go": src}))
	for name, runs := range oldInitializers(t, fa, src) {
		want := strings.HasPrefix(name, "runs")
		if !want && !strings.HasPrefix(name, "safe") {
			continue
		}
		checked++
		if runs != want {
			t.Errorf("%s: could run code = %v, want %v", name, runs, want)
		}
	}
	if checked != 41 { // Without safeZero, which has no value.
		t.Errorf("checked %d initializers, want 41", checked)
	}
}

func TestCouldRunCode_Names(t *testing.T) {
	t.Parallel()
	fa := loadModule(t, writeModule(t, map[string]string{
		"p/p.go": "package p\n",
		// The names that the old version takes from an unchanged file.
		"p/names.go": `package p

type (
	Struct  struct{ A any }
	Slice   []Struct
	Keys    map[any]int
	Array   [1]byte
	Alias   = Struct
	Generic[T any] struct{ V T }
	List[T any] []T
)

const Constant = 1

func Function(int) int { return 1 }

func new(int) int { return 1 }

func int8(int) int { return 1 }
`,
		"q/q.go":        "package q\n\ntype T struct{ A int }\n\ntype M map[any]int\n\nconst C = 1\n\nfunc F(int) int { return 1 }\n",
		"changed/c.go":  "package changed\n\ntype T struct{ A int }\n",
		"p/imports.go":  "package p\n\nimport (\n\t_ \"example.com/m/changed\"\n\t_ \"example.com/m/q\"\n\t_ \"errors\"\n)\n",
		"make/make.go":  "package make\n\ntype T struct{}\n",
		"p/imports2.go": "package p\n\nimport _ \"example.com/m/make\"\n",
	}))
	for src, want := range map[string]bool{
		`Struct{A: 1}`: false, `&Struct{}`: false, `Slice{{A: 1}, {}}`: false, `Alias{A: 1}`: false, `[]Alias{{A: 1}}`: false,
		`[]*Struct{{A: 1}}`: false, `map[string]Struct{"a": {A: 1}}`: false, `[...]Struct{0: {A: 1}}`: false,
		`Generic[int]{V: 1}`: false, `[]Generic[int]{{V: 1}}`: false, `(*Struct)(nil)`: false, `Struct.String`: false,
		`-Constant + 2`: false, `int64(5) * Constant`: false, `int64(Function(1)) * 2`: true, `struct{ A int }{1}`: false, `Struct{A: []int{1}}`: false,
		`q.T{A: 1}`: false, `[]q.T{{A: 1}}`: false, `(*q.T)(nil)`: false, `q.F`: false, `q.C + 1`: false, `[]q.T(nil)`: false,
		`func() int { return Function(1) }`: false, `make(map[string]int, 5)`: false, `uint8(1)`: false,

		`Keys{1: 1}`: true, `map[any]int{}`: true, `[]Keys{{}}`: true, `q.M{}`: true, `map[Struct]int{}`: true,
		`Array(variable)`: true, `(*Array)(variable)`: true, `[1]byte(variable)`: true, `List[int]{1}`: true, // The last one is safe, but that isn't worth the effort.
		`Function(1)`: true, `(*Function)(nil)`: true, `q.F(1)`: true, `(*q.F)(nil)`: true, `Struct{A: Function(1)}`: true,
		`map[string]Struct{"a": {A: Function(1)}}`: true, `new(1)`: true, `int8(1)`: true, `make(map[string]int, Function(1))`: true,
		`Unknown{}`: true, `Unknown(1)`: true, `unknown.T{}`: true, `variable.Field`: true, `variable / variable`: true,
		`changed.T{A: 1}`: true, `[]changed.T{}`: false, `[]changed.T{{A: 1}}`: true, `changed.T`: false,
	} {
		old := "package p\n\nimport (\n\t\"example.com/m/changed\"\n\t\"example.com/m/q\"\n)\n\nvar x = " + src + "\n"
		if got := oldInitializers(t, fa, old, "changed/c.go")["x"]; got != want {
			t.Errorf("%s: could run code = %v, want %v", src, got, want)
		}
	}

	// An import can take the name of a builtin, and what the old version declared itself comes first.
	for old, want := range map[string]bool{
		"package p\n\nimport \"example.com/m/make\"\n\nvar x = make([]int, 1)\n":       true,
		"package p\n\ntype Struct map[any]int\n\nvar x = Struct{}\n":                   true,
		"package p\n\ntype Function struct{}\n\nvar x = Function{}\n":                  false,
		"package p\n\ntype A = B\n\ntype B = A\n\nvar x = A{}\n":                       true,
		"package p\n\nimport \"errors\"\n\nvar x = errors.New(\"a\")\n":                false,
		"package p\n\nimport errors \"example.com/m/q\"\n\nvar x = errors.New(\"\")\n": true,
	} {
		if got := oldInitializers(t, fa, old)["x"]; got != want {
			t.Errorf("%s: could run code = %v, want %v", old, got, want)
		}
	}
}

// What the new version declares in a changed file was not there before.
func TestCouldRunCode_NewNames(t *testing.T) {
	t.Parallel()
	fa := loadModule(t, writeModule(t, map[string]string{
		"p/p.go":   "package p\n\ntype T struct{}\n",
		"p/new.go": "package p\n\nfunc new(int) int { return 1 }\n",
	}))
	const old = "package p\n\nvar x = new(int)\n"
	if !oldInitializers(t, fa, old)["x"] {
		t.Error("new is a function of an unchanged file, so it could run code")
	}
	if oldInitializers(t, fa, old, "p/new.go")["x"] {
		t.Error("the function new was added, so the old version meant the builtin")
	}
}
