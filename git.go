package selectivetesting

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// repository is a git repository with a working tree. All paths in it are absolute and without symlinks.
type repository struct {
	root string
	env  []string // For every git command.

	shown      map[string]bool // The files that git knows, so that it shows if one changes.
	hidden     []string        // The files that git ignores, or has another reason not to look at.
	submodules []*repository
}

const (
	symlinkMode   = "120000"
	submoduleMode = "160000"
	noMode        = "000000" // The file doesn't exist on that side.
)

// changesSince returns every file that differs between the working tree and the commit where a ref and HEAD parted, in the
// whole repository that contains a folder.
func changesSince(dir, ref string) (*repository, []changedFile, error) {
	repo, err := openRepository(dir)
	if err != nil {
		return nil, nil, err
	}
	base, err := repo.mergeBase(ref)
	if err != nil {
		return nil, nil, err
	}
	changes, err := repo.changes(base)
	if err != nil {
		return nil, nil, err
	}
	files, err := repo.withOldContent(changes)
	return repo, files, err
}

// changes returns what differs between the working tree and a commit, including files that git doesn't track yet. A
// submodule is one change, whatever differs in it.
func (r *repository) changes(base string) ([]rawChange, error) {
	var diff, untracked, ignored, tracked []byte
	command := func(out *[]byte, args ...string) func() error {
		return func() (err error) {
			*out, err = r.git(nil, args...)
			return err
		}
	}
	err := inParallel(
		// Without the last options, settings of the user could hide a change. Submodules are looked at below.
		command(&diff, "diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--ignore-submodules=dirty", base),
		command(&untracked, "ls-files", "--others", "--exclude-standard", "-z"),
		command(&ignored, "ls-files", "--others", "--ignored", "--exclude-standard", "-z"),
		command(&tracked, "ls-files", "-v", "-s", "-z"),
	)
	if err != nil {
		return nil, err
	}

	changes, err := parseRawDiff(diff)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, change := range changes {
		seen[change.path] = true
	}
	r.shown = make(map[string]bool)
	for _, path := range split(untracked) {
		r.shown[r.path(path)] = true
		// If it was removed from the index only, the diff has it with its old content.
		if !seen[path] {
			changes = append(changes, rawChange{path: path, oldMode: noMode})
		}
	}
	for _, path := range split(ignored) {
		if !strings.HasSuffix(path, "/") {
			r.hidden = append(r.hidden, r.path(path))
		} else if err := r.hideFolder(r.path(path)); err != nil { // It has a repository of its own.
			return nil, err
		}
	}

	var unchecked, submodules []trackedFile
	for _, line := range split(tracked) {
		file, err := parseTracked(line)
		switch {
		case err != nil:
			return nil, err
		case file.mode != submoduleMode:
			r.shown[r.path(file.path)] = true
			if (file.assumed || file.skipped) && !seen[file.path] {
				unchecked = append(unchecked, file)
			}
		case exists(filepath.Join(r.path(file.path), ".git")):
			submodules = append(submodules, file)
		default:
			// It was not fetched, or its files are here without a repository. git shows no change of those.
			if err := r.hideFolder(r.path(file.path)); err != nil {
				return nil, err
			}
		}
	}
	different, err := r.compareUnchecked(unchecked)
	if err != nil {
		return nil, err
	}
	changes = append(changes, different...)

	// git can look into submodules too, but settings and marks of single files can hide a change there.
	inSubmodules := make([]bool, len(submodules))
	var lookInto []func() error
	for i, file := range submodules {
		submodule := &repository{root: r.path(file.path), env: without(r.env, repositoryVariables...)}
		r.submodules = append(r.submodules, submodule)
		lookInto = append(lookInto, func() error {
			changes, err := submodule.changes("HEAD")
			inSubmodules[i] = len(changes) > 0
			if err != nil {
				return fmt.Errorf("submodule %s: %w", file.path, err)
			}
			return nil
		})
	}
	if err := inParallel(lookInto...); err != nil {
		return nil, err
	}
	for i, file := range submodules {
		if inSubmodules[i] && !seen[file.path] {
			changes = append(changes, rawChange{path: file.path, oldMode: submoduleMode, newMode: submoduleMode})
		}
	}
	return changes, nil
}

// hideFolder adds the files of a folder that git doesn't look into.
func (r *repository) hideFolder(folder string) error {
	return filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil // It can disappear at any time.
		case err != nil:
			return err
		case entry.IsDir() && entry.Name() == ".git":
			return filepath.SkipDir
		case !entry.IsDir():
			r.hidden = append(r.hidden, path)
		}
		return nil
	})
}

// shows reports whether git shows if a file changes. It is false for a file that didn't exist when git was asked.
func (r *repository) shows(path string) bool {
	for _, submodule := range r.submodules {
		if isBelow(path, submodule.root) {
			return submodule.shows(path)
		}
	}
	return r.shown[path]
}

