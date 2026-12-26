package selectivetesting

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/gittest"
	"github.com/ezraisw/go-selectivetesting/internal/util"
)

func unchangedNote(ref string) string {
	return fmt.Sprintf("nothing changed since the last commit that %q and HEAD have in common", ref)
}

func hiddenNote(files string) string {
	return "git doesn't show changes of files that the build or a test uses, so they count as changed on every run: " + files +
		`. If they can't change without another file, add them to "ignore".`
}

func exemptNote(files string) string {
	return `git doesn't show changes of files that the build or a test uses, and "ignore" says that they don't matter: ` + files
}

// since loads a module of the repository, and returns the tests that are selected and the notes.
func since(r gittest.Repo, folder string, options ...Option) ([]string, []string) {
	r.T.Helper()
	fa := NewFileAnalyzer(tempPkg, nil, slices.Concat([]Option{WithModuleDir(filepath.Join(r.Dir, folder)), WithSince("HEAD")}, options)...)
	if err := fa.Load(); err != nil {
		r.T.Fatal(err)
	}
	return determined(fa), fa.Notes()
}

// determined returns the tests of DetermineTests as "path.Test", sorted.
func determined(fa *FileAnalyzer) []string {
	tests, _ := fa.DetermineTests()
	names := []string{}
	for pkg, tested := range tests {
		for name := range tested.Names {
			names = append(names, pkg+"."+name)
		}
	}
	slices.Sort(names)
	return names
}

func TestSince(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		"app/go.mod":      "module " + tempPkg + "\n\ngo 1.26\n",
		"app/p/p.go":      "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 2 }\n",
		"app/p/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) { One() }\n\nfunc TestTwo(t *testing.T) { Two() }\n",
	})

	tests, notes := since(r, "app")
	assertEqual(t, "without a change", append(tests, notes...), []string{unchangedNote("HEAD")})
	// The pattern "all" has the standard library in it. It isn't in the repository, but it can't change either. All of it
	// takes long to load.
	tests, notes = since(r, "app", WithPatterns("./...", "errors"))
	assertEqual(t, "without a change, with the standard library", append(tests, notes...), []string{unchangedNote("HEAD")})

	r.Write(map[string]string{"app/p/p.go": "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 3 }\n"})
	tests, _ = since(r, "app")
	assertEqual(t, "after a change", tests, []string{tempPkg + "/p.TestTwo"})

	// With all tests, it doesn't matter what changed.
	tests, _ = since(r, "app", WithTestAll(true), WithSince("unknown"))
	assertEqual(t, "with all tests", tests, []string{tempPkg + "/p.*"})

	err := NewFileAnalyzer(tempPkg, []string{"p.go"}, WithModuleDir(filepath.Join(r.Dir, "app")), WithSince("HEAD")).Load()
	if want := "use only one of WithSince, WithDiff and a list of files"; err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
	if err := NewFileAnalyzer(tempPkg, nil, WithModuleDir(filepath.Join(r.Dir, "app")), WithSince("unknown")).Load(); err == nil {
		t.Error("no error for an unknown ref")
	}
}

