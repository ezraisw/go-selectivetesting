package selectivetesting

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// findChanges finds the changed files before anything is loaded, so that mistakes show early. It returns the repository if
// they come from git.
func (fa *FileAnalyzer) findChanges() (*changes.Repository, error) {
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

	var repo *changes.Repository
	var err error
	switch {
	case fa.testAll: // It doesn't matter what changed.
	case fa.since != nil && *fa.since == "":
		err = errors.New("WithSince needs a commit, branch or tag")
	case fa.since != nil:
		repo, fa.changed, err = changes.Since(fa.moduleDir, *fa.since)
	case fa.diff != nil:
		fa.changed, err = changes.FromDiff(fa.diff.content, fa.diff.baseDir)
		if err == nil && len(fa.changed) == 0 && len(bytes.TrimSpace(fa.diff.content)) == 0 {
			fa.always.notes = append(fa.always.notes, "the diff is empty, so nothing is selected. Check the command that wrote it")
		}
	default:
		fa.changed = changes.FromList(fa.notableFileNames.ToSlice())
	}
	return repo, err
}

// diffSource is a unified diff, and the folder that its paths start from.
type diffSource struct {
	content []byte
	baseDir string
}

// addNotComparable adds what the build uses, but git doesn't show changes of. It counts as changed on every run. Otherwise
// changes in generated files, for example, could go untested without anyone noticing.
func (fa *FileAnalyzer) addNotComparable(repo *changes.Repository) {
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
	for _, file := range repo.Hidden() {
		if fa.isData(file) {
			used.Add(file)
		}
	}

	outside := make(map[*localModule]bool)
	for _, m := range fa.index.modules {
		outside[m] = !repo.Contains(m.dir)
	}
	var hidden []string
	for file := range used {
		// A symlink can lead out of the repository. If the whole module is outside, that is covered below.
		if !repo.Shows(file) && (repo.Contains(file) || file == work || !outside[fa.index.moduleOf(file)]) {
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
			fa.changed = append(fa.changed, changes.File{Path: file, Origin: changes.Unreadable})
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
func (fa *FileAnalyzer) builtFiles(repo *changes.Repository) util.Set[string] {
	files := util.NewSet[string]()
	add := func(pkg *packages.Package, file string) {
		if isLocal(pkg) || repo.Contains(file) {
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
	if len(fa.changed) == 0 || slices.ContainsFunc(fa.changed, func(file changes.File) bool {
		folder := resolveFolder(filepath.Dir(file.Path))
		return util.Exists(file.Path) || len(fa.index.folders[folder]) > 0 || folder != base && util.Exists(folder)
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
		paths = append(paths, util.RelativeTo(m.dir, file))
	}
	return slices.ContainsFunc(fa.ignore, func(pattern string) bool {
		return slices.ContainsFunc(paths, func(path string) bool { return util.MatchFilePattern(pattern, path) })
	})
}
