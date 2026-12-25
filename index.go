package selectivetesting

import (
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

// fileIndex finds what the loader knows about a file. All paths in it are resolved, see resolveFolder.
type fileIndex struct {
	dir     string // The folder of the module.
	inGraph util.Set[*packages.Package]
	cgoPkgs []string                       // The import paths of the packages that use cgo.
	files   map[string][]knownFile         // By path.
	folders map[string][]*packages.Package // The packages in a folder.
	modules []*localModule                 // Every local module that is used, the one furthest down first.
	goMods  map[string]bool                // The go.mod files of other local modules.

	links func() []link
}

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

type localModule struct {
	dir  string
	pkgs []*packages.Package // The ones that are loaded.
}

// link is a symlink. git only lists the files it leads to if they change.
type link struct{ target, path string }

func newFileIndex(l *loaded) *fileIndex {
	x := &fileIndex{
		inGraph: util.SetFrom(l.graph),
		files:   make(map[string][]knownFile),
		folders: make(map[string][]*packages.Package),
		goMods:  make(map[string]bool),
	}

	resolved := make(map[string]string) // By folder, because most files share it with others.
	resolve := func(folder string) string {
		return util.MapGetOrCreate(resolved, folder, func() string { return resolveFolder(folder) })
	}
	add := func(pkg *packages.Package, file string, kind fileKind) {
		folder := resolve(filepath.Dir(file))
		if !slices.Contains(x.folders[folder], pkg) {
			x.folders[folder] = append(x.folders[folder], pkg)
		}
		known := knownFile{pkg, file, kind}
		location := filepath.Join(folder, filepath.Base(file))
		x.files[location] = append(x.files[location], known)

		// A symlink is found by its target too, which is the file that really changes.
		if info, err := os.Lstat(file); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			if target, err := filepath.EvalSymlinks(file); err == nil && target != location {
				x.files[target] = append(x.files[target], known)
			}
		}
	}

	modules := make(map[string]*localModule)
	module := func(dir string) *localModule {
		return util.MapGetOrCreate(modules, dir, func() *localModule { return &localModule{dir: dir} })
	}
	if l.dir != "" {
		x.dir = resolve(l.dir)
		module(x.dir)
	}

	for _, pkgs := range l.byPath {
		for _, pkg := range pkgs {
			if isTestBinary(pkg) || !x.inGraph.Has(pkg) && !isLocal(pkg) {
				continue
			}
			if inLocalModule(pkg) {
				m := module(resolve(pkg.Module.Dir))
				m.pkgs = append(m.pkgs, pkg)
			}
			for _, file := range pkg.GoFiles {
				if slices.Contains(pkg.CompiledGoFiles, file) {
					add(pkg, file, goFile)
				} else {
					add(pkg, file, cgoFile)
					x.cgoPkgs = append(x.cgoPkgs, pkg.PkgPath)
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

	for _, m := range modules {
		x.modules = append(x.modules, m)
	}
	slices.SortFunc(x.modules, func(a, b *localModule) int {
		if len(a.dir) != len(b.dir) {
			return len(b.dir) - len(a.dir)
		}
		return strings.Compare(a.dir, b.dir)
	})
	for _, dir := range slices.Concat(replacedModules(x.dir), workspaceModules(x.dir)) {
		x.goMods[filepath.Join(resolve(dir), "go.mod")] = true
	}
	for _, m := range x.modules {
		x.goMods[filepath.Join(m.dir, "go.mod")] = true
	}

	x.links = sync.OnceValue(x.findLinks)
	return x
}

// replacedModules returns the folders of the modules that go.mod replaces with local ones, also if no package of them is
// loaded. Their requirements still take part in choosing the versions of all others.
func replacedModules(dir string) []string {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if dir == "" || err != nil {
		return nil
	}
	file, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return nil
	}
	return replacements(dir, file.Replace)
}

// workspaceModules returns the folders of the modules in the workspace of a folder.
func workspaceModules(dir string) []string {
	work := os.Getenv("GOWORK")
	if work == "off" || dir == "" {
		return nil
	}
	if work == "" {
		for folder := dir; ; folder = filepath.Dir(folder) {
			if work = filepath.Join(folder, "go.work"); exists(work) {
				break
			}
			if folder == filepath.Dir(folder) {
				return nil
			}
		}
	}

	data, err := os.ReadFile(work)
	if err != nil {
		return nil
	}
	file, err := modfile.ParseWork(work, data, nil)
	if err != nil {
		return nil
	}
	dirs := replacements(filepath.Dir(work), file.Replace)
	for _, use := range file.Use {
		dirs = append(dirs, absoluteFrom(filepath.Dir(work), use.Path))
	}
	return dirs
}

func replacements(dir string, replaces []*modfile.Replace) []string {
	var dirs []string
	for _, replace := range replaces {
		if replace.New.Version == "" {
			dirs = append(dirs, absoluteFrom(dir, replace.New.Path))
		}
	}
	return dirs
}

func absoluteFrom(dir, name string) string {
	name = filepath.FromSlash(name)
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(dir, name)
}

// findLinks returns the symlinks next to the packages, and below their testdata folders.
func (x *fileIndex) findLinks() []link {
	var links []link
	check := func(path string, entry fs.DirEntry) {
		if entry.Type()&fs.ModeSymlink == 0 {
			return
		}
		if target, err := filepath.EvalSymlinks(path); err == nil {
			links = append(links, link{target, path})
		}
	}

	folders := make(map[string]bool)
	for folder := range x.folders {
		folders[folder] = true
	}
	for _, m := range x.modules {
		folders[m.dir] = true
	}
	for folder := range folders {
		entries, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			check(filepath.Join(folder, entry.Name()), entry)
		}
		_ = filepath.WalkDir(filepath.Join(folder, "testdata"), func(path string, entry fs.DirEntry, err error) error {
			if err == nil {
				check(path, entry)
			}
			return nil
		})
	}
	return links
}

// linksTo returns the other paths of a file, through symlinks.
func (x *fileIndex) linksTo(file string) []string {
	var paths []string
	for _, l := range x.links() {
		if l.target == file || isBelow(file, l.target) {
			paths = append(paths, filepath.Join(l.path, strings.TrimPrefix(file, l.target)))
		}
	}
	return paths
}

// moduleOf returns the local module that contains a file, or nil if it is in none of those that are used.
func (x *fileIndex) moduleOf(file string) *localModule {
	for folder := filepath.Dir(file); ; folder = filepath.Dir(folder) {
		for _, m := range x.modules {
			if m.dir == folder {
				return m
			}
		}
		// A folder with its own go.mod is another module.
		if exists(filepath.Join(folder, "go.mod")) || folder == filepath.Dir(folder) {
			return nil
		}
	}
}

// isUnmatchedPackage reports whether a folder holds a package that neither matches a pattern nor is used by one that does.
func (x *fileIndex) isUnmatchedPackage(folder string) bool {
	if len(x.folders[folder]) > 0 {
		return false
	}
	// A folder whose Go files are all excluded, such as one with a generator, is no package.
	_, err := build.ImportDir(folder, 0)
	return err == nil
}

// isInUnmatchedPackage reports whether the closest package above a file is one that isUnmatchedPackage describes.
func (x *fileIndex) isInUnmatchedPackage(m *localModule, file string) bool {
	for folder := filepath.Dir(file); folder == m.dir || isBelow(folder, m.dir); folder = filepath.Dir(folder) {
		if x.isUnmatchedPackage(folder) {
			return true
		}
		if len(x.folders[folder]) > 0 {
			return false
		}
	}
	return false
}

func hasTestFiles(folder string) bool {
	files, err := filepath.Glob(filepath.Join(folder, "*_test.go"))
	return err != nil || len(files) > 0
}

func exists(file string) bool {
	_, err := os.Lstat(file)
	return err == nil
}

// isBelow reports whether a path is somewhere below a folder.
func isBelow(path, folder string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(folder, string(filepath.Separator))+string(filepath.Separator)) && path != folder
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
