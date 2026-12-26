package patch

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// git runs a git command in a folder and returns its output. Differences are no error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	cmd := exec.Command("git", append([]string{
		"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil && !slices.Contains(args, "--no-index") {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func parseOne(t *testing.T, diff string) File {
	t.Helper()
	files, err := Parse([]byte(diff))
	if err != nil {
		t.Fatalf("%v in:\n%s", err, diff)
	}
	if len(files) != 1 {
		t.Fatalf("%d files, want one, in:\n%s", len(files), diff)
	}
	return files[0]
}

func lines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func TestUndo(t *testing.T) {
	t.Parallel()
	const five = "1\n2\n3\n4\n5\n"
	for _, c := range []struct{ what, old, new string }{
		{"one line changed", five, "1\n2\nx\n4\n5\n"},
		{"added at the start", five, "x\n" + five},
		{"added in the middle", five, "1\n2\nx\ny\n3\n4\n5\n"},
		{"added at the end", five, five + "x\n"},
		{"removed at the start", five, "2\n3\n4\n5\n"},
		{"removed in the middle", five, "1\n4\n5\n"},
		{"removed at the end", five, "1\n2\n3\n"},
		{"several hunks", lines(60), strings.NewReplacer("line 5\n", "x\n", "line 30\n", "", "line 55\n", "line 55\ny\nz\n").Replace(lines(60))},
		{"no newline before", "1\n2", "1\n2\n3\n"},
		{"no newline afterwards", "1\n2\n3\n", "1\n2"},
		{"no newline on both sides", "1\n2\n3", "1\nx\n3"},
		{"everything removed", five, ""},
		{"everything added", "", five},
		{"windows", "1\r\n2\r\n3\r\n", "1\r\nx\r\n3\r\n"},
		{"lines that look like a diff", "-- a\n++ b\n@@ -1 +1 @@\ndiff --git a/x b/x\n", "-- c\n++ d\n@@ -1 +1 @@\n--- a\n+++ b\n"},
		{"empty lines", "1\n\n\n4\n\n", "1\n\n\nx\n\n"},
		{"nothing", five, five},
	} {
		for _, args := range [][]string{{}, {"-U0"}, {"-U1"}, {"-c", "diff.suppressBlankEmpty=true"}} {
			dir := t.TempDir()
			write(t, dir, map[string]string{"old": c.old, "new": c.new})
			config, options := []string{}, args
			if len(args) > 0 && args[0] == "-c" {
				config, options = args, nil
			}
			diff := git(t, dir, slices.Concat(config, []string{"diff", "--no-index"}, options, []string{"old", "new"})...)
			if diff == "" {
				continue
			}
			// The names differ, so take only the hunks.
			diff = "--- f\n+++ f\n" + diff[strings.Index(diff, "@@"):]
			got, err := parseOne(t, diff).Undo([]byte(c.new))
			if err != nil || string(got) != c.old {
				t.Errorf("%s %q: %q and %v, want %q, for:\n%s", c.what, args, got, err, c.old, diff)
			}
		}
	}
}

// With core.autocrlf, the diff has other line ends than the files. The Go parser doesn't care.
func TestUndo_LineEnds(t *testing.T) {
	t.Parallel()
	const diff = "--- f\n+++ f\n@@ -1,3 +1,3 @@\n 1\n-2\n+x\n 3\n"
	for _, c := range []struct{ what, diff, new, want string }{
		{"only in the file", diff, "1\r\nx\r\n3\r\n4\r\n", "1\r\n2\n3\r\n4\r\n"},
		{"only in the diff", strings.ReplaceAll(diff, "\n", "\r\n"), "1\nx\n3\n4\n", "1\n2\r\n3\n4\n"},
		{"everywhere", strings.ReplaceAll(diff, "\n", "\r\n"), "1\r\nx\r\n3\r\n", "1\r\n2\r\n3\r\n"},
		// From --ignore-space-at-eol. The change of the first line is not in the diff.
		{"ignored", "--- f\n+++ f\n@@ -1,2 +1 @@\n 1\n\\ No newline at end of file\n-2\n", "1", "1\n2\n"},
	} {
		got, err := parseOne(t, c.diff).Undo([]byte(c.new))
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %q and %v, want %q", c.what, got, err, c.want)
		}
	}
}

