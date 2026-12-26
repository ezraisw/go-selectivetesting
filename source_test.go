package selectivetesting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangesFromDiff(t *testing.T) {
	t.Parallel()
	const twenty = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14\n15\n16\n17\n18\n19\n20\n"
	for what, change := range map[string]func(r repo){
		"changed": func(r repo) { r.write(map[string]string{"app/a.go": "new\n", "go.mod": "new\n", "data.txt": "new\n"}) },
		"new": func(r repo) {
			r.write(map[string]string{"app/new.go": "new\n", "app/empty.go": "", "new.txt": "new\n"})
		},
		"deleted":  func(r repo) { r.write(map[string]string{"app/a.go": "DELETE", "data.txt": "DELETE"}) },
		"renamed":  func(r repo) { r.git("mv", "app/long.go", "other.go") },
		"replaced": func(r repo) { r.git("mv", "-f", "app/long.go", "app/a.go") },
		"renamed and changed": func(r repo) {
			r.git("mv", "app/long.go", "other.go")
			r.write(map[string]string{"other.go": strings.Replace(twenty, "7\n", "x\n", 1)})
		},
		"special names": func(r repo) { r.write(map[string]string{"sp ace/é\".go": "new\n"}) },
		"another mode": func(r repo) {
			for _, name := range []string{"app/a.go", "data.txt"} {
				if err := os.Chmod(filepath.Join(r.dir, filepath.FromSlash(name)), 0o755); err != nil {
					r.t.Fatal(err)
				}
			}
		},
		"now a symlink": func(r repo) {
			r.write(map[string]string{"app/a.go": "DELETE"})
			if err := os.Symlink("long.go", filepath.Join(r.dir, "app", "a.go")); err != nil {
				r.t.Skip(err)
			}
		},
		"submodule": func(r repo) {
			sub := repo{r.t, filepath.Join(r.dir, "libs", "sub")}
			sub.write(map[string]string{"s.go": "new\n"})
			sub.commit("change")
		},
		"binary": func(r repo) { r.write(map[string]string{"pic.bin": "\x00\x02"}) },
		"other line ends": func(r repo) {
			r.git("config", "core.autocrlf", "true")
			r.write(map[string]string{"app/long.go": strings.ReplaceAll(strings.Replace(twenty, "7\n", "x\n", 1), "\n", "\r\n")})
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			sub := newRepo(t, map[string]string{"s.go": "old\n"})
			r := newRepo(t, map[string]string{
				"app/a.go": "old\n", "app/long.go": twenty, "go.mod": "old go.mod\n", "data.txt": "old\n", "sp ace/é\".go": "old\n",
				"pic.bin": "\x00\x01",
			})
			r.git("submodule", "-q", "add", sub.dir, "libs/sub")
			r.commit("submodule")
			change(r)
			r.git("add", "-A") // The diff has no untracked files.

			want := r.changesSince("", "HEAD")
			for _, args := range [][]string{{}, {"--no-renames"}, {"-U0"}, {"--binary"}} {
				files, err := changesFromDiff(r.diff(append(args, "HEAD")...), r.dir)
				if err != nil {
					t.Errorf("%q: %v", args, err)
					continue
				}
				got := r.describe(files)
				for i := range got {
					got[i] = strings.ReplaceAll(got[i], "\r", "")
				}
				assertEqual(t, "changes from the diff", got, want)
			}
		})
	}
}

// With Git LFS, for example, a file on disk isn't what the diff shows. That only matters for the files that are compared.
func TestChangesFromDiff_OtherContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "picture.png"), []byte("the real picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := changesFromDiff([]byte("diff --git a/picture.png b/picture.png\n--- a/picture.png\n+++ b/picture.png\n@@ -1 +1 @@\n-oid 1\n+oid 2\n"), dir)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "changes", repo{t, dir}.describe(files), []string{"picture.png: -"})
}

