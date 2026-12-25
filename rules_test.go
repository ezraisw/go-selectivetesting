package selectivetesting

import (
	"path/filepath"
	"strings"
	"testing"
)

// Every variable is named after what is expected of its initializer.
const initializers = `package m

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

type T struct {
	A    int
	Name string
}

type key struct{ v any }

func (T) Method() {}

func f() int { return 1 }

const size = 3

var (
	safeZero        int
	safeConstant    = 5 * time.Second
	safeName        = safeZero
	safeNil         []int = nil
	safeOtherName   = strings.ToUpper
	safeMethodExpr  = T.Method
	safeError       = errors.New("x")
	safeSlice       = []int{1, 2}
	safeNested      = [][]T{{{A: 1}}, nil}
	safePointer     = &T{A: 1}
	safeAddress     = &safeZero
	safeFuncLiteral = func() int { return f() }
	safeNew         = new(T)
	safeMakeMap     = make(map[string]int)
	safeMakeSlice   = make([]int, size)
	safeConversion  = []byte("x")
	safeInterface   = error(nil)
	safeMap         = map[string]int{"a": 1}
	safeParens      = (safeZero)
)

var (
	fn      = f
	current *T
	raw     = []byte{1, 2, 3, 4}
	value   any = "x"
	a, b    = 1, 0
	n       = 3
	ch      chan int
)

var (
	runsCall          = f()
	runsOtherCall     = regexp.MustCompile("x")
	runsErrorOfCall   = errors.New(strings.ToUpper("x"))
	runsFuncLiteral   = func() int { return 1 }()
	runsFuncVariable  = fn()
	runsField         = current.Name
	runsMethodValue   = current.Method
	runsIndex         = raw[0]
	runsDereference   = *current
	runsAssertion     = value.(string)
	runsDivision      = a / b
	runsMakeVariable  = make([]int, n)
	runsReceive       = <-ch
	runsArray         = [4]byte(raw)
	runsArrayPointer  = (*[4]byte)(raw)
	runsInterfaceKey  = map[any]int{"a": 1}
	runsInterfaceKey2 = map[key]int{}
	runsInterfaceKey3 = map[[1]any]int{}
	runsPart          = []int{f()}
	runsPartOfStruct  = T{A: f()}
	runsMapKey        = map[int]string{f(): "x"}
	runsAddressOfCall = &T{A: f()}
	runsSecond, _     = 1, f()
)
`

func TestCanRunCode(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{"m.go": initializers})
	// Some of the initializers would panic, but they are never run.
	checked := 0
	for _, d := range loadModule(t, dir).graph.declsIn(filepath.Join(dir, "m.go")) {
		runs := strings.HasPrefix(d.name, "runs")
		if !runs && !strings.HasPrefix(d.name, "safe") {
			continue
		}
		checked++
		if d.startup != runs {
			t.Errorf("%s: startup = %v, want %v", d.name, d.startup, runs)
		}
	}
	if checked != 42 {
		t.Errorf("checked %d initializers, want 42", checked)
	}
}

func TestDetermineTests_LinknamePush(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n\nrequire example.com/ext v1.0.0\n",
		// impl implements a function that api only declares.
		"api/api.go":    "package api\n\nfunc provided() int\n\nfunc Use() int { return provided() }\n",
		"api/empty.s":   "// This file lets the package declare functions without a body.\n",
		"api/a_test.go": "package api\n\nimport \"testing\"\n\nfunc TestUse(t *testing.T) { Use() }\n",
		"impl/impl.go":  "package impl\n\nimport _ \"unsafe\"\n\n//go:linkname provide example.com/m/api.provided\nfunc provide() int { return value() }\n",
		"impl/value.go": "package impl\n\nfunc value() int { return 1 }\n",
		// A package outside of the graph can call this one.
		"hook/hook.go": "package hook\n\nimport _ \"unsafe\"\n\n//go:linkname hook time.unknownHook\nfunc hook() {}\n",
		// This one is only made available.
		"open/open.go": "package open\n\nimport _ \"unsafe\"\n\n//go:linkname open\nfunc open() {}\n",
		// A vendored package, which is not in the graph and doesn't import this module, pulls a function out of it.
		"vendor/modules.txt":             "# example.com/ext v1.0.0\n## explicit; go 1.22\nexample.com/ext\n",
		"vendor/example.com/ext/ext.go":  "package ext\n\nimport _ \"unsafe\"\n\n//go:linkname pulled example.com/m/pulled.pulled\nfunc pulled()\n\nfunc Call() { pulled() }\n",
		"vendor/example.com/ext/empty.s": "// This file lets the package declare functions without a body.\n",
		"pulled/pulled.go":               "package pulled\n\nfunc pulled() {}\n\nfunc other() {}\n",
		"other/o.go": "package other\n\nimport (\n\t\"example.com/ext\"\n\t_ \"example.com/m/hook\"\n\t_ \"example.com/m/pulled\"\n)\n\n" +
			"func O() { ext.Call() }\n",
		"other/o_test.go": "package other" + emptyTest,
	})
	fa := loadModule(t, dir)
	for file, want := range map[string][]string{
		"impl/value.go": {tempPkg + "/api.TestUse"},
		"open/open.go":  {},
		// It is unknown who calls these, but only a program that contains their package can.
		"hook/hook.go":     {tempPkg + "/other.TestIt"},
		"pulled/pulled.go": {tempPkg + "/other.TestIt"},
	} {
		selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(file)))
		assertEqual(t, "tests selected for "+file, sortedIDs(selected), want)
	}
}

