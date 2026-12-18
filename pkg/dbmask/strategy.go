package dbmask

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"

	fakedata "github.com/brianvoe/gofakeit/v7/data"
)

// Masker applies strategies to values in postgres text form, keyed by one
// secret. Two maskers with the same key produce the same output for the same
// strategy and input; the column a value sits in plays no part, which is what
// keeps a masked key equal to the masked foreign keys that reference it.
type Masker struct {
	key []byte
}

// NewMasker returns a Masker keyed by key, which must be at least 16 bytes.
func NewMasker(key []byte) (*Masker, error) {
	if len(key) < 16 {
		return nil, fmt.Errorf("dbmask: a masking key is at least 16 bytes, got %d", len(key))
	}
	return &Masker{key: bytes.Clone(key)}, nil
}

// Field is what a strategy needs to know about the column a value is written
// to.
type Field struct {
	Type ColumnType
	// MaxChars is a varchar(n)/char(n) cap; 0 is unbounded.
	MaxChars int
	// Unique says the column is in a primary key or a unique index, so the
	// output must stay distinct for distinct inputs.
	Unique bool
}

// Mask returns v, a value in postgres text form, written with strategy s into
// a column described by f. It never returns v for a strategy other than
// StrategyKeep. StrategyNull is the caller's (it writes NULL, which is not a
// text value); Mask refuses it.
func (m *Masker) Mask(s Strategy, f Field, v string) (string, error) {
	switch s {
	case StrategyKeep:
		return v, nil
	case StrategyNull:
		return "", fmt.Errorf("dbmask: strategy null writes NULL, not a value")
	}
	var out string
	switch f.Type.Class {
	case ClassJSON:
		out = m.maskJSONColumn(s, v)
	case ClassBytes:
		out = m.maskBytes(s, v)
	case ClassUUID:
		out = m.uuid(v)
	case ClassInt:
		out = m.integer(f.Type.Name, v)
	case ClassNetwork:
		out = m.ip(v, f.Type.Name == "cidr")
	case ClassSearch:
		out = ""
	default:
		out = m.maskText(s, f, v)
	}
	return out, nil
}

// maskText is a strategy on a text value.
func (m *Masker) maskText(s Strategy, f Field, v string) string {
	tag := ""
	if f.Unique {
		tag = m.hexTag(s, v, 8)
	}
	switch s {
	case StrategyHash:
		return fit(hex.EncodeToString(m.sum("hash", v)[:16]), f.MaxChars, "")
	case StrategyRedact:
		return fit("[redacted]", f.MaxChars, tag)
	case StrategyEmail:
		if f.Type.Name == "citext" {
			v = strings.ToLower(v)
		}
		return m.email(v, f.MaxChars)
	case StrategyName:
		return fit(m.name(v), f.MaxChars, tag)
	case StrategyPhone:
		return fit(m.phone(v), f.MaxChars, "")
	case StrategyAddress:
		return fit(m.address(v), f.MaxChars, tag)
	case StrategyIP:
		return fit(m.ip(v, false), f.MaxChars, "")
	case StrategyJSONRedact:
		if out, ok := m.jsonRedact(v); ok {
			return fit(out, f.MaxChars, "")
		}
		return fit(m.text(v), f.MaxChars, tag)
	default: // StrategyText
		return fit(m.text(v), f.MaxChars, tag)
	}
}

// sum is the keyed hash of one strategy's input.
func (m *Masker) sum(strategy, v string) []byte {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(strategy))
	h.Write([]byte{0})
	h.Write([]byte(v))
	return h.Sum(nil)
}

// stream is a deterministic run of pseudo-random numbers drawn from the keyed
// hash of one input: HMAC in counter mode.
type stream struct {
	m       *Masker
	seed    []byte
	buf     []byte
	counter uint64
}

func (m *Masker) stream(strategy, v string) *stream {
	return &stream{m: m, seed: m.sum(strategy, v)}
}

