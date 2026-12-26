package selectivetesting

import (
	"go/ast"
	"go/doc"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/go/packages"
)

// declID identifies a declaration by its place in the source. Its name would not be enough, because a package can
// have several init functions, for example.
type declID struct {
	file         string // Absolute path.
	line, column int
}

// decl is a top-level function or method, one spec of a const, var or type declaration, or a blank import.
type decl struct {
	id       declID
	pkg      string      // The import path of the tested package, see testedPackage.
	kind     token.Token // FUNC, CONST, VAR, TYPE or IMPORT.
	name     string      // Such as "Memory.Save", "TestSave" or "init". The names of one spec are joined with ", ".
	names    []string    // Every name it can be found by, see graph.named.
	inTest   bool        // Declared in a _test.go file.
	test     bool        // Run by go test.
	testMain bool
	startup  bool     // Runs when a program that contains its package starts.
	unseen   bool     // Called by code that is not in the graph, which any program that contains its package can have.
	embeds   []string // The patterns of its go:embed directives.
	usedBy   map[*decl]struct{}

	// A function without a body or a variable without a value, which go:linkname or assembly can provide.
	onlyDeclared bool

	// A type or constant that assembly names. It knows the sizes, fields and values from a generated header, so if this
	// declaration changes, the package may not build any more, with all programs that contain it.
	inAssembly bool
}

func (d *decl) addUser(user *decl) {
	if user != d {
		d.usedBy[user] = struct{}{}
	}
}

// graph holds the declarations of the loaded packages, and which of them use each other.
type graph struct {
	fset  *token.FileSet
	decls map[declID]*decl
	files map[string][]*decl // By path, in source order.
	pkgs  map[string][]*decl // By import path of the tested package.
	spans map[*token.File][]span

	linked map[string][]*decl // The declarations that the go:linkname directives of a file name. They can be in another.
	debug  map[string]bool    // The files with a go:debug directive.

	assembly map[string]util.Set[string] // The names in the assembly files of each package, see addAssembly.

	// The import paths of the packages that use a function or variable through go:linkname, by its name, if no declaration
	// of it is in the graph. Assembly or another go:linkname can provide it. If neither does, their programs don't link.
	missing map[string][]string
}

// span is the piece of a file that a declaration takes up.
type span struct {
	start, end token.Pos
	decl       *decl
}

func newGraph(l *loaded) *graph {
	g := &graph{
		decls: make(map[declID]*decl),
		files: make(map[string][]*decl),
		pkgs:  make(map[string][]*decl),
		spans: make(map[*token.File][]span),

		linked: make(map[string][]*decl),
		debug:  make(map[string]bool),

		assembly: make(map[string]util.Set[string]),
		missing:  make(map[string][]string),
	}

	ifaceMethods := make(map[string]util.Set[string]) // The names of all interface methods, by tested package.
	// By import path and not by package, because go test can build a package again for the tests of another one. That
	// variant is not in the graph itself, but its declarations are the same, because it shares the files.
	inGraph := make(map[string]bool)
	for _, pkg := range l.graph {
		g.fset = pkg.Fset
		inGraph[pkg.PkgPath] = true
		names := util.MapGetOrCreate(ifaceMethods, testedPackage(pkg), func() util.Set[string] { return util.NewSet[string]() })
		for _, file := range pkg.Syntax {
			g.addFile(pkg, file, names)
		}
	}
	for _, decls := range g.files {
		sort.Slice(decls, func(i, j int) bool {
			a, b := decls[i].id, decls[j].id
			return a.line < b.line || a.line == b.line && a.column < b.column
		})
	}

	for _, pkg := range l.graph {
		g.addLinks(pkg, inGraph)
		g.addReceiverLinks(pkg, ifaceMethods[testedPackage(pkg)])
		g.addAssembly(pkg)
		for _, file := range pkg.Syntax {
			g.addDirectives(pkg, file)
		}
	}
	for _, pkgs := range l.byPath {
		for _, pkg := range pkgs {
			if !inGraph[pkg.PkgPath] {
				g.addOutsideLinks(pkg)
			}
		}
	}
	return g
}

