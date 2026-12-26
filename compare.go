package selectivetesting

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/build"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// sourceGroup holds both versions of the changed files of a package that are built together: its ordinary files, its test
// files, or its external test package. Moving code from one to another changes when it runs. The files that are not in
// here are the same on both sides.
type sourceGroup struct {
	pkgs     []*packages.Package // Every variant of the package, and its external test package.
	file     string              // One of the files.
	inTest   bool                // These are _test.go files.
	external bool                // They belong to the external test package.
	old, new []*sourceFile
}

// compareGoFiles adds what changed in the declarations of the Go files whose old content is known. It returns the paths
// of the files that it could compare, resolved like those in the index.
func (fa *FileAnalyzer) compareGoFiles(im *impact, files []changes.File) map[string]bool {
	type groupKey struct {
		folder           string
		inTest, external bool
	}
	done := make(map[string]bool)
	groups := make(map[groupKey]*sourceGroup)
	goroot := ""
	for _, changed := range files {
		file := resolveFile(changed.Path)
		if changed.Origin != changes.Compared || filepath.Ext(file) != ".go" || isSymlink(file) {
			continue
		}
		pkgs := slices.DeleteFunc(slices.Clone(fa.index.folders[filepath.Dir(file)]), func(pkg *packages.Package) bool {
			return !fa.index.inGraph.Has(pkg)
		})
		if len(pkgs) == 0 {
			continue
		}
		ctx, err := fa.buildContext()
		if err != nil {
			im.notes = append(im.notes, fmt.Sprintf("no Go files are compared, because the settings of the go command are unknown: %v", err))
			return nil
		}
		goroot = ctx.GOROOT

		oldFile, err := fa.readOld(ctx, file, changed.Old)
		if err != nil {
			continue
		}
		newFile, err := fa.readNew(file)
		if err != nil {
			continue
		}
		done[file] = true

		group := func(source *sourceFile) *sourceGroup {
			inTest := strings.HasSuffix(file, "_test.go")
			// The go command does this too, because the name of the package itself can end like this.
			external := inTest && strings.HasSuffix(source.pkgName, "_test") &&
				!slices.ContainsFunc(pkgs, func(pkg *packages.Package) bool { return pkg.Name == source.pkgName && !isExternalTest(pkg) })
			key := groupKey{filepath.Dir(file), inTest, external}
			if groups[key] == nil {
				groups[key] = &sourceGroup{pkgs: pkgs, file: file, inTest: key.inTest, external: key.external}
			}
			return groups[key]
		}
		if oldFile != nil {
			g := group(oldFile)
			g.old = append(g.old, oldFile)
		}
		if newFile != nil {
			g := group(newFile)
			g.new = append(g.new, newFile)
		}
	}
	changed := changedPaths(files)
	otherModules := slices.ContainsFunc(files, func(file changes.File) bool {
		return slices.Contains([]string{"go.mod", "go.work"}, filepath.Base(file.Path))
	})
	for key, g := range groups {
		old := &oldPackage{files: g.old, changed: changed, loaded: fa.loaded, goroot: goroot, otherModules: otherModules}
		if !key.external {
			// The two groups share their names.
			if other := groups[groupKey{key.folder, !key.inTest, false}]; other != nil {
				old.files = slices.Concat(g.old, other.old)
			}
		}
		for _, pkg := range g.pkgs {
			// The variant with the most files, which is the one with the test files.
			if isExternalTest(pkg) == key.external && (old.pkg == nil || len(pkg.GoFiles) > len(old.pkg.GoFiles)) {
				old.pkg = pkg
			}
		}
		fa.compareGroup(im, g, old)
	}
	return done
}

// readOld reads the old version of a file. It returns nil if it was no part of its package.
func (fa *FileAnalyzer) readOld(ctx *build.Context, file string, content []byte) (*sourceFile, error) {
	if content == nil {
		return nil, nil
	}
	old := *ctx
	old.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(content)), nil }
	if included, err := old.MatchFile(filepath.Split(file)); err != nil || !included {
		return nil, err
	}
	source, err := readSource(file, content, fa.loaded.packageName)
	if err != nil {
		return nil, err
	}
	if source.usesCgo && !ctx.CgoEnabled {
		return nil, nil // The go command leaves it out too, although no constraint says so.
	}
	return source, nil
}

