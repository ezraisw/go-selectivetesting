package selectivetesting

import (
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

// knownFile is a file that the loader reports for a package.
type knownFile struct {
	pkg  *packages.Package
	path string // As the loader reports it.
	kind fileKind
}

type fileKind int

const (
	goFile fileKind = iota
	cgoFile
	excludedFile // By build constraints.
	otherFile    // Assembly, C and similar.
)

// fileIndex finds the packages of a file. All paths in it are resolved, see resolve.
type fileIndex struct {
	dir     string                         // The folder of the module.
	files   map[string][]knownFile         // By path.
	folders map[string][]*packages.Package // The packages in a folder.
	goMods  map[string]bool                // The go.mod files of other local modules that are loaded.
}

func newFileIndex(l *loaded) *fileIndex {
	x := &fileIndex{
		dir:     resolveFolder(l.dir),
		files:   make(map[string][]knownFile),
		folders: make(map[string][]*packages.Package),
		goMods:  make(map[string]bool),
	}

	resolved := make(map[string]string) // By folder, because most files share it with others.
	add := func(pkg *packages.Package, file string, kind fileKind) {
		folder, ok := resolved[filepath.Dir(file)]
		if !ok {
			folder = resolveFolder(filepath.Dir(file))
			resolved[filepath.Dir(file)] = folder
		}
		if !slices.Contains(x.folders[folder], pkg) {
			x.folders[folder] = append(x.folders[folder], pkg)
		}
		known := knownFile{pkg, file, kind}
		location := filepath.Join(folder, filepath.Base(file))
		x.files[location] = append(x.files[location], known)

		// A symlink is found by its target too, which is the file that really changes.
		if info, err := os.Lstat(file); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if target, err := filepath.EvalSymlinks(file); err == nil && target != location {
				x.files[target] = append(x.files[target], known)
			}
		}
	}

	inGraph := util.SetFrom(l.graph)
	for _, pkgs := range l.byPath {
		for _, pkg := range pkgs {
			if isTestBinary(pkg) || !inGraph.Has(pkg) && !isLocal(pkg) {
				continue
			}
			if pkg.Module != nil && pkg.Module.GoMod != "" && pkg.Module.Dir != l.dir {
				x.goMods[filepath.Join(resolveFolder(filepath.Dir(pkg.Module.GoMod)), "go.mod")] = true
			}
			for _, file := range pkg.GoFiles {
				if slices.Contains(pkg.CompiledGoFiles, file) {
					add(pkg, file, goFile)
				} else {
					add(pkg, file, cgoFile)
				}
			}
			for _, file := range pkg.IgnoredFiles {
				add(pkg, file, excludedFile)
			}
			for _, file := range pkg.OtherFiles {
				add(pkg, file, otherFile)
			}
		}
	}
	return x
}

// isLocal reports whether the files of a package can be changed by the user. That is so for vendored packages, and for
// those of a workspace or a local replace, but not for the standard library and downloaded modules.
func isLocal(pkg *packages.Package) bool {
	m := pkg.Module
	if m == nil {
		return false
	}
	return m.Dir == "" || m.Version == "" || m.Replace != nil && m.Replace.Version == ""
}

// resolveFolder returns the absolute path of a folder without symlinks. If it doesn't exist, that applies to the part
// that does.
func resolveFolder(folder string) string {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return folder
	}
	missing := ""
	for current := abs; ; current = filepath.Dir(current) {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, missing)
		}
		if current == filepath.Dir(current) {
			return abs
		}
		missing = filepath.Join(filepath.Base(current), missing)
	}
}

// classify returns what the changed files affect directly.
//
// A change is unsure unless a rule says how to follow it. All rules that know a file are added together. If none does,
// everything is affected, apart from files that can't matter.
func (fa *FileAnalyzer) classify(paths []string) impact {
	var im impact
	for _, changed := range paths {
		abs, err := filepath.Abs(changed)
		if err != nil {
			abs = changed
		}
		// Only the folder is resolved, because a symlink is a file of its own.
		file := filepath.Join(resolveFolder(filepath.Dir(abs)), filepath.Base(abs))

		// Each rule has to run, so these can't be combined with ||.
		known := fa.addMiscUsages(&im, abs, file)
		known = fa.addPackageFile(&im, file) || known
		known = fa.addEmbeddedFile(&im, file) || known
		known = fa.addTestData(&im, file) || known
		known = fa.addModuleFile(&im, file) || known
		if !known && !fa.cannotMatter(file) {
			im.everything = append(im.everything, fa.relativePath(file)+` changed. If it can't affect tests, add it to "ignore". `+
				`If it affects some, use "miscUsages".`)
		}
	}
	return im
}

// relativePath returns the path of a file from the folder of the module, separated by slashes. It starts with "../" for
// files outside of the module.
func (fa *FileAnalyzer) relativePath(file string) string {
	rel, err := filepath.Rel(fa.index.dir, file)
	if err != nil {
		return filepath.ToSlash(file)
	}
	return filepath.ToSlash(rel)
}