// addFile adds the declarations of a file, and the names of its interface methods to ifaceMethods.
func (g *graph) addFile(pkg *packages.Package, file *ast.File, ifaceMethods util.Set[string]) {
	tokenFile := g.fset.File(file.Package)
	if _, ok := g.spans[tokenFile]; ok {
		return // A package and its test variant share their files.
	}
	g.spans[tokenFile] = []span{}

	ast.Inspect(file, func(n ast.Node) bool {
		if iface, ok := n.(*ast.InterfaceType); ok {
			ifaceMethods.Add(interfaceMethods(iface)...)
		}
		return true
	})

	examples := make(map[string]bool) // Those that go test runs.
	if strings.HasSuffix(tokenFile.Name(), "_test.go") {
		for _, example := range doc.Examples(file) {
			examples["Example"+example.Name] = example.Output != "" || example.EmptyOutput
		}
	}

	var vars []span
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			g.addFunc(pkg, d, examples)
		case *ast.GenDecl:
			var repeated *decl // The last constant with a value.
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.ImportSpec:
					if !importsStartupCode(spec) {
						continue
					}
					if added := g.addDecl(pkg, spec, d.Tok, "import "+spec.Path.Value, nil); added != nil {
						added.startup = true
					}
				case *ast.TypeSpec:
					names := []string{spec.Name.Name}
					if iface, ok := spec.Type.(*ast.InterfaceType); ok {
						names = append(names, interfaceMethods(iface)...)
					}
					g.addDecl(pkg, spec, d.Tok, spec.Name.Name, names)
				case *ast.ValueSpec:
					var names []string
					for _, name := range spec.Names {
						names = append(names, name.Name)
					}
					added := g.addDecl(pkg, spec, d.Tok, strings.Join(names, ", "), names)
					if added == nil {
						continue
					}
					if d.Tok == token.VAR {
						added.startup = canRunCode(pkg.TypesInfo, spec)
						added.onlyDeclared = len(spec.Values) == 0
						vars = append(vars, span{spec.Pos(), spec.End(), added})
					} else if len(spec.Values) > 0 {
						repeated = added
					} else if repeated != nil {
						// A constant without a value repeats the expression above it, and so uses the same things.
						repeated.addUser(added)
					}
				}
			}
		}
	}
	addEmbeds(file, vars)
}

func interfaceMethods(iface *ast.InterfaceType) []string {
	var names []string
	for _, method := range iface.Methods.List {
		for _, name := range method.Names {
			names = append(names, name.Name)
		}
	}
	return names
}

func (g *graph) addFunc(pkg *packages.Package, fn *ast.FuncDecl, examples map[string]bool) {
	name, names := fn.Name.Name, []string{fn.Name.Name}
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		name = baseTypeName(fn.Recv.List[0].Type) + "." + name
		names = append(names, name)
	}
	added := g.addDecl(pkg, fn, token.FUNC, name, names)
	if added == nil || fn.Recv != nil {
		return
	}
	added.startup = name == "init"
	added.onlyDeclared = fn.Body == nil
	if !added.inTest {
		return
	}
	added.testMain = name == "TestMain" && takes(fn, "M")
	added.test = isTestName(name, "Test") && takes(fn, "T") || isTestName(name, "Fuzz") && takes(fn, "F") || examples[name]
}

// isTestName reports whether go test takes a function for a test with the given prefix, such as TestA and Test1, but not
// Testdata.
func isTestName(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return rest == "" || !unicode.IsLower(r)
}

// takes reports whether a pointer to the given type of package testing is the only parameter of fn. Like go test, it
// doesn't check which package the type is from.
func takes(fn *ast.FuncDecl, typeName string) bool {
	params := fn.Type.Params.List
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	pointer, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch t := pointer.X.(type) {
	case *ast.Ident: // From a dot import.
		return t.Name == typeName
	case *ast.SelectorExpr:
		return t.Sel.Name == typeName
	}
	return false
}

// baseTypeName returns T for receiver types such as *T and T[K].
func baseTypeName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

// addDecl adds a declaration, unless a test variant of the package already did. It returns nil for code that the package
// does not contain itself.
func (g *graph) addDecl(pkg *packages.Package, node ast.Node, kind token.Token, name string, names []string) *decl {
	// Only follow //line comments for generated files, which are the ones the package does not list. That leads from the
	// output of cgo to the original file. In all others, a generator such as goyacc can have written such comments.
	raw := g.fset.PositionFor(node.Pos(), false)
	pos := raw
	if !slices.Contains(pkg.GoFiles, pos.Filename) {
		pos = g.fset.Position(node.Pos())
	}
	if !slices.Contains(pkg.GoFiles, pos.Filename) {
		// The original file can have such comments too. The first one, which cgo adds, still leads to it.
		tokenFile := g.fset.File(node.Pos())
		pos = g.fset.Position(tokenFile.Pos(0))
		for offset := 0; !slices.Contains(pkg.GoFiles, pos.Filename); offset++ {
			if offset == tokenFile.LineCount() {
				return nil
			}
			pos = g.fset.Position(tokenFile.LineStart(offset + 1))
		}
		// Its place in that file is unknown, so take the one in the generated file. Negative, to not mix them up.
		pos.Line, pos.Column = raw.Line, -raw.Column
	}

	id := declID{pos.Filename, pos.Line, pos.Column}
	d, ok := g.decls[id]
	if !ok {
		d = &decl{
			id:     id,
			pkg:    testedPackage(pkg),
			kind:   kind,
			name:   name,
			names:  names,
			inTest: strings.HasSuffix(pos.Filename, "_test.go"),
			usedBy: make(map[*decl]struct{}),
		}
		g.decls[id] = d
		g.files[id.file] = append(g.files[id.file], d)
		g.pkgs[d.pkg] = append(g.pkgs[d.pkg], d)
	}
	tokenFile := g.fset.File(node.Pos())
	g.spans[tokenFile] = append(g.spans[tokenFile], span{node.Pos(), node.End(), d})
	return d
}