// readNew reads the current version of a file. It returns nil if it is no part of its package.
func (fa *FileAnalyzer) readNew(file string) (*sourceFile, error) {
	for _, f := range fa.index.files[file] {
		if f.kind != goFile && f.kind != cgoFile || resolveFile(f.path) != file {
			continue
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return readSource(f.path, content, fa.loaded.packageName) // The graph has it by this path.
	}
	return nil, nil
}

// compareGroup adds what the differences between both versions affect.
func (fa *FileAnalyzer) compareGroup(im *impact, g *sourceGroup, old *oldPackage) {
	unsure := old.importsDiffer(g) || g.usesOtherC()
	unsure = !fa.addDirectives(im, g) || unsure
	if g.isRenamed() {
		fa.addWholePackage(im, g.pkgs[0], g.file)
	}

	variables, inits := g.startsInOtherOrder()
	unsure = unsure || inits || variables && slices.ContainsFunc(fa.graph.pkgs[testedPackage(g.pkgs[0])], func(d *decl) bool {
		// It matters what the initializer of another one did before.
		return d.startup && d.kind == token.VAR
	})

	removed := util.NewSet[string]()
	for _, change := range g.changes() {
		if change.new != nil {
			d := fa.graph.decls[declID{change.new.file.name, change.new.line, change.new.column}]
			if d != nil {
				im.decls = append(im.decls, d)
			}
			unsure = unsure || d == nil
		}
		if change.old != nil {
			// The new version doesn't show what ran at the start.
			unsure = unsure || old.couldRunCode(change.old)
			if change.new == nil {
				unsure = !fa.addRemoved(im, g, change.old) || unsure
				removed.Add(change.old.names...)
			}
		}
	}
	unsure = !fa.addRebound(im, g, removed) || unsure
	if unsure {
		fa.addDependents(im, g.pkgs[0], g.file)
	}
}

// addRemoved adds what a declaration affects that is gone. It returns false if that could be anything that depends on the
// package. Code that used it had to change too, so only what doesn't use it by name is left, and addRebound.
func (fa *FileAnalyzer) addRemoved(im *impact, g *sourceGroup, d *sourceDecl) bool {
	pkg := testedPackage(g.pkgs[0])
	for _, name := range d.names {
		// If someone still needs it, their programs don't link. So this affects all of their tests.
		im.dependents = append(im.dependents, fa.graph.missing[pkg+"."+name]...)
		if fa.graph.assembly[pkg].Has(name[strings.Index(name, ".")+1:]) {
			return false
		}
	}

	isMethod := strings.HasPrefix(d.key, "method ")
	if g.inTest && (isMethod || d.key == "func TestMain") {
		return false
	}
	if !isMethod {
		// If a type has the name of a function now, "var x = name(1)" is a conversion and doesn't call it any more.
		isType := slices.ContainsFunc(g.pkgs, func(pkg *packages.Package) bool {
			return isExternalTest(pkg) == g.external && slices.ContainsFunc(d.names, func(name string) bool {
				_, ok := pkg.Types.Scope().Lookup(name).(*types.TypeName)
				return ok
			})
		})
		return !isType || strings.HasPrefix(d.key, "type ")
	}
	// Whoever called it needed a value of the receiver type, see addReceiverLinks. It can also have hidden a method of an
	// embedded type.
	receiver, _, _ := strings.Cut(d.names[0], ".")
	typeName, ok := g.typeBehind(receiver)
	if !ok {
		return false
	}
	for _, d := range fa.graph.pkgs[pkg] {
		if d.name == typeName {
			im.decls = append(im.decls, d)
		}
	}
	return true
}

// typeBehind returns the name of the type that a receiver in the old version belonged to. That is another one if the
// receiver is an alias.
func (g *sourceGroup) typeBehind(name string) (string, bool) {
	for range 100 { // An alias can't lead to itself, but old code can be wrong.
		spec := g.oldType(name)
		if spec == nil {
			return "", false
		}
		if !spec.Assign.IsValid() {
			return name, true
		}
		name = baseTypeName(spec.Type)
	}
	return "", false
}

// oldType returns the declaration that a type had in the old version, or nil if there is none.
func (g *sourceGroup) oldType(name string) *ast.TypeSpec {
	for _, file := range g.old {
		for _, d := range file.decls {
			if d.key == "type "+name {
				return d.node.(*ast.TypeSpec)
			}
		}
	}
	// No changed file had it, so it is in one that is still the same.
	for _, pkg := range g.pkgs {
		for _, file := range pkg.Syntax {
			for _, d := range file.Decls {
				if d, ok := d.(*ast.GenDecl); ok && d.Tok == token.TYPE {
					for _, spec := range d.Specs {
						if spec := spec.(*ast.TypeSpec); spec.Name.Name == name {
							return spec
						}
					}
				}
			}
		}
	}
	return nil
}

// addRebound adds the declarations that use a removed name and still compile, because it now means something else, such as
// a builtin. It returns false if it can't tell which one.
func (fa *FileAnalyzer) addRebound(im *impact, g *sourceGroup, removed util.Set[string]) bool {
	if removed.Len() == 0 {
		return true
	}
	sure := true
	for _, pkg := range g.pkgs {
		if isExternalTest(pkg) != g.external {
			continue // It has names of its own.
		}
		for _, file := range pkg.Syntax {
			selected := make(map[*ast.Ident]bool) // Names after a dot never meant a declaration of this package.
			ast.Inspect(file, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					selected[n.Sel] = true
				case *ast.Ident:
					if !removed.Has(n.Name) || selected[n] || !isFromOutside(pkg, n) {
						return true
					}
					d := fa.graph.declAt(n.Pos())
					switch {
					case d == nil,
						d.kind == token.VAR, // Its initializer could call a function that is gone.
						// In the test binary of a package, its ordinary code can get a name from a test file. What is followed
						// from there would affect other packages too, so take all tests of this one.
						g.inTest && !d.inTest:
						sure = false
					default:
						im.decls = append(im.decls, d)
					}
				}
				return true
			})
		}
	}
	return sure
}

