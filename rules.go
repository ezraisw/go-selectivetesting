package selectivetesting

import (
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// importsStartupCode reports whether an import only exists to run the startup code of a package.
func importsStartupCode(spec *ast.ImportSpec) bool {
	if spec.Name == nil || spec.Name.Name != "_" {
		return false
	}
	path, err := strconv.Unquote(spec.Path.Value)
	// These two are imported for go:embed and go:linkname.
	return err == nil && path != "embed" && path != "unsafe"
}

// addEmbeds gives the patterns of the go:embed directives in a file to its variables, which have to be in source order.
// Like the compiler, it takes the next variable after a directive. There can be other comments and blank lines between
// them.
func addEmbeds(file *ast.File, vars []span) {
	for _, group := range file.Comments {
		for _, comment := range group.List {
			patterns, ok := strings.CutPrefix(comment.Text, "//go:embed ")
			if !ok {
				continue
			}
			i := slices.IndexFunc(vars, func(v span) bool { return v.start > comment.Pos() })
			if i >= 0 {
				vars[i].decl.embeds = append(vars[i].decl.embeds, splitPatterns(patterns)...)
			}
		}
	}
}

// splitPatterns splits the patterns of a go:embed directive. One with spaces is quoted like a Go string.
func splitPatterns(directive string) []string {
	var patterns []string
	for rest := strings.TrimSpace(directive); rest != ""; rest = strings.TrimSpace(rest) {
		if quoted, err := strconv.QuotedPrefix(rest); err == nil {
			if pattern, err := strconv.Unquote(quoted); err == nil {
				patterns = append(patterns, pattern)
			}
			rest = rest[len(quoted):]
			continue
		}
		end := strings.IndexFunc(rest, unicode.IsSpace)
		if end < 0 {
			end = len(rest)
		}
		patterns = append(patterns, rest[:end])
		rest = rest[end:]
	}
	return patterns
}

// addDirectives adds the links that comments make outside of Go's own rules. go:linkname connects any two functions or
// variables, and C code of any package can call what is exported to it.
func (g *graph) addDirectives(pkg *packages.Package, file *ast.File) {
	// The loader replaces files that use cgo with generated ones.
	name := g.fset.File(file.Package).Name()
	usesCgo := !slices.Contains(pkg.GoFiles, name)

	for _, group := range file.Comments {
		for _, comment := range group.List {
			fields := strings.Fields(comment.Text)
			switch {
			case strings.HasPrefix(comment.Text, "//go:debug "):
				g.debug[name] = true
			case len(fields) == 2 && fields[0] == "//export" && usesCgo:
				for _, d := range g.topLevel(testedPackage(pkg), fields[1]) {
					d.unseen = true
				}
			case len(fields) == 3 && fields[0] == "//go:linkname":
				// With only one name, it allows others to link to it. Those have a directive with both.
				targets := g.linkTargets(fields[2])
				for _, d := range g.topLevel(testedPackage(pkg), fields[1]) {
					g.linked[name] = append(g.linked[name], d)
					for _, target := range targets {
						if d.onlyDeclared {
							target.addUser(d) // The target implements it.
						} else {
							d.addUser(target) // It implements the target.
						}
					}
					if len(targets) == 0 && !d.onlyDeclared {
						// It implements something outside of the graph, so it is unknown who calls it.
						d.unseen = true
					} else if len(targets) == 0 {
						g.addMissing(fields[2], pkg)
					}
				}
			}
		}
	}
}

// addOutsideLinks marks the declarations that a package outside of the graph uses through go:linkname. That needs no
// import, so the package can be one that doesn't seem to depend on the module.
func (g *graph) addOutsideLinks(pkg *packages.Package) {
	for _, file := range pkg.Syntax {
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if !strings.HasPrefix(comment.Text, "//go:linkname ") {
					continue
				}
				if fields := strings.Fields(comment.Text); len(fields) == 3 {
					targets := g.linkTargets(fields[2])
					for _, target := range targets {
						target.unseen = true
					}
					if len(targets) == 0 {
						g.addMissing(fields[2], pkg)
					}
				}
			}
		}
	}
}

// topLevel returns the declarations of a function or variable of a package. Unlike named, it leaves out methods, unless
// the name includes their type.
func (g *graph) topLevel(pkg, name string) []*decl {
	return slices.DeleteFunc(g.named(pkg, name), func(d *decl) bool {
		return strings.Contains(d.name, ".") && !strings.Contains(name, ".")
	})
}

// linkTargets returns the declarations that a go:linkname directive names, such as "example.com/a.name",
// "example.com/a.T.method" or "example.com/a.(*T).method".
func (g *graph) linkTargets(target string) []*decl {
	target = linkName(target)
	var decls []*decl
	for pkg := range g.pkgs {
		if name, ok := strings.CutPrefix(target, pkg+"."); ok {
			decls = append(decls, g.topLevel(pkg, name)...)
		}
	}
	return decls
}

// linkName returns the target of a go:linkname directive in the form "example.com/a.T.method".
func linkName(target string) string {
	// Dots in the last part of the import path can be escaped.
	return strings.NewReplacer("%2e", ".", "(*", "", ")", "").Replace(target)
}

func (g *graph) addMissing(target string, user *packages.Package) {
	name := linkName(target)
	if !slices.Contains(g.missing[name], user.PkgPath) {
		g.missing[name] = append(g.missing[name], user.PkgPath)
	}
}