// C code of any package can call a function that is exported to it.
func TestDetermineTests_ExportedToC(t *testing.T) {
	t.Parallel()
	if !runsHere(t, "native/c/") {
		t.Skip("cgo is not available")
	}
	dir := writeModule(t, map[string]string{
		"c/call.go": `package c

/*
extern int goValue(void);
static inline int callGo(void) { return goValue(); }
*/
import "C"

//export goValue
func goValue() C.int { return C.int(value()) }

func Call() int { return int(C.callGo()) }
`,
		"c/value.go":      "package c\n\nfunc value() int { return 1 }\n",
		"c/c_test.go":     "package c\n\nimport \"testing\"\n\nfunc TestCall(t *testing.T) { Call() }\n",
		"user/u.go":       "package user\n\nimport _ \"example.com/m/c\"\n",
		"user/u_test.go":  "package user" + emptyTest,
		"other/o.go":      "package other\n\n// The comment below is not in a cgo file.\n//\n//export notExported\nfunc notExported() {}\n",
		"other/o_test.go": "package other" + emptyTest,
	})
	fa := loadModule(t, dir)
	for file, want := range map[string][]string{
		"c/value.go": {tempPkg + "/c.TestCall", tempPkg + "/user.TestIt"}, // Only programs that contain package c.
		"other/o.go": {},
	} {
		selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(file)))
		assertEqual(t, "tests selected for "+file, sortedIDs(selected), want)
	}
}

func startupModule(t *testing.T) string {
	t.Helper()
	testOf := func(pkg, body string) string {
		return "package " + pkg + "\n\nimport \"testing\"\n\n" + body
	}
	return writeModule(t, map[string]string{
		"driver/driver.go": "package driver\n",
		"p/p.go":           "package p\n\nfunc P() {}\n",
		"p/helper.go":      "package p\n\nfunc helper() {}\n",
		"p/p_test.go":      testOf("p", "func init() { helper() }\n\nfunc TestP1(t *testing.T) {}\n\nfunc TestP2(t *testing.T) {}\n"),
		"q/q.go":           "package q\n\nimport \"example.com/m/p\"\n\nfunc Q() { p.P() }\n",
		"q/drivers.go":     "package q\n\nimport _ \"example.com/m/driver\"\n",
		"q/embeds.go":      "package q\n\nimport (\n\t_ \"embed\"\n\t_ \"unsafe\"\n)\n",
		"q/image.go":       "package q\n\nimport _ \"image/png\"\n",
		"q/q_test.go":      testOf("q", "func TestQ(t *testing.T) {}\n"),
		"r/r.go":           "package r\n\nimport \"example.com/m/q\"\n\nfunc R() { q.Q() }\n",
		"r/r_test.go":      testOf("r", "func TestR(t *testing.T) {}\n"),
	})
}

// Test files are only part of the test binary of their own package.
func TestDetermineTests_StartupInTestFile(t *testing.T) {
	t.Parallel()
	dir := startupModule(t)
	selected := selectPaths(loadModule(t, dir), filepath.Join(dir, "p", "helper.go"))
	assertEqual(t, "tests selected for p/helper.go", sortedIDs(selected), []string{tempPkg + "/p.TestP1", tempPkg + "/p.TestP2"})
}

func TestDetermineTests_BlankImport(t *testing.T) {
	t.Parallel()
	dir := startupModule(t)
	fa := loadModule(t, dir)
	for file, want := range map[string][]string{
		"q/drivers.go": {tempPkg + "/q.TestQ", tempPkg + "/r.TestR"},
		"q/image.go":   {tempPkg + "/q.TestQ", tempPkg + "/r.TestR"},
		"q/embeds.go":  {}, // These two have no startup code that matters to others.
	} {
		selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(file)))
		assertEqual(t, "tests selected for "+file, sortedIDs(selected), want)
	}
}