func (s *stream) next() uint64 {
	if len(s.buf) < 8 {
		h := hmac.New(sha256.New, s.m.key)
		h.Write(s.seed)
		var c [8]byte
		binary.BigEndian.PutUint64(c[:], s.counter)
		s.counter++
		h.Write(c[:])
		s.buf = append(s.buf, h.Sum(nil)...)
	}
	n := binary.BigEndian.Uint64(s.buf[:8])
	s.buf = s.buf[8:]
	return n
}

// n returns a number in [0, k).
func (s *stream) n(k int) int { return int(s.next() % uint64(k)) }

func (s *stream) bytes(n int) []byte {
	out := make([]byte, 0, n+8)
	for len(out) < n {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], s.next())
		out = append(out, b[:]...)
	}
	return out[:n]
}

func (s *stream) pick(words []string) string { return words[s.n(len(words))] }

// hexTag is a short keyed digest of v, appended to a fake that must stay
// distinct on a unique column.
func (m *Masker) hexTag(s Strategy, v string, n int) string {
	return hex.EncodeToString(m.sum("tag:"+string(s), v))[:n]
}

var (
	firstNames  = fakedata.Person["first"]
	lastNames   = fakedata.Person["last"]
	streetNames = fakedata.Address["street_name"]
	cities      = fakedata.Address["city"]
	states      = fakedata.Address["state_abr"]
	loremWords  = fakedata.Lorem["word"]
)

// email is `first.last.<hex12>@example.com`. Identity follows the column's
// equality semantics, not email-address conventions.
func (m *Masker) email(v string, maxChars int) string {
	s := m.stream("email", v)
	tag := hex.EncodeToString(m.sum("email-tag", v))[:12]
	local := asciiLetters(s.pick(firstNames)) + "." + asciiLetters(s.pick(lastNames)) + "." + tag
	const domain = "@example.com"
	if maxChars > 0 && utf8.RuneCountInString(local)+len(domain) > maxChars {
		// The distinguishing part goes first; then whatever of the domain fits.
		local = tag
		if len(local)+len(domain) > maxChars {
			return truncateRunes(local+domain, maxChars)
		}
	}
	return local + domain
}

func (m *Masker) name(v string) string {
	words := len(strings.Fields(v))
	if words == 0 {
		return v
	}
	s := m.stream("name", strings.ToLower(strings.TrimSpace(v)))
	if words == 1 {
		return s.pick(firstNames)
	}
	return s.pick(firstNames) + " " + s.pick(lastNames)
}

// phone replaces every digit and keeps everything else, so `+1 (415) 555-0100`
// stays shaped like one.
func (m *Masker) phone(v string) string {
	s := m.stream("phone", digitsOf(v))
	var b strings.Builder
	for _, r := range v {
		if r >= '0' && r <= '9' {
			b.WriteByte(byte('0' + s.n(10)))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (m *Masker) address(v string) string {
	if strings.TrimSpace(v) == "" {
		return v
	}
	s := m.stream("address", strings.ToLower(strings.TrimSpace(v)))
	out := fmt.Sprintf("%d %s %s", 1+s.n(9999), s.pick(lastNames), s.pick(streetNames))
	if strings.ContainsAny(v, ",\n") {
		out += fmt.Sprintf(", %s, %s %05d", s.pick(cities), s.pick(states), s.n(100000))
	}
	return out
}

// text is filler words as long as v (in characters). An empty value stays
// empty: its length says nothing.
func (m *Masker) text(v string) string {
	n := utf8.RuneCountInString(v)
	if n == 0 {
		return ""
	}
	s := m.stream("text", v)
	var b strings.Builder
	for b.Len() < n {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s.pick(loremWords))
	}
	return strings.TrimRight(b.String()[:n], " ")
}

// jsonRedact keeps a document's structure and keys, replaces every string with
// filler of its length and every number with 0. ok is false when v is not
// json.
func (m *Masker) jsonRedact(v string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(v))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "", false
	}
	if dec.More() {
		return "", false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m.redactValue(doc)); err != nil {
		return "", false
	}
	return strings.TrimSuffix(buf.String(), "\n"), true
}