// What the build uses but git can't compare counts as changed on every run.
func TestSince_NotComparable(t *testing.T) {
	t.Parallel()
	sub := gittest.New(t, map[string]string{
		".gitignore": "gen.go\n", "go.mod": "module example.com/sub\n\ngo 1.26\n", "s/s.go": "package s\n", "t/t.go": "package t\n",
	})

	outside := gittest.New(t, map[string]string{"go.mod": "module example.com/outside\n\ngo 1.26\n", "o.go": "package outside\n"})
	r := gittest.New(t, map[string]string{
		".gitignore": "gen*.go\n*.bin\ngo.work\nunused.txt\n",
		"app/go.mod": fmt.Sprintf("module %s\n\ngo 1.26\n\nrequire (\n\texample.com/outside v0.0.0\n\texample.com/sub v0.0.0\n)\n\n"+
			"replace (\n\texample.com/outside => %s\n\texample.com/sub => ./sub\n)\n", tempPkg, filepath.ToSlash(outside.Dir)),
		"app/gen/plain.go":      "package gen\n",
		"app/gen/g_test.go":     "package gen" + emptyTest,
		"app/usesgen/u.go":      "package usesgen\n\nimport _ \"example.com/m/gen\"\n",
		"app/usesgen/u_test.go": "package usesgen" + emptyTest,
		"app/embeds/e.go":       "package embeds\n\nimport _ \"embed\"\n\n//go:embed data.bin\nvar data string\n\nfunc Data() string { return data }\n",
		"app/embeds/e_test.go":  "package embeds\n\nimport \"testing\"\n\nfunc TestData(t *testing.T) { Data() }\n\nfunc TestOther(t *testing.T) {}\n",
		"app/insub/i.go":        "package insub\n\nimport _ \"example.com/sub/s\"\n",
		"app/insub/i_test.go":   "package insub" + emptyTest,
		"app/intsub/i.go":       "package intsub\n\nimport _ \"example.com/sub/t\"\n",
		"app/intsub/i_test.go":  "package intsub" + emptyTest,
		"app/out/o.go":          "package out\n\nimport _ \"example.com/outside\"\n",
		"app/out/o_test.go":     "package out" + emptyTest,
		"app/plain/p.go":        "package plain\n",
		"app/plain/p_test.go":   "package plain" + emptyTest,
	})

	r.Git("submodule", "-q", "add", sub.Dir, "app/sub")
	r.Commit("submodule")
	r.Write(map[string]string{
		"app/gen/gen.go":         "package gen\n",
		"app/gen/gen_other.go":   "//go:build other\n\npackage gen\n",
		"app/plain/gen_other.go": "//go:build other\n\npackage plain\n",
		"app/plain/unused.txt":   "x",
		"app/embeds/data.bin":    "x",
		"app/sub/s/gen.go":       "package s\n",
	})

	outRel := util.RelativeTo(filepath.Join(r.Dir, "app"), outside.Dir)
	outsideNote := outRel + ` is outside of the git repository, so it counts as changed on every run. If it can't change, add "` + outRel + `/..." to "ignore".`
	gen := []string{tempPkg + "/gen.*", tempPkg + "/usesgen.*"}
	for _, c := range []struct {
		what   string
		ignore []string
		tests  []string
		notes  []string
	}{
		{"without the setting", nil,
			slices.Concat([]string{tempPkg + "/embeds.TestData"}, gen[:1], []string{tempPkg + "/insub.*", tempPkg + "/out.*"}, gen[1:]),
			[]string{outsideNote, hiddenNote("embeds/data.bin and 2 more")}},
		{"ignoring code", []string{"gen/gen.go", "sub/..."},
			[]string{tempPkg + "/embeds.TestData", tempPkg + "/out.*"},
			[]string{outsideNote, exemptNote("gen/gen.go and 1 more"), hiddenNote("embeds/data.bin")}},
		{"ignoring the other module", []string{"*.bin", outRel + "/..."},
			slices.Concat(gen[:1], []string{tempPkg + "/insub.*"}, gen[1:]),
			[]string{exemptNote("embeds/data.bin"), hiddenNote("gen/gen.go and 1 more")}},
		{"ignoring everything", []string{"*.bin", "gen*.go", outRel + "/..."}, []string{},
			[]string{exemptNote("embeds/data.bin and 2 more")}},
	} {
		tests, notes := since(r, "app", WithIgnore(c.ignore...))
		assertEqual(t, "tests "+c.what, tests, c.tests)
		assertEqual(t, "notes "+c.what, notes, append(c.notes, unchangedNote("HEAD")))
	}
}

// git ignores files that tests read, too.
func TestSince_IgnoredData(t *testing.T) {
	t.Parallel()
	other := gittest.New(t, map[string]string{"x.txt": "x"})
	r := gittest.New(t, map[string]string{
		".gitignore":                "golden.txt\nout/\n*.sql\n.DS_Store\nclone/\n",
		"app/go.mod":                "module " + tempPkg + "\n\ngo 1.26\n",
		"app/data/d_test.go":        "package data" + emptyTest,
		"app/data/testdata/in.txt":  "tracked",
		"app/plain/p.go":            "package plain\n",
		"app/plain/p_test.go":       "package plain" + emptyTest,
		"app/usage/u.go":            "package usage\n\nfunc Query() {}\n",
		"app/usage/u_test.go":       "package usage\n\nimport \"testing\"\n\nfunc TestQuery(t *testing.T) { Query() }\n\nfunc TestOther(t *testing.T) {}\n",
		"app/unused/testdata/x.txt": "x",
	})

	usage := WithMiscUsages(MiscUsage{Regexp: regexp.MustCompile(`/sql/.+\.sql$`), UsedBy: []MiscUser{{PkgPath: tempPkg + "/usage", ObjNames: []string{"Query"}}}})
	tests, notes := since(r, "app", usage)
	assertEqual(t, "without ignored files", append(tests, notes...), []string{unchangedNote("HEAD")})

	r.Write(map[string]string{
		"app/data/testdata/golden.txt": "x", "app/data/testdata/deep/golden.txt": "x", "app/plain/testdata/out/result.txt": "x",
		"app/plain/golden.txt": "x", "app/sql/q.sql": "x", "app/.DS_Store": "x",
	})
	data, plain, query := tempPkg+"/data.*", tempPkg+"/plain.*", tempPkg+"/usage.TestQuery"
	tests, notes = since(r, "app", usage)
	assertEqual(t, "tests", tests, []string{data, plain, query})
	assertEqual(t, "notes", notes, []string{hiddenNote("data/testdata/deep/golden.txt and 3 more"), unchangedNote("HEAD")})

	tests, notes = since(r, "app", usage, WithIgnore("golden.txt", "sql/..."))
	assertEqual(t, "tests with ignore", tests, []string{plain})
	assertEqual(t, "notes with ignore", notes, []string{
		exemptNote("data/testdata/deep/golden.txt and 2 more"), hiddenNote("plain/testdata/out/result.txt"), unchangedNote("HEAD"),
	})

	// A clone in the test data has a repository of its own.
	r.Git("clone", "-q", other.Dir, "app/data/testdata/clone")
	tests, _ = since(r, "app", usage, WithIgnore("golden.txt", "sql/...", "result.txt"))
	assertEqual(t, "tests with a clone", tests, []string{data})
}

