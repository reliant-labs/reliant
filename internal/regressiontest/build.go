package regressiontest

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/obsbackend"
)

// kind is how a parameter or field is recorded and written.
type kind int

const (
	kindOther kind = iota // recorded by its type at most
	kindString
	kindBytes
	kindInt
	kindUint
	kindFloat
	kindBool
	kindEnum
	kindList
	kindMap
	kindMessage
)

// field is one parameter of the target, or one field of a proto message, as
// the project's Go types declare it.
type field struct {
	// name is what it is recorded under, goName its struct field.
	name, goName string
	kind         kind
	bits         int
	// typ is its Go type, elem a list's element's.
	typ, elem string
	// zero is what an unknown one is given, elemZero one element of a list
	// or map.
	zero, elemZero string
	// mapKey writes a map's i-th key; nil for a key forge cannot make up.
	mapKey func(i int) string
	// wrap writes the value into its place (an optional scalar's pointer, a
	// oneof's wrapper, a variadic's dots); "" is the value itself.
	wrap string
	// enum finds an enum's Go constant by its proto name, "" for none.
	enum func(name string) string
	// fields are a message's: a function, because messages nest without end.
	fields func() []field
}

var (
	lenShape   = regexp.MustCompile(`^\[len=(\d+)\]$`)
	countShape = regexp.MustCompile(`^\[count=(\d+)\]$`)
)

// Bounds on what a recorded length or count makes the test allocate.
const (
	maxLen        = 1 << 20
	maxCount      = 100_000
	maxMapEntries = 8
)

// build writes the call's arguments, one expression per parameter, from the
// recorded ones. It is the only place a recorded argument is read.
func build(t *target, recorded *obsbackend.Forensics) ([]string, []Input) {
	b := &builder{}
	if recorded != nil {
		b.args = recorded.Arguments
	}
	b.s = newSanitizer(b.args)
	var exprs []string
	for _, p := range t.params {
		if t.kind == KindRPC {
			exprs = append(exprs, b.request(p))
			continue
		}
		expr, how := b.value(p, p.name)
		exprs = append(exprs, line(expr, how))
	}
	return exprs, b.inputs
}

type builder struct {
	args   map[string]string
	s      *sanitizer
	inputs []Input
}

// line is expr as one element of a list, with a comment where a reader could
// take it for production's.
func line(expr, recorded string) string {
	switch recorded {
	case RecordedPlaceholder:
		return expr + ", // placeholder"
	case RecordedShape:
		return expr + ", // only its shape was recorded"
	case RecordedNothing:
		return expr + ", // not recorded"
	}
	return expr + ","
}

// request is an rpc's request, whose fields are recorded at the top level.
func (b *builder) request(f field) string {
	if len(b.args) > 0 {
		return b.message(f, "")
	}
	var names []string
	for _, m := range f.fields() {
		names = append(names, m.name)
		b.inputs = append(b.inputs, Input{Name: m.name, Recorded: RecordedNothing})
	}
	if len(names) == 0 {
		return literal(f) + "}"
	}
	return literal(f) + "\n// Not recorded: " + strings.Join(names, ", ") + ".\n}"
}

// value is the expression for f, recorded under path, and how much of it was
// recorded: "" for a message, whose fields say it themselves.
func (b *builder) value(f field, path string) (expr, recorded string) {
	switch v, ok := b.args[path]; {
	case f.kind == kindMessage && b.beneath(path):
		expr = b.message(f, path+".")
	case f.kind == kindMessage:
		expr, recorded = literal(f)+"}", RecordedNothing
		if ok { // a time, or a message nested too deep
			recorded = RecordedShape
		}
	case ok:
		expr, recorded = b.scalar(f, v)
	}
	if expr == "" {
		expr, recorded = f.zero, RecordedNothing
	}
	if recorded != "" {
		b.inputs = append(b.inputs, Input{Name: path, Value: plain(expr), Recorded: recorded})
	}
	if f.wrap != "" {
		expr = strings.Replace(f.wrap, "%s", expr, 1)
	}
	return expr, recorded
}

func literal(f field) string { return "&" + strings.TrimPrefix(f.typ, "*") + "{" }

