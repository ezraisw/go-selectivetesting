package selectivetesting

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/ezraisw/go-selectivetesting/internal/util"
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
	if fa.testAll {
		return nil, nil // It doesn't matter what changed.
	}
	if fa.since == "" {
		fa.changed = listedFiles(fa.notableFileNames.ToSlice())
		return nil, nil
	}
	if fa.notableFileNames.Len() > 0 {
		return nil, errors.New("use only one of WithSince and a list of files")
	}
	repo, files, err := changesSince(fa.moduleDir, fa.since)
	fa.changed = files
	return repo, err
}

// addNotComparable adds what the build uses, but git doesn't show changes of. It counts as changed on every run. Otherwise
// changes in generated files, for example, could go untested without anyone noticing.
func (fa *FileAnalyzer) addNotComparable(repo *repository) error {
	used := util.NewSet[string]()
	for file, known := range fa.index.files {
		if slices.ContainsFunc(known, func(f knownFile) bool { return f.kind != excludedFile && fa.index.inGraph.Has(f.pkg) }) {
			used.Add(file)
		}
	}
	for _, pkg := range fa.loaded.graph {
		for _, file := range pkg.EmbedFiles {
			used.Add(resolveFile(file))
		}
	}
	work := workspaceFile(fa.index.dir)
	if work != "" {
		work = resolveFile(work)
		used.Add(work)
	}

	hidden, err := repo.ignored(used.ToSlice())
	if err != nil {
		return err
	}
	outside := make(map[*localModule]bool)
	for _, m := range fa.index.modules {
		outside[m] = !repo.contains(m.dir)
	}
	for file := range used {
		// A symlink can lead out of the repository. If the whole module is outside, that is covered below.
		if !repo.contains(file) && (file == work || !outside[fa.index.moduleOf(file)]) {
			hidden = append(hidden, file)
		}
	}
	slices.Sort(hidden)

	var names []string
	for _, file := range hidden {
		switch {
		case file == work:
			// It is personal in most projects, and would select everything on every run.
			fa.always.notes = append(fa.always.notes, fmt.Sprintf("git doesn't show changes of %s. If it changed, run all tests.", fa.relativePath(file)))
		case !fa.isExempt(file):
			fa.changed = append(fa.changed, changedFile{path: file, origin: unreadable})
			names = append(names, fa.relativePath(file))
		}
	}
	if len(names) > 0 {
		example := names[0]
		if len(names) > 1 {
			example += fmt.Sprintf(" and %d more", len(names)-1)
		}
		fa.always.notes = append(fa.always.notes, fmt.Sprintf(
			`git doesn't show changes of files that the build uses, so they count as changed on every run: %s. `+
				`If they can't change without another file, add them to "ignore".`, example))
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
	return nil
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
