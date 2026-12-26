package selectivetesting

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/patch"
	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// changedFile is a file that differs between two versions.
type changedFile struct {
	path   string
	old    []byte // Its old content, if its origin is compared. nil if it didn't exist.
	origin origin
}

// origin says where a changed file comes from, and so what is known about its old version.
type origin int

const (
	listed     origin = iota // From a list of files, which doesn't say what they were like before.
	compared                 // The old content is known.
	unreadable               // The old content should be known, but isn't. What the file may have lost counts as well.
)

// listedFiles returns files that are only known by their path.
func listedFiles(paths []string) []changedFile {
	files := make([]changedFile, 0, len(paths))
	for _, path := range paths {
		files = append(files, changedFile{path: path})
	}
	return files
}

// findChanges finds the changed files before anything is loaded, so that mistakes show early. It returns the repository if
// they come from git.
func (fa *FileAnalyzer) findChanges() (*repository, error) {
	fa.changed, fa.always = nil, impact{}
	sources := 0
	for _, used := range []bool{fa.since != nil, fa.diff != nil, fa.notableFileNames.Len() > 0} {
		if used {
			sources++
		}
	}
	if sources > 1 {
		return nil, errors.New("use only one of WithSince, WithDiff and a list of files")
	}

	var repo *repository
	var err error
	switch {
	case fa.testAll: // It doesn't matter what changed.
	case fa.since != nil && *fa.since == "":
		err = errors.New("WithSince needs a commit, branch or tag")
	case fa.since != nil:
		repo, fa.changed, err = changesSince(fa.moduleDir, *fa.since)
	case fa.diff != nil:
		fa.changed, err = changesFromDiff(fa.diff.content, fa.diff.baseDir)
		if err == nil && len(fa.changed) == 0 && len(bytes.TrimSpace(fa.diff.content)) == 0 {
			fa.always.notes = append(fa.always.notes, "the diff is empty, so nothing is selected. Check the command that wrote it")
		}
	default:
		fa.changed = listedFiles(fa.notableFileNames.ToSlice())
	}
	return repo, err
}

// diffSource is a unified diff, and the folder that its paths start from.
type diffSource struct {
	content []byte
	baseDir string
}

