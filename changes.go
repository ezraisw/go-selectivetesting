package selectivetesting

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// defaultIgnore are patterns of files that don't affect tests, unless a rule knows better.
var defaultIgnore = []string{"*.md", "LICENSE*", ".gitignore", ".editorconfig", ".github/..."}

// classify returns what the changed files affect directly.
//
// A change is unsure unless a rule says how to follow it. All rules that know a file are added together. If none does,
// everything is affected, apart from files that can't matter.
func (fa *FileAnalyzer) classify(files []changedFile) impact {
	var im impact
	done := fa.compareGoFiles(&im, files)
	for _, changed := range files {
		abs, err := filepath.Abs(changed.path)
		if err != nil {
			abs = changed.path
		}
		file := resolveFile(abs)

		// Each rule has to run, so these can't be combined with ||.
		known := fa.addMiscUsages(&im, abs, file)
		for _, name := range append([]linkedPath{{file, true}}, fa.index.linksTo(file)...) {
			found := fa.addPackageFile(&im, name.path, changed.origin, done[name.path])
			found = fa.addEmbeddedFile(&im, name.path) || found
			found = fa.addTestData(&im, name.path) || found
			found = fa.addModuleFile(&im, name.path, changedFile{file, changed.old, changed.origin}) || found
			known = known || found && name.exact
		}
		if !known {
			fa.addUnknownFile(&im, file)
		}
	}
	return im
}

// relativePath returns the path of a file from the folder of the module, separated by slashes. It starts with "../" for
// files outside of the module.
func (fa *FileAnalyzer) relativePath(file string) string { return relativeTo(fa.index.dir, file) }

func relativeTo(folder, file string) string {
	rel, err := filepath.Rel(folder, file)
	if err != nil {
		return filepath.ToSlash(file)
	}
	return filepath.ToSlash(rel)
}

// addMiscUsages adds what the configuration says about a file. The patterns can contain the path as the user sees it, so
// that is matched too.
func (fa *FileAnalyzer) addMiscUsages(im *impact, abs, file string) bool {
	if len(fa.miscUsages) == 0 {
		return false
	}
	// git gives the path without symlinks, but the user can have opened the module through one.
	given, resolved := fa.moduleFolder()
	paths := []string{abs, file, filepath.Join(given, filepath.FromSlash(relativeTo(resolved, file)))}
	known := false
	for _, miscUsage := range fa.miscUsages {
		if !slices.ContainsFunc(paths, miscUsage.Regexp.MatchString) {
			continue
		}
		known = true
		for _, user := range miscUsage.UsedBy {
			decls := fa.miscUserDecls(user)
			if len(decls) == 0 {
				im.notes = append(im.notes, fmt.Sprintf("miscUsages says that %s is used by %s, but finds nothing there",
					fa.relativePath(file), user.PkgPath))
			}
			im.decls = append(im.decls, decls...)
		}
	}
	return known
}

func (fa *FileAnalyzer) miscUserDecls(user MiscUser) []*decl {
	var decls []*decl

	// Is recursive?
	if strings.HasSuffix(user.PkgPath, "/...") {
		for pkgPath, pkgDecls := range fa.graph.pkgs {
			if util.MatchPkgPattern(user.PkgPath, pkgPath) {
				decls = append(decls, pkgDecls...)
			}
		}
		return decls
	}

	if user.All {
		return fa.graph.pkgs[user.PkgPath]
	}
	for _, fileName := range user.FileNames {
		decls = append(decls, fa.graph.declsIn(filepath.Join(fa.loaded.folder(user.PkgPath), fileName))...)
	}
	for _, objName := range user.ObjNames {
		decls = append(decls, fa.graph.named(user.PkgPath, objName)...)
	}
	return decls
}

