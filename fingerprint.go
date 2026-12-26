package selectivetesting

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// sourceFile is one version of a Go file, read without types.
type sourceFile struct {
	name    string
	pkgName string
	decls   []sourceDecl // In source order.
	imports []sourceImport
	usesCgo bool

	// What the comments of the file say that matters to more than one declaration: "//go:" comments that belong to none,
	// go:linkname and the exports to C in any case, and the C code above import "C". Without go:generate and go:build.
	directives []string
}

// sourceDecl is a function, a method, or one spec of a const, var or type declaration.
type sourceDecl struct {
	file         *sourceFile
	key          string   // "func F", "method T.M", "var a, b", "const X" or "type T".
	names        []string // What it declares: "F", "T.M", "a" and "b".
	print        string   // The same as long as nothing that it means can have changed.
	node         ast.Node // The function or spec.
	line, column int      // Of the node, like declID.
}

// sourceImport has the name that the file gives to an import: "", or "_" and "." with their special meaning.
type sourceImport struct{ name, path string }

// readSource reads a Go file. packageName returns the name of the package with an import path, or "" if it is unknown.
func readSource(name string, content []byte, packageName func(path string) string) (*sourceFile, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, content, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	s := &sourceFile{name: name, pkgName: file.Name.Name}

	// What every declaration takes from its file, apart from the imports that it names.
	var shared strings.Builder
	importPaths := make(map[string]string) // By the name that the file uses.
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		imported := sourceImport{path: path}
		if spec.Name != nil {
			imported.name = spec.Name.Name
		}
		s.imports = append(s.imports, imported)
		s.usesCgo = s.usesCgo || path == "C"

		switch {
		case imported.name == ".":
			fmt.Fprintf(&shared, "import . %q ", path)
		// Two imports can seem to have the same name, if one of the packages got it after this version. Then take both.
		case imported.name != "":
			importPaths[imported.name] += path
		case packageName(path) != "":
			importPaths[packageName(path)] += path
		default:
			// Any name in the file could mean this package.
			fmt.Fprintf(&shared, "import ? %q ", path)
		}
	}
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if comment.Pos() < file.Package && constraint.IsGoBuild(comment.Text) {
				shared.WriteString(formatConstraint(comment.Text))
			}
		}
	}

	add := func(kind string, node ast.Node, names ...string) *sourceDecl {
		p := printer{importPaths: importPaths}
		p.WriteString(shared.String())
		p.print(reflect.ValueOf(node))
		pos := fset.PositionFor(node.Pos(), false)
		s.decls = append(s.decls, sourceDecl{
			file:   s,
			key:    kind + " " + strings.Join(names, ", "),
			names:  names,
			print:  p.String(),
			node:   node,
			line:   pos.Line,
			column: pos.Column,
		})
		return &s.decls[len(s.decls)-1]
	}
	owned := make(map[*ast.CommentGroup][]int) // The declarations that the directives in a comment belong to.
	own := func(comments ...*ast.CommentGroup) {
		for _, group := range comments {
			if group != nil {
				owned[group] = append(owned[group], len(s.decls)-1)
			}
		}
	}

	var vars []int
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil && len(d.Recv.List) > 0 {
				add("method", d, baseTypeName(d.Recv.List[0].Type)+"."+d.Name.Name)
				own(d.Doc)
				continue
			}
			added := add("func", d, d.Name.Name)
			own(d.Doc)
			if strings.HasSuffix(name, "_test.go") && strings.HasPrefix(d.Name.Name, "Example") {
				// One of them is the expected output.
				for _, group := range file.Comments {
					if d.Pos() <= group.Pos() && group.End() <= d.End() {
						added.print += fmt.Sprintf("%q ", group.Text())
					}
				}
			}
		case *ast.GenDecl:
			var repeated *ast.ValueSpec // The last constant with a value.
			for place, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.ImportSpec:
					if spec.Path.Value != `"C"` {
						continue
					}
					var code strings.Builder
					code.WriteString("C:")
					for _, group := range []*ast.CommentGroup{d.Doc, spec.Doc} {
						if group != nil {
							for _, comment := range group.List {
								code.WriteString("\n")
								code.WriteString(comment.Text)
							}
						}
					}
					s.directives = append(s.directives, code.String())
				case *ast.TypeSpec:
					add("type", spec, spec.Name.Name)
					own(d.Doc, spec.Doc)
				case *ast.ValueSpec:
					var names []string
					for _, name := range spec.Names {
						names = append(names, name.Name)
					}
					added := add(d.Tok.String(), spec, names...)
					own(d.Doc, spec.Doc)
					if d.Tok == token.VAR {
						vars = append(vars, len(s.decls)-1)
						continue
					}
					if len(spec.Values) > 0 {
						repeated = spec
					} else if repeated != nil {
						p := printer{importPaths: importPaths}
						p.print(reflect.ValueOf(repeated.Type))
						p.print(reflect.ValueOf(repeated.Values))
						added.print += "repeats " + p.String()
					}
					if repeated != nil && usesIota(repeated) {
						added.print += fmt.Sprintf("at %d ", place)
					}
				}
			}
		}
	}

	for _, group := range file.Comments {
		for _, comment := range group.List {
			var owners []int
			switch {
			case strings.HasPrefix(comment.Text, "//export "):
				if !s.usesCgo {
					continue
				}
				if owners = owned[group]; len(owners) == 0 {
					continue // It is an ordinary comment.
				}
			case !strings.HasPrefix(comment.Text, "//go:"),
				strings.HasPrefix(comment.Text, "//go:generate"),
				constraint.IsGoBuild(comment.Text):
				continue
			case strings.HasPrefix(comment.Text, "//go:embed"):
				// It belongs to the next variable, see addEmbeds.
				i := slices.IndexFunc(vars, func(i int) bool { return s.decls[i].node.Pos() > comment.Pos() })
				if i >= 0 {
					owners = vars[i : i+1]
				}
			default:
				owners = owned[group]
			}
			for _, i := range owners {
				s.decls[i].print += comment.Text + " "
			}
			if len(owners) == 0 || strings.HasPrefix(comment.Text, "//go:linkname ") || strings.HasPrefix(comment.Text, "//export ") {
				s.directives = append(s.directives, comment.Text)
			}
		}
	}
	return s, nil
}