// addMiscUsages adds what the configuration says about a file. The patterns can contain the path as the user sees it, so
// both are matched.
func (fa *FileAnalyzer) addMiscUsages(im *impact, abs, file string) bool {
	known := false
	for _, miscUsage := range fa.miscUsages {
		if !miscUsage.Regexp.MatchString(abs) && !miscUsage.Regexp.MatchString(file) {
			continue
		}
		known = true
		for _, user := range miscUsage.UsedBy {
			im.decls = append(im.decls, fa.miscUserDecls(user)...)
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

// addPackageFile adds what a source file of a package affects.
func (fa *FileAnalyzer) addPackageFile(im *impact, file string) bool {
	known := false
	for _, f := range fa.index.files[file] {
		known = true
		switch {
		case !fa.inModule(fa.loaded, f.pkg) || f.kind == otherFile:
			im.dependents = append(im.dependents, f.pkg.PkgPath)
		case f.kind == goFile:
			im.decls = append(im.decls, fa.graph.declsIn(f.path)...)
		default:
			// C code can be used by the whole package. Of an excluded file, it is unknown what it did before.
			im.decls = append(im.decls, fa.graph.pkgs[testedPackage(f.pkg)]...)
		}
	}
	if known || filepath.Ext(file) != ".go" || exists(file) {
		return known
	}

	// What a deleted file declared is no longer known, so the rest of its package counts as changed.
	for _, pkg := range fa.index.folders[filepath.Dir(file)] {
		known = true
		if fa.inModule(fa.loaded, pkg) {
			im.decls = append(im.decls, fa.graph.pkgs[testedPackage(pkg)]...)
		} else {
			im.dependents = append(im.dependents, pkg.PkgPath)
		}
	}
	return known
}

func exists(file string) bool {
	_, err := os.Lstat(file)
	return err == nil
}

// addEmbeddedFile adds the variables that embed a file, also if the file has been deleted.
func (fa *FileAnalyzer) addEmbeddedFile(im *impact, file string) bool {
	known := false
	for folder := filepath.Dir(file); ; folder = filepath.Dir(folder) {
		rel, err := filepath.Rel(folder, file)
		if err != nil {
			return known
		}
		for _, pkg := range fa.index.folders[folder] {
			for _, d := range fa.graph.pkgs[testedPackage(pkg)] {
				if slices.ContainsFunc(d.embeds, func(pattern string) bool { return embeds(pattern, filepath.ToSlash(rel)) }) {
					im.decls = append(im.decls, d)
					known = true
				}
			}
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
	parts := strings.Split(fa.relativePath(file), "/")
	i := slices.Index(parts[:len(parts)-1], "testdata")
	if i < 0 || parts[0] == ".." {
		return false
	}
	folder := filepath.Join(fa.index.dir, filepath.Join(parts[:i]...))

	// The tests of the package next to it, or else of all packages below the folder that holds it.
	var pkgs []string
	for _, pkg := range fa.index.folders[folder] {
		pkgs = append(pkgs, testedPackage(pkg))
	}
	if len(pkgs) == 0 {
		for other, below := range fa.index.folders {
			if !strings.HasPrefix(other, folder+string(filepath.Separator)) {
				continue
			}
			for _, pkg := range below {
				pkgs = append(pkgs, testedPackage(pkg))
			}
		}
	}
	im.packages = append(im.packages, pkgs...)
	return len(pkgs) > 0
}

// addModuleFile adds everything if a file decides which packages the module is built with.
func (fa *FileAnalyzer) addModuleFile(im *impact, file string) bool {
	rel := fa.relativePath(file)
	name := path.Base(rel)

	known := rel == "go.mod" || rel == "go.sum" || rel == "vendor/modules.txt" || fa.index.goMods[file]
	if name == "go.work" || name == "go.work.sum" {
		// The go command looks for it in the folder of the module, and in every folder above.
		folder := filepath.Dir(file)
		known = folder == fa.index.dir || strings.HasPrefix(fa.index.dir, strings.TrimSuffix(folder, string(filepath.Separator))+string(filepath.Separator))
	}
	if work := os.Getenv("GOWORK"); filepath.IsAbs(work) {
		known = known || strings.TrimSuffix(file, ".sum") == filepath.Join(resolveFolder(filepath.Dir(work)), filepath.Base(work))
	}

	if known {
		im.everything = append(im.everything, rel+" changed")
	}
	return known
}

// cannotMatter reports whether a file that no rule knows can be left out.
func (fa *FileAnalyzer) cannotMatter(file string) bool {
	rel := fa.relativePath(file)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return true
	}
	// A folder with its own go.mod is another module.
	for folder := path.Dir(rel); folder != "."; folder = path.Dir(folder) {
		if exists(filepath.Join(fa.index.dir, filepath.FromSlash(folder), "go.mod")) {
			return true
		}
	}
	// The loader reports every Go file that the packages matched by the patterns depend on.
	if path.Ext(rel) == ".go" {
		return true
	}
	return slices.ContainsFunc(slices.Concat(defaultIgnore, fa.ignore), func(pattern string) bool {
		return util.MatchFilePattern(pattern, rel)
	})
}
