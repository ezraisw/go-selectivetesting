package selectivetesting

import (
	"bytes"
	"errors"
	"fmt"
	"go/build"
	"os/exec"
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
			packages.NeedEmbedPatterns |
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
		dir:       moduleFolder(fa.moduleDir),
		byPath:    make(map[string][]*packages.Package),
		importers: make(map[*packages.Package][]*packages.Package),
	}
	isRoot := util.SetFrom(roots)
	for _, pkg := range roots {
		if !isTestBinary(pkg) {
			l.roots = append(l.roots, pkg)
		}
	}

	// Follow the packages that match a pattern, all others whose files are part of a local module, and every package that
	// depends on one of them.
	inGraph := util.NewSet[*packages.Package]()
	packages.Visit(roots, nil, func(pkg *packages.Package) {
		l.byPath[pkg.PkgPath] = append(l.byPath[pkg.PkgPath], pkg)
		follow := isRoot.Has(pkg) || inLocalModule(pkg) || pkg.Module == nil && util.IsSubPackage(fa.basePkg, pkg.PkgPath)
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

// askBuildContext asks the go command for the settings that decide which files it builds. The ones that this program was
// built with can differ, for example through GOFLAGS or -race.
func (fa *FileAnalyzer) askBuildContext() (*build.Context, error) {
	fields := []string{
		"{{context.Compiler}}", "{{context.GOOS}}", "{{context.GOARCH}}", "{{context.CgoEnabled}}",
		`{{join context.BuildTags ","}}`, `{{join context.ToolTags ","}}`, `{{join context.ReleaseTags ","}}`,
	}
	cmd := exec.Command("go", slices.Concat([]string{"list"}, fa.buildFlags, []string{"-f", strings.Join(fields, "|"), "unsafe"})...)
	cmd.Dir = fa.moduleDir
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			err = fmt.Errorf("go list: %s", bytes.TrimSpace(exitErr.Stderr))
		}
		return nil, err
	}

	values := strings.Split(strings.TrimSpace(string(out)), "|")
	if len(values) != len(fields) {
		return nil, fmt.Errorf("go list: unexpected output %q", out)
	}
	list := func(value string) []string {
		return strings.FieldsFunc(value, func(r rune) bool { return r == ',' })
	}
	ctx := build.Default
	ctx.Compiler, ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = values[0], values[1], values[2], values[3] == "true"
	ctx.BuildTags, ctx.ToolTags, ctx.ReleaseTags = list(values[4]), list(values[5]), list(values[6])
	return &ctx, nil
}

// moduleFolder returns the folder of the module that contains a folder: the closest one with a go.mod. If there is none,
// it is the folder itself, which can be the root of a workspace, for example.
func moduleFolder(folder string) string {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return folder
	}
	for current := abs; ; current = filepath.Dir(current) {
		if exists(filepath.Join(current, "go.mod")) {
			return current
		}
		if current == filepath.Dir(current) {
			return abs
		}
	}
}

// isLocal reports whether the user can change the files of a package. That is so for the module itself, for others in a
// workspace or a local replace, and for vendored packages, but not for the standard library and downloaded modules.
func isLocal(pkg *packages.Package) bool {
	m := pkg.Module
	if m == nil {
		return false
	}
	return m.Dir == "" || m.Version == "" || m.Replace != nil && m.Replace.Version == ""
}

// inLocalModule reports whether a package is local, but not vendored. A vendored package has a module without a folder.
func inLocalModule(pkg *packages.Package) bool { return isLocal(pkg) && pkg.Module.Dir != "" }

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
	if isExternalTest(pkg) {
		return pkg.ForTest
	}
	return pkg.PkgPath
}

// isExternalTest reports whether pkg is the package p_test, in the test files of p.
func isExternalTest(pkg *packages.Package) bool {
	return pkg.ForTest != "" && pkg.PkgPath == pkg.ForTest+"_test"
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

// packageName returns the name of the package with an import path, or "" if it is not loaded.
func (l *loaded) packageName(path string) string {
	if path == "C" {
		return path
	}
	if pkgs := l.byPath[path]; len(pkgs) > 0 {
		return pkgs[0].Name
	}
	return ""
}

// plain returns the package with an import path as others import it, without its test files. It is nil if it is not loaded.
func (l *loaded) plain(path string) *packages.Package {
	for _, pkg := range l.byPath[path] {
		if pkg.ForTest == "" {
			return pkg
		}
	}
	return nil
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