// allHidden returns the files that git doesn't show changes of, also those in submodules.
func (r *repository) allHidden() []string {
	hidden := slices.Clone(r.hidden)
	for _, submodule := range r.submodules {
		hidden = append(hidden, submodule.allHidden()...)
	}
	return hidden
}

// Environment variables that say which repository git uses. Hooks have some of them. They don't apply to submodules. This is
// the relevant part of what "git rev-parse --local-env-vars" lists.
var repositoryVariables = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR", "GIT_IMPLICIT_WORK_TREE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE", "GIT_REPLACE_REF_BASE", "GIT_NO_REPLACE_OBJECTS",
	"GIT_INTERNAL_SUPER_PREFIX",
}

// without returns an environment without some variables.
func without(env []string, names ...string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return slices.Contains(names, name)
	})
}

func openRepository(dir string) (*repository, error) {
	r := &repository{root: dir, env: append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")} // Don't get in the way of other git commands.
	if os.Getenv("GIT_DIR") != "" {
		if err := r.keepWorkTree(); err != nil {
			return nil, err
		}
	}
	root, err := r.git(nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, noRepository(err)
	}
	r.root = filepath.FromSlash(strings.TrimSuffix(string(root), "\n"))
	return r, nil
}

func noRepository(err error) error {
	var gitErr *gitError
	if errors.As(err, &gitErr) {
		// It can also belong to another user, for example in a container. Then git says how to allow that.
		return fmt.Errorf("-since needs a git repository: %s", gitErr.stderr)
	}
	return fmt.Errorf("-since needs git: %w", err)
}

// keepWorkTree handles GIT_DIR, which git sets for some hooks. git then takes the folder that it runs in as the top of the
// working tree, and paths in the environment start there too. That is the folder of the user, not that of the module.
func (r *repository) keepWorkTree() error {
	here := &repository{env: r.env}
	out, err := here.git(nil, "rev-parse", "--absolute-git-dir", "--show-toplevel")
	if err != nil {
		return noRepository(err)
	}
	gitDir, top, _ := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")

	plain := without(r.env, "GIT_DIR", "GIT_WORK_TREE")
	found, err := (&repository{root: r.root, env: plain}).git(nil, "rev-parse", "--absolute-git-dir")
	if err == nil && strings.TrimSuffix(string(found), "\n") == gitDir && os.Getenv("GIT_WORK_TREE") == "" {
		r.env = plain // git finds the same repository by itself, and knows its working tree better.
		return nil
	}
	r.env = append(plain, "GIT_DIR="+gitDir, "GIT_WORK_TREE="+top)
	return nil
}

// path returns the absolute path of a file in the repository.
func (r *repository) path(name string) string { return filepath.Join(r.root, filepath.FromSlash(name)) }

// contains reports whether an absolute path is in the repository.
func (r *repository) contains(path string) bool { return path == r.root || isBelow(path, r.root) }

// mergeBase returns the last commit that a ref and HEAD have in common.
func (r *repository) mergeBase(ref string) (string, error) {
	unknown := fmt.Errorf(`git doesn't know %q. If it is a branch of a remote, fetch it first, for example with "git fetch origin main"`, ref)
	if strings.HasPrefix(ref, "-") {
		return "", unknown // No ref starts like this, but options do.
	}
	// From here on, only the hash is used, so that the ref can't be taken for anything else.
	hash, err := r.git(nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", unknown
	}
	base, err := r.git(nil, "merge-base", strings.TrimSpace(string(hash)), "HEAD")
	if err == nil {
		return strings.TrimSpace(string(base)), nil
	}
	if shallow, err := r.git(nil, "rev-parse", "--is-shallow-repository"); err == nil && strings.TrimSpace(string(shallow)) == "true" {
		return "", fmt.Errorf(`%q and HEAD have no common commit in this shallow clone. Fetch the history with "git fetch --unshallow", `+
			`or set "fetch-depth: 0" for actions/checkout`, ref)
	}
	var gitErr *gitError
	if errors.As(err, &gitErr) && gitErr.stderr != "" {
		return "", err
	}
	return "", fmt.Errorf("%q and HEAD have no common commit", ref)
}

// rawChange is a file in the output of git diff --raw.
type rawChange struct {
	path             string // From the root of the repository.
	oldMode, newMode string
	oldID            string // Of its old content.
	unreadable       bool   // It isn't known whether it really changed, and how.
}

func parseRawDiff(out []byte) ([]rawChange, error) {
	var changes []rawChange
	fields := split(out)
	for i := 0; i+1 < len(fields); i += 2 {
		// ":100644 100644 <old id> <new id> M", and then the path.
		info := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(info) != 5 {
			return nil, fmt.Errorf("git diff: unexpected output %q", fields[i])
		}
		changes = append(changes, rawChange{path: fields[i+1], oldMode: info[0], newMode: info[1], oldID: info[2]})
	}
	return changes, nil
}

// trackedFile is a file in the output of git ls-files.
type trackedFile struct {
	path, mode, id string

	// Whether git was told not to look for changes in it, with --assume-unchanged or --skip-worktree. The second one also
	// means that the file can be missing on purpose, in a sparse checkout.
	assumed, skipped bool
}

func parseTracked(line string) (trackedFile, error) {
	// "H 100644 <id> 0\t<path>". A lower-case letter means --assume-unchanged, and an S --skip-worktree.
	info, path, ok := strings.Cut(line, "\t")
	fields := strings.Fields(info)
	if !ok || len(fields) != 4 {
		return trackedFile{}, fmt.Errorf("git ls-files: unexpected output %q", line)
	}
	tag := strings.ToUpper(fields[0])
	return trackedFile{path, fields[1], fields[2], fields[0] != tag, tag == "S"}, nil
}

// compareUnchecked returns those files that really differ, out of the ones that git was told not to check. git knows them
// as they are in the index, and the diff doesn't have them, so that is also what they were in the old commit.
func (r *repository) compareUnchecked(files []trackedFile) ([]rawChange, error) {
	var changes []rawChange
	var present []trackedFile
	var names strings.Builder
	for _, file := range files {
		switch {
		case !exists(r.path(file.path)):
			if !file.skipped {
				changes = append(changes, rawChange{path: file.path, oldMode: file.mode, newMode: noMode, oldID: file.id})
			}
		case file.mode == symlinkMode || strings.Contains(file.path, "\n"):
			// git can't be asked about these, so they count as changed.
			changes = append(changes, rawChange{path: file.path, unreadable: true})
		default:
			present = append(present, file)
			fmt.Fprintln(&names, file.path)
		}
	}
	if len(present) == 0 {
		return changes, nil
	}

	// This applies the filters of the repository, for example for the ends of lines.
	out, err := r.git([]byte(names.String()), "hash-object", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) != len(present) {
		return nil, fmt.Errorf("git hash-object: %d ids for %d files", len(ids), len(present))
	}
	for i, file := range present {
		if ids[i] != file.id {
			changes = append(changes, rawChange{path: file.path, oldMode: file.mode, newMode: file.mode, oldID: file.id})
		}
	}
	return changes, nil
}

// withOldContent reads the old content of the changed files that are compared by it.
func (r *repository) withOldContent(changes []rawChange) ([]changedFile, error) {
	var files []changedFile
	var ids strings.Builder
	var needed []int // The files that the ids belong to.
	for _, change := range changes {
		file := changedFile{path: r.path(change.path), origin: compared}
		switch {
		case change.unreadable || isSpecial(change.oldMode) || isSpecial(change.newMode):
			file.origin = unreadable
		case change.oldMode != noMode && needsContent(change.path):
			fmt.Fprintln(&ids, change.oldID)
			needed = append(needed, len(files))
		}
		files = append(files, file)
	}
	if len(needed) == 0 {
		return files, nil
	}

	out, stderr, err := r.run([]byte(ids.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	// "<id> blob <size>\n<content>\n" for each, or "<id> missing\n".
	reader := bufio.NewReader(bytes.NewReader(out))
	for _, i := range needed {
		header, err := reader.ReadString('\n')
		fields := strings.Fields(header)
		if err != nil || len(fields) != 3 {
			return nil, fmt.Errorf("git can't read the old version of %s: %s", filepath.ToSlash(relativeTo(r.root, files[i].path)),
				strings.TrimSpace(header+" "+string(stderr)))
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("git cat-file: unexpected output %q", header)
		}
		files[i].old = make([]byte, size)
		if _, err := io.ReadFull(reader, files[i].old); err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		if _, err := reader.Discard(1); err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
	}
	return files, nil
}

func isSpecial(mode string) bool { return mode == symlinkMode || mode == submoduleMode }

// needsContent reports whether the old content of a file is of any use. All others are only known by their path.
func needsContent(path string) bool {
	name := path[strings.LastIndex(path, "/")+1:]
	return strings.HasSuffix(name, ".go") || name == "go.mod" || name == "go.sum"
}

// split splits output that ends each part with a zero byte.
func split(out []byte) []string {
	if len(out) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

// gitError is a git command that failed.
type gitError struct {
	args   []string
	stderr string
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), e.stderr)
}

// git runs a git command at the top of the working tree and returns its output. Paths start there too. The error is a
// *gitError, unless git can't be started.
func (r *repository) git(stdin []byte, args ...string) ([]byte, error) {
	out, _, err := r.run(stdin, args...)
	return out, err
}

func (r *repository) run(stdin []byte, args ...string) (stdout, stderr []byte, err error) {
	var outBuf, errBuf bytes.Buffer
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = r.root, r.env
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &outBuf, &errBuf
	err = cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		err = &gitError{args, strings.TrimSpace(errBuf.String())}
	}
	return outBuf.Bytes(), errBuf.Bytes(), err
}

// inParallel runs functions at the same time, but not too many, and returns their errors.
func inParallel(functions ...func() error) error {
	errs := make([]error, len(functions))
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, function := range functions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = function()
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}
