package selectivetesting

import (
	"go/format"
	"strings"
	"testing"
)

// knownNames is what the tests know about the names of packages.
func knownNames(path string) string {
	return map[string]string{
		"embed": "embed", "fmt": "fmt", "html/template": "template", "strings": "strings", "text/template": "template",
		"gopkg.in/yaml.v3": "yaml", "example.com/one": "help", "example.com/two": "help", "C": "C",
	}[path]
}

func readTestSource(t *testing.T, name, src string) *sourceFile {
	t.Helper()
	file, err := readSource(name, []byte(src), knownNames)
	if err != nil {
		t.Fatalf("%v in:\n%s", err, src)
	}
	return file
}

// printOf returns the fingerprint of the declaration with the given key.
func printOf(t *testing.T, name, src, key string) string {
	t.Helper()
	file := readTestSource(t, name, src)
	var keys []string
	for _, d := range file.decls {
		if d.key == key {
			return d.print
		}
		keys = append(keys, d.key)
	}
	t.Fatalf("no %q among %q in:\n%s", key, keys, src)
	return ""
}

// versions are two versions of a file, and the declaration to compare.
type versions struct{ what, key, old, new string }

func TestFingerprint_Same(t *testing.T) {
	t.Parallel()
	const messy = "package p\nfunc  f( a int,b  ...int )(x int){ // c\ng( a,\n b...,\n)\n\n\nreturn  a+ 1 }"
	clean, err := format.Source([]byte(messy))
	if err != nil {
		t.Fatal(err)
	}
	const imports = "import (\n\t\"fmt\"\n\t. \"strings\"\n)\n\n"
	const f = "func f() { fmt.Println(ToUpper(\"a\")) }\n"

	for _, v := range []versions{
		{"formatting", "func f", messy, string(clean)},
		{"comments", "func f", "package p\nfunc f() { /* a */ g() }", "package p\n// doc\nfunc f() {\n\tg() // b\n}"},
		{"comments of fields", "type T", "package p\ntype T struct{ A int }", "package p\ntype T struct {\n\t// A is one.\n\tA int // a\n}"},
		{"go:generate", "func f", "package p\nfunc f() {}", "package p\n//go:generate stringer\nfunc f() {}"},
		{"line ends", "var a", "package p\nvar a = `x\ny`\n", "package p\r\nvar a = `x\r\ny`\r\n"},
		{"an import that it doesn't use", "func f", "package p\n" + f, "package p\nimport \"html/template\"\nvar T template.HTML\n" + f},
		{"another place in a file", "func f", "package p\n" + imports + f, "package p\n" + imports + "func a() {}\n\n" + f},
		{"alone or in a group", "var a", "package p\nvar a = 1", "package p\nvar (\n\tb = 2\n\ta = 1\n)"},
		{"the format of the constraint", "func f", "//go:build a&&b\n\npackage p\nfunc f() {}", "//go:build a && b\n\npackage p\nfunc f() {}"},
		{"a constant without iota that moves", "const B", "package p\nconst (\n\tA = 1\n\tB\n)", "package p\nconst (\n\tA = 1\n\tX\n\tB\n)"},
		{"another output of no example", "func f", "package p\nfunc f() {\n\tg()\n\t// Output: a\n}", "package p\nfunc f() {\n\tg()\n\t// Output: b\n}"},
		{"a comment about export without cgo", "func f", "package p\nfunc f() {}", "package p\n//export f\nfunc f() {}"},
	} {
		if printOf(t, "p.go", v.old, v.key) != printOf(t, "p.go", v.new, v.key) {
			t.Errorf("%s: different, want the same", v.what)
		}
	}
}

