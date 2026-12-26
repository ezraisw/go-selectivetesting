package selectivetesting

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// repository is a git repository with a working tree.
type repository struct {
	root       string
	submodules []string // Their folders.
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
	base, err := mergeBase(dir, ref)
	if err != nil {
		return nil, nil, err
	}

	var diff, untracked, tracked []byte
	err = inParallel(
		func() (err error) {
			// Without the last options, settings of the user could hide a change.
			diff, err = git(dir, nil, "diff", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--no-relative",
				"--ignore-submodules=none", base)
			return err
		},
		func() (err error) {
			untracked, err = git(dir, nil, "ls-files", "--others", "--exclude-standard", "-z", "--full-name", "--", ":/")
			return err
		},
		func() (err error) {
			tracked, err = git(dir, nil, "ls-files", "-v", "-s", "-z", "--full-name", "--", ":/")
			return err
		},
	)
	if err != nil {
		return nil, nil, err
	}

	changes, err := parseRawDiff(diff)
	if err != nil {
		return nil, nil, err
	}
	seen := make(map[string]bool)
	for _, change := range changes {
		seen[change.path] = true
	}
	var unchecked []trackedFile
	for _, line := range split(tracked) {
		file, err := parseTracked(line)
		if err != nil {
			return nil, nil, err
		}
		if file.mode == submoduleMode {
			repo.submodules = append(repo.submodules, repo.path(file.path))
		} else if (file.assumed || file.skipped) && !seen[file.path] {
			unchecked = append(unchecked, file)
		}
	}
	different, err := repo.compareUnchecked(unchecked)
	if err != nil {
		return nil, nil, err
	}
	changes = append(changes, different...)

	files, err := repo.withOldContent(changes)
	if err != nil {
		return nil, nil, err
	}
	for _, path := range split(untracked) {
		// If it was removed from the index only, the diff has it with its old content.
		if !seen[path] {
			files = append(files, changedFile{path: repo.path(path), origin: compared})
		}
	}
	return repo, files, nil
}

func openRepository(dir string) (*repository, error) {
	root, err := git(dir, nil, "rev-parse", "--show-toplevel")
	var gitErr *gitError
	switch {
	case errors.As(err, &gitErr):
		// It can also belong to another user, for example in a container. Then git says how to allow that.
		return nil, fmt.Errorf("-since needs a git repository: %s", gitErr.stderr)
	case err != nil:
		return nil, fmt.Errorf("-since needs git: %w", err)
	}
	return &repository{root: filepath.FromSlash(strings.TrimSuffix(string(root), "\n"))}, nil
}

// path returns the absolute path of a file in the repository.
func (r *repository) path(name string) string { return filepath.Join(r.root, filepath.FromSlash(name)) }

// contains reports whether an absolute path is in the repository.
func (r *repository) contains(path string) bool { return path == r.root || isBelow(path, r.root) }