// addAssembly makes the functions of pkg without a body use every declaration of the package. They are implemented in
// assembly, which can call any of them. It also marks the types and constants that assembly names.
func (g *graph) addAssembly(pkg *packages.Package) {
	isAssembly := func(file string) bool { return strings.EqualFold(filepath.Ext(file), ".s") }
	if !slices.ContainsFunc(pkg.OtherFiles, isAssembly) {
		return
	}
	names := util.NewSet[string]()
	for _, file := range pkg.OtherFiles {
		if isAssembly(file) || isHeader(file) {
			// If the file can't be read, the package doesn't build anyway.
			content, _ := os.ReadFile(file)
			addAssemblyNames(names, string(content))
		}
	}
	g.assembly[testedPackage(pkg)] = names

	for _, file := range pkg.Syntax {
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if implemented := g.declAt(d.Pos()); implemented != nil && d.Body == nil {
					for _, used := range g.pkgs[implemented.pkg] {
						used.addUser(implemented)
					}
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					named := g.declAt(spec.Pos())
					if named != nil && !named.inTest && (d.Tok == token.TYPE || d.Tok == token.CONST) {
						named.inAssembly = slices.ContainsFunc(named.names, names.Has)
					}
				}
			}
		}
	}
}

// addAssemblyNames adds every name in an assembly file that belongs to a declaration in Go. Functions and variables have a
// middle dot in front. A constant X is const_X in the header that is generated for assembly, and a type T is part of names
// such as T__size and T_field.
func addAssemblyNames(names util.Set[string], content string) {
	for _, word := range strings.FieldsFunc(content, func(r rune) bool {
		return r != '_' && r != '·' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if strings.Contains(word, "·") {
			names.Add(strings.Split(word, "·")...)
			continue
		}
		if constant, ok := strings.CutPrefix(word, "const_"); ok {
			names.Add(constant)
		}
		for i, r := range word {
			if r == '_' {
				names.Add(word[:i])
			}
		}
	}
}

// canRunCode reports whether the initializers of a variable declaration can run code or panic when a program starts.
// If they can, they affect every program that contains the package, not only the users of the variable.
//
// It knows what is safe. Everything else counts as running code.
func canRunCode(info *types.Info, spec *ast.ValueSpec) bool {
	for _, value := range spec.Values {
		if !isSafe(info, value) {
			return true
		}
	}
	return false
}

func isSafe(info *types.Info, expr ast.Expr) bool {
	if info.Types[expr].Value != nil {
		return true // A constant.
	}

	switch e := expr.(type) {
	case *ast.Ident, *ast.FuncLit:
		return true
	case *ast.ParenExpr:
		return isSafe(info, e.X)
	case *ast.SelectorExpr:
		// The name of something in another package, or a method of a type. Selecting from a value can panic.
		if x, ok := e.X.(*ast.Ident); ok {
			if _, ok := info.Uses[x].(*types.PkgName); ok {
				return true
			}
		}
		return info.Types[e.X].IsType()
	case *ast.UnaryExpr:
		// The address of a variable or a composite value.
		return e.Op == token.AND && isSafe(info, e.X)
	case *ast.CompositeLit:
		return isSafeComposite(info, e)
	case *ast.CallExpr:
		return isSafeCall(info, e)
	}
	return false
}

func isSafeComposite(info *types.Info, lit *ast.CompositeLit) bool {
	t := info.TypeOf(lit)
	if t == nil {
		return false
	}
	// A nested literal can leave out the & of its type.
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}
	_, isStruct := t.Underlying().(*types.Struct)
	if m, ok := t.Underlying().(*types.Map); ok && containsInterface(m.Key()) {
		return false // Some keys, such as slices, panic.
	}

	for _, element := range lit.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok {
			// The key of a struct is the name of a field.
			if !isStruct && !isSafe(info, pair.Key) {
				return false
			}
			element = pair.Value
		}
		if !isSafe(info, element) {
			return false
		}
	}
	return true
}

func isSafeCall(info *types.Info, call *ast.CallExpr) bool {
	if info.Types[call.Fun].IsType() {
		return len(call.Args) == 1 && isSafeConversion(info, call) && isSafe(info, call.Args[0])
	}

	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		builtin, ok := info.Uses[fun].(*types.Builtin)
		if !ok || len(call.Args) == 0 {
			return false
		}
		switch builtin.Name() {
		case "new":
			// Since Go 1.26, the argument can also be a value.
			return info.Types[call.Args[0]].IsType() || isSafe(info, call.Args[0])
		case "make":
			for _, size := range call.Args[1:] {
				if info.Types[size].Value == nil {
					return false
				}
			}
			return true
		}
	case *ast.SelectorExpr:
		f, ok := info.Uses[fun.Sel].(*types.Func)
		return ok && f.FullName() == "errors.New" && isSafe(info, call.Args[0])
	}
	return false
}

// isSafeConversion reports whether a conversion can't panic. Only those from a slice to an array, or to a pointer to one,
// can.
func isSafeConversion(info *types.Info, conversion *ast.CallExpr) bool {
	from, to := info.TypeOf(conversion.Args[0]), info.TypeOf(conversion.Fun)
	if from == nil || to == nil {
		return false
	}
	if _, ok := from.Underlying().(*types.Slice); !ok {
		return true
	}
	if pointer, ok := to.Underlying().(*types.Pointer); ok {
		to = pointer.Elem()
	}
	_, toArray := to.Underlying().(*types.Array)
	return !toArray
}

// containsInterface reports whether a value of type t can hold a value of any type, directly or in a part of it.
func containsInterface(t types.Type) bool {
	switch t := t.Underlying().(type) {
	case *types.Interface:
		return true
	case *types.Array:
		return containsInterface(t.Elem())
	case *types.Struct:
		for i := 0; i < t.NumFields(); i++ {
			if containsInterface(t.Field(i).Type()) {
				return true
			}
		}
	}
	return false
}
