package selectivetesting

import (
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// oldPackage is what is known about the old version of a package: the old content of its changed files, and all other
// files as they still are. It only looks up names, so the old code doesn't have to compile.
type oldPackage struct {
	files   []*sourceFile     // The old version of the changed files.
	pkg     *packages.Package // The current version, or nil if there is none.
	changed map[string]bool   // The paths of all changed files, of any package, and their folders. See changedPaths.
	loaded  *loaded
}

// changedPaths returns the resolved paths of changed files, and of their folders.
func changedPaths(files []changedFile) map[string]bool {
	paths := make(map[string]bool)
	for _, file := range files {
		path := resolveFile(file.path)
		paths[path], paths[filepath.Dir(path)] = true, true
	}
	return paths
}

// couldRunCode reports whether a declaration of the old version could run code when a program started: an init function,
// or a variable with an initializer that isn't known to be safe. This is canRunCode without types.
func (o *oldPackage) couldRunCode(d *sourceDecl) bool {
	spec, ok := d.node.(*ast.ValueSpec)
	if !ok || !d.isInitialized() {
		return d.isInitialized()
	}
	return slices.ContainsFunc(spec.Values, func(value ast.Expr) bool { return !o.isSafe(d.file, value) })
}

// registering are the packages of the standard library whose startup code changes what others do: it registers hashes,
// image formats, HTTP handlers or flags, for example. All others only prepare themselves. testing is not among them,
// because every test binary contains it.
var registering = map[string]bool{
	"crypto/md5": true, "crypto/sha1": true, "crypto/sha256": true, "crypto/sha3": true, "crypto/sha512": true,
	"crypto/tls/fipsonly": true, "expvar": true, "image/gif": true, "image/jpeg": true, "image/png": true,
	"net/http/httptest": true, "net/http/pprof": true, "plugin": true, "testing/quick": true, "time/tzdata": true,
}

// importsDiffer reports whether the startup code that the imports of a group bring in is not the same in both versions.
func (o *oldPackage) importsDiffer(g *sourceGroup) bool {
	// What the unchanged files import is part of both sides.
	unchanged := make(map[string]bool)
	if o.pkg != nil {
		for _, file := range o.pkg.Syntax {
			isTest := strings.HasSuffix(o.pkg.Fset.Position(file.Package).Filename, "_test.go")
			if o.isChanged(file.Package) || isTest && !g.inTest {
				continue
			}
			for _, spec := range file.Imports {
				if path, err := strconv.Unquote(spec.Path.Value); err == nil {
					unchanged[path] = true
				}
			}
		}
	}
	imports := func(files []*sourceFile) (paths map[string]bool, blank map[string]bool) {
		paths, blank = maps.Clone(unchanged), make(map[string]bool)
		for _, file := range files {
			for _, imported := range file.imports {
				paths[imported.path] = true
				blank[imported.path] = blank[imported.path] || imported.name == "_"
			}
		}
		return paths, blank
	}
	differ := false
	only := func(paths, blank, others map[string]bool) {
		for path := range paths {
			if others[path] || path == "embed" || path == "unsafe" {
				continue
			}
			pkg := o.loaded.plain(path)
			// A package that isn't loaded is one that nothing imports any more, or C code.
			differ = differ || pkg == nil || pkg.Module != nil || slices.Contains(o.loaded.graph, pkg) || blank[path]
		}
	}
	old, oldBlank := imports(g.old)
	current, currentBlank := imports(g.new)
	only(old, oldBlank, current)
	only(current, currentBlank, old)
	return differ || !maps.Equal(o.registered(old, g.inTest), o.registered(current, g.inTest))
}

// registered returns the registering packages that some imports bring in, other than those in every test binary.
func (o *oldPackage) registered(paths map[string]bool, inTest bool) map[string]bool {
	found, seen := make(map[string]bool), make(map[*packages.Package]bool)
	var visit func(pkg *packages.Package)
	visit = func(pkg *packages.Package) {
		if pkg == nil || seen[pkg] {
			return
		}
		seen[pkg] = true
		if registering[pkg.PkgPath] {
			found[pkg.PkgPath] = true
		}
		for _, imported := range pkg.Imports {
			visit(imported)
		}
	}

	visit(o.loaded.plain("testing/internal/testdeps")) // What the generated main package imports.
	always := maps.Clone(found)
	for path := range paths {
		visit(o.loaded.plain(path))
	}
	maps.DeleteFunc(found, func(path string, _ bool) bool {
		// These two only register a flag, which tests don't have to know about.
		return always[path] || inTest && (path == "net/http/httptest" || path == "testing/quick")
	})
	return found
}

// oldType is a type of the old version: either an expression in a file, or a type that is still the same.
type oldType struct {
	file *sourceFile
	expr ast.Expr
	same types.Type
}

func (o *oldPackage) isSafe(file *sourceFile, expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit, *ast.Ident, *ast.FuncLit:
		return true
	case *ast.ParenExpr:
		return o.isSafe(file, e.X)
	case *ast.SelectorExpr:
		// The name of something in another package, or a method of a type. Selecting from a value can panic.
		if x, ok := e.X.(*ast.Ident); ok && file.importPath(x.Name, o.loaded) != "" {
			return true
		}
		_, ok := o.underlying(oldType{file: file, expr: e.X})
		return ok
	case *ast.UnaryExpr:
		return e.Op == token.AND && o.isSafe(file, e.X) || o.isConstant(file, e)
	case *ast.BinaryExpr:
		return o.isConstant(file, e)
	case *ast.CompositeLit:
		return o.isSafeComposite(file, e, oldType{file: file, expr: e.Type})
	case *ast.CallExpr:
		return o.isSafeCall(file, e)
	}
	return false
}