// addLinks records what the declarations of pkg use. A used object belongs to the declaration that contains its
// position, which also covers fields, interface methods and instantiated generics.
func (g *graph) addLinks(pkg *packages.Package, inGraph map[string]bool) {
	link := func(userPos token.Pos, used types.Object) {
		if used == nil || used.Pkg() == nil || !inGraph[used.Pkg().Path()] {
			return
		}
		// A local variable is used by the function that declares it.
		if v, ok := used.(*types.Var); ok && !v.IsField() && v.Parent() != used.Pkg().Scope() {
			return
		}
		usedDecl := g.declAt(used.Pos())
		if usedDecl == nil {
			return
		}
		if user := g.declAt(userPos); user != nil {
			usedDecl.addUser(user)
		}
	}

	// An inferred type can be used without naming it.
	linkType := func(userPos token.Pos, obj types.Object) {
		if obj == nil || obj.Pkg() == nil {
			return
		}
		if _, ok := obj.(*types.PkgName); ok {
			return
		}
		for _, typeName := range getUsedTypeNames(obj.Type()) {
			link(userPos, typeName)
		}
	}

	for ident, used := range pkg.TypesInfo.Uses {
		link(ident.Pos(), used)
	}
	for ident, defined := range pkg.TypesInfo.Defs {
		linkType(ident.Pos(), defined)
	}
	for node, implicit := range pkg.TypesInfo.Implicits {
		linkType(node.Pos(), implicit)
	}
}

// addReceiverLinks records the receiver type of each method as its user.
//
// A method can be called without a visible usage, through an interface or reflection. But whoever calls it needs a value
// of the receiver type, and some code had to name that type to create the value. So the users of the type are the ones
// that can be affected.
func (g *graph) addReceiverLinks(pkg *packages.Package, ifaceMethods util.Set[string]) {
	for _, file := range pkg.Syntax {
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil {
				continue
			}
			// Reflection can't call an unexported method, and only interfaces of the same package can have it.
			if !fn.Name.IsExported() && !ifaceMethods.Has(fn.Name.Name) {
				continue
			}
			method, ok := pkg.TypesInfo.Defs[fn.Name].(*types.Func)
			methodDecl := g.declAt(fn.Pos())
			if !ok || methodDecl == nil {
				continue
			}
			for _, typeName := range getUsedTypeNames(method.Type().(*types.Signature).Recv().Type()) {
				if typeDecl := g.declAt(typeName.Pos()); typeDecl != nil {
					methodDecl.addUser(typeDecl)
				}
			}
		}
	}
}

// declAt returns the declaration around pos, or nil if there is none.
func (g *graph) declAt(pos token.Pos) *decl {
	if !pos.IsValid() {
		return nil
	}
	spans := g.spans[g.fset.File(pos)]
	i := sort.Search(len(spans), func(i int) bool { return spans[i].start > pos }) - 1
	if i < 0 || pos >= spans[i].end {
		return nil
	}
	return spans[i].decl
}

// declAtLine returns the last declaration that starts at or before a line, or nil if there is none.
func (g *graph) declAtLine(file string, line int) *decl {
	decls := g.files[file]
	i := sort.Search(len(decls), func(i int) bool { return decls[i].id.line > line }) - 1
	if i < 0 {
		return nil
	}
	return decls[i]
}

// declsIn returns the declarations of a file, in source order.
func (g *graph) declsIn(file string) []*decl { return g.files[file] }

// named returns the declarations of a package that declare name. "Save" also finds the method "Memory.Save", and the
// interfaces that have a method of that name.
func (g *graph) named(pkg, name string) []*decl {
	var decls []*decl
	for _, d := range g.pkgs[pkg] {
		if slices.Contains(d.names, name) {
			decls = append(decls, d)
		}
	}
	return decls
}