func TestUndo_DoesNotMatch(t *testing.T) {
	t.Parallel()
	const diff = "--- f\n+++ f\n@@ -1,3 +1,3 @@\n 1\n-2\n+x\n 3\n@@ -9,2 +9,3 @@\n 9\n+y\n 10\n"
	file := parseOne(t, diff)
	good := "1\nx\n3\n4\n5\n6\n7\n8\n9\ny\n10\n"
	if _, err := file.Undo([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, content, want string }{
		{"a context line", strings.Replace(good, "3\n", "z\n", 1), `line 3 is "z", but the diff has "3"`},
		{"an added line", strings.Replace(good, "y\n", "z\n", 1), `line 10 is "z", but the diff has "y"`},
		{"a line more", "0\n" + good, `line 1 is "0", but the diff has "1"`},
		{"a short file", "1\nx\n3\n4\n", `it has 4 lines, but the diff has "9" in line 9`},
		{"a file that ends in a hunk", strings.TrimSuffix(good, "10\n"), `it has 10 lines, but the diff has "10" in line 11`},
		{"no newline at the end", strings.TrimSuffix(good, "\n"), `line 11 is "10" without a newline, but the diff has "10"`},
		{"an empty file", "", `it has 0 lines, but the diff has "1" in line 1`},
	} {
		if _, err := file.Undo([]byte(c.content)); err == nil || err.Error() != c.want {
			t.Errorf("%s: error %q, want %q", c.what, err, c.want)
		}
	}
}

// describe returns files as "old -> new", with what else is known about them.
func describe(files []File) []string {
	names := []string{}
	for _, f := range files {
		name := f.Old + " -> " + f.New
		if f.Binary {
			name += " binary"
		}
		if f.Special {
			name += " special"
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Whatever the settings are, the same change gives the same paths.
func TestParse_Paths(t *testing.T) {
	t.Parallel()
	dir, sub := t.TempDir(), t.TempDir()
	git(t, sub, "init", "-q", "-b", "main")
	write(t, sub, map[string]string{"s.go": "s\n"})
	git(t, sub, "add", "-A")
	git(t, sub, "commit", "-q", "-m", "sub")

	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, map[string]string{
		"a/x.go": "x\n", "b/x.go": "bx\n", "sp ace/é \".go": "special\n", "sp ace/empty b/me.txt": "", "deleted.go": "deleted\n",
		"a/before.go": lines(20), "copied.go": lines(30), "bin ary": "\x00\x01", "sp ace/mode.go": "mode\n", "link.go": "link\n",
		"deleted empty.go": "", "same.go": "same\n",
	})
	git(t, dir, "submodule", "-q", "add", sub, "libs/sub mod")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "base")

	write(t, dir, map[string]string{
		"a/x.go": "x2\n", "b/x.go": "bx2\n", "sp ace/é \".go": "special2\n", "added.go": "added\n", "sp ace/added empty.go": "",
		"b/before.go": strings.Replace(lines(20), "line 3\n", "x\n", 1), "copy of it.go": strings.Replace(lines(30), "line 3\n", "x\n", 1),
		"copied.go": strings.Replace(lines(30), "line 9\n", "x\n", 1), "bin ary": "\x00\x02", "libs/sub mod/s.go": "s2\n",
	})
	for _, name := range []string{"deleted.go", "a/before.go", "link.go", "deleted empty.go"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "sp ace", "mode.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("same.go", filepath.Join(dir, "link.go")); err != nil {
		t.Skip(err)
	}
	git(t, filepath.Join(dir, "libs", "sub mod"), "commit", "-q", "-a", "-m", "change")
	git(t, dir, "add", "-A")

	base := []string{
		" -> added.go", "a/x.go -> a/x.go", "b/x.go -> b/x.go", "bin ary -> bin ary binary", "copied.go -> copied.go", "deleted.go -> ",
		"libs/sub mod -> libs/sub mod special", "link.go -> link.go special", "sp ace/mode.go -> sp ace/mode.go",
		"sp ace/é \".go -> sp ace/é \".go",
	}
	moved := []string{"a/before.go -> ", " -> b/before.go", " -> copy of it.go", "deleted empty.go -> ", " -> sp ace/added empty.go"}
	// git takes an empty file for a renamed one too.
	renamed := []string{"a/before.go -> b/before.go", " -> copy of it.go", "deleted empty.go -> sp ace/added empty.go"}
	inner := []string{"libs/sub mod/s.go -> libs/sub mod/s.go"}
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"diff", "--no-renames"}, slices.Concat(base, moved)},
		{[]string{"diff"}, slices.Concat(base, renamed)},
		{[]string{"diff", "-C", "--find-copies-harder"}, slices.Concat(base, renamed)},
		{[]string{"diff", "--binary", "-U0"}, slices.Concat(base, renamed)},
		{[]string{"-c", "diff.noprefix=true", "diff"}, slices.Concat(base, renamed)},
		{[]string{"-c", "diff.mnemonicPrefix=true", "diff"}, slices.Concat(base, renamed)},
		{[]string{"-c", "core.quotePath=false", "diff"}, slices.Concat(base, renamed)},
		{[]string{"-c", "diff.submodule=log", "diff"}, slices.Concat(base, renamed)},
		{[]string{"-c", "diff.submodule=diff", "diff"}, slices.Concat(base, renamed, inner)},
		{[]string{"diff", "--stat", "-p"}, slices.Concat(base, renamed)},
		{[]string{"diff", "-R", "--no-renames"}, nil},
	} {
		diff := git(t, dir, append(c.args, "HEAD")...)
		files, err := Parse([]byte(diff))
		if err != nil {
			t.Errorf("%q: %v", c.args, err)
			continue
		}
		if c.want == nil {
			// The other way around, every path is on the other side.
			for _, name := range slices.Concat(base, moved) {
				name, rest, _ := strings.Cut(name, " -> ")
				rest, kind := strings.CutSuffix(rest, " special")
				binary := strings.HasSuffix(rest, " binary")
				other := strings.TrimSuffix(rest, " binary") + " -> " + name
				if kind {
					other += " special"
				}
				if binary {
					other += " binary"
				}
				c.want = append(c.want, other)
			}
		}
		want := slices.Clone(c.want)
		slices.Sort(want)
		if got := describe(files); !slices.Equal(got, want) {
			t.Errorf("%q:\n got %q\nwant %q", c.args, got, want)
		}
	}

	// The old content of the file that became a symlink is what the diff removes.
	files, err := Parse([]byte(git(t, dir, "diff", "HEAD")))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Old == "link.go" {
			if old, err := file.Undo([]byte("same\n")); err != nil || string(old) != "link\n" {
				t.Errorf("old content of the symlink: %q, %v", old, err)
			}
		}
	}

	// An email with one patch has text around it.
	git(t, dir, "commit", "-q", "-m", "change\n\n--- this is\n+++ no diff\nnor is this: @@ -1 +1 @@")
	files, err = Parse([]byte(git(t, dir, "format-patch", "--stdout", "--no-renames", "HEAD~1")))
	want := slices.Concat(base, moved)
	slices.Sort(want)
	if got := describe(files); err != nil || !slices.Equal(got, want) {
		t.Errorf("email: %v\n got %q\nwant %q", err, got, want)
	}
}

