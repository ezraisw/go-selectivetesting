package selectivetesting

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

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

	startupCode sync.Map // The results of hasStartupCode, by package.
}

func (fa *FileAnalyzer) load() (*loaded, error) {
	return fa.loadPackages(slices.ContainsFunc(fa.patterns, fa.canBeStandard))
}

// canBeStandard reports whether a pattern can match packages of the standard library, judged by its form. The import paths
// of other modules have a dot in their first part, unless it is the one of the user. So do relative paths.
func (fa *FileAnalyzer) canBeStandard(pattern string) bool {
	first, _, _ := strings.Cut(filepath.ToSlash(pattern), "/")
	return !strings.Contains(first, ".") && !filepath.IsAbs(pattern) && !util.IsSubPackage(fa.basePkg, strings.TrimSuffix(pattern, "/..."))
}

// loadPackages loads the packages that match the patterns, and everything that they depend on. Unless complete is set, the
// code in the functions of the standard library is left out, which saves time and a lot of memory. None of it uses the code
// of the user, so only its declarations matter. If it turns out that a package of the standard library is followed itself,
// everything is loaded again.
func (fa *FileAnalyzer) loadPackages(complete bool) (*loaded, error) {
	parse := fa.parseFile
	if complete {
		parse = nil // The default.
	}
	roots, err := packages.Load(&packages.Config{
		Dir:       fa.moduleDir,
		ParseFile: parse,
		Mode: packages.NeedCompiledGoFiles |
			packages.NeedDeps |
			packages.NeedEmbedFiles | // Also reports patterns that match no file as errors.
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

	// The code of a package that is followed always matters.
	if !complete && slices.ContainsFunc(l.graph, func(pkg *packages.Package) bool { return slices.ContainsFunc(pkg.GoFiles, fa.isStandard) }) {
		return fa.loadPackages(true)
	}
	if err := packageErrors(roots, l.graph); err != nil {
		return nil, err
	}
	return l, nil
}

// parseFile parses a file for loadPackages, without the code in its functions if it is part of the standard library.
func (fa *FileAnalyzer) parseFile(fset *token.FileSet, name string, content []byte) (*ast.File, error) {
	file, err := parser.ParseFile(fset, name, content, parser.AllErrors|parser.ParseComments)
	if file == nil || !fa.isStandard(name) {
		return file, err
	}
	for _, d := range file.Decls {
		// A function without a body is implemented somewhere else, so the others have to keep theirs. An endless loop is
		// valid whatever the function returns.
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
			start, end := fn.Body.Lbrace, fn.Body.Rbrace
			fn.Body.List = []ast.Stmt{&ast.ForStmt{For: start, Body: &ast.BlockStmt{Lbrace: start, Rbrace: end}}}
		}
	}
	return file, err
}

// isStandard reports whether a file is part of the standard library. If the go command doesn't say where that is, none is.
// Then loading only takes longer, so the error doesn't matter here.
func (fa *FileAnalyzer) isStandard(file string) bool {
	ctx, err := fa.buildContext()
	return err == nil && isBelowGoroot(ctx.GOROOT, file)
}

// isBelowGoroot reports whether a file is part of the standard library, given the folder of Go. It is false for "".
func isBelowGoroot(goroot, file string) bool { return util.IsBelow(file, filepath.Join(goroot, "src")) }

// askBuildContext asks the go command for the settings that decide which files it builds. The ones that this program was
// built with can differ, for example through GOFLAGS or -race.
func (fa *FileAnalyzer) askBuildContext() (*build.Context, error) {
	fields := []string{
		"{{context.Compiler}}", "{{context.GOOS}}", "{{context.GOARCH}}", "{{context.CgoEnabled}}", "{{context.GOROOT}}",
		`{{join context.BuildTags ","}}`, `{{join context.ToolTags ","}}`, `{{join context.ReleaseTags ","}}`,
	}
	cmd := exec.Command("go", slices.Concat([]string{"list"}, fa.buildFlags, []string{"-f", strings.Join(fields, "|"), "unsafe"})...)
	cmd.Dir = fa.moduleDir
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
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
	ctx.Compiler, ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled, ctx.GOROOT = values[0], values[1], values[2], values[3] == "true", values[4]
	ctx.BuildTags, ctx.ToolTags, ctx.ReleaseTags = list(values[5]), list(values[6]), list(values[7])
	return &ctx, nil
}

// moduleFolder returns the folder of the module that contains a folder. That is the closest one with a go.mod. If there is
// none, it is the folder itself, which can be the root of a workspace, for example.
func moduleFolder(folder string) string {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return folder
	}
	for current := abs; ; current = filepath.Dir(current) {
		if util.Exists(filepath.Join(current, "go.mod")) {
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
	add := func(err error) {
		if !seen.Has(err.Error()) {
			seen.Add(err.Error())
			errs = append(errs, err)
		}
	}
	for _, pkg := range slices.Concat(pkgLists...) {
		for _, err := range pkg.Errors {
			add(err)
		}
		// Any other source file could provide the functions without a body. The go command doesn't complain then either. For
		// some packages of the standard library, the runtime provides them.
		if !isLocal(pkg) || usesCgo(pkg) || slices.ContainsFunc(pkg.OtherFiles, func(file string) bool { return !isHeader(file) }) {
			continue
		}
		for _, fn := range withoutBody(pkg) {
			// The compiler reports it, but the type checker doesn't.
			add(fmt.Errorf("%s: missing function body", pkg.Fset.Position(fn.Name.Pos())))
		}
	}
	return errors.Join(errs...)
}

// withoutBody returns the functions of a package without a body that no go:linkname or go:wasmimport provides.
func withoutBody(pkg *packages.Package) []*ast.FuncDecl {
	var fns []*ast.FuncDecl
	provided := make(map[string]bool)
	for _, file := range pkg.Syntax {
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body == nil {
				fns = append(fns, fn)
				if fn.Doc != nil && slices.ContainsFunc(fn.Doc.List, func(comment *ast.Comment) bool {
					return strings.HasPrefix(comment.Text, "//go:wasmimport ")
				}) {
					provided[fn.Name.Name] = true
				}
			}
		}
	}
	if len(fns) == 0 {
		return nil
	}
	for _, fields := range linknames(pkg) {
		provided[fields[1]] = true
	}
	return slices.DeleteFunc(fns, func(fn *ast.FuncDecl) bool { return provided[fn.Name.Name] })
}

// linknames returns the go:linkname directives of a package, split into the directive, the local name, and the name of the
// target if there is one.
func linknames(pkg *packages.Package) [][]string {
	var all [][]string
	for _, file := range pkg.Syntax {
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if !strings.HasPrefix(comment.Text, "//go:linkname ") {
					continue
				}
				if fields := strings.Fields(comment.Text); len(fields) == 2 || len(fields) == 3 {
					all = append(all, fields)
				}
			}
		}
	}
	return all
}

