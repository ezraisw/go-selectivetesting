package changes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/gittest"
)

func TestFromDiff(t *testing.T) {
	t.Parallel()
	const twenty = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14\n15\n16\n17\n18\n19\n20\n"
	for what, change := range map[string]func(r gittest.Repo){
		"changed": func(r gittest.Repo) {
			r.Write(map[string]string{"app/a.go": "new\n", "go.mod": "new\n", "data.txt": "new\n"})
		},
		"new": func(r gittest.Repo) {
			r.Write(map[string]string{"app/new.go": "new\n", "app/empty.go": "", "new.txt": "new\n"})
		},
		"deleted":  func(r gittest.Repo) { r.Write(map[string]string{"app/a.go": "DELETE", "data.txt": "DELETE"}) },
		"renamed":  func(r gittest.Repo) { r.Git("mv", "app/long.go", "other.go") },
		"replaced": func(r gittest.Repo) { r.Git("mv", "-f", "app/long.go", "app/a.go") },
		"renamed and changed": func(r gittest.Repo) {
			r.Git("mv", "app/long.go", "other.go")
			r.Write(map[string]string{"other.go": strings.Replace(twenty, "7\n", "x\n", 1)})
		},
		"special names": func(r gittest.Repo) { r.Write(map[string]string{"sp ace/é\".go": "new\n"}) },
		"another mode": func(r gittest.Repo) {
			for _, name := range []string{"app/a.go", "data.txt"} {
				if err := os.Chmod(filepath.Join(r.Dir, filepath.FromSlash(name)), 0o755); err != nil {
					r.T.Fatal(err)
				}
			}
		},
		"now a symlink": func(r gittest.Repo) {
			r.Write(map[string]string{"app/a.go": "DELETE"})
			if err := os.Symlink("long.go", filepath.Join(r.Dir, "app", "a.go")); err != nil {
				r.T.Skip(err)
			}
		},
		"submodule": func(r gittest.Repo) {
			sub := gittest.Repo{T: r.T, Dir: filepath.Join(r.Dir, "libs", "sub")}
			sub.Write(map[string]string{"s.go": "new\n"})
			sub.Commit("change")
		},
		"binary": func(r gittest.Repo) { r.Write(map[string]string{"pic.bin": "\x00\x02"}) },
		"other line ends": func(r gittest.Repo) {
			r.Git("config", "core.autocrlf", "true")
			r.Write(map[string]string{"app/long.go": strings.ReplaceAll(strings.Replace(twenty, "7\n", "x\n", 1), "\n", "\r\n")})
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			sub := gittest.New(t, map[string]string{"s.go": "old\n"})
			r := gittest.New(t, map[string]string{
				"app/a.go": "old\n", "app/long.go": twenty, "go.mod": "old go.mod\n", "data.txt": "old\n", "sp ace/é\".go": "old\n",
				"pic.bin": "\x00\x01",
			})
			r.Git("submodule", "-q", "add", sub.Dir, "libs/sub")
			r.Commit("submodule")
			change(r)
			r.Git("add", "-A") // The diff has no untracked files.

			want := since(r, "", "HEAD")
			for _, args := range [][]string{{}, {"--no-renames"}, {"-U0"}, {"--binary"}} {
				files, err := FromDiff(r.Diff(append(args, "HEAD")...), r.Dir)
				if err != nil {
					t.Errorf("%q: %v", args, err)
					continue
				}
				got := describe(t, r.Dir, files)
				for i := range got {
					got[i] = strings.ReplaceAll(got[i], "\r", "")
				}
				assertEqual(t, "changes from the diff", got, want)
			}
		})
	}
}

// With Git LFS, for example, a file on disk isn't what the diff shows. That only matters for the files that are compared.
func TestFromDiff_OtherContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "picture.png"), []byte("the real picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := FromDiff([]byte("diff --git a/picture.png b/picture.png\n--- a/picture.png\n+++ b/picture.png\n@@ -1 +1 @@\n-oid 1\n+oid 2\n"), dir)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "changes", describe(t, dir, files), []string{"picture.png: -"})
}

func TestFromDiff_Errors(t *testing.T) {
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
		if files, err := FromDiff([]byte(c.diff), dir); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v and error %v, want %q", c.what, files, err, c.want)
		}
	}
}

// Other tools can write absolute paths, and a file system can take "A.go" and "a.go" for the same file.
func TestFromDiff_Paths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	if err := os.WriteFile(path, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := FromDiff([]byte("--- /elsewhere/a.go\n+++ "+path+"\n@@ -1 +1 @@\n-old\n+new\n"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "absolute", describe(t, dir, files), []string{"a.go: old"})

	if err := os.Link(path, filepath.Join(dir, "A.go")); err != nil { // Under both names, like there.
		t.Skip(err)
	}
	files, err = FromDiff([]byte("diff --git a/A.go b/a.go\nsimilarity index 100%\nrename from A.go\nrename to a.go\n"), dir)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "upper and lower case", describe(t, dir, files), []string{"A.go: new", "a.go: -"})
}
