// Copyright (c) 2026 Reliant Labs

package wfcel

import (
	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	"github.com/reliant-labs/reliant/internal/personaldata"
)

// celRedactPersonalFunctions are what a workflow applies to text that may hold
// personal data (an error message, an alert's labels, what an agent wrote about
// them) before it sends it somewhere other people read.
//
//	redactPersonal(s)        s with each email address, IP address, phone number
//	                         and credential replaced by [email], [ip], [phone] or
//	                         [credential]; the text around them, ids, versions,
//	                         times and code are kept
//	redactPersonal(m)        a map or list with every string in it, keys
//	                         included, treated so, and every value under a key
//	                         that names a credential or a phone number replaced
//	redactPersonal(s, base)  s, a revision of base, with only what it added
//	                         treated so: lines base already has are kept
//	redactCredentials(s)     s with only its credentials replaced
//
// Any other value is returned as it is. They are the counterpart of the
// untrusted functions, not a replacement: those make text inert and keep what
// it says.
//
// Redact the whole text, and cut after: untrustedText(redactPersonal(s), 120).
// A cut first can leave half an address, which no longer looks like one, and
// redacting line by line cannot see a private key, which takes several.
//
// Text over maxRedactBytes is refused before any work is done, and the step
// fails: nothing goes out unredacted.
//
// They run in workflow code, so they are pure functions of their arguments. A
// change to the rules changes what a replayed run computes. That is safe where
// the result is only sent, because Temporal does not compare an activity's
// input, so a workflow must not choose its next step by what redaction left.
func celRedactPersonalFunctions() []cel.EnvOption {
	tooLong := func(function string, n int) ref.Val {
		return types.NewErr("%s(): the text is %d bytes; the limit is %d", function, n, maxRedactBytes)
	}
	return []cel.EnvOption{
		cel.Function("redactPersonal",
			cel.Overload("redact_personal_dyn", []*cel.Type{cel.DynType}, cel.DynType,
				cel.UnaryBinding(func(val ref.Val) ref.Val {
					if s, ok := val.(types.String); ok {
						if len(s) > maxRedactBytes {
							return tooLong("redactPersonal", len(s))
						}
						return types.String(personaldata.Redact(string(s)))
					}
					native, err := celValueToJSON(val)
					if err != nil {
						return types.NewErr("redactPersonal() failed to convert value: %v", err)
					}
					if n := textBytes(native); n > maxRedactBytes {
						return tooLong("redactPersonal", n)
					}
					switch native.(type) {
					case string, []byte, []any, map[string]any:
						return types.DefaultTypeAdapter.NativeToValue(personaldata.Value(native))
					default:
						return val
					}
				})),
			cel.Overload("redact_personal_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.StringType,
				cel.BinaryBinding(func(val, base ref.Val) ref.Val {
					s, ok1 := val.Value().(string)
					b, ok2 := base.Value().(string)
					if !ok1 || !ok2 {
						return types.NewErr("redactPersonal() with a base takes two strings")
					}
					if n := len(s) + len(b); n > maxRedactBytes {
						return tooLong("redactPersonal", n)
					}
					return types.String(personaldata.RedactAdded(s, b))
				}))),
		cel.Function("redactCredentials",
			cel.Overload("redact_credentials_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(val ref.Val) ref.Val {
					s, ok := val.Value().(string)
					if !ok {
						return types.NewErr("redactCredentials() takes a string")
					}
					if len(s) > maxRedactBytes {
						return tooLong("redactCredentials", len(s))
					}
					return types.String(personaldata.RedactCredentials(s))
				}))),
	}
}

// maxRedactBytes bounds one call's text. It takes about a second, on a workflow
// task; the evaluation cost is only charged once a call has returned.
const maxRedactBytes = 512 << 10

// redactCost charges a redaction a unit for each byte it reads, 16 times what
// reading JSON costs: it runs some forty patterns over the text.
func redactCost(args []ref.Val) *uint64 {
	n := uint64(1)
	for _, v := range args {
		if native, err := celValueToJSON(v); err == nil {
			n += uint64(textBytes(native))
		}
	}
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
