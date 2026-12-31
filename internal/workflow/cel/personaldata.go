// Copyright (c) 2026 Reliant Labs

package wfcel

import (
	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	"github.com/reliant-labs/reliant/internal/personaldata"
)

// celRedactPersonalFunction is redactPersonal: what a workflow applies to text
// that may hold personal data (an error message, an alert's labels, what an
// agent wrote about them) before it sends it somewhere other people read.
//
//	redactPersonal(s)    s with each email address, IP address, phone number and
//	                     credential replaced by [email], [ip], [phone] or
//	                     [credential]; the text around them, ids, versions, times
//	                     and code are kept
//	redactPersonal(m)    a map or list with every string in it, keys included,
//	                     treated so, and the whole value under a key that names a
//	                     credential or a phone number replaced
//
// Any other value is returned as it is. It is the counterpart of the untrusted
// functions, not a replacement: they make text inert and keep what it says.
// Redact before cutting: untrustedText(redactPersonal(s), 120), or a cut can
// leave half an address that no longer looks like one.
//
// Text over maxRedactBytes is refused before any work is done, and the step
// fails: nothing goes out unredacted.
//
// It runs in workflow code, so it is a pure function of its argument. A change
// to its rules changes what a replayed run computes. That is safe where the
// result is only sent, because Temporal does not compare an activity's input,
// so a workflow must not choose its next step by what redaction left.
func celRedactPersonalFunction() cel.EnvOption {
	tooLong := func(n int) ref.Val {
		return types.NewErr("redactPersonal(): the text is %d bytes; the limit is %d", n, maxRedactBytes)
	}
	return cel.Function("redactPersonal",
		cel.Overload("redact_personal_dyn", []*cel.Type{cel.DynType}, cel.DynType,
			cel.UnaryBinding(func(val ref.Val) ref.Val {
				if s, ok := val.(types.String); ok {
					if len(s) > maxRedactBytes {
						return tooLong(len(s))
					}
					return types.String(personaldata.Redact(string(s)))
				}
				native, err := celValueToJSON(val)
				if err != nil {
					return types.NewErr("redactPersonal() failed to convert value: %v", err)
				}
				if n := textBytes(native); n > maxRedactBytes {
					return tooLong(n)
				}
				switch native.(type) {
				case string, []byte, []any, map[string]any:
					return types.DefaultTypeAdapter.NativeToValue(personaldata.Value(native))
				default:
					return val
				}
			})))
}

// maxRedactBytes bounds one call's text. It takes about a second, on a workflow
// task; the evaluation cost is only charged once a call has returned.
const maxRedactBytes = 512 << 10

// redactPersonalCost charges redactPersonal a unit for each byte it reads, 16
// times what reading JSON costs: it runs some twenty patterns over the text.
func redactPersonalCost(v ref.Val) *uint64 {
	native, err := celValueToJSON(v)
	if err != nil {
		native = nil
	}
	n := uint64(textBytes(native)) + 1
	if n > maxRedactBytes {
		n = 1 // refused before any work; let its own error be the one reported
	}
	return &n
}

func textBytes(v any) int {
	n := 0
	switch v := v.(type) {
	case string:
		n = len(v)
	case []byte:
		n = len(v)
	case []any:
		for _, item := range v {
			n += textBytes(item) + 1
		}
	case map[string]any:
		for k, item := range v {
			n += len(k) + textBytes(item) + 1
		}
	}
	return n
}