// addPackageFile adds what a source file of a package affects. done says that compareGoFiles has added its declarations.
func (fa *FileAnalyzer) addPackageFile(im *impact, file string, origin origin, done bool) bool {
	known := done
	for _, f := range fa.index.files[file] {
		known = true
		if done && resolveFile(f.path) == file {
			continue
		}
		if origin != listed && filepath.Ext(file) == ".go" {
			// It could be compared, but wasn't: git ignores it, it didn't parse, or this package has it through a symlink.
			fa.addDependents(im, f.pkg, f.path)
		}
		switch {
		case !fa.index.inGraph.Has(f.pkg):
			im.dependents = append(im.dependents, f.pkg.PkgPath)
		case f.kind == otherFile:
			im.dependents = append(im.dependents, f.pkg.PkgPath)
			if isHeader(file) {
				// Any package that uses cgo can include it.
				im.dependents = append(im.dependents, fa.index.cgoPkgs...)
			}
		case f.kind == goFile:
			im.decls = append(im.decls, fa.graph.declsIn(f.path)...)
			im.decls = append(im.decls, fa.graph.linked[f.path]...)
			if fa.graph.debug[f.path] {
				// It changes the settings of the program that the package is built into, which is its own test binary.
				im.packages = append(im.packages, testedPackage(f.pkg))
			}
		case f.kind == cgoFile:
			// Its C code can be used by the whole package. Linker flags in it matter to every program with the package.
			fa.addWholePackage(im, f.pkg, file)
			fa.addDependents(im, f.pkg, file)
		default:
			// Of an excluded file, it is unknown what it did before.
			fa.addWholePackage(im, f.pkg, file)
		}
	}
	if known || filepath.Ext(file) != ".go" || exists(file) {
		return known
	}

	// What a deleted file declared is no longer known, so the rest of its package counts as changed.
	for _, pkg := range fa.index.folders[filepath.Dir(file)] {
		known = true
		fa.addWholePackage(im, pkg, file)
		if origin != listed {
			fa.addDependents(im, pkg, file)
		}
	}
	return known
}

// addDependents adds every test that a file of a package could ever have affected, also through code that is gone.
func (fa *FileAnalyzer) addDependents(im *impact, pkg *packages.Package, file string) {
	if strings.HasSuffix(file, "_test.go") {
		im.packages = append(im.packages, testedPackage(pkg)) // It is only part of its own test binary.
	} else {
		im.dependents = append(im.dependents, testedPackage(pkg))
	}
}

// addWholePackage adds everything that a file of a package can affect as the package is now.
func (fa *FileAnalyzer) addWholePackage(im *impact, pkg *packages.Package, file string) {
	switch {
	case strings.HasSuffix(file, "_test.go"):
		im.packages = append(im.packages, testedPackage(pkg)) // It is only part of its own test binary.
	case fa.index.inGraph.Has(pkg):
		im.decls = append(im.decls, fa.graph.pkgs[testedPackage(pkg)]...)
	default:
		im.dependents = append(im.dependents, pkg.PkgPath)
	}
}

func isHeader(file string) bool {
	return slices.Contains([]string{".h", ".hh", ".hpp", ".hxx"}, strings.ToLower(filepath.Ext(file)))
}

// addEmbeddedFile adds the variables that embed a file, also if the file has been deleted.
func (fa *FileAnalyzer) addEmbeddedFile(im *impact, file string) bool {
	known := false
	for folder := filepath.Dir(file); ; folder = filepath.Dir(folder) {
		rel := relativeTo(folder, file)
		matches := func(pattern string) bool { return embeds(pattern, rel) }

		for _, pkg := range fa.index.folders[folder] {
			claimed := false
			if fa.index.inGraph.Has(pkg) {
				for _, d := range fa.graph.pkgs[testedPackage(pkg)] {
					if slices.ContainsFunc(d.embeds, matches) {
						im.decls = append(im.decls, d)
						claimed = true
					}
				}
			}
			// The variable is unknown if the package is not in the graph, or if its comment is not right above it.
			if !claimed && slices.ContainsFunc(pkg.EmbedPatterns, func(pattern string) bool {
				// The loader puts the folder of the package in front.
				return matches(filepath.ToSlash(strings.TrimPrefix(pattern, pkg.Dir+string(filepath.Separator))))
			}) {
				fa.addWholePackage(im, pkg, "")
				claimed = true
			}
			known = known || claimed
		}
		if folder == filepath.Dir(folder) {
			return known
		}
	}
}