// changesFromDiff returns the files in a unified diff. The files on disk are the new version, and the old one comes from
// undoing the diff.
func changesFromDiff(diff []byte, baseDir string) ([]changedFile, error) {
	parsed, err := patch.Parse(diff)
	if err != nil {
		return nil, err
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	path := func(name string) string {
		if name = filepath.FromSlash(name); filepath.IsAbs(name) {
			return name
		}
		return filepath.Join(base, name)
	}

	created := make(map[string]bool)
	for _, f := range parsed {
		created[f.New] = true
	}
	// A file system can take "A.go" and "a.go" for the same file. Then it exists under its old name too.
	sameFile := func(f patch.File) bool {
		old, err1 := os.Stat(path(f.Old))
		current, err2 := os.Stat(path(f.New))
		return strings.EqualFold(f.Old, f.New) && err1 == nil && err2 == nil && os.SameFile(old, current)
	}
	var files []changedFile
	for _, f := range parsed {
		if f.New != "" && !exists(path(f.New)) {
			return nil, fmt.Errorf("the diff doesn't match: %s doesn't exist. The paths of a diff are relative to -relativepath", f.New)
		}
		if f.Old != "" && !created[f.Old] && exists(path(f.Old)) && !sameFile(f) {
			return nil, fmt.Errorf("the diff deletes %s, but it still exists", f.Old)
		}

		var old []byte
		origin := compared
		switch {
		case f.Special || f.Binary && (needsContent(f.Old) || needsContent(f.New)):
			origin = unreadable
		case f.Old != "" && needsContent(f.Old):
			var current []byte
			if f.New != "" {
				if current, err = os.ReadFile(path(f.New)); err != nil {
					return nil, err
				}
			}
			if old, err = f.Undo(current); err != nil {
				return nil, fmt.Errorf("the diff doesn't match %s: %w", cmp.Or(f.New, f.Old), err)
			}
		}
		if f.Old != "" {
			files = append(files, changedFile{path(f.Old), old, origin})
		}
		if f.New != "" && f.New != f.Old {
			files = append(files, changedFile{path: path(f.New), origin: origin})
		}
	}
	return files, nil
}

// addNotComparable adds what the build uses, but git doesn't show changes of. It counts as changed on every run. Otherwise
// changes in generated files, for example, could go untested without anyone noticing.
func (fa *FileAnalyzer) addNotComparable(repo *repository) {
	if len(fa.changed) == 0 {
		// For example on the main branch itself, after merging.
		fa.always.notes = append(fa.always.notes, fmt.Sprintf("nothing changed since the last commit that %q and HEAD have in common", *fa.since))
	}

	used := fa.builtFiles(repo)
	work := workspaceFile(fa.index.dir)
	if work != "" {
		work = resolveFile(work)
		used.Add(work)
	}
	for _, file := range repo.allHidden() {
		if fa.isData(file) {
			used.Add(file)
		}
	}

	outside := make(map[*localModule]bool)
	for _, m := range fa.index.modules {
		outside[m] = !repo.contains(m.dir)
	}
	var hidden []string
	for file := range used {
		// A symlink can lead out of the repository. If the whole module is outside, that is covered below.
		if !repo.shows(file) && (repo.contains(file) || file == work || !outside[fa.index.moduleOf(file)]) {
			hidden = append(hidden, file)
		}
	}
	slices.Sort(hidden)

	var counted, exempt []string
	for _, file := range hidden {
		switch {
		case file == work:
			// It is personal in most projects, and would select everything on every run.
			fa.always.notes = append(fa.always.notes, fmt.Sprintf("git doesn't show changes of %s. If it changed, run all tests.", fa.relativePath(file)))
		case fa.isExempt(file):
			exempt = append(exempt, fa.relativePath(file))
		default:
			fa.changed = append(fa.changed, changedFile{path: file, origin: unreadable})
			counted = append(counted, fa.relativePath(file))
		}
	}
	const about = "git doesn't show changes of files that the build or a test uses, "
	if len(counted) > 0 {
		fa.always.notes = append(fa.always.notes, about+"so they count as changed on every run: "+firstOf(counted)+
			`. If they can't change without another file, add them to "ignore".`)
	}
	if len(exempt) > 0 {
		// The pattern can be meant for other files.
		fa.always.notes = append(fa.always.notes, about+`and "ignore" says that they don't matter: `+firstOf(exempt))
	}

	for _, m := range fa.index.modules {
		if !outside[m] || fa.isExempt(filepath.Join(m.dir, "go.mod")) {
			continue
		}
		for _, pkg := range m.pkgs {
			fa.always.dependents = append(fa.always.dependents, pkg.PkgPath)
		}
		rel := fa.relativePath(m.dir)
		fa.always.notes = append(fa.always.notes, fmt.Sprintf(
			`%s is outside of the git repository, so it counts as changed on every run. If it can't change, add "%s/..." to "ignore".`, rel, rel))
	}
}

// builtFiles returns the files that the packages in the graph are built from, apart from those that can't change without
// go.mod or another version of Go: vendored packages, downloaded modules and the standard library.
func (fa *FileAnalyzer) builtFiles(repo *repository) util.Set[string] {
	files := util.NewSet[string]()
	add := func(pkg *packages.Package, file string) {
		if isLocal(pkg) || repo.contains(file) {
			files.Add(file)
		}
	}
	for file, known := range fa.index.files {
		for _, f := range known {
			if f.kind != excludedFile && fa.index.inGraph.Has(f.pkg) {
				add(f.pkg, file)
			}
		}
	}
	for _, pkg := range fa.loaded.graph {
		for _, file := range pkg.EmbedFiles {
			add(pkg, resolveFile(file))
		}
	}
	return files
}

// firstOf returns the first name, and how many there are.
func firstOf(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return fmt.Sprintf("%s and %d more", names[0], len(names)-1)
}

// isData reports whether a test can read a file, because it is test data or the configuration says so.
func (fa *FileAnalyzer) isData(file string) bool {
	var im impact
	if strings.Contains(filepath.ToSlash(file), "/testdata/") { // There can be many other files.
		fa.addTestData(&im, file)
	}
	fa.addMiscUsages(&im, file, file)
	return len(im.packages)+len(im.dependents)+len(im.decls) > 0
}

// checkDeletions handles a diff that only deletes files. If anything else is in a diff, it has to match the files on disk.
// Here, the only sign that the paths start from the right folder is that a deleted file was next to something. Without one,
// the change is unknown.
func (fa *FileAnalyzer) checkDeletions() {
	base := resolveFolder(fa.diff.baseDir)
	if len(fa.changed) == 0 || slices.ContainsFunc(fa.changed, func(file changedFile) bool {
		folder := resolveFolder(filepath.Dir(file.path))
		return exists(file.path) || len(fa.index.folders[folder]) > 0 || folder != base && exists(folder)
	}) {
		return
	}
	fa.always.everything = append(fa.always.everything,
		"the diff only deletes files, and nothing shows that its paths are right. They are relative to -relativepath")
}

// isExempt reports whether the user says that a file can't affect tests on its own. The path can start at the folder of the
// module or, for other modules, also at theirs.
func (fa *FileAnalyzer) isExempt(file string) bool {
	paths := []string{fa.relativePath(file)}
	if m := fa.index.moduleOf(file); m != nil {
		paths = append(paths, relativeTo(m.dir, file))
	}
	return slices.ContainsFunc(fa.ignore, func(pattern string) bool {
		return slices.ContainsFunc(paths, func(path string) bool { return util.MatchFilePattern(pattern, path) })
	})
}
