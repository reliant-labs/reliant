package regressiontest

import (
	"fmt"
	"go/types"
	"reflect"
	"strconv"
	"strings"
)

// typeExpr is t as the test file writes it.
func typeExpr(t types.Type) string {
	return types.TypeString(t, func(p *types.Package) string { return pkgRef{p.Path(), p.Name()}.String() })
}

func zeroOf(t types.Type) string {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsString != 0:
			return `""`
		case u.Info()&types.IsBoolean != 0:
			return "false"
		case u.Info()&types.IsNumeric != 0:
			return "0"
		}
	case *types.Struct, *types.Array:
		return typeExpr(t) + "{}"
	}
	return "nil"
}

// elemZeroOf is one element of a composite literal, whose type is implied. A
// pointer to a struct points to an empty one.
func elemZeroOf(t types.Type) string {
	pointee := t
	if p, ok := t.Underlying().(*types.Pointer); ok {
		pointee = p.Elem()
	}
	if _, ok := pointee.Underlying().(*types.Struct); ok {
		return "{}"
	}
	return zeroOf(t)
}

// fieldOf describes a parameter or proto field of type t, recorded as name.
// The kinds are the recorder's (internal/generator/contract/observed_forensics.go).
func fieldOf(name string, t types.Type) field {
	f := field{name: name, typ: typeExpr(t), zero: zeroOf(t)}
	if n := namedPointee(t); n != nil && isMessage(n) {
		f.kind = kindMessage
		f.fields = func() []field { return messageFields(n) }
		return f
	}
	if n, ok := types.Unalias(t).(*types.Named); ok && isEnum(n) {
		f.kind, f.bits = kindEnum, 32
		f.enum = func(v string) string { return enumConst(n, v) }
		return f
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		f.kind, f.bits = basicKind(u)
	case *types.Slice:
		if b, ok := u.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			f.kind = kindBytes
			break
		}
		f.kind, f.elem, f.elemZero = kindList, typeExpr(u.Elem()), elemZeroOf(u.Elem())
	case *types.Map:
		f.kind, f.elemZero = kindMap, elemZeroOf(u.Elem())
		if b, ok := u.Key().Underlying().(*types.Basic); ok {
			switch k, _ := basicKind(b); k {
			case kindString:
				f.mapKey = func(i int) string { return fmt.Sprintf(`"key-%d"`, i) }
			case kindInt, kindUint:
				f.mapKey = strconv.Itoa
			}
		}
	}
	return f
}

func basicKind(b *types.Basic) (kind, int) {
	bits := map[types.BasicKind]int{
		types.Int8: 8, types.Int16: 16, types.Int32: 32,
		types.Uint8: 8, types.Uint16: 16, types.Uint32: 32, types.Float32: 32,
	}[b.Kind()]
	if bits == 0 {
		bits = 64
	}
	switch {
	case b.Info()&types.IsString != 0:
		return kindString, 0
	case b.Info()&types.IsBoolean != 0:
		return kindBool, 0
	case b.Info()&types.IsUnsigned != 0:
		return kindUint, bits
	case b.Info()&types.IsInteger != 0:
		return kindInt, bits
	case b.Info()&types.IsFloat != 0:
		return kindFloat, bits
	}
	return kindOther, 0
}

func isMessage(n *types.Named) bool {
	return methodOf(n, n.Obj().Pkg(), "ProtoReflect") != nil
}

func isEnum(n *types.Named) bool {
	return !types.IsInterface(n) && methodOf(n, n.Obj().Pkg(), "Number") != nil && methodOf(n, n.Obj().Pkg(), "Descriptor") != nil
}

// enumConst is the Go constant of n for the proto value name v: protoc-gen-go
// prefixes it with the enum's name, or for a nested enum its message's.
func enumConst(n *types.Named, v string) string {
	prefixes := []string{n.Obj().Name()}
	if i := strings.LastIndex(n.Obj().Name(), "_"); i > 0 {
		prefixes = append(prefixes, n.Obj().Name()[:i])
	}
	for _, p := range prefixes {
		if c, ok := n.Obj().Pkg().Scope().Lookup(p + "_" + v).(*types.Const); ok && types.Identical(c.Type(), n) {
			return pkgRef{n.Obj().Pkg().Path(), n.Obj().Pkg().Name()}.String() + "." + c.Name()
		}
	}
	return ""
}

// messageFields are the settable fields of the generated message n.
func messageFields(n *types.Named) []field {
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	var out []field
	for i := range st.NumFields() {
		v, tag := st.Field(i), reflect.StructTag(st.Tag(i))
		if !v.Exported() {
			continue
		}
		if tag.Get("protobuf_oneof") != "" {
			out = append(out, oneofFields(n, v)...)
			continue
		}
		name := protoName(tag)
		if name == "" {
			continue
		}
		f := fieldOf(name, v.Type())
		if p, ok := v.Type().(*types.Pointer); ok && f.kind != kindMessage { // an optional scalar
			f = fieldOf(name, p.Elem())
			f.wrap = optionalWrap(p.Elem())
			if f.kind == kindEnum {
				f.zero = f.typ + "(0)" // 0.Enum() is no Go
			}
		}
		f.goName = v.Name()
		out = append(out, f)
	}
	return out
}

// optionalWrap makes a pointer of a scalar's value.
func optionalWrap(t types.Type) string {
	if _, ok := types.Unalias(t).(*types.Named); ok { // an enum
		return "%s.Enum()"
	}
	name := typeExpr(t)
	return protoPkg + strings.ToUpper(name[:1]) + name[1:] + "(%s)"
}

// oneofFields are the members of the oneof field v of n: each is set through
// a wrapper struct that implements the field's interface.
func oneofFields(n *types.Named, v *types.Var) []field {
	pkg := n.Obj().Pkg()
	iface, ok := v.Type().Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	var out []field
	for _, name := range pkg.Scope().Names() {
		w, ok := pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || !strings.HasPrefix(name, n.Obj().Name()+"_") || !types.Implements(types.NewPointer(w.Type()), iface) {
			continue
		}
		st, ok := w.Type().Underlying().(*types.Struct)
		if !ok || st.NumFields() != 1 {
			continue
		}
		f := fieldOf(protoName(reflect.StructTag(st.Tag(0))), st.Field(0).Type())
		f.goName = v.Name()
		f.wrap = "&" + typeExpr(w.Type()) + "{" + st.Field(0).Name() + ": %s}"
		out = append(out, f)
	}
	return out
}

func protoName(tag reflect.StructTag) string {
	for part := range strings.SplitSeq(tag.Get("protobuf"), ",") {
		if name, ok := strings.CutPrefix(part, "name="); ok {
			return name
		}
	}
	return ""
}