func TestParse_PlainDiff(t *testing.T) {
	t.Parallel()
	files, err := Parse([]byte(`diff -ruN old/dir/x y.go new/dir/x y.go
--- old/dir/x y.go	2026-12-26 10:00:00.000000000 +0100
+++ new/dir/x y.go	2026-12-26 11:00:00.000000000 +0100
@@ -1 +1 @@
-a
+b
--- /abs/old/gone.go	2026-12-26 10:00:00.000000000 +0100
+++ gone.go	1970-01-01 01:00:00.000000000 +0100
@@ -1 +0,0 @@
-a
Binary files old/pic and x.bin and new/pic and x.bin differ
--- edited.go.orig	2026-12-26 10:00:00.000000000 +0100
+++ edited.go	2026-12-26 11:00:00.000000000 +0100
@@ -1 +1 @@
-a
+b
--- added.go	1969-12-31 19:00:00.000000000 -0500
+++ added.go	2026-12-26 11:00:00.000000000 +0100
@@ -0,0 +1 @@
+a
--- without/date.go
+++ without/date.go
@@ -1 +1 @@
-a
+b
`))
	// The new name is the one that is relative to the files on disk.
	want := []string{
		" -> added.go", "edited.go -> edited.go", "gone.go -> ", "new/dir/x y.go -> new/dir/x y.go",
		"new/pic and x.bin -> new/pic and x.bin binary", "without/date.go -> without/date.go",
	}
	if got := describe(files); err != nil || !slices.Equal(got, want) {
		t.Errorf("%v\n got %q\nwant %q", err, got, want)
	}

	// Mercurial has the prefixes of git, but not its header.
	files, err = Parse([]byte(`diff -r 3f2a1c a/x.go
--- a/a/x.go	Sat Dec 26 10:00:00 2026 +0100
+++ b/a/x.go	Sat Dec 26 11:00:00 2026 +0100
@@ -1,1 +1,1 @@
-a
+b
diff -r 3f2a1c gone.go
--- a/gone.go	Sat Dec 26 10:00:00 2026 +0100
+++ /dev/null	Thu Jan 01 00:00:00 1970 +0000
@@ -1,1 +0,0 @@
-a
diff -r 3f2a1c added.go
--- /dev/null	Thu Jan 01 00:00:00 1970 +0000
+++ b/added.go	Sat Dec 26 11:00:00 2026 +0100
@@ -0,0 +1,1 @@
+a
`))
	want = []string{" -> added.go", "a/x.go -> a/x.go", "gone.go -> "}
	if got := describe(files); err != nil || !slices.Equal(got, want) {
		t.Errorf("Mercurial: %v\n got %q\nwant %q", err, got, want)
	}
}