// isConstant reports whether an expression is known to be made of constants. Then the compiler evaluates it.
func (o *oldPackage) isConstant(file *sourceFile, expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return true
	case *ast.ParenExpr:
		return o.isConstant(file, e.X)
	case *ast.UnaryExpr:
		return e.Op != token.AND && e.Op != token.ARROW && o.isConstant(file, e.X)
	case *ast.BinaryExpr:
		return o.isConstant(file, e.X) && o.isConstant(file, e.Y)
	case *ast.Ident:
		d, obj := o.lookup(file, e.Name)
		if d != nil {
			_, isValue := d.node.(*ast.ValueSpec)
			return isValue && !d.isVar()
		}
		_, ok := obj.(*types.Const)
		return ok
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			_, ok := o.lookupIn(file.importPath(x.Name, o.loaded), e.Sel.Name).(*types.Const)
			return ok
		}
	case *ast.CallExpr:
		// A conversion such as time.Duration(5).
		t, ok := o.underlying(oldType{file: file, expr: e.Fun})
		_, isBasic := t.same.(*types.Basic)
		return ok && isBasic && len(e.Args) == 1 && o.isConstant(file, e.Args[0])
	}
	return false
}

// isSafeComposite reports whether a composite literal is safe. Its type is given, because a nested one can leave it out.
func (o *oldPackage) isSafeComposite(file *sourceFile, lit *ast.CompositeLit, t oldType) bool {
	u, ok := o.underlying(t)
	if !ok {
		return false
	}
	if elem, ok := u.pointedTo(); ok && lit.Type == nil {
		if u, ok = o.underlying(elem); !ok {
			return false
		}
	}
	key, elem, isMap, isList := u.elements()
	if isMap && !o.isSafeKey(key) {
		return false // Some keys, such as slices, panic.
	}

	part := func(expr ast.Expr, t oldType) bool {
		if nested, ok := expr.(*ast.CompositeLit); ok && nested.Type == nil {
			return o.isSafeComposite(file, nested, t)
		}
		return o.isSafe(file, expr)
	}
	for _, element := range lit.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok {
			// The key of a struct is the name of a field.
			if (isMap || isList) && !part(pair.Key, key) {
				return false
			}
			element = pair.Value
		}
		if !part(element, elem) {
			return false
		}
	}
	return true
}

