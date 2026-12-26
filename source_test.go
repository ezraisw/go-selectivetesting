package selectivetesting

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/gittest"
)

// If a diff only deletes files, nothing on disk can show that its paths start from another folder.
func TestDiff_OnlyDeletions(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		"app/go.mod":         "module " + tempPkg + "\n\ngo 1.26\n",
		"app/gone/gone.go":   "package gone\n",
		"app/p/p.go":         "package p\n",
		"app/p/init.go":      "package p\n\nfunc init() {}\n",
		"app/p/p_test.go":    "package p" + emptyTest,
		"app/q/q_test.go":    "package q" + emptyTest,
		"docs/one.txt":       "x",
		"docs/two.txt":       "x",
		"app/main_helper.go": "package main\n",
	})

	const note = "everything selected: the diff only deletes files, and nothing shows that its paths are right. They are relative to -relativepath"
	everything := []string{tempPkg + "/p.*", tempPkg + "/q.*"}
	for _, c := range []struct {
		what, deleted, base string
		tests, notes        []string
	}{
		{"right folder", "app/p/init.go", "", everything[:1], []string{}},
		{"too far down", "app/p/init.go", "app", everything, []string{note}},
		{"too far up", "app/main_helper.go", "..", everything, []string{note}},
		{"a whole folder", "app/gone/gone.go", "", everything, []string{note}}, // It looks the same as the wrong folder.
		{"outside of the module", "docs/one.txt", "", []string{}, []string{}},
	} {
		r.Write(map[string]string{c.deleted: "DELETE"})
		folder := filepath.Dir(c.deleted)
		os.Remove(filepath.Join(r.Dir, folder)) // git doesn't keep an empty folder either.
		fa := NewFileAnalyzer(tempPkg, nil, WithModuleDir(filepath.Join(r.Dir, "app")), WithDiff(r.Diff(), filepath.Join(r.Dir, c.base)))
		if err := fa.Load(); err != nil {
			t.Fatal(err)
		}
		assertEqual(t, "tests, "+c.what, determined(fa), c.tests)
		assertEqual(t, "notes, "+c.what, append([]string{}, fa.Notes()...), c.notes)
		r.Git("checkout", "-q", ".")
	}
}

func TestDiff(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		"app/go.mod":      "module " + tempPkg + "\n\ngo 1.26\n",
		"app/p/p.go":      "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 2 }\n",
		"app/p/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) { One() }\n\nfunc TestTwo(t *testing.T) { Two() }\n",
	})

	r.Write(map[string]string{"app/p/p.go": "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 3 }\n"})
	diff := r.Diff()
	load := func(files []string, options ...Option) (*FileAnalyzer, error) {
		fa := NewFileAnalyzer(tempPkg, files, append([]Option{WithModuleDir(filepath.Join(r.Dir, "app"))}, options...)...)
		return fa, fa.Load()
	}

	fa, err := load(nil, WithDiff(diff, r.Dir))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // It can be asked again, also after loading again.
		assertEqual(t, "tests", determined(fa), []string{tempPkg + "/p.TestTwo"})
		assertEqual(t, "notes", append([]string{}, fa.Notes()...), []string{})
		if err := fa.Load(); err != nil {
			t.Fatal(err)
		}
	}

	for _, empty := range [][]byte{nil, []byte("\n")} {
		fa, err := load(nil, WithDiff(empty, r.Dir))
		if err != nil {
			t.Fatal(err)
		}
		assertEqual(t, "tests of an empty diff", determined(fa), []string{})
		assertEqual(t, "notes of an empty diff", fa.Notes(), []string{"the diff is empty, so nothing is selected. Check the command that wrote it"})
	}

	const want = "use only one of WithSince, WithDiff and a list of files"
	for what, c := range map[string]struct {
		files   []string
		options []Option
	}{
		"a list and WithSince":     {[]string{"a.go"}, []Option{WithSince("HEAD")}},
		"a list and WithDiff":      {[]string{"a.go"}, []Option{WithDiff(diff, r.Dir)}},
		"WithSince and WithDiff":   {nil, []Option{WithSince("HEAD"), WithDiff(diff, r.Dir)}},
		"WithSince and empty diff": {nil, []Option{WithSince("HEAD"), WithDiff(nil, r.Dir)}},
	} {
		if _, err := load(c.files, c.options...); err == nil || err.Error() != want {
			t.Errorf("%s: error %v, want %q", what, err, want)
		}
	}
}
