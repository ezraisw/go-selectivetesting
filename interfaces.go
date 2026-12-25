package selectivetesting

import (
	"go/types"

	"golang.org/x/tools/go/packages"
)

// analyzeInterfaces records each interface method as a user of the methods that implement it, so that changing an
// implementation reaches the callers of the interface. It cannot tell which implementation a caller really gets, so
// callers are reached from all of them.
//
// Generic types, and interfaces declared outside the loaded packages, are not covered.
func (fa *FileAnalyzer) analyzeInterfaces(pkgs []*packages.Package) {
	// A package with in-package tests is loaded twice, and types from the two variants are not identical. Compare the
	// types of all variants, since any one variant of an interface may only match one variant of an implementation.
	var ifaces []*types.Interface
	methodSets := make(map[string][]*types.MethodSet) // By the name of each method in the set.
	for _, pkg := range pkgs {
		scope := pkg.Types.Scope()
		for _, name := range scope.Names() {
			typeName, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || typeName.IsAlias() {
				continue
			}
			named, ok := typeName.Type().(*types.Named)
			if !ok || named.TypeParams().Len() > 0 {
				continue
			}

			if iface, ok := named.Underlying().(*types.Interface); ok {
				if iface.IsMethodSet() && iface.NumMethods() > 0 {
					ifaces = append(ifaces, iface)
				}
				continue
			}

			// The method set of the pointer also includes the methods of the value.
			methodSet := types.NewMethodSet(types.NewPointer(named))
			for i := 0; i < methodSet.Len(); i++ {
				methodName := methodSet.At(i).Obj().Name()
				methodSets[methodName] = append(methodSets[methodName], methodSet)
			}
		}
	}

	for _, iface := range ifaces {
		// Only types that have the rarest method can implement the interface.
		candidates := methodSets[iface.Method(0).Name()]
		for i := 1; i < iface.NumMethods(); i++ {
			if other := methodSets[iface.Method(i).Name()]; len(other) < len(candidates) {
				candidates = other
			}
		}
		for _, methodSet := range candidates {
			fa.addImplementation(iface, methodSet)
		}
	}
}

// addImplementation records the usages between iface and the methods in methodSet, if they implement it.
func (fa *FileAnalyzer) addImplementation(iface *types.Interface, methodSet *types.MethodSet) {
	impls := make([]types.Object, iface.NumMethods())
	for i := range impls {
		method := iface.Method(i)
		selection := methodSet.Lookup(method.Pkg(), method.Name())
		if selection == nil || !types.Identical(selection.Type(), method.Type()) {
			return
		}
		impls[i] = selection.Obj()
	}

	for i, impl := range impls {
		ifaceDef := fa.getDefinition(iface.Method(i))
		implDef := fa.getDefinition(impl)

		// Either can be declared outside the loaded packages, and embedding an interface makes it implement itself.
		if ifaceDef == nil || implDef == nil || ifaceDef == implDef {
			continue
		}
		ifaceDef.usingObjNames.Add(types.ObjectString(impl, nil))
		implDef.usedByObjNames.Add(types.ObjectString(iface.Method(i), nil))
	}
}
