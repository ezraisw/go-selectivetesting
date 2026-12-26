package selectivetesting

import "go/types"

func getUsedTypeNames(t types.Type) []*types.TypeName {
	typeNames := make([]*types.TypeName, 0)
	switch ct := types.Unalias(t).(type) {
	case *types.Array:
		typeNames = append(typeNames, getUsedTypeNames(ct.Elem())...)
	case *types.Basic:
		break
	case *types.Chan:
		typeNames = append(typeNames, getUsedTypeNames(ct.Elem())...)
	case *types.Interface:
		for method := range ct.ExplicitMethods() {
			typeNames = append(typeNames, getUsedTypeNames(method.Type())...)
		}
		for embedded := range ct.EmbeddedTypes() {
			typeNames = append(typeNames, getUsedTypeNames(embedded)...)
		}
	case *types.Map:
		typeNames = append(typeNames, getUsedTypeNames(ct.Key())...)
		typeNames = append(typeNames, getUsedTypeNames(ct.Elem())...)
	case *types.Named:
		if obj := ct.Obj(); obj != nil {
			typeNames = append(typeNames, ct.Obj())
		}
	case *types.Pointer:
		typeNames = append(typeNames, getUsedTypeNames(ct.Elem())...)
	case *types.Signature:
		typeNames = append(typeNames, getUsedTypeNames(ct.Params())...)
		typeNames = append(typeNames, getUsedTypeNames(ct.Results())...)
	case *types.Slice:
		typeNames = append(typeNames, getUsedTypeNames(ct.Elem())...)
	case *types.Struct:
		for field := range ct.Fields() {
			typeNames = append(typeNames, getUsedTypeNames(field.Type())...)
		}
	case *types.Tuple:
		for v := range ct.Variables() {
			typeNames = append(typeNames, getUsedTypeNames(v.Type())...)
		}
	case *types.TypeParam:
		if obj := ct.Obj(); obj != nil {
			typeNames = append(typeNames, ct.Obj())
		}
	case *types.Union:
		for term := range ct.Terms() {
			typeNames = append(typeNames, getUsedTypeNames(term.Type())...)
		}
	}
	return typeNames
}