// isFromOutside reports whether a name means something that its package doesn't declare: a builtin, an import, or
// something from a dot import.
func isFromOutside(pkg *packages.Package, ident *ast.Ident) bool {
	switch used := pkg.TypesInfo.Uses[ident].(type) {
	case nil:
		return false // It is declared here.
	case *types.PkgName:
		return true
	case *types.Var:
		return !used.IsField() && used.Pkg() != pkg.Types
	default:
		return used.Pkg() != pkg.Types
	}
}

// usesOtherC reports whether the use of C code differs in a way that can affect unchanged declarations.
//
// If two files define the same C function, cgo gives the one of the first file that uses it to the whole package. So a
// use that is added to a file, or that is gone from it, can change what others call.
func (g *sourceGroup) usesOtherC() bool {
	cgoFiles := make(map[string]bool)
	for _, pkg := range g.pkgs {
		for _, file := range pkg.GoFiles {
			if !slices.Contains(pkg.CompiledGoFiles, file) {
				cgoFiles[filepath.Base(file)] = true
			}
		}
	}
	type use struct{ file, key, print string }
	differ := make(map[use]int)
	count := func(files []*sourceFile, n int) {
		for _, file := range files {
			if !file.usesCgo {
				continue
			}
			cgoFiles[filepath.Base(file.name)] = true
			for _, d := range file.decls {
				if d.namesC() {
					differ[use{filepath.Base(file.name), d.key, d.print}] += n
				}
			}
		}
	}
	count(g.old, -1)
	count(g.new, 1)
	return len(cgoFiles) > 1 && slices.ContainsFunc(slices.Collect(maps.Values(differ)), func(n int) bool { return n != 0 })
}

// namesC reports whether a declaration uses something from C. The name is part of its print, with the path behind it.
func (d *sourceDecl) namesC() bool { return strings.Contains(d.print, `C"C" `) }