// Without -N, diff only names the files that one side doesn't have, in the language of the user. Skipping such a line would
// hide a change.
func TestParse_OnlyOneSide(t *testing.T) {
	t.Parallel()
	const file = "--- old/a.go\n+++ new/a.go\n@@ -1 +1 @@\n-a\n+b\n"
	const command = "diff -ru old/a.go new/a.go\n"
	for _, c := range []struct{ diff, want string }{
		{"Only in old: gone.go\n" + file, `line 1: "Only in old: gone.go"`},
		{command + file + "Only in old: gone.go\n", `line 7: "Only in old: gone.go"`},
		{"Nur in old: gone.go.\n" + command + file, `line 1: "Nur in old: gone.go."`},
		{command + file + "Binärdateien old/pic und new/pic sind verschieden.\n", `line 7: "Binärdateien old/pic und new/pic sind verschieden."`},
		{"Only in old: gone.go\n", `line 1: "Only in old: gone.go"`},
	} {
		want := c.want + ` doesn't show what changed. Use git diff, or diff with -N and LC_ALL=C`
		if files, err := Parse([]byte(c.diff)); err == nil || err.Error() != want {
			t.Errorf("%q:\n got %+v and error %v\nwant %s", c.diff, files, err, want)
		}
	}

	// This is only text in front of a diff of git.
	const prose = "Only in rare cases: this.\n\ndiff -u is what it uses.\n"
	if files, err := Parse([]byte(prose + "diff --git a/f.go b/f.go\n--- a/f.go\n+++ b/f.go\n@@ -1 +1 @@\n-a\n+b\n")); err != nil || len(files) != 1 {
		t.Errorf("text in front: %+v, %v", files, err)
	}
}

// PowerShell can put a byte order mark in front.
func TestParse_ByteOrderMark(t *testing.T) {
	t.Parallel()
	const diff = "\xef\xbb\xbfdiff --git a/a.go b/b.go\nsimilarity index 100%\nrename from a.go\nrename to b.go\n"
	files, err := Parse([]byte(diff))
	if got, want := describe(files), []string{"a.go -> b.go"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v\n got %q\nwant %q", err, got, want)
	}
	if files, err := Parse([]byte("\xef\xbb\xbf\n")); err != nil || len(files) > 0 {
		t.Errorf("empty input: %+v, %v", files, err)
	}
}

