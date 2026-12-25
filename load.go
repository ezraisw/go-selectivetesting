package selectivetesting

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// loaded holds the packages that an analysis works on.
type loaded struct {
	roots []*packages.Package // Matched by the patterns, with their test variants.
	graph []*packages.Package // The packages whose declarations are followed, see load.
	dir   string              // The folder of the module.

	byPath    map[string][]*packages.Package // Every loaded package, with its variants.
	importers map[*packages.Package][]*packages.Package
}

func (fa *FileAnalyzer) load() (*loaded, error) {
	roots, err := packages.Load(&packages.Config{
		Dir: fa.moduleDir,
		Mode: packages.NeedCompiledGoFiles |
			packages.NeedDeps |
			packages.NeedEmbedFiles | // Reports patterns that match no file as errors.
			packages.NeedFiles |
			packages.NeedForTest |
			packages.NeedImports |
			packages.NeedModule |
			packages.NeedName |
			packages.NeedSyntax |
			packages.NeedTypes |
			packages.NeedTypesInfo,
		BuildFlags: fa.buildFlags,
		Tests:      true,
	}, fa.patterns...)
	if err != nil {
		return nil, err
	}

	l := &loaded{
		byPath:    make(map[string][]*packages.Package),
		importers: make(map[*packages.Package][]*packages.Package),
	}
	for _, pkg := range roots {
		if isTestBinary(pkg) {
			continue
		}
		l.roots = append(l.roots, pkg)
		if l.dir == "" && pkg.Module != nil {
			l.dir = pkg.Module.Dir
		}
	}

	// Follow the packages of the module, also those that match no pattern, and every other package that depends on one
	// of them. A plugin in a second module can link two packages of this one, for example.
	inGraph := util.NewSet[*packages.Package]()
	packages.Visit(roots, nil, func(pkg *packages.Package) {
		l.byPath[pkg.PkgPath] = append(l.byPath[pkg.PkgPath], pkg)
		follow := fa.inModule(l, pkg)
		for _, imported := range pkg.Imports {
			l.importers[imported] = append(l.importers[imported], pkg)
			follow = follow || inGraph.Has(imported)
		}
		if follow && !isTestBinary(pkg) {
			inGraph.Add(pkg)
			l.graph = append(l.graph, pkg)
		}
	})

	if err := packageErrors(roots, l.graph); err != nil {
		return nil, err
	}
	return l, nil
}

// inModule reports whether pkg belongs to the module that is analyzed. Its import path alone doesn't tell, because
// example.com/m/sub can be another module than example.com/m.
func (fa *FileAnalyzer) inModule(l *loaded, pkg *packages.Package) bool {
	if pkg.Module != nil && l.dir != "" {
		return pkg.Module.Dir == l.dir
	}
	return util.IsSubPackage(fa.basePkg, pkg.PkgPath)
}

// packageErrors returns the errors found in the given packages. Usages in code that does not compile may be missing,
// which would silently leave out tests.
func packageErrors(pkgLists ...[]*packages.Package) error {
	// The test variant of a package repeats the errors of the package itself.
	seen := util.NewSet[string]()

	var errs []error
	for _, pkg := range slices.Concat(pkgLists...) {
		for _, err := range pkg.Errors {
			if seen.Has(err.Error()) {
				continue
			}
			seen.Add(err.Error())
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// isTestBinary reports whether pkg is the main package that go test generates to run the tests of a package.
func isTestBinary(pkg *packages.Package) bool {
	if pkg.Name != "main" || !strings.HasSuffix(pkg.ID, ".test") {
		return false
	}
	for _, imported := range pkg.Imports {
		// A package built for the tests of p has an ID such as "p [p.test]".
		if strings.HasSuffix(imported.ID, " ["+pkg.ID+"]") {
			return true
		}
	}
	return false
}

// testedPackage returns the import path of the package that go test needs to run the tests in pkg: p for p itself, for p
// built with its tests, and for the external test package p_test.
func testedPackage(pkg *packages.Package) string {
	if pkg.ForTest != "" && pkg.PkgPath == pkg.ForTest+"_test" {
		return pkg.ForTest
	}
	return pkg.PkgPath
}

// folder returns the folder of the package with the given import path, or "" if it is not in the graph.
func (l *loaded) folder(pkgPath string) string {
	for _, pkg := range l.graph {
		if testedPackage(pkg) == pkgPath && len(pkg.GoFiles) > 0 {
			return filepath.Dir(pkg.GoFiles[0])
		}
	}
	return ""
}

// dependents returns the tested packages whose test binary contains the package with the given import path, sorted.
//
// This follows packages, not import paths. By import path alone, a package that q only imports in its tests would seem
// to affect the packages that import q.
func (l *loaded) dependents(pkgPath string) []string {
	queue := slices.Clone(l.byPath[pkgPath])
	seen := util.SetFrom(queue)
	tested := []string{}
	for i := 0; i < len(queue); i++ {
		if isTestBinary(queue[i]) {
			tested = append(tested, strings.TrimSuffix(queue[i].PkgPath, ".test"))
		}
		for _, importer := range l.importers[queue[i]] {
			if !seen.Has(importer) {
				seen.Add(importer)
				queue = append(queue, importer)
			}
		}
	}
	slices.Sort(tested)
	return tested
}