func (o *oldPackage) isSafeCall(file *sourceFile, call *ast.CallExpr) bool {
	fun := ast.Unparen(call.Fun)
	if t, ok := o.underlying(oldType{file: file, expr: fun}); ok {
		// Converting a slice to an array, or to a pointer to one, can panic.
		if elem, ok := t.pointedTo(); ok {
			if t, ok = o.underlying(elem); !ok {
				return false
			}
		}
		return !t.isArray() && len(call.Args) == 1 && o.isSafe(file, call.Args[0])
	}
	if len(call.Args) == 0 {
		return false
	}

	switch fun := fun.(type) {
	case *ast.Ident:
		if d, obj := o.lookup(file, fun.Name); d != nil || obj == nil || obj.Pkg() != nil {
			return false // Not the builtin with this name.
		}
		switch fun.Name {
		case "new":
			_, ok := o.underlying(oldType{file: file, expr: call.Args[0]})
			return ok || o.isSafe(file, call.Args[0])
		case "make":
			return !slices.ContainsFunc(call.Args[1:], func(size ast.Expr) bool { return !o.isConstant(file, size) })
		}
	case *ast.SelectorExpr:
		x, ok := fun.X.(*ast.Ident)
		return ok && fun.Sel.Name == "New" && file.importPath(x.Name, o.loaded) == "errors" && o.isSafe(file, call.Args[0])
	}
	return false
}

// importPath returns the path of the import with a name in the file, or "" if there is none, or if it is unknown.
func (s *sourceFile) importPath(name string, l *loaded) string {
	for _, imported := range s.imports {
		if imported.name == name || imported.name == "" && l.packageName(imported.path) == name {
			return imported.path
		}
	}
	return ""
}

// lookup returns what a name meant in a file of the old version: a declaration in a changed file, or anything else that
// is still the same. It returns neither if that is unknown.
func (o *oldPackage) lookup(file *sourceFile, name string) (*sourceDecl, types.Object) {
	if file.importPath(name, o.loaded) != "" {
		return nil, nil
	}
	for _, old := range o.files {
		for i := range old.decls {
			if d := &old.decls[i]; slices.Contains(d.names, name) {
				return d, nil
			}
		}
	}
	if o.pkg != nil {
		// If the old version had it in a changed file, it would be among those declarations.
		if obj := o.pkg.Types.Scope().Lookup(name); obj != nil && !o.isChanged(obj.Pos()) {
			return nil, obj
		}
	}
	return nil, types.Universe.Lookup(name) // nil if it is from a dot import, for example.
}

// isChanged reports whether a position in the current package is in a changed file.
func (o *oldPackage) isChanged(pos token.Pos) bool {
	return o.changed[resolveFile(o.pkg.Fset.PositionFor(pos, false).Filename)] ||
		o.changed[resolveFile(o.pkg.Fset.Position(pos).Filename)] // For the generated files of cgo.
}

// lookupIn returns something in another package, or nil if it is unknown, also because that package changed too.
func (o *oldPackage) lookupIn(path, name string) types.Object {
	pkgs := o.loaded.byPath[path]
	if len(pkgs) == 0 || pkgs[0].Types == nil || len(pkgs[0].GoFiles) > 0 && o.changed[filepath.Dir(resolveFile(pkgs[0].GoFiles[0]))] {
		return nil
	}
	return pkgs[0].Types.Scope().Lookup(name)
}