func TestParse_Errors(t *testing.T) {
	t.Parallel()
	const start = "diff --git a/f.go b/f.go\nindex 1..2 100644\n--- a/f.go\n+++ b/f.go\n"
	for _, c := range []struct{ what, diff, want string }{
		{"no diff", "Usage: diff [options]\n", "there is no diff in the input"},
		{"a hunk header", start + "@@ -1,x +1 @@\n-a\n+b\n", `line 5: "@@ -1,x +1 @@" is no valid hunk`},
		{"a cut-off hunk", start + "@@ -1,2 +1,2 @@\n 1\n-a\n", "line 8: the diff ends in the middle of a hunk"},
		{"a broken hunk", start + "@@ -1,2 +1,2 @@\n 1\nx\n", `line 7: "x" doesn't belong into a hunk`},
		{"too many lines", start + "@@ -1,2 +1 @@\n 1\n 2\n", "line 7: the hunk has more lines than its header says"},
		{"a merge", "diff --cc f.go\nindex 1,2..3\n--- a/f.go\n+++ b/f.go\n@@@ -1,1 -1,1 +1,1 @@@\n", "line 1: combined diffs are not supported, use git diff with one commit"},
		{"colors", "\x1b[1mdiff --git a/f.go b/f.go\x1b[m\n", "line 1: the diff has color codes, use git diff --no-color"},
		{"utf-16", "\xff\xfed\x00i\x00f\x00f\x00", "the diff is in UTF-16. PowerShell does that, use git diff --output=<file> instead of >"},
		{"other prefixes", "diff --git old/f.go new1/f.go\n--- old/f.go\n+++ new1/f.go\n", `line 1: the paths in "diff --git old/f.go new1/f.go" are unclear, use git diff without its own prefixes`},
	} {
		if files, err := Parse([]byte(c.diff)); err == nil || err.Error() != c.want {
			t.Errorf("%s: %+v and error %q, want %q", c.what, files, err, c.want)
		}
	}

	for _, empty := range []string{"", "\n", " \r\n"} {
		if files, err := Parse([]byte(empty)); err != nil || len(files) > 0 {
			t.Errorf("empty input %q: %+v, %v", empty, files, err)
		}
	}
}

// Each patch of a series is for another version of the file, so none of them can be undone on the last one.
func TestParse_Series(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	for i, content := range []string{lines(40), strings.Replace(lines(40), "line 5\n", "x\n", 1), strings.NewReplacer("line 5\n", "x\n", "line 30\n", "y\n").Replace(lines(40))} {
		write(t, dir, map[string]string{"f.go": content})
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-q", "-m", fmt.Sprint(i))
	}
	const want = `the diff changes f.go twice. Pass one diff, such as from "git diff", not a series of patches`
	for _, args := range [][]string{{"format-patch", "--stdout", "HEAD~2"}, {"log", "-p", "HEAD~2.."}} {
		if _, err := Parse([]byte(git(t, dir, args...))); err == nil || err.Error() != want {
			t.Errorf("%q: error %v, want %q", args, err, want)
		}
	}
}

func TestUndo_RandomEdits(t *testing.T) {
	t.Parallel()
	random := rand.New(rand.NewSource(1))
	dir := t.TempDir()
	edit := func(content []string) []string {
		for range 1 + random.Intn(6) {
			i := random.Intn(len(content) + 1)
			switch random.Intn(3) {
			case 0:
				content = slices.Insert(slices.Clone(content), i, fmt.Sprintf("new %d", random.Intn(5)))
			case 1:
				if i < len(content) {
					content = slices.Delete(slices.Clone(content), i, min(i+1+random.Intn(3), len(content)))
				}
			case 2:
				if i < len(content) {
					content = slices.Clone(content)
					content[i] = "\t"
				}
			}
		}
		return content
	}
	for range 300 {
		var old []string
		for range random.Intn(60) {
			old = append(old, fmt.Sprintf("line %d", random.Intn(8))) // Many lines are the same.
		}
		current := edit(old)
		join := func(lines []string) string {
			content := strings.Join(lines, "\n")
			if random.Intn(3) > 0 && content != "" {
				content += "\n"
			}
			return content
		}
		oldContent, newContent := join(old), join(current)
		write(t, dir, map[string]string{"old": oldContent, "new": newContent})
		diff := git(t, dir, "diff", "--no-index", fmt.Sprintf("-U%d", random.Intn(4)), "old", "new")
		i := strings.Index(diff, "@@")
		if i < 0 {
			continue
		}
		got, err := parseOne(t, "--- f\n+++ f\n"+diff[i:]).Undo([]byte(newContent))
		if err != nil || !bytes.Equal(got, []byte(oldContent)) {
			t.Fatalf("%v\n got %q\nwant %q\nfor:\n%s", err, got, oldContent, diff)
		}
	}
}
