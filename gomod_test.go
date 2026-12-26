package selectivetesting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
)

const depsMod = `module example.com/m

go 1.26

require (
	example.com/one v1.1.0
	example.com/two v1.0.0
	example.com/unused v1.0.0 // indirect
)

replace (
	example.com/one => ./one
	example.com/two => ./two
	example.com/unused => ./unused
)
`

// depsModule has a package a that uses module one, and a package b that uses module two.
func depsModule(goMod string) map[string]string {
	const sum = "example.com/other v1.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n" +
		"example.com/other v1.0.0/go.mod h1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA=\n" +
		"example.com/one v1.1.0 h1:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCA=\n" +
		"example.com/one v1.1.0/go.mod h1:DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDA=\n"
	return map[string]string{
		"go.mod": goMod, "go.sum": sum,
		"a/a.go": "package a\n\nimport _ \"example.com/one/sub\"\n", "a/a_test.go": "package a" + emptyTest,
		"b/b.go": "package b\n\nimport _ \"example.com/two\"\n", "b/b_test.go": "package b" + emptyTest,
		"one/go.mod": "module example.com/one\n\ngo 1.26\n", "one/sub/sub.go": "package sub\n",
		"two/go.mod": "module example.com/two\n\ngo 1.26\n", "two/two.go": "package two\n",
		"unused/go.mod": "module example.com/unused\n\ngo 1.26\n",
	}
}

func TestCompareModuleFile(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, depsModule(depsMod))
	fa := loadModule(t, dir)
	sum, err := os.ReadFile(filepath.Join(dir, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}

	replaced := func(content, old, new string) []byte {
		if !strings.Contains(content, old) {
			t.Fatalf("%q is not in %q", old, content)
		}
		return []byte(strings.Replace(content, old, new, 1))
	}
	a, b := tempPkg+"/a.TestIt", tempPkg+"/b.TestIt"
	everything, nothing := []string{a, b}, []string{}
	for _, c := range []struct {
		what, file string
		old        []byte
		want       []string
	}{
		{"nothing", "go.mod", []byte(depsMod), nothing},
		{"the version of one", "go.mod", replaced(depsMod, "one v1.1.0", "one v1.0.0"), []string{a}},
		{"a new requirement", "go.mod", replaced(depsMod, "\texample.com/two v1.0.0\n", ""), []string{b}},
		{"a requirement that is gone", "go.mod", replaced(depsMod, "require (", "require (\n\texample.com/gone v1.0.0"), nothing},
		{"the version of an unused module", "go.mod", replaced(depsMod, "unused v1.0.0", "unused v0.9.0"), nothing},
		{"a comment", "go.mod", replaced(depsMod, "go 1.26", "// This is the version.\ngo 1.26 // or later"), nothing},
		{"indirect", "go.mod", replaced(depsMod, " // indirect", ""), nothing},
		{"the order", "go.mod", []byte(`module example.com/m
replace example.com/two => ./two
replace example.com/one => ./one
replace example.com/unused => ./unused
require example.com/unused v1.0.0
require example.com/two v1.0.0
require example.com/one v1.1.0
go 1.26
`), nothing},
		{"the line ends", "go.mod", []byte(strings.ReplaceAll(depsMod, "\n", "\r\n")), nothing},
		{"retract", "go.mod", []byte(depsMod + "\nretract v0.0.1\n"), nothing},

		{"the version of Go", "go.mod", replaced(depsMod, "go 1.26", "go 1.25"), everything},
		{"an old version of Go", "go.mod", replaced(depsMod, "go 1.26", "go 1.16"), everything},
		{"no version of Go", "go.mod", replaced(depsMod, "go 1.26\n", ""), everything},
		{"the toolchain", "go.mod", []byte(depsMod + "\ntoolchain go1.27.0\n"), everything},
		{"a setting", "go.mod", []byte(depsMod + "\ngodebug panicnil=1\n"), everything},
		{"the name of the module", "go.mod", replaced(depsMod, "module example.com/m", "module example.com/n"), everything},
		{"a replacement", "go.mod", replaced(depsMod, "one => ./one", "one => ../one"), everything},
		{"an excluded version", "go.mod", []byte(depsMod + "\nexclude example.com/one v1.2.0\n"), everything},
		{"a tool", "go.mod", []byte(depsMod + "\ntool example.com/one/cmd\n"), everything},
		{"a file that doesn't parse", "go.mod", []byte("<<<<<<< HEAD\n" + depsMod), everything},
		{"a new file", "go.mod", nil, everything},

		{"nothing in go.sum", "go.sum", sum, nothing},
		{"a new line in go.sum", "go.sum", replaced(string(sum), "example.com/other v1.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n", ""), nothing},
		{"a line that is gone", "go.sum", append([]byte("example.com/one v1.0.0 h1:X=\n"), sum...), nothing},
		{"another hash", "go.sum", replaced(string(sum), "h1:C", "h1:X"), []string{a}},
		{"another hash of go.mod", "go.sum", replaced(string(sum), "h1:D", "h1:X"), []string{a}},
		{"another hash of something unused", "go.sum", replaced(string(sum), "h1:A", "h1:X"), nothing},
		{"a new go.sum", "go.sum", nil, nothing},
		{"a go.sum that can't be read", "go.sum", append([]byte("<<<<<<< HEAD\n"), sum...), everything},

		{"modules.txt", "vendor/modules.txt", []byte("# example.com/one v1.0.0\n"), nothing},
		{"go.mod of another module", "one/go.mod", []byte("module example.com/one\n\ngo 1.25\n"), everything},
	} {
		changed := []changes.File{{Path: filepath.Join(dir, filepath.FromSlash(c.file)), Old: c.old, Origin: changes.Compared}}
		assertEqual(t, c.what, sortedIDs(fa.follow(fa.classify(changed))), c.want)
	}

	for _, name := range []string{"go.mod", "go.sum", "vendor/modules.txt"} {
		for _, origin := range []changes.Origin{changes.Listed, changes.Unreadable} {
			changed := []changes.File{{Path: filepath.Join(dir, filepath.FromSlash(name)), Origin: origin}}
			assertEqual(t, name+" without its old content", sortedIDs(fa.follow(fa.classify(changed))), everything)
		}
	}
}

// Versions of the workspace depend on all of its modules, and old modules don't list everything that they need.
func TestCompareModuleFile_Everything(t *testing.T) {
	t.Parallel()
	workspace, old := depsModule(depsMod), depsModule(depsMod)
	workspace["go.work"] = "go 1.26\n\nuse .\n"
	for name, content := range old {
		old[name] = strings.Replace(content, "go 1.26", "go 1.16", 1)
	}
	for name, files := range map[string]map[string]string{"workspace": workspace, "go 1.16": old} {
		dir := writeModule(t, files)
		fa := loadModule(t, dir)
		old := []byte(strings.Replace(files["go.mod"], "one v1.1.0", "one v1.0.0", 1))
		changed := []changes.File{{Path: filepath.Join(dir, "go.mod"), Old: old, Origin: changes.Compared}}
		assertEqual(t, name, sortedIDs(fa.follow(fa.classify(changed))), []string{tempPkg + "/a.TestIt", tempPkg + "/b.TestIt"})
	}
}