// addDirectives adds what the directives affect that only one version has. It returns false if that could be anything that
// depends on the package.
func (fa *FileAnalyzer) addDirectives(im *impact, g *sourceGroup) bool {
	differ := make(map[string]int) // How often the new version has a directive more than the old one.
	for _, file := range g.old {
		for _, directive := range file.directives {
			differ[directive]--
		}
	}
	for _, file := range g.new {
		for _, directive := range file.directives {
			differ[directive]++
		}
	}

	sure := true
	for directive, more := range differ {
		switch {
		case more == 0:
		case strings.HasPrefix(directive, "//go:debug "):
			// It changes the settings of the program that the package is built into, which is its own test binary.
			im.packages = append(im.packages, testedPackage(g.pkgs[0]))
		case strings.HasPrefix(directive, "//go:linkname "):
			// If one end needs what the other one provided, programs with either package don't link any more.
			sure = false
			if fields := strings.Fields(directive); len(fields) == 3 {
				for _, target := range fa.graph.linkTargets(fields[2]) {
					im.dependents = append(im.dependents, target.pkg)
				}
			}
		case strings.HasPrefix(directive, "//go:"):
			fa.addWholePackage(im, g.pkgs[0], g.file)
		default:
			// C code, or what is exported to it. Every program with this package contains it, also if nobody calls it.
			sure = false
		}
	}
	return sure
}

// isRenamed reports whether the name of the package was another one in an old file.
func (g *sourceGroup) isRenamed() bool {
	return slices.ContainsFunc(g.old, func(file *sourceFile) bool {
		return !slices.ContainsFunc(g.pkgs, func(pkg *packages.Package) bool { return pkg.Name == file.pkgName })
	})
}

// declChange is a declaration that differs. old is nil if it is new, and new is nil if it is gone.
type declChange struct{ old, new *sourceDecl }

// changes returns the declarations that differ. One that only moved to another place or file of the group does not.
func (g *sourceGroup) changes() []declChange {
	byKey := func(files []*sourceFile) map[string][]*sourceDecl {
		decls := make(map[string][]*sourceDecl)
		for _, file := range files {
			for i := range file.decls {
				d := &file.decls[i]
				decls[d.key] = append(decls[d.key], d)
			}
		}
		return decls
	}
	old, current := byKey(g.old), byKey(g.new)

	var changes []declChange
	for key, decls := range current {
		// There can be several init functions, for example.
		left := old[key]
		var differ []*sourceDecl
		for _, d := range decls {
			if i := slices.IndexFunc(left, func(o *sourceDecl) bool { return o.print == d.print }); i >= 0 {
				left = slices.Delete(slices.Clone(left), i, i+1)
			} else {
				differ = append(differ, d)
			}
		}
		for i := range max(len(left), len(differ)) {
			var change declChange
			if i < len(left) {
				change.old = left[i]
			}
			if i < len(differ) {
				change.new = differ[i]
			}
			changes = append(changes, change)
		}
	}
	for key, decls := range old {
		if len(current[key]) == 0 {
			for _, d := range decls {
				changes = append(changes, declChange{old: d})
			}
		}
	}
	return changes
}

// isInitialized reports whether a declaration does something when the program starts: an init function, or a variable
// with a value.
func (d *sourceDecl) isInitialized() bool {
	if d.isVar() {
		return len(d.node.(*ast.ValueSpec).Values) > 0
	}
	return d.key == "func init"
}

func (d *sourceDecl) isVar() bool { return strings.HasPrefix(d.key, "var ") }

// startsInOtherOrder reports whether variables with a value, or init functions, that both versions have are in another
// order, or in another file. Go initializes variables file by file, and then runs the init functions.
func (g *sourceGroup) startsInOtherOrder() (variables, inits bool) {
	type step struct{ file, key, print string }
	steps := func(files []*sourceFile, variables bool) []step {
		var steps []step
		for _, file := range files {
			for i := range file.decls {
				if d := &file.decls[i]; d.isInitialized() && d.isVar() == variables {
					steps = append(steps, step{filepath.Base(file.name), d.key, d.print})
				}
			}
		}
		slices.SortStableFunc(steps, func(a, b step) int { return cmp.Compare(a.file, b.file) })
		return steps
	}
	// What only one version has is a difference of its own.
	only := func(steps, others []step) []step {
		return slices.DeleteFunc(slices.Clone(steps), func(a step) bool {
			return !slices.ContainsFunc(others, func(b step) bool { return a.key == b.key && a.print == b.print })
		})
	}
	differ := func(variables bool) bool {
		old, current := steps(g.old, variables), steps(g.new, variables)
		return !slices.Equal(only(old, current), only(current, old))
	}
	return differ(true), differ(false)
}

func isSymlink(file string) bool {
	info, err := os.Lstat(file)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}