func (m *Masker) redactValue(v any) any {
	switch x := v.(type) {
	case string:
		return m.text(x)
	case json.Number:
		return 0
	case []any:
		for i := range x {
			x[i] = m.redactValue(x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = m.redactValue(x[k])
		}
		return x
	}
	return v // bool, nil
}

func (m *Masker) maskJSONColumn(s Strategy, v string) string {
	switch s {
	case StrategyRedact:
		return "{}"
	case StrategyHash:
		return `"` + hex.EncodeToString(m.sum("hash", v)[:16]) + `"`
	}
	if out, ok := m.jsonRedact(v); ok {
		return out
	}
	return "null"
}

// maskBytes is a bytea in postgres's hex output form (`\x0a1b…`): hash keeps
// its length, redact empties it.
func (m *Masker) maskBytes(s Strategy, v string) string {
	if s == StrategyRedact {
		return `\x`
	}
	n := 16
	if strings.HasPrefix(v, `\x`) {
		n = (len(v) - 2) / 2
	}
	return `\x` + hex.EncodeToString(m.stream("bytes", v).bytes(n))
}

// uuid is a version-4-shaped uuid drawn from the keyed hash.
func (m *Masker) uuid(v string) string {
	b := m.sum("uuid", strings.ToLower(v))[:16]
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// integer is a positive number in the column type's range.
func (m *Masker) integer(typeName, v string) string {
	limit := uint64(1<<63 - 1)
	switch typeName {
	case "int2":
		limit = 1<<15 - 1
	case "int4":
		limit = 1<<31 - 1
	}
	return fmt.Sprint(1 + m.stream("int", v).next()%limit)
}

// ip is an address in a private range of the input's family: 10.0.0.0/8 for
// IPv4, fd00::/8 for IPv6. A prefix length is kept; on a cidr column the host
// bits are cleared, as cidr requires.
func (m *Masker) ip(v string, cidr bool) string {
	s := m.stream("ip", v)
	addrPart, bits, hasBits := strings.Cut(strings.TrimSpace(v), "/")
	orig, err := netip.ParseAddr(addrPart)
	var addr netip.Addr
	if err == nil && orig.Is6() && !orig.Is4In6() {
		b := s.bytes(16)
		b[0] = 0xfd
		addr = netip.AddrFrom16([16]byte(b))
	} else {
		b := s.bytes(3)
		addr = netip.AddrFrom4([4]byte{10, b[0], b[1], b[2]})
	}
	if !hasBits || err != nil {
		return addr.String()
	}
	var n int
	if _, scanErr := fmt.Sscanf(bits, "%d", &n); scanErr != nil || n < 0 || n > addr.BitLen() {
		return addr.String()
	}
	p := netip.PrefixFrom(addr, n)
	if cidr {
		p = p.Masked()
	}
	return p.String()
}

// fit caps out at maxChars characters (0 is no cap). A non-empty tag is kept
// whole at the end, so a value that must stay distinct still does after the
// cut.
func fit(out string, maxChars int, tag string) string {
	switch {
	case tag != "" && out == "":
		out = tag
	case tag != "":
		out += " " + tag
	}
	if maxChars <= 0 || utf8.RuneCountInString(out) <= maxChars {
		return out
	}
	if tag == "" {
		return truncateRunes(out, maxChars)
	}
	if len(tag) >= maxChars {
		return tag[:maxChars]
	}
	head := truncateRunes(strings.TrimSuffix(out, " "+tag), maxChars-len(tag)-1)
	if head == "" {
		return tag
	}
	return head + " " + tag
}

func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

func asciiLetters(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r < unicode.MaxASCII && unicode.IsLetter(r) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "x"
	}
	return b.String()
}

func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