// message is f with the fields recorded under prefix. A field with no record
// is left out: the recorder skips one the caller did not set, and one marked
// debug_redact.
func (b *builder) message(f field, prefix string) string {
	out := literal(f) + "\n"
	for _, m := range f.fields() {
		if _, ok := b.args[prefix+m.name]; ok || b.beneath(prefix+m.name) {
			expr, recorded := b.value(m, prefix+m.name)
			out += m.goName + ": " + line(expr, recorded) + "\n"
		}
	}
	return out + "}"
}

func (b *builder) beneath(path string) bool {
	for k := range b.args {
		if strings.HasPrefix(k, path+".") {
			return true
		}
	}
	return false
}

// scalar is the expression for a recorded value of f, and how much of it was
// recorded; "" when f cannot have been recorded as v.
//
//nolint:gocognit // one case per kind
func (b *builder) scalar(f field, v string) (expr, recorded string) {
	length, isLen := shape(lenShape, v, maxLen)
	count, isCount := shape(countShape, v, maxCount)
	if strings.HasPrefix(v, "[type=") {
		return f.zero, RecordedShape
	}
	switch f.kind {
	case kindString:
		if isLen {
			return f.filler(length), RecordedShape
		}
		return strconv.Quote(b.s.id(v)), map[bool]string{true: RecordedValue, false: RecordedPlaceholder}[v == ""]
	case kindBytes:
		if isLen {
			return fmt.Sprintf("%sRepeat([]byte(\"x\"), %d)", bytesPkg, length), RecordedShape
		}
	case kindInt, kindUint, kindEnum:
		if f.kind == kindEnum {
			if c := f.enum(v); c != "" {
				return c, RecordedValue
			}
		}
		if n := b.s.digits(length, false); isLen && f.fits(n) {
			return n, RecordedShape // a secret-named number: its digit count
		}
		if f.fits(v) {
			expr, recorded = kept(b.s.integer(v))
			if f.kind == kindEnum { // a number the enum has no name for
				expr = f.typ + "(" + expr + ")"
			}
			return expr, recorded
		}
	case kindFloat:
		if isLen {
			return b.s.digits(min(length, 15), false), RecordedShape
		}
		if n, err := strconv.ParseFloat(v, f.bits); err == nil {
			expr, recorded = kept(b.s.float(n))
			if math.IsNaN(n) || math.IsInf(n, 0) {
				expr = f.typ + "(" + expr + ")"
			}
			return expr, recorded
		}
	case kindBool:
		if v == "true" || v == "false" {
			return v, RecordedValue
		}
	case kindList:
		switch {
		case isCount && count == 0:
			return "nil", RecordedValue
		case isCount && count == 1:
			return "[]" + f.elem + "{" + f.elemZero + "}", RecordedShape
		case isCount:
			return fmt.Sprintf("%sRepeat([]%s{%s}, %d)", slicesPkg, f.elem, f.elemZero, count), RecordedShape
		}
	case kindMap:
		if isCount && f.mapKey != nil {
			var entries []string
			for i := range min(count, maxMapEntries) {
				entries = append(entries, f.mapKey(i+1)+": "+f.elemZero)
			}
			return f.typ + "{" + strings.Join(entries, ", ") + "}", RecordedShape
		}
	}
	return "", ""
}

func kept(expr string, same bool) (string, string) {
	if same {
		return expr, RecordedValue
	}
	return expr, RecordedPlaceholder
}

// fits reports whether v is an integer f's type holds. A synthetic integer of
// v's digit count then fits too: it is about the smallest there is.
func (f field) fits(v string) bool {
	var err error
	if f.kind == kindUint {
		_, err = strconv.ParseUint(v, 10, f.bits)
	} else {
		_, err = strconv.ParseInt(v, 10, f.bits)
	}
	return err == nil
}

// filler is a string of n bytes, of f's type.
func (f field) filler(n int) string {
	if n <= 64 {
		return strconv.Quote(strings.Repeat("x", n))
	}
	s := fmt.Sprintf("%sRepeat(\"x\", %d)", stringsPkg, n)
	if f.typ != "string" {
		return f.typ + "(" + s + ")"
	}
	return s
}

func shape(re *regexp.Regexp, v string, limit int) (int, bool) {
	m := re.FindStringSubmatch(v)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n > limit {
		n = limit
	}
	return n, true
}
