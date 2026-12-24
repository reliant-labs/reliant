package adminaction

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// RedactFunc reports whether a response field is cleared for operators.
type RedactFunc func(protoreflect.FieldDescriptor) bool

// DebugRedacted reports whether fd is marked [debug_redact = true].
func DebugRedacted(fd protoreflect.FieldDescriptor) bool {
	opts, ok := fd.Options().(*descriptorpb.FieldOptions)
	return ok && opts.GetDebugRedact()
}

// Redact clears, in place, every field of m — at any depth, in nested
// messages, lists and map values — that is marked debug_redact or that
// marked reports. A cleared field reads as unset. Use it on a copy
// (proto.Clone) when the message is shared.
func Redact(m proto.Message, marked RedactFunc) {
	if m == nil {
		return
	}
	redactMessage(m.ProtoReflect(), marked)
}

func redactMessage(m protoreflect.Message, marked RedactFunc) {
	if !m.IsValid() {
		return
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if DebugRedacted(fd) || (marked != nil && marked(fd)) {
			m.Clear(fd) // clearing the current field is allowed during Range
			return true
		}
		switch {
		case fd.IsList() && fd.Message() != nil:
			l := v.List()
			for i := range l.Len() {
				redactMessage(l.Get(i).Message(), marked)
			}
		case fd.IsMap() && fd.MapValue().Message() != nil:
			v.Map().Range(func(_ protoreflect.MapKey, mv protoreflect.Value) bool {
				redactMessage(mv.Message(), marked)
				return true
			})
		case !fd.IsList() && !fd.IsMap() && fd.Message() != nil:
			redactMessage(v.Message(), marked)
		}
		return true
	})
}
