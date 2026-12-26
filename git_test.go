package selectivetesting

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// repo is a git repository in a temporary folder.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T, files map[string]string) repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := repo{t, dir}
	r.git("init", "-q", "-b", "main")
	r.write(files)
	r.commit("base")
	return r
}

// git runs a git command and returns its output without the white space around it.
func (r repo) git(args ...string) string {
	r.t.Helper()
	return strings.TrimSpace(string(r.run(args...)))
}

// diff returns the output of git diff as it is. White space at the end can belong to the last line of a file.
func (r repo) diff(args ...string) []byte {
	r.t.Helper()
	return r.run(append([]string{"diff"}, args...)...)
}

func (r repo) run(args ...string) []byte {
	r.t.Helper()
	// The configuration of the user is turned off in TestMain.
	args = slices.Concat([]string{
		"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always",
	}, args)
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// write writes files, or removes those with the content DELETE.
func (r repo) write(files map[string]string) {
	r.t.Helper()
	for name, content := range files {
		path := filepath.Join(r.dir, filepath.FromSlash(name))
		if content == "DELETE" {
			if err := os.Remove(path); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r repo) commit(message string) {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", message)
}

// describe returns the changed files as "path: old content", sorted. "-" means that a file didn't exist, or that the old
// content doesn't matter.
func (r repo) describe(files []changedFile) []string {
	lines := []string{}
	for _, file := range files {
		rel, err := filepath.Rel(r.dir, file.path)
		if err != nil {
			r.t.Fatal(err)
		}
		line := filepath.ToSlash(rel) + ": "
		switch {
		case file.origin == unreadable:
			line += "unreadable"
		case file.origin == listed:
			line += "listed"
		case file.old == nil:
			line += "-"
		default:
			line += strings.TrimSpace(string(file.old))
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

func (r repo) changesSince(folder, ref string) []string {
	r.t.Helper()
	_, files, err := changesSince(filepath.Join(r.dir, folder), ref)
	if err != nil {
		r.t.Fatal(err)
	}
	return r.describe(files)
}

func TestChangesSince(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{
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
	r.git("checkout", "-q", "-b", "feature")
	r.write(map[string]string{"app/committed.go": "new", "app/added.go": "new"})
	r.commit("change")

	// The other branch goes on. That is no change of this one.
	r.git("checkout", "-q", "main")
	r.write(map[string]string{"app/same.go": "changed on main", "app/onmain.go": "new", "app/changed.go": "changed on main"})
	r.commit("main")
	r.git("tag", "later")
	r.git("checkout", "-q", "feature")

	r.write(map[string]string{
		"app/staged.go": "new", "app/changed.go": "new", "app/deleted.go": "DELETE", "app/before.go": "DELETE",
		"app/after.go": "old name", "app/ignored.go": "new", "app/sp ace/é\".go": "new", "app/data.txt": "new", "lib/lib.go": "new",
		"lib/untracked.go": "new", "go.mod": "new", "go.sum": "new", "app/link.go": "DELETE", "app/new line\n.go": "new",
	})
	if err := os.Symlink("same.go", filepath.Join(r.dir, "app", "link.go")); err != nil {
		t.Skip(err)
	}
	r.git("add", "app/staged.go")
	r.git("rm", "-q", "--cached", "app/uncached.go")
	for _, name := range []string{"mode.go", "mode.sh"} {
		if err := os.Chmod(filepath.Join(r.dir, "app", name), 0o755); err != nil {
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
			assertEqual(t, "changes since "+ref+" in "+folder, r.changesSince(folder, ref), want)
		}
	}

	r.git("add", "-A")
	r.git("commit", "-q", "-m", "everything")
	want = slices.DeleteFunc(want, func(line string) bool { return line == "app/uncached.go: old uncached" })
	assertEqual(t, "after committing", r.changesSince("", "main"), want)
	assertEqual(t, "since the last commit", r.changesSince("", "HEAD"), []string{})
}

// Settings of the user must not hide a change.
func TestChangesSince_UserConfig(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{
		"app/a.go": "old a\n", "app/same.go": "same\n", "lib/b.go": "old b\n", "app/assumed.go": "old assumed\n",
		"app/skipped.go": "old skipped\n", "app/untouched.go": "same\n", "app/gone.go": "gone\n", "app/data.txt": "old data\n",
		"app/assumedgone.go": "old gone\n",
	})
	other := newRepo(t, map[string]string{"sub.go": "old sub\n"})
	r.git("submodule", "-q", "add", other.dir, "sub")
	r.commit("submodule")
	for key, value := range map[string]string{
		"diff.relative": "true", "diff.ignoreSubmodules": "all", "diff.noprefix": "true", "diff.renames": "copies",
		"color.ui": "always", "core.quotePath": "true", "core.autocrlf": "true", "diff.external": "false",
		"status.showUntrackedFiles": "no", "diff.submodule": "log", "submodule.sub.ignore": "all",
	} {
		r.git("config", key, value)
	}

	r.write(map[string]string{
		"app/a.go": "new a\r\n", "lib/b.go": "new b\r\n", "app/assumed.go": "new\r\n", "app/skipped.go": "new\r\n",
		"app/untouched.go": "same\r\n", "app/data.txt": "new\r\n", "sub/untracked.go": "new\n", "app/new.go": "new\r\n",
		"app/gone.go": "DELETE", "app/assumedgone.go": "DELETE",
	})
	for flag, names := range map[string][]string{
		"--assume-unchanged": {"app/assumed.go", "app/untouched.go", "app/assumedgone.go"},
		"--skip-worktree":    {"app/skipped.go", "app/gone.go", "app/data.txt"},
	} {
		r.git(append([]string{"update-index", flag}, names...)...)
	}
	assertEqual(t, "changes", r.changesSince("app", "HEAD"), []string{
		"app/a.go: old a", "app/assumed.go: old assumed", "app/assumedgone.go: old gone", "app/data.txt: -", "app/new.go: -", "app/skipped.go: old skipped",
		"lib/b.go: old b", "sub: unreadable",
	})
}

func TestChangesSince_Submodule(t *testing.T) {
	t.Parallel()
	for what, change := range map[string]func(sub repo){
		"another commit": func(sub repo) {
			sub.write(map[string]string{"sub.go": "new"})
			sub.commit("change")
		},
		"a changed file":   func(sub repo) { sub.write(map[string]string{"sub.go": "new"}) },
		"an untracked one": func(sub repo) { sub.write(map[string]string{"new.go": "new"}) },
		"an untracked one that a setting hides": func(sub repo) {
			sub.git("config", "status.showUntrackedFiles", "no")
			sub.write(map[string]string{"new.go": "new"})
		},
		"a file that git doesn't check": func(sub repo) {
			sub.git("update-index", "--assume-unchanged", "sub.go")
			sub.write(map[string]string{"sub.go": "new"})
		},
		"a file in its own submodule, which a setting hides": func(sub repo) {
			sub.git("config", "submodule.inner.ignore", "all")
			repo{t, filepath.Join(sub.dir, "inner")}.write(map[string]string{"inner.go": "new"})
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			inner := newRepo(t, map[string]string{"inner.go": "old"})
			other := newRepo(t, map[string]string{"sub.go": "old"})
			other.git("submodule", "-q", "add", inner.dir, "inner")
			other.commit("submodule")
			r := newRepo(t, map[string]string{"a.go": "a"})
			r.git("submodule", "-q", "add", other.dir, "libs/sub")
			r.git("submodule", "-q", "update", "--init", "--recursive")
			r.commit("submodule")
			assertEqual(t, "without a change", r.changesSince("", "HEAD"), []string{})
			change(repo{t, filepath.Join(r.dir, "libs", "sub")})
			assertEqual(t, "changes", r.changesSince("", "HEAD"), []string{"libs/sub: unreadable"})
		})
	}
}

func TestChangesSince_Errors(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a.go": "a"})
	r.git("checkout", "-q", "--orphan", "unrelated")
	r.commit("unrelated")
	r.git("checkout", "-q", "main")
	r.write(map[string]string{"a.go": "b"})
	r.commit("second")

	// Only the last commit, as actions/checkout does it, and one of another branch.
	shallow := repo{t, t.TempDir()}
	shallow.git("clone", "-q", "--depth", "1", "--no-single-branch", "file://"+r.dir, ".")

	// Without the old contents, and without a way to get them.
	origin := newRepo(t, map[string]string{"p.go": "old"})
	origin.write(map[string]string{"p.go": "new"})
	origin.commit("second")
	origin.git("config", "uploadpack.allowFilter", "true")
	partial := repo{t, t.TempDir()}
	partial.git("clone", "-q", "--filter=blob:none", "file://"+origin.dir, ".")
	if err := os.Rename(origin.dir, origin.dir+"-gone"); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ what, dir, ref, want string }{
		{"no repository", t.TempDir(), "main", "-since needs a git repository: "},
		{"unknown ref", r.dir, "origin/main", `git doesn't know "origin/main". If it is a branch of a remote, fetch it first`},
		{"option as ref", r.dir, "--all", `git doesn't know "--all"`},
		{"file as ref", r.dir, "HEAD:a.go", `git doesn't know "HEAD:a.go"`},
		{"unrelated", r.dir, "unrelated", `"unrelated" and HEAD have no common commit`},
		{"shallow", shallow.dir, "origin/unrelated", `"origin/unrelated" and HEAD have no common commit in this shallow clone. Fetch the history with "git fetch --unshallow", or set "fetch-depth: 0" for actions/checkout`},
		{"missing content", partial.dir, "HEAD~1", "git can't read the old version of p.go: "},
	} {
		_, files, err := changesSince(c.dir, c.ref)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v and error %q, want %q", c.what, files, err, c.want)
		}
	}
}

// These change the environment, so they can't run in parallel.
func TestChangesSince_Environment(t *testing.T) {
	r := newRepo(t, map[string]string{"a.go": "a"})
	t.Run("another owner", func(t *testing.T) {
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		_, _, err := changesSince(r.dir, "main")
		if err == nil || !strings.HasPrefix(err.Error(), "-since needs a git repository: ") || !strings.Contains(err.Error(), "safe.directory") {
			t.Errorf("error %q, want one with the solution of git", err)
		}
	})
	t.Run("no git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if _, _, err := changesSince(r.dir, "main"); err == nil || !strings.HasPrefix(err.Error(), "-since needs git: ") {
			t.Errorf("error %q, want one that says that git is missing", err)
		}
	})

	sub := newRepo(t, map[string]string{"s.go": "s"})
	r = newRepo(t, map[string]string{"app/go.mod": "module " + tempPkg + "\n\ngo 1.26\n", "app/p.go": "package p\n", "app/p_test.go": "package p" + emptyTest})
	r.git("submodule", "-q", "add", sub.dir, "sub")
	r.commit("submodule")
	tree := repo{t, filepath.Join(filepath.Dir(r.dir), "tree")}
	r.git("worktree", "add", "-q", tree.dir)
	t.Run("options for paths", func(t *testing.T) {
		t.Setenv("GIT_LITERAL_PATHSPECS", "1")
		tests, notes := repo{t, r.dir}.since("app")
		assertEqual(t, "without a change", append(tests, notes...), []string{unchangedNote("HEAD")})
	})
	// git sets these for the hooks of a linked working tree.
	gitDir := tree.git("rev-parse", "--absolute-git-dir")
	t.Run("in a hook", func(t *testing.T) {
		t.Setenv("GIT_DIR", gitDir)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(gitDir, "index"))
		t.Chdir(tree.dir)
		tests, notes := repo{t, tree.dir}.since("app")
		assertEqual(t, "without a change", append(tests, notes...), []string{unchangedNote("HEAD")})
	})
	t.Run("in a hook with a submodule", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(r.dir, ".git"))
		t.Setenv("GIT_INDEX_FILE", filepath.Join(r.dir, ".git", "index"))
		t.Chdir(r.dir)
		assertEqual(t, "without a change", r.changesSince("app", "HEAD"), []string{})
	})
	// Some keep the repository of their settings away from the files.
	t.Run("repository in another folder", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		plain := newRepo(t, map[string]string{"app/a.go": "old"})
		if err := os.Rename(filepath.Join(plain.dir, ".git"), elsewhere); err != nil {
			t.Fatal(err)
		}
		plain.write(map[string]string{"app/a.go": "new"})
		t.Chdir(filepath.Join(plain.dir, "app"))
		t.Setenv("GIT_DIR", elsewhere)
		t.Setenv("GIT_WORK_TREE", "..") // From the current folder, whatever -moduledir is.
		assertEqual(t, "changes", plain.changesSince("app", "HEAD"), []string{"app/a.go: old"})
		t.Chdir(plain.dir)
		os.Unsetenv("GIT_WORK_TREE") // Setenv restores it.
		assertEqual(t, "changes without GIT_WORK_TREE", plain.changesSince("app", "HEAD"), []string{"app/a.go: old"})
	})
}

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
func (r repo) since(folder string, options ...Option) ([]string, []string) {
	r.t.Helper()
	fa := NewFileAnalyzer(tempPkg, nil, slices.Concat([]Option{WithModuleDir(filepath.Join(r.dir, folder)), WithSince("HEAD")}, options)...)
	if err := fa.Load(); err != nil {
		r.t.Fatal(err)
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
	r := newRepo(t, map[string]string{
		"app/go.mod":      "module " + tempPkg + "\n\ngo 1.26\n",
		"app/p/p.go":      "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 2 }\n",
		"app/p/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) { One() }\n\nfunc TestTwo(t *testing.T) { Two() }\n",
	})
	tests, notes := r.since("app")
	assertEqual(t, "without a change", append(tests, notes...), []string{unchangedNote("HEAD")})
	// The pattern "all" has the standard library in it. It isn't in the repository, but it can't change either. All of it
	// takes long to load.
	tests, notes = r.since("app", WithPatterns("./...", "errors"))
	assertEqual(t, "without a change, with the standard library", append(tests, notes...), []string{unchangedNote("HEAD")})

	r.write(map[string]string{"app/p/p.go": "package p\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 3 }\n"})
	tests, _ = r.since("app")
	assertEqual(t, "after a change", tests, []string{tempPkg + "/p.TestTwo"})

	// With all tests, it doesn't matter what changed.
	tests, _ = r.since("app", WithTestAll(true), WithSince("unknown"))
	assertEqual(t, "with all tests", tests, []string{tempPkg + "/p.*"})

	err := NewFileAnalyzer(tempPkg, []string{"p.go"}, WithModuleDir(filepath.Join(r.dir, "app")), WithSince("HEAD")).Load()
	if want := "use only one of WithSince, WithDiff and a list of files"; err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
	if err := NewFileAnalyzer(tempPkg, nil, WithModuleDir(filepath.Join(r.dir, "app")), WithSince("unknown")).Load(); err == nil {
		t.Error("no error for an unknown ref")
	}
}

// What the build uses but git can't compare counts as changed on every run.
func TestSince_NotComparable(t *testing.T) {
	t.Parallel()
	sub := newRepo(t, map[string]string{
		".gitignore": "gen.go\n", "go.mod": "module example.com/sub\n\ngo 1.26\n", "s/s.go": "package s\n", "t/t.go": "package t\n",
	})
	outside := newRepo(t, map[string]string{"go.mod": "module example.com/outside\n\ngo 1.26\n", "o.go": "package outside\n"})
	r := newRepo(t, map[string]string{
		".gitignore": "gen*.go\n*.bin\ngo.work\nunused.txt\n",
		"app/go.mod": fmt.Sprintf("module %s\n\ngo 1.26\n\nrequire (\n\texample.com/outside v0.0.0\n\texample.com/sub v0.0.0\n)\n\n"+
			"replace (\n\texample.com/outside => %s\n\texample.com/sub => ./sub\n)\n", tempPkg, filepath.ToSlash(outside.dir)),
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
	r.git("submodule", "-q", "add", sub.dir, "app/sub")
	r.commit("submodule")
	r.write(map[string]string{
		"app/gen/gen.go":         "package gen\n",
		"app/gen/gen_other.go":   "//go:build other\n\npackage gen\n",
		"app/plain/gen_other.go": "//go:build other\n\npackage plain\n",
		"app/plain/unused.txt":   "x",
		"app/embeds/data.bin":    "x",
		"app/sub/s/gen.go":       "package s\n",
	})

	outRel := relativeTo(filepath.Join(r.dir, "app"), outside.dir)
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
		tests, notes := r.since("app", WithIgnore(c.ignore...))
		assertEqual(t, "tests "+c.what, tests, c.tests)
		assertEqual(t, "notes "+c.what, notes, append(c.notes, unchangedNote("HEAD")))
	}
}

// git ignores files that tests read, too.
func TestSince_IgnoredData(t *testing.T) {
	t.Parallel()
	other := newRepo(t, map[string]string{"x.txt": "x"})
	r := newRepo(t, map[string]string{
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
	tests, notes := r.since("app", usage)
	assertEqual(t, "without ignored files", append(tests, notes...), []string{unchangedNote("HEAD")})

	r.write(map[string]string{
		"app/data/testdata/golden.txt": "x", "app/data/testdata/deep/golden.txt": "x", "app/plain/testdata/out/result.txt": "x",
		"app/plain/golden.txt": "x", "app/sql/q.sql": "x", "app/.DS_Store": "x",
	})
	data, plain, query := tempPkg+"/data.*", tempPkg+"/plain.*", tempPkg+"/usage.TestQuery"
	tests, notes = r.since("app", usage)
	assertEqual(t, "tests", tests, []string{data, plain, query})
	assertEqual(t, "notes", notes, []string{hiddenNote("data/testdata/deep/golden.txt and 3 more"), unchangedNote("HEAD")})

	tests, notes = r.since("app", usage, WithIgnore("golden.txt", "sql/..."))
	assertEqual(t, "tests with ignore", tests, []string{plain})
	assertEqual(t, "notes with ignore", notes, []string{
		exemptNote("data/testdata/deep/golden.txt and 2 more"), hiddenNote("plain/testdata/out/result.txt"), unchangedNote("HEAD"),
	})

	// A clone in the test data has a repository of its own.
	r.git("clone", "-q", other.dir, "app/data/testdata/clone")
	tests, _ = r.since("app", usage, WithIgnore("golden.txt", "sql/...", "result.txt"))
	assertEqual(t, "tests with a clone", tests, []string{data})
}

// The index can have a submodule in a folder that has no repository of its own. git shows no change in there.
func TestSince_SubmoduleWithoutRepository(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{
		"app/go.mod": "module " + tempPkg + "\n\ngo 1.26\n",
		"app/a/a.go": "package a\n\nimport _ \"example.com/m/extra/e\"\n", "app/a/a_test.go": "package a" + emptyTest,
		"app/b/b.go": "package b\n", "app/b/b_test.go": "package b" + emptyTest,
	})
	r.git("update-index", "--add", "--cacheinfo", "160000,"+r.git("rev-parse", "HEAD")+",app/extra")
	r.git("commit", "-q", "-m", "submodule")
	r.write(map[string]string{"app/extra/e/e.go": "package e\n", "app/extra/t/testdata/x.txt": "x", "app/extra/t/t_test.go": "package t" + emptyTest})
	tests, notes := r.since("app")
	assertEqual(t, "tests", tests, []string{tempPkg + "/a.*", tempPkg + "/extra/t.*"})
	assertEqual(t, "notes", notes, []string{hiddenNote("extra/e/e.go and 2 more"), unchangedNote("HEAD")})
}

// The advice for unknown files doesn't help with a folder that has packages.
func TestSince_ChangedSubmodule(t *testing.T) {
	t.Parallel()
	sub := newRepo(t, map[string]string{"s/s.go": "package s\n"})
	r := newRepo(t, map[string]string{"go.mod": "module " + tempPkg + "\n\ngo 1.26\n", "p/p.go": "package p\n", "p/p_test.go": "package p" + emptyTest})
	r.git("submodule", "-q", "add", sub.dir, "libs/sub")
	r.commit("submodule")
	r.write(map[string]string{"libs/sub/s/new.go": "package s\n"})
	tests, notes := r.since("")
	assertEqual(t, "tests", tests, []string{tempPkg + "/p.*"})
	assertEqual(t, "notes", notes, []string{"everything selected: libs/sub changed, a folder with packages. git lists a submodule this way"})
}

// The patterns of miscUsages contain the path as the user sees it, and git the one without symlinks.
func TestSince_ThroughSymlink(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{
		"app/go.mod":         "module " + tempPkg + "\n\ngo 1.26\n",
		"app/p/p_test.go":    "package p" + emptyTest,
		"app/q/q_test.go":    "package q" + emptyTest,
		"app/p/testdata/x.x": "old",
	})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(r.dir, link); err != nil {
		t.Skip(err)
	}
	r.write(map[string]string{"app/p/testdata/x.x": "new"})
	usage := WithMiscUsages(MiscUsage{
		Regexp: regexp.MustCompile("^" + regexp.QuoteMeta(filepath.Join(link, "app")) + "/p/testdata/"),
		UsedBy: []MiscUser{{PkgPath: tempPkg + "/q", All: true}},
	})
	tests, _ := repo{t, link}.since("app", usage)
	assertEqual(t, "tests", tests, []string{tempPkg + "/p.*", tempPkg + "/q.*"})
}

// A go.work is personal in most projects. It would select everything on every run.
func TestSince_Workspace(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/go.mod": "module " + tempPkg + "\n\ngo 1.26\n", "app/p/p.go": "package p\n", "app/p/p_test.go": "package p" + emptyTest,
	}
	ignored := newRepo(t, files)
	ignored.write(map[string]string{".gitignore": "go.work\n"})
	ignored.commit("ignore")
	ignored.write(map[string]string{"go.work": "go 1.26\n\nuse ./app\n"})
	tests, notes := ignored.since("app")
	assertEqual(t, "tests", tests, []string{})
	assertEqual(t, "notes", notes, []string{"git doesn't show changes of ../go.work. If it changed, run all tests.", unchangedNote("HEAD")})

	tracked := newRepo(t, files)
	tracked.write(map[string]string{"go.work": "go 1.26\n\nuse ./app\n"})
	tests, _ = tracked.since("app")
	assertEqual(t, "tests with a new go.work", tests, []string{tempPkg + "/p.*"})
	tracked.commit("workspace")
	tests, notes = tracked.since("app")
	assertEqual(t, "with a tracked go.work", append(tests, notes...), []string{unchangedNote("HEAD")})
}