func TestFingerprint_Different(t *testing.T) {
	t.Parallel()
	const use = "\n\nfunc f() { template.HTMLEscapeString(\"a\") }"
	const unknown = "\n\nfunc f() {}"
	const cgo = "package p\n\nimport \"C\"\n\n"

	for _, v := range []versions{
		{"an alias and a type", "type A", "package p\ntype A = B", "package p\ntype A B"},
		{"a spread argument", "func f", "package p\nfunc f() { g(a...) }", "package p\nfunc f() { g(a) }"},
		{"a full slice", "func f", "package p\nfunc f() { _ = a[1:2:3] }", "package p\nfunc f() { _ = a[1:2] }"},
		{"a struct tag", "type T", "package p\ntype T struct{ A int `json:\"a\"` }", "package p\ntype T struct{ A int `json:\"b\"` }"},
		{"the direction of a channel", "var c", "package p\nvar c <-chan int", "package p\nvar c chan<- int"},
		{"an operator", "var a", "package p\nvar a = b + c", "package p\nvar a = b - c"},
		{"the receiver", "method T.M", "package p\nfunc (T) M() {}", "package p\nfunc (*T) M() {}"},

		{"another package with the same name", "func f", "package p\nimport \"text/template\"" + use, "package p\nimport \"html/template\"" + use},
		{"the same with a name of its own", "func f", "package p\nimport template \"fmt\"" + use, "package p\nimport template \"strings\"" + use},
		{"a name that hides a builtin", "func f", "package p\nfunc f() { _ = len(\"\") }", "package p\nimport len \"fmt\"\nfunc f() { _ = len(\"\") }"},
		{"another dot import", "func f", "package p\nimport . \"example.com/one\"\nfunc f() { G() }", "package p\nimport . \"example.com/two\"\nfunc f() { G() }"},
		{"an import with an unknown name", "func f", "package p\nimport \"example.com/go-a\"" + unknown, "package p\nimport \"example.com/go-b\"" + unknown},

		{"the constraint", "func f", "//go:build a\n\npackage p\nfunc f() {}", "//go:build go1.21\n\npackage p\nfunc f() {}"},
		{"a directive of a function", "func f", "package p\nfunc f() {}", "package p\n\n// f is slow.\n//\n//go:noinline\nfunc f() {}"},
		{"a directive of a type in a group", "type T", "package p\ntype (\n\tT int\n)", "package p\ntype (\n\t//go:notinheap\n\tT int\n)"},
		{"a pattern", "var a", "package p\n//go:embed a\nvar a string", "package p\n//go:embed b\nvar a string"},
		{"a pattern with a gap", "var a", "package p\n//go:embed a\n\n// a is a file.\nvar a string", "package p\n//go:embed b\n\n// a is a file.\nvar a string"},
		{"an exported function", "func f", cgo + "//export f\nfunc f() {}", cgo + "func f() {}"},

		{"iota of its own", "const B", "package p\nconst (\n\tA = \"x\"\n\tB = iota\n)", "package p\nconst (\n\tA = \"x\"\n\tX = \"y\"\n\tB = iota\n)"},
		{"a repeated iota", "const B", "package p\nconst (\n\tA = iota\n\tB\n)", "package p\nconst (\n\tA = iota\n\tX\n\tB\n)"},
		{"a repeated expression", "const B", "package p\nconst (\n\tA = 1\n\tB\n)", "package p\nconst (\n\tA = 2\n\tB\n)"},
		{"a repeated type", "const B", "package p\nconst (\n\tA int = 1\n\tB\n)", "package p\nconst (\n\tA uint = 1\n\tB\n)"},
	} {
		if printOf(t, "p.go", v.old, v.key) == printOf(t, "p.go", v.new, v.key) {
			t.Errorf("%s: the same, want different", v.what)
		}
	}

	const example = "package p\nfunc ExampleF() {\n\tf()\n\t// Output: "
	if printOf(t, "p_test.go", example+"a\n}", "func ExampleF") == printOf(t, "p_test.go", example+"b\n}", "func ExampleF") {
		t.Error("the output of an example: the same, want different")
	}
}

func TestReadSource(t *testing.T) {
	t.Parallel()
	file := readTestSource(t, "p.go", `// Package p is documented.

//go:build linux

//go:debug panicnil=1

package p

import (
	_ "embed"
	. "fmt"
	"gopkg.in/yaml.v3"
	named "strings"
)

//go:linkname local example.com/m.remote

const X, Y = 1, 2

type (
	T struct{}
	G[K any] struct{}
)

//go:generate stringer

var a, b = 1, 2

//go:noinline
func f() {}

func (t *T) M() {}
func (G[K]) M() {}
func init() {}
func init() {}
`)

	var keys, names []string
	for _, d := range file.decls {
		keys = append(keys, d.key)
		names = append(names, d.names...)
	}
	assertEqual(t, "keys", keys, []string{
		"const X, Y", "type T", "type G", "var a, b", "func f", "method T.M", "method G.M", "func init", "func init",
	})
	assertEqual(t, "names", names, []string{"X", "Y", "T", "G", "a", "b", "f", "T.M", "G.M", "init", "init"})
	var imports []string
	for _, imported := range file.imports {
		imports = append(imports, imported.name+" "+imported.path)
	}
	assertEqual(t, "imports", imports, []string{"_ embed", ". fmt", " gopkg.in/yaml.v3", "named strings"})
	assertEqual(t, "directives", file.directives, []string{"//go:debug panicnil=1", "//go:linkname local example.com/m.remote"})
	if file.name != "p.go" || file.pkgName != "p" || file.usesCgo {
		t.Errorf("name %q, package %q, uses cgo: %v", file.name, file.pkgName, file.usesCgo)
	}
	if f := file.decls[4]; f.line != 30 || f.column != 1 {
		t.Errorf("f is at %d:%d, want 30:1", f.line, f.column)
	}
	if !readTestSource(t, "c.go", "package p\nimport \"C\"\n").usesCgo {
		t.Error("the file uses cgo")
	}
}

func TestReadSource_Errors(t *testing.T) {
	t.Parallel()
	for _, src := range []string{"", "package p\nfunc f( {}\n", "<<<<<<< HEAD\npackage p\n"} {
		if _, err := readSource("p.go", []byte(src), knownNames); err == nil {
			t.Errorf("no error for %q", strings.TrimSpace(src))
		}
	}
}