// usesCgo reports whether a file of a package imports "C". The loader has replaced it with a generated one.
func usesCgo(pkg *packages.Package) bool {
	return slices.ContainsFunc(pkg.GoFiles, func(file string) bool { return !slices.Contains(pkg.CompiledGoFiles, file) })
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

// testedPackage returns the import path of the package that go test needs to run the tests in pkg. That is p for p itself,
// for p built with its tests, and for the external test package p_test.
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

// contained returns the packages with the given import paths, and everything that they import, directly or not.
func (l *loaded) contained(paths []string) map[*packages.Package]bool {
	found := make(map[*packages.Package]bool)
	var visit func(pkg *packages.Package)
	visit = func(pkg *packages.Package) {
		if pkg == nil || found[pkg] {
			return
		}
		found[pkg] = true
		for _, imported := range pkg.Imports {
			visit(imported)
		}
	}
	for _, path := range paths {
		visit(l.plain(path))
	}
	return found
}

// hasStartupCode reports whether a package does something in every program that contains it, because it runs Go or C code
// at the start, or provides a function under another name. What it imports doesn't count.
func (l *loaded) hasStartupCode(pkg *packages.Package) bool {
	if known, ok := l.startupCode.Load(pkg); ok {
		return known.(bool)
	}
	has := usesCgo(pkg) ||
		slices.ContainsFunc(pkg.OtherFiles, func(file string) bool {
			return !isHeader(file) && !strings.EqualFold(filepath.Ext(file), ".s")
		}) ||
		slices.ContainsFunc(pkg.Syntax, func(file *ast.File) bool {
			return slices.ContainsFunc(file.Decls, func(d ast.Decl) bool { return isStartupCode(pkg.TypesInfo, d) })
		})
	if links := linknames(pkg); !has && len(links) > 0 {
		declared := make(map[string]bool) // Without a body, so others provide them.
		for _, file := range pkg.Syntax {
			for _, d := range file.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Body == nil {
					declared[fn.Name.Name] = true
				}
			}
		}
		has = slices.ContainsFunc(links, func(fields []string) bool { return len(fields) == 3 && !declared[fields[1]] })
	}
	l.startupCode.Store(pkg, has)
	return has
}

func isStartupCode(info *types.Info, d ast.Decl) bool {
	switch d := d.(type) {
	case *ast.FuncDecl:
		return d.Recv == nil && d.Name.Name == "init"
	case *ast.GenDecl:
		return d.Tok == token.VAR && slices.ContainsFunc(d.Specs, func(spec ast.Spec) bool {
			return canRunCode(info, spec.(*ast.ValueSpec))
		})
	}
	return false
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