func TestChangesFromDiff_Errors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, content := range map[string]string{"a.go": "1\n2\n", "still.go": "x\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ what, diff, want string }{
		{"another version", "--- a.go\n+++ a.go\n@@ -1,2 +1,2 @@\n 1\n-x\n+3\n", `the diff doesn't match a.go: line 2 is "2", but the diff has "3"`},
		{"a missing file", "diff --git a/app/b.go b/app/b.go\n--- a/app/b.go\n+++ b/app/b.go\n@@ -1 +1 @@\n-1\n+2\n",
			"the diff doesn't match: app/b.go doesn't exist. The paths of a diff are relative to -relativepath"},
		{"a file that is still there", "diff --git a/still.go b/still.go\ndeleted file mode 100644\n--- a/still.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n",
			"the diff deletes still.go, but it still exists"},
		{"a renamed file that is still there", "diff --git a/still.go b/a.go\nsimilarity index 100%\nrename from still.go\nrename to a.go\n",
			"the diff deletes still.go, but it still exists"},
		{"no diff", "Usage:", "there is no diff in the input"},
	} {
		if files, err := changesFromDiff([]byte(c.diff), dir); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v and error %v, want %q", c.what, files, err, c.want)
		}
	}
}

// Other tools can write absolute paths, and a file system can take "A.go" and "a.go" for the same file.
func TestChangesFromDiff_Paths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	if err := os.WriteFile(path, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := changesFromDiff([]byte("--- /elsewhere/a.go\n+++ "+path+"\n@@ -1 +1 @@\n-old\n+new\n"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "absolute", repo{t, dir}.describe(files), []string{"a.go: old"})

	if err := os.Link(path, filepath.Join(dir, "A.go")); err != nil { // Under both names, like there.
		t.Skip(err)
	}
	files, err = changesFromDiff([]byte("diff --git a/A.go b/a.go\nsimilarity index 100%\nrename from A.go\nrename to a.go\n"), dir)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "upper and lower case", repo{t, dir}.describe(files), []string{"A.go: new", "a.go: -"})
}

// If a diff only deletes files, nothing on disk can show that its paths start from another folder.
func TestDiff_OnlyDeletions(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{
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
		r.write(map[string]string{c.deleted: "DELETE"})
		folder := filepath.Dir(c.deleted)
		os.Remove(filepath.Join(r.dir, folder)) // git doesn't keep an empty folder either.
		fa := NewFileAnalyzer(tempPkg, nil, WithModuleDir(filepath.Join(r.dir, "app")), WithDiff(r.diff(), filepath.Join(r.dir, c.base)))
		if err := fa.Load(); err != nil {
			t.Fatal(err)
		}
		assertEqual(t, "tests, "+c.what, determined(fa), c.tests)
		assertEqual(t, "notes, "+c.what, append([]string{}, fa.Notes()...), c.notes)
		r.git("checkout", "-q", ".")
	}
}

func TestDiff(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{
		"app/go.mod":      "module " + tempPkg + "\n\ngo 1.26\n",
		"app/p/p.go":      "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 2 }\n",
		"app/p/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) { One() }\n\nfunc TestTwo(t *testing.T) { Two() }\n",
	})
	r.write(map[string]string{"app/p/p.go": "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 3 }\n"})
	diff := r.diff()
	load := func(files []string, options ...Option) (*FileAnalyzer, error) {
		fa := NewFileAnalyzer(tempPkg, files, append([]Option{WithModuleDir(filepath.Join(r.dir, "app"))}, options...)...)
		return fa, fa.Load()
	}

	fa, err := load(nil, WithDiff(diff, r.dir))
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
		fa, err := load(nil, WithDiff(empty, r.dir))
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
		"a list and WithDiff":      {[]string{"a.go"}, []Option{WithDiff(diff, r.dir)}},
		"WithSince and WithDiff":   {nil, []Option{WithSince("HEAD"), WithDiff(diff, r.dir)}},
		"WithSince and empty diff": {nil, []Option{WithSince("HEAD"), WithDiff(nil, r.dir)}},
	} {
		if _, err := load(c.files, c.options...); err == nil || err.Error() != want {
			t.Errorf("%s: error %v, want %q", what, err, want)
		}
	}
}
