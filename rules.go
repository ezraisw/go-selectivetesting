package selectivetesting

import (
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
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
