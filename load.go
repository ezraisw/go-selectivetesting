package selectivetesting

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// loaded holds the packages that an analysis works on.
type loaded struct {
	roots []*packages.Package // Matched by the patterns, with their test variants.
	graph []*packages.Package // The packages whose declarations are followed.
	dir   string              // The folder of the module.
}

func (fa *FileAnalyzer) load() (*loaded, error) {
	roots, err := packages.Load(&packages.Config{
		Dir: fa.moduleDir,
		Mode: packages.NeedCompiledGoFiles |
			packages.NeedDeps |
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

	l := &loaded{}
	for _, pkg := range roots {
		if isTestBinary(pkg) {
			continue
		}
		l.roots = append(l.roots, pkg)
		if l.dir == "" && pkg.Module != nil {
			l.dir = pkg.Module.Dir
		}
	}
	l.graph = l.roots

	if err := fa.packageErrors(roots); err != nil {
		return nil, err
	}
	return l, nil
}

// packageErrors returns the errors found in the loaded packages and in their dependencies within the base package.
// Usages in code that does not compile may be missing, which would silently leave out tests.
func (fa *FileAnalyzer) packageErrors(pkgs []*packages.Package) error {
	roots := util.SetFrom(pkgs)

	// The test variant of a package repeats the errors of the package itself.
	seen := util.NewSet[string]()

	var errs []error
	packages.Visit(pkgs, nil, func(pkg *packages.Package) {
		if !roots.Has(pkg) && !util.IsSubPackage(fa.basePkg, pkg.PkgPath) {
			return
		}
		for _, err := range pkg.Errors {
			if seen.Has(err.Error()) {
				continue
			}
			seen.Add(err.Error())
			errs = append(errs, err)
		}
	})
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

// folder returns the folder of the package with the given import path, or "" if it is not a root.
func (l *loaded) folder(pkgPath string) string {
	for _, pkg := range l.roots {
		if testedPackage(pkg) == pkgPath && len(pkg.GoFiles) > 0 {
			return filepath.Dir(pkg.GoFiles[0])
		}
	}
	return ""
}