// embeds reports whether a go:embed pattern includes a file, given by its path from the folder of the package.
func embeds(pattern, file string) bool {
	pattern, all := strings.CutPrefix(pattern, "all:")
	for part := file; part != "."; part = path.Dir(part) {
		if matched, err := path.Match(pattern, part); err != nil || !matched {
			continue
		}
		if all || part == file {
			return true
		}
		// The pattern matches a folder. That leaves out hidden files below it.
		hidden := false
		for _, name := range strings.Split(strings.TrimPrefix(file, part+"/"), "/") {
			hidden = hidden || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
		}
		return !hidden
	}
	return pattern == "." && all
}

// addTestData adds the tests that can read a file below a testdata folder.
func (fa *FileAnalyzer) addTestData(im *impact, file string) bool {
	for _, m := range fa.index.modules {
		parts := strings.Split(relativeTo(m.dir, file), "/")
		i := slices.Index(parts[:len(parts)-1], "testdata")
		if i < 0 || parts[0] == ".." {
			continue
		}
		folder := filepath.Join(m.dir, filepath.Join(parts[:i]...))
		if fa.index.isUnmatchedPackage(folder) {
			return true // Its tests match no pattern, and no other package depends on it.
		}

		known := false
		for _, pkg := range fa.index.folders[folder] {
			known = true
			if hasTestFiles(folder) {
				im.packages = append(im.packages, testedPackage(pkg))
			} else {
				// A package without tests of its own provides the data to others.
				im.dependents = append(im.dependents, testedPackage(pkg))
			}
		}
		if known {
			return true
		}

		// There is no package next to it, so it can be for all packages below the folder that holds it.
		for other, pkgs := range fa.index.folders {
			if !isBelow(other, folder) {
				continue
			}
			for _, pkg := range pkgs {
				known = true
				im.packages = append(im.packages, testedPackage(pkg))
			}
		}
		if known {
			return true
		}
	}
	return false
}

// addModuleFile adds everything if a file decides which packages the module is built with, unless comparing it shows
// which ones changed. The path can be another one than that of the changed file, through a symlink.
func (fa *FileAnalyzer) addModuleFile(im *impact, file string, changed changedFile) bool {
	rel := fa.relativePath(file)
	name := path.Base(rel)

	own := rel == "go.mod" || rel == "go.sum" || rel == "vendor/modules.txt"
	if own && file == changed.path && fa.compareModuleFile(im, changed) {
		return true
	}
	known := own || fa.index.goMods[file]
	if name == "go.work" || name == "go.work.sum" {
		// The go command looks for it in the folder of the module, and in every folder above.
		folder := filepath.Dir(file)
		known = folder == fa.index.dir || isBelow(fa.index.dir, folder)
	}
	if work := os.Getenv("GOWORK"); filepath.IsAbs(work) {
		known = known || strings.TrimSuffix(file, ".sum") == filepath.Join(resolveFolder(filepath.Dir(work)), filepath.Base(work))
	}

	if known {
		im.everything = append(im.everything, rel+" changed")
	}
	return known
}

// addUnknownFile adds everything that a file can affect that no rule knows, unless it can't matter.
func (fa *FileAnalyzer) addUnknownFile(im *impact, file string) {
	// git lists a changed submodule as a folder, which can contain packages or a whole module.
	if fa.index.holdsPackages(file) {
		im.everything = append(im.everything, fa.relativePath(file)+" changed, a folder with packages. git lists a submodule this way")
		return
	}
	m := fa.index.moduleOf(file)
	if m == nil {
		return // It is outside of the modules that are used.
	}
	if path.Ext(file) == ".go" {
		return // The loader reports every Go file that the packages matched by the patterns depend on.
	}
	rel := relativeTo(m.dir, file)
	if slices.ContainsFunc(slices.Concat(defaultIgnore, fa.ignore), func(pattern string) bool {
		return util.MatchFilePattern(pattern, rel)
	}) {
		return
	}
	if fa.index.isInUnmatchedPackage(m, file) {
		return
	}

	if m.dir == fa.index.dir {
		im.everything = append(im.everything, fa.relativePath(file)+` changed. If it can't affect tests, add it to "ignore". `+
			`If it affects some, use "miscUsages".`)
		return
	}
	// Another module can only affect the tests that depend on it.
	for _, pkg := range m.pkgs {
		im.dependents = append(im.dependents, pkg.PkgPath)
	}
}