// formatConstraint returns a go:build line in its usual format.
func formatConstraint(line string) string {
	if expr, err := constraint.Parse(line); err == nil {
		return "//go:build " + expr.String() + " "
	}
	return line + " "
}

// usesIota reports whether the values of a constant depend on its place in the group.
func usesIota(spec *ast.ValueSpec) bool {
	found := false
	for _, value := range spec.Values {
		ast.Inspect(value, func(n ast.Node) bool {
			ident, ok := n.(*ast.Ident)
			found = found || ok && ident.Name == "iota"
			return !found
		})
	}
	return found
}

// printer writes a syntax tree without comments and positions, so that the result only depends on what the code means.
type printer struct {
	strings.Builder
	importPaths map[string]string // By the name that the file uses.
}

var posType = reflect.TypeFor[token.Pos]()

func (p *printer) print(v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid: // An interface without a value.
		p.WriteString("nil ")
	case reflect.Interface, reflect.Pointer:
		if v.Type() == reflect.TypeFor[*ast.CommentGroup]() {
			return // Before looking for nil, so that a missing comment is the same as any other.
		}
		if v.IsNil() {
			p.WriteString("nil ")
			return
		}
		if ident, ok := reflect.TypeAssert[*ast.Ident](v); ok {
			// The same name can mean another package. It can also be a field, for example, but that doesn't matter, because
			// it only makes a difference if the imports of the file change.
			fmt.Fprintf(p, "%s%q ", ident.Name, p.importPaths[ident.Name])
			return
		}
		p.print(v.Elem())
	case reflect.Struct:
		fmt.Fprintf(p, "%s{", v.Type().Name())
		for _, field := range v.Fields() {
			if field.Type() == posType {
				// Whether there is a "=" in an alias, or "..." in a call, only shows in its position.
				fmt.Fprintf(p, "%v ", field.Interface().(token.Pos).IsValid())
			} else {
				p.print(field)
			}
		}
		p.WriteString("} ")
	case reflect.Slice:
		fmt.Fprintf(p, "[%d ", v.Len())
		for i := range v.Len() {
			p.print(v.Index(i))
		}
		p.WriteString("] ")
	default:
		fmt.Fprintf(p, "%#v ", v.Interface())
	}
}