// The index can have a submodule in a folder that has no repository of its own. git shows no change in there.
func TestSince_SubmoduleWithoutRepository(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		"app/go.mod": "module " + tempPkg + "\n\ngo 1.26\n",
		"app/a/a.go": "package a\n\nimport _ \"example.com/m/extra/e\"\n", "app/a/a_test.go": "package a" + emptyTest,
		"app/b/b.go": "package b\n", "app/b/b_test.go": "package b" + emptyTest,
	})

	r.Git("update-index", "--add", "--cacheinfo", "160000,"+r.Git("rev-parse", "HEAD")+",app/extra")
	r.Git("commit", "-q", "-m", "submodule")
	r.Write(map[string]string{"app/extra/e/e.go": "package e\n", "app/extra/t/testdata/x.txt": "x", "app/extra/t/t_test.go": "package t" + emptyTest})
	tests, notes := since(r, "app")
	assertEqual(t, "tests", tests, []string{tempPkg + "/a.*", tempPkg + "/extra/t.*"})
	assertEqual(t, "notes", notes, []string{hiddenNote("extra/e/e.go and 2 more"), unchangedNote("HEAD")})
}

// The advice for unknown files doesn't help with a folder that has packages.
func TestSince_ChangedSubmodule(t *testing.T) {
	t.Parallel()
	sub := gittest.New(t, map[string]string{"s/s.go": "package s\n"})
	r := gittest.New(t, map[string]string{"go.mod": "module " + tempPkg + "\n\ngo 1.26\n", "p/p.go": "package p\n", "p/p_test.go": "package p" + emptyTest})
	r.Git("submodule", "-q", "add", sub.Dir, "libs/sub")
	r.Commit("submodule")
	r.Write(map[string]string{"libs/sub/s/new.go": "package s\n"})
	tests, notes := since(r, "")
	assertEqual(t, "tests", tests, []string{tempPkg + "/p.*"})
	assertEqual(t, "notes", notes, []string{"everything selected: libs/sub changed, a folder with packages. git lists a submodule this way"})
}

// The patterns of miscUsages contain the path as the user sees it, and git the one without symlinks.
func TestSince_ThroughSymlink(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		"app/go.mod":         "module " + tempPkg + "\n\ngo 1.26\n",
		"app/p/p_test.go":    "package p" + emptyTest,
		"app/q/q_test.go":    "package q" + emptyTest,
		"app/p/testdata/x.x": "old",
	})

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(r.Dir, link); err != nil {
		t.Skip(err)
	}
	r.Write(map[string]string{"app/p/testdata/x.x": "new"})
	usage := WithMiscUsages(MiscUsage{
		Regexp: regexp.MustCompile("^" + regexp.QuoteMeta(filepath.Join(link, "app")) + "/p/testdata/"),
		UsedBy: []MiscUser{{PkgPath: tempPkg + "/q", All: true}},
	})
	tests, _ := since(gittest.Repo{T: t, Dir: link}, "app", usage)
	assertEqual(t, "tests", tests, []string{tempPkg + "/p.*", tempPkg + "/q.*"})
}

// A go.work is personal in most projects. It would select everything on every run.
func TestSince_Workspace(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/go.mod": "module " + tempPkg + "\n\ngo 1.26\n", "app/p/p.go": "package p\n", "app/p/p_test.go": "package p" + emptyTest,
	}
	ignored := gittest.New(t, files)
	ignored.Write(map[string]string{".gitignore": "go.work\n"})
	ignored.Commit("ignore")
	ignored.Write(map[string]string{"go.work": "go 1.26\n\nuse ./app\n"})
	tests, notes := since(ignored, "app")
	assertEqual(t, "tests", tests, []string{})
	assertEqual(t, "notes", notes, []string{"git doesn't show changes of ../go.work. If it changed, run all tests.", unchangedNote("HEAD")})

	tracked := gittest.New(t, files)
	tracked.Write(map[string]string{"go.work": "go 1.26\n\nuse ./app\n"})
	tests, _ = since(tracked, "app")
	assertEqual(t, "tests with a new go.work", tests, []string{tempPkg + "/p.*"})
	tracked.Commit("workspace")
	tests, notes = since(tracked, "app")
	assertEqual(t, "with a tracked go.work", append(tests, notes...), []string{unchangedNote("HEAD")})
}