// mergeBase returns the last commit that a ref and HEAD have in common.
func mergeBase(dir, ref string) (string, error) {
	// From here on, only the hash is used, so that the ref can't be taken for anything else.
	hash, err := git(dir, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf(`git doesn't know %q. If it is a branch of a remote, fetch it first, for example with "git fetch origin main"`, ref)
	}
	base, err := git(dir, nil, "merge-base", strings.TrimSpace(string(hash)), "HEAD")
	if err == nil {
		return strings.TrimSpace(string(base)), nil
	}
	if shallow, err := git(dir, nil, "rev-parse", "--is-shallow-repository"); err == nil && strings.TrimSpace(string(shallow)) == "true" {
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
		changes = append(changes, rawChange{fields[i+1], info[0], info[1], info[2]})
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
				changes = append(changes, rawChange{file.path, file.mode, noMode, file.id})
			}
		case file.mode == symlinkMode || strings.Contains(file.path, "\n"):
			// git can't be asked about these, so they count as changed.
			changes = append(changes, rawChange{file.path, symlinkMode, symlinkMode, file.id})
		default:
			present = append(present, file)
			fmt.Fprintln(&names, file.path)
		}
	}
	if len(present) == 0 {
		return changes, nil
	}

	// This applies the filters of the repository, for example for the ends of lines.
	out, err := git(r.root, []byte(names.String()), "hash-object", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) != len(present) {
		return nil, fmt.Errorf("git hash-object: %d ids for %d files", len(ids), len(present))
	}
	for i, file := range present {
		if ids[i] != file.id {
			changes = append(changes, rawChange{file.path, file.mode, file.mode, file.id})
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
		case isSpecial(change.oldMode) || isSpecial(change.newMode):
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

	out, stderr, err := runGit(r.root, []byte(ids.String()), "cat-file", "--batch")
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
	return slices.DeleteFunc(files, func(file changedFile) bool {
		// Only its mode changed, which doesn't matter to the compiler.
		return file.old != nil && filepath.Ext(file.path) == ".go" && hasContent(file.path, file.old)
	}), nil
}

func isSpecial(mode string) bool { return mode == symlinkMode || mode == submoduleMode }

// needsContent reports whether the old content of a file is of any use. All others are only known by their path.
func needsContent(path string) bool {
	name := path[strings.LastIndex(path, "/")+1:]
	return strings.HasSuffix(name, ".go") || name == "go.mod" || name == "go.sum"
}

func hasContent(path string, want []byte) bool {
	content, err := os.ReadFile(path)
	return err == nil && bytes.Equal(content, want)
}

// ignored returns those files of the repository that git ignores and doesn't track. The paths have to be absolute and
// without symlinks in their folder. It asks each submodule about its own files.
func (r *repository) ignored(files []string) ([]string, error) {
	var own strings.Builder
	inSubmodule := make(map[string][]string)
	for _, file := range files {
		if i := slices.IndexFunc(r.submodules, func(submodule string) bool { return isBelow(file, submodule) }); i >= 0 {
			inSubmodule[r.submodules[i]] = append(inSubmodule[r.submodules[i]], file)
		} else if isBelow(file, r.root) {
			own.WriteString(file + "\x00")
		}
	}

	var ignored []string
	if own.Len() > 0 {
		out, err := git(r.root, []byte(own.String()), "check-ignore", "--stdin", "-z")
		var gitErr *gitError
		if err != nil && !(errors.As(err, &gitErr) && gitErr.code == 1) { // It is 1 if there are none.
			return nil, err
		}
		for _, file := range split(out) {
			ignored = append(ignored, filepath.FromSlash(file))
		}
	}
	for folder, files := range inSubmodule {
		submodule, err := openRepository(folder)
		if err != nil {
			return nil, err
		}
		tracked, err := git(folder, nil, "ls-files", "-v", "-s", "-z", "--full-name", "--", ":/")
		if err != nil {
			return nil, err
		}
		for _, line := range split(tracked) {
			if file, err := parseTracked(line); err == nil && file.mode == submoduleMode {
				submodule.submodules = append(submodule.submodules, submodule.path(file.path))
			}
		}
		more, err := submodule.ignored(files)
		if err != nil {
			return nil, err
		}
		ignored = append(ignored, more...)
	}
	slices.Sort(ignored)
	return ignored, nil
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
	code   int
	stderr string
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), e.stderr)
}

// git runs a git command in a folder and returns its output. The error is a *gitError, unless git can't be started.
func git(dir string, stdin []byte, args ...string) ([]byte, error) {
	out, _, err := runGit(dir, stdin, args...)
	return out, err
}

func runGit(dir string, stdin []byte, args ...string) (stdout, stderr []byte, err error) {
	var outBuf, errBuf bytes.Buffer
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0") // Don't get in the way of other git commands.
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &outBuf, &errBuf
	err = cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		err = &gitError{args, exitErr.ExitCode(), strings.TrimSpace(errBuf.String())}
	}
	return outBuf.Bytes(), errBuf.Bytes(), err
}

// inParallel runs functions at the same time and returns their errors.
func inParallel(functions ...func() error) error {
	errs := make([]error, len(functions))
	done := make(chan struct{})
	for i, function := range functions {
		go func() {
			errs[i] = function()
			done <- struct{}{}
		}()
	}
	for range functions {
		<-done
	}
	return errors.Join(errs...)
}
