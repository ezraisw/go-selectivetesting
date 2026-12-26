// Package gittest creates git repositories for tests.
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Repo is a git repository in a temporary folder.
type Repo struct {
	T   *testing.T
	Dir string
}

// IgnoreUserConfig turns off the git settings of the user, so that tests don't depend on them. TestMain has to call it.
func IgnoreUserConfig() {
	for _, name := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		if err := os.Setenv(name, os.DevNull); err != nil {
			panic(err)
		}
	}
}

// New creates a repository with one commit on the branch main. It skips the test if git is not installed.
func New(t *testing.T, files map[string]string) Repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := Repo{T: t, Dir: dir}
	r.Git("init", "-q", "-b", "main")
	r.Write(files)
	r.Commit("base")
	return r
}

// Git runs a git command and returns its output without the white space around it.
func (r Repo) Git(args ...string) string {
	r.T.Helper()
	return strings.TrimSpace(string(r.run(args...)))
}

// Diff returns the output of git diff as it is. White space at the end can belong to the last line of a file.
func (r Repo) Diff(args ...string) []byte {
	r.T.Helper()
	return r.run(append([]string{"diff"}, args...)...)
}

func (r Repo) run(args ...string) []byte {
	r.T.Helper()
	args = slices.Concat([]string{
		"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always",
	}, args)
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.T.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// Write writes files, or removes those with the content DELETE.
func (r Repo) Write(files map[string]string) {
	r.T.Helper()
	for name, content := range files {
		path := filepath.Join(r.Dir, filepath.FromSlash(name))
		if content == "DELETE" {
			if err := os.Remove(path); err != nil {
				r.T.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.T.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			r.T.Fatal(err)
		}
	}
}

// Commit commits everything, also if nothing changed.
func (r Repo) Commit(message string) {
	r.T.Helper()
	r.Git("add", "-A")
	r.Git("commit", "-q", "--allow-empty", "-m", message)
}