// underlying returns the type literal behind a type. It returns false if the expression is no type, or if it is unknown.
func (o *oldPackage) underlying(t oldType) (oldType, bool) {
	for range 100 { // Old code can be wrong, so that a type leads to itself.
		if t.same != nil {
			return oldType{same: t.same.Underlying()}, true
		}
		switch e := t.expr.(type) {
		case *ast.ParenExpr:
			t.expr = e.X
		case *ast.StarExpr:
			// Without its type, *x is a value.
			_, ok := o.underlying(oldType{file: t.file, expr: e.X})
			return t, ok
		case *ast.ArrayType, *ast.MapType, *ast.StructType, *ast.FuncType, *ast.InterfaceType, *ast.ChanType:
			return t, true
		case *ast.IndexExpr, *ast.IndexListExpr:
			// The elements of any other generic type depend on its arguments.
			base := t
			if index, ok := e.(*ast.IndexExpr); ok {
				base.expr = index.X
			} else {
				base.expr = e.(*ast.IndexListExpr).X
			}
			base, ok := o.underlying(base)
			return base, ok && base.isStruct()
		case *ast.Ident:
			d, obj := o.lookup(t.file, e.Name)
			if d == nil {
				return typeOf(obj)
			}
			spec, ok := d.node.(*ast.TypeSpec)
			if !ok {
				return oldType{}, false
			}
			t = oldType{file: d.file, expr: spec.Type}
		case *ast.SelectorExpr:
			x, ok := e.X.(*ast.Ident)
			if !ok {
				return oldType{}, false
			}
			return typeOf(o.lookupIn(t.file.importPath(x.Name, o.loaded), e.Sel.Name))
		default:
			return oldType{}, false
		}
	}
	return oldType{}, false
}

func typeOf(obj types.Object) (oldType, bool) {
	name, ok := obj.(*types.TypeName)
	if !ok {
		return oldType{}, false
	}
	return oldType{same: name.Type().Underlying()}, true
}

// The following only make sense for the result of underlying.

func (t oldType) isStruct() bool {
	if t.same != nil {
		_, ok := t.same.(*types.Struct)
		return ok
	}
	_, ok := t.expr.(*ast.StructType)
	return ok
}

func (t oldType) isArray() bool {
	if t.same != nil {
		_, ok := t.same.(*types.Array)
		return ok
	}
	array, ok := t.expr.(*ast.ArrayType)
	return ok && array.Len != nil
}

func (t oldType) pointedTo() (oldType, bool) {
	if t.same != nil {
		pointer, ok := t.same.(*types.Pointer)
		if !ok {
			return oldType{}, false
		}
		return oldType{same: pointer.Elem()}, true
	}
	star, ok := t.expr.(*ast.StarExpr)
	if !ok {
		return oldType{}, false
	}
	return oldType{file: t.file, expr: star.X}, true
}

// elements returns the types of the keys and values of a map, or of the elements of a slice or array.
func (t oldType) elements() (key, elem oldType, isMap, isList bool) {
	if t.same != nil {
		switch u := t.same.(type) {
		case *types.Map:
			return oldType{same: u.Key()}, oldType{same: u.Elem()}, true, false
		case *types.Slice:
			return oldType{}, oldType{same: u.Elem()}, false, true
		case *types.Array:
			return oldType{}, oldType{same: u.Elem()}, false, true
		}
		return oldType{}, oldType{}, false, false
	}
	switch e := t.expr.(type) {
	case *ast.MapType:
		return oldType{file: t.file, expr: e.Key}, oldType{file: t.file, expr: e.Value}, true, false
	case *ast.ArrayType:
		return oldType{}, oldType{file: t.file, expr: e.Elt}, false, true
	}
	return oldType{}, oldType{}, false, false
}

// isSafeKey reports whether a map can't panic because of the value of a key.
func (o *oldPackage) isSafeKey(key oldType) bool {
	u, ok := o.underlying(key)
	if !ok {
		return false
	}
	if u.same != nil {
		return !containsInterface(u.same)
	}
	switch u.expr.(type) {
	case *ast.StarExpr, *ast.ChanType:
		return true
	}
	return false // It can contain an interface.
}
