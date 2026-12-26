package changes

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/gittest"
)

func TestMain(m *testing.M) {
	gittest.IgnoreUserConfig()
	os.Exit(m.Run())
}

func assertEqual(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

// describe returns the changed files as "path: old content", sorted. "-" means that a file didn't exist, or that the old
// content doesn't matter.
func describe(t *testing.T, dir string, files []File) []string {
	t.Helper()
	lines := []string{}
	for _, file := range files {
		rel, err := filepath.Rel(dir, file.Path)
		if err != nil {
			t.Fatal(err)
		}
		line := filepath.ToSlash(rel) + ": "
		switch {
		case file.Origin == Unreadable:
			line += "unreadable"
		case file.Origin == Listed:
			line += "listed"
		case file.Old == nil:
			line += "-"
		default:
			line += strings.TrimSpace(string(file.Old))
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

// since describes the changes that Since finds from a folder of the repository.
func since(r gittest.Repo, folder, ref string) []string {
	r.T.Helper()
	_, files, err := Since(filepath.Join(r.Dir, folder), ref)
	if err != nil {
		r.T.Fatal(err)
	}
	return describe(r.T, r.Dir, files)
}

func TestSince(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		".gitignore":        "ignored.go\n",
		"app/committed.go":  "old committed",
		"app/staged.go":     "old staged",
		"app/changed.go":    "old changed",
		"app/deleted.go":    "old deleted",
		"app/before.go":     "old name",
		"app/mode.go":       "old mode",
		"app/mode.sh":       "old mode",
		"app/link.go":       "old link",
		"app/uncached.go":   "old uncached",
		"app/same.go":       "same",
		"app/sp ace/é\".go": "old special",
		"app/data.txt":      "old data",
		"lib/lib.go":        "old lib",
		"go.mod":            "old go.mod",
		"go.sum":            "old go.sum",
	})

	r.Git("checkout", "-q", "-b", "feature")
	r.Write(map[string]string{"app/committed.go": "new", "app/added.go": "new"})
	r.Commit("change")

	// The other branch goes on. That is no change of this one.
	r.Git("checkout", "-q", "main")
	r.Write(map[string]string{"app/same.go": "changed on main", "app/onmain.go": "new", "app/changed.go": "changed on main"})
	r.Commit("main")
	r.Git("tag", "later")
	r.Git("checkout", "-q", "feature")

	r.Write(map[string]string{
		"app/staged.go": "new", "app/changed.go": "new", "app/deleted.go": "DELETE", "app/before.go": "DELETE",
		"app/after.go": "old name", "app/ignored.go": "new", "app/sp ace/é\".go": "new", "app/data.txt": "new", "lib/lib.go": "new",
		"lib/untracked.go": "new", "go.mod": "new", "go.sum": "new", "app/link.go": "DELETE", "app/new line\n.go": "new",
	})
	if err := os.Symlink("same.go", filepath.Join(r.Dir, "app", "link.go")); err != nil {
		t.Skip(err)
	}
	r.Git("add", "app/staged.go")
	r.Git("rm", "-q", "--cached", "app/uncached.go")
	for _, name := range []string{"mode.go", "mode.sh"} {
		if err := os.Chmod(filepath.Join(r.Dir, "app", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"app/added.go: -",
		"app/after.go: -",
		"app/before.go: old name",
		"app/changed.go: old changed",
		"app/committed.go: old committed",
		"app/data.txt: -",
		"app/deleted.go: old deleted",
		"app/link.go: unreadable",
		"app/mode.go: old mode",
		"app/mode.sh: -",
		"app/new line\n.go: -",
		"app/sp ace/é\".go: old special",
		"app/staged.go: old staged",
		"app/uncached.go: old uncached", // Like mode.go, with the same content as before. Comparing them selects nothing.
		"go.mod: old go.mod",
		"go.sum: old go.sum",
		"lib/lib.go: old lib",
		"lib/untracked.go: -",
	}
	for _, folder := range []string{"", "app"} {
		for _, ref := range []string{"main", "later", "main~1"} {
			assertEqual(t, "changes since "+ref+" in "+folder, since(r, folder, ref), want)
		}
	}

	r.Git("add", "-A")
	r.Git("commit", "-q", "-m", "everything")
	want = slices.DeleteFunc(want, func(line string) bool { return line == "app/uncached.go: old uncached" })
	assertEqual(t, "after committing", since(r, "", "main"), want)
	assertEqual(t, "since the last commit", since(r, "", "HEAD"), []string{})
}

// Settings of the user must not hide a change.
func TestSince_UserConfig(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{
		"app/a.go": "old a\n", "app/same.go": "same\n", "lib/b.go": "old b\n", "app/assumed.go": "old assumed\n",
		"app/skipped.go": "old skipped\n", "app/untouched.go": "same\n", "app/gone.go": "gone\n", "app/data.txt": "old data\n",
		"app/assumedgone.go": "old gone\n",
	})

	other := gittest.New(t, map[string]string{"sub.go": "old sub\n"})
	r.Git("submodule", "-q", "add", other.Dir, "sub")
	r.Commit("submodule")
	for key, value := range map[string]string{
		"diff.relative": "true", "diff.ignoreSubmodules": "all", "diff.noprefix": "true", "diff.renames": "copies",
		"color.ui": "always", "core.quotePath": "true", "core.autocrlf": "true", "diff.external": "false",
		"status.showUntrackedFiles": "no", "diff.submodule": "log", "submodule.sub.ignore": "all",
	} {
		r.Git("config", key, value)
	}

	r.Write(map[string]string{
		"app/a.go": "new a\r\n", "lib/b.go": "new b\r\n", "app/assumed.go": "new\r\n", "app/skipped.go": "new\r\n",
		"app/untouched.go": "same\r\n", "app/data.txt": "new\r\n", "sub/untracked.go": "new\n", "app/new.go": "new\r\n",
		"app/gone.go": "DELETE", "app/assumedgone.go": "DELETE",
	})
	for flag, names := range map[string][]string{
		"--assume-unchanged": {"app/assumed.go", "app/untouched.go", "app/assumedgone.go"},
		"--skip-worktree":    {"app/skipped.go", "app/gone.go", "app/data.txt"},
	} {
		r.Git(append([]string{"update-index", flag}, names...)...)
	}
	assertEqual(t, "changes", since(r, "app", "HEAD"), []string{
		"app/a.go: old a", "app/assumed.go: old assumed", "app/assumedgone.go: old gone", "app/data.txt: -", "app/new.go: -", "app/skipped.go: old skipped",
		"lib/b.go: old b", "sub: unreadable",
	})
}

func TestSince_Submodule(t *testing.T) {
	t.Parallel()
	for what, change := range map[string]func(sub gittest.Repo){
		"another commit": func(sub gittest.Repo) {
			sub.Write(map[string]string{"sub.go": "new"})
			sub.Commit("change")
		},
		"a changed file":   func(sub gittest.Repo) { sub.Write(map[string]string{"sub.go": "new"}) },
		"an untracked one": func(sub gittest.Repo) { sub.Write(map[string]string{"new.go": "new"}) },
		"an untracked one that a setting hides": func(sub gittest.Repo) {
			sub.Git("config", "status.showUntrackedFiles", "no")
			sub.Write(map[string]string{"new.go": "new"})
		},
		"a file that git doesn't check": func(sub gittest.Repo) {
			sub.Git("update-index", "--assume-unchanged", "sub.go")
			sub.Write(map[string]string{"sub.go": "new"})
		},
		"a file in its own submodule, which a setting hides": func(sub gittest.Repo) {
			sub.Git("config", "submodule.inner.ignore", "all")
			gittest.Repo{T: t, Dir: filepath.Join(sub.Dir, "inner")}.Write(map[string]string{"inner.go": "new"})
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			inner := gittest.New(t, map[string]string{"inner.go": "old"})
			other := gittest.New(t, map[string]string{"sub.go": "old"})
			other.Git("submodule", "-q", "add", inner.Dir, "inner")
			other.Commit("submodule")
			r := gittest.New(t, map[string]string{"a.go": "a"})
			r.Git("submodule", "-q", "add", other.Dir, "libs/sub")
			r.Git("submodule", "-q", "update", "--init", "--recursive")
			r.Commit("submodule")
			assertEqual(t, "without a change", since(r, "", "HEAD"), []string{})
			change(gittest.Repo{T: t, Dir: filepath.Join(r.Dir, "libs", "sub")})
			assertEqual(t, "changes", since(r, "", "HEAD"), []string{"libs/sub: unreadable"})
		})
	}
}

func TestSince_Errors(t *testing.T) {
	t.Parallel()
	r := gittest.New(t, map[string]string{"a.go": "a"})
	r.Git("checkout", "-q", "--orphan", "unrelated")
	r.Commit("unrelated")
	r.Git("checkout", "-q", "main")
	r.Write(map[string]string{"a.go": "b"})
	r.Commit("second")

	// Only the last commit, as actions/checkout does it, and one of another branch.
	shallow := gittest.Repo{T: t, Dir: t.TempDir()}
	shallow.Git("clone", "-q", "--depth", "1", "--no-single-branch", "file://"+r.Dir, ".")

	// Without the old contents, and without a way to get them.
	origin := gittest.New(t, map[string]string{"p.go": "old"})
	origin.Write(map[string]string{"p.go": "new"})
	origin.Commit("second")
	origin.Git("config", "uploadpack.allowFilter", "true")
	partial := gittest.Repo{T: t, Dir: t.TempDir()}
	partial.Git("clone", "-q", "--filter=blob:none", "file://"+origin.Dir, ".")
	if err := os.Rename(origin.Dir, origin.Dir+"-gone"); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ what, dir, ref, want string }{
		{"no repository", t.TempDir(), "main", "-since needs a git repository: "},
		{"unknown ref", r.Dir, "origin/main", `git doesn't know "origin/main". If it is a branch of a remote, fetch it first`},
		{"option as ref", r.Dir, "--all", `git doesn't know "--all"`},
		{"file as ref", r.Dir, "HEAD:a.go", `git doesn't know "HEAD:a.go"`},
		{"unrelated", r.Dir, "unrelated", `"unrelated" and HEAD have no common commit`},
		{"shallow", shallow.Dir, "origin/unrelated", `"origin/unrelated" and HEAD have no common commit in this shallow clone. Fetch the history with "git fetch --unshallow", or set "fetch-depth: 0" for actions/checkout`},
		{"missing content", partial.Dir, "HEAD~1", "git can't read the old version of p.go: "},
	} {
		_, files, err := Since(c.dir, c.ref)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v and error %q, want %q", c.what, files, err, c.want)
		}
	}
}

// These change the environment, so they can't run in parallel.
func TestSince_Environment(t *testing.T) {
	r := gittest.New(t, map[string]string{"a.go": "a"})
	t.Run("another owner", func(t *testing.T) {
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		_, _, err := Since(r.Dir, "main")
		if err == nil || !strings.HasPrefix(err.Error(), "-since needs a git repository: ") || !strings.Contains(err.Error(), "safe.directory") {
			t.Errorf("error %q, want one with the solution of git", err)
		}
	})
	t.Run("no git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if _, _, err := Since(r.Dir, "main"); err == nil || !strings.HasPrefix(err.Error(), "-since needs git: ") {
			t.Errorf("error %q, want one that says that git is missing", err)
		}
	})

	sub := gittest.New(t, map[string]string{"s.go": "s"})
	r = gittest.New(t, map[string]string{"app/go.mod": "module m\n", "app/p.go": "package p\n"})
	r.Git("submodule", "-q", "add", sub.Dir, "sub")
	r.Commit("submodule")
	tree := gittest.Repo{T: t, Dir: filepath.Join(filepath.Dir(r.Dir), "tree")}
	r.Git("worktree", "add", "-q", tree.Dir)
	t.Run("options for paths", func(t *testing.T) {
		t.Setenv("GIT_LITERAL_PATHSPECS", "1")
		assertEqual(t, "without a change", since(r, "app", "HEAD"), []string{})
	})
	// git sets these for the hooks of a linked working tree.
	gitDir := tree.Git("rev-parse", "--absolute-git-dir")
	t.Run("in a hook", func(t *testing.T) {
		t.Setenv("GIT_DIR", gitDir)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(gitDir, "index"))
		t.Chdir(tree.Dir)
		assertEqual(t, "without a change", since(tree, "app", "HEAD"), []string{})
	})
	t.Run("in a hook with a submodule", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(r.Dir, ".git"))
		t.Setenv("GIT_INDEX_FILE", filepath.Join(r.Dir, ".git", "index"))
		t.Chdir(r.Dir)
		assertEqual(t, "without a change", since(r, "app", "HEAD"), []string{})
	})
	// Some keep the repository of their settings away from the files.
	t.Run("repository in another folder", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		plain := gittest.New(t, map[string]string{"app/a.go": "old"})
		if err := os.Rename(filepath.Join(plain.Dir, ".git"), elsewhere); err != nil {
			t.Fatal(err)
		}
		plain.Write(map[string]string{"app/a.go": "new"})
		t.Chdir(filepath.Join(plain.Dir, "app"))
		t.Setenv("GIT_DIR", elsewhere)
		t.Setenv("GIT_WORK_TREE", "..") // From the current folder, whatever -moduledir is.
		assertEqual(t, "changes", since(plain, "app", "HEAD"), []string{"app/a.go: old"})
		t.Chdir(plain.Dir)
		os.Unsetenv("GIT_WORK_TREE") // Setenv restores it.
		assertEqual(t, "changes without GIT_WORK_TREE", since(plain, "app", "HEAD"), []string{"app/a.go: old"})
	})
}
