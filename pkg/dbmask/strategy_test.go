package dbmask

import (
	"encoding/json"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func testMasker(t *testing.T, key string) *Masker {
	t.Helper()
	m, err := NewMasker([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustMask(t *testing.T, m *Masker, s Strategy, f Field, v string) string {
	t.Helper()
	out, err := m.Mask(s, f, v)
	if err != nil {
		t.Fatalf("Mask(%s, %q): %v", s, v, err)
	}
	return out
}

var text = Field{Type: ColumnType{Class: ClassText, Name: "text"}}

func TestNewMasker_RefusesAShortKey(t *testing.T) {
	if _, err := NewMasker([]byte("short")); err == nil {
		t.Fatal("a 5-byte key was accepted")
	}
}

// The same key, strategy and input give the same output; another key gives
// another output; the input never comes back.
func TestMask_DeterministicPerKey(t *testing.T) {
	a, b := testMasker(t, "0123456789abcdef-key-a"), testMasker(t, "0123456789abcdef-key-b")
	for _, s := range []Strategy{StrategyHash, StrategyEmail, StrategyName, StrategyPhone, StrategyAddress, StrategyText} {
		in := "Ada Lovelace, 12 Analytical St, London +44 20 7946 0958 ada@example.org"
		x, y := mustMask(t, a, s, text, in), mustMask(t, a, s, text, in)
		if x != y {
			t.Errorf("%s: two runs differ: %q vs %q", s, x, y)
		}
		if x == in {
			t.Errorf("%s returned its input", s)
		}
		if s != StrategyName && mustMask(t, b, s, text, in) == x {
			t.Errorf("%s: two keys gave the same output %q", s, x)
		}
	}
}

func TestMask_Shapes(t *testing.T) {
	m := testMasker(t, "0123456789abcdef-shapes")

	email := mustMask(t, m, StrategyEmail, text, "Grace.Hopper@navy.mil")
	if !regexp.MustCompile(`^[a-z]+\.[a-z]+\.[0-9a-f]{12}@example\.com$`).MatchString(email) {
		t.Errorf("email = %q", email)
	}
	for _, input := range []string{"grace.hopper@navy.mil", "Grace.Hopper@navy.mil "} {
		if again := mustMask(t, m, StrategyEmail, text, input); again == email {
			t.Errorf("TEXT email identity lost for %q: %q", input, again)
		}
	}
	citext := Field{Type: ColumnType{Class: ClassText, Name: "citext"}}
	if a, b := mustMask(t, m, StrategyEmail, citext, "Grace.Hopper@navy.mil"), mustMask(t, m, StrategyEmail, citext, "grace.hopper@NAVY.mil"); a != b {
		t.Errorf("citext email identity differs: %q vs %q", a, b)
	}

	phone := mustMask(t, m, StrategyPhone, text, "+1 (415) 555-0100")
	if !regexp.MustCompile(`^\+\d \(\d{3}\) \d{3}-\d{4}$`).MatchString(phone) || phone == "+1 (415) 555-0100" {
		t.Errorf("phone = %q, want the same punctuation with new digits", phone)
	}

	if name := mustMask(t, m, StrategyName, text, "Grace Brewster Hopper"); len(strings.Fields(name)) != 2 {
		t.Errorf("a three-word name masks to two words, got %q", name)
	}
	if name := mustMask(t, m, StrategyName, text, "Cher"); len(strings.Fields(name)) != 1 {
		t.Errorf("a one-word name masks to one word, got %q", name)
	}

	if addr := mustMask(t, m, StrategyAddress, text, "1 Infinite Loop, Cupertino, CA 95014"); !regexp.MustCompile(`^\d+ \S+ \S+, .+, [A-Z]{2} \d{5}$`).MatchString(addr) {
		t.Errorf("address = %q", addr)
	}

	in := "The quick brown fox jumps over the lazy dog"
	if out := mustMask(t, m, StrategyText, text, in); utf8.RuneCountInString(out) > len(in) || utf8.RuneCountInString(out) < len(in)-1 || strings.Contains(out, "fox") {
		t.Errorf("text = %q, want filler about %d characters long", out, len(in))
	}
	if out := mustMask(t, m, StrategyText, text, ""); out != "" {
		t.Errorf("empty text masks to %q, want empty", out)
	}
	if out := mustMask(t, m, StrategyRedact, text, "anything"); out != "[redacted]" {
		t.Errorf("redact = %q", out)
	}
}

func TestMask_TypedColumns(t *testing.T) {
	m := testMasker(t, "0123456789abcdef-typed")

	u := mustMask(t, m, StrategyHash, Field{Type: ColumnType{Class: ClassUUID}}, "8f0e2c7a-7a2b-4c1e-9d55-2a3b4c5d6e7f")
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(u) {
		t.Errorf("uuid = %q", u)
	}

	b := mustMask(t, m, StrategyHash, Field{Type: ColumnType{Class: ClassBytes}}, `\xdeadbeef`)
	if !regexp.MustCompile(`^\\x[0-9a-f]{8}$`).MatchString(b) || b == `\xdeadbeef` {
		t.Errorf("bytea hash = %q, want 4 other bytes", b)
	}
	if r := mustMask(t, m, StrategyRedact, Field{Type: ColumnType{Class: ClassBytes}}, `\xdeadbeef`); r != `\x` {
		t.Errorf("bytea redact = %q", r)
	}

	i4 := mustMask(t, m, StrategyHash, Field{Type: ColumnType{Class: ClassInt, Name: "int4"}}, "4155550100")
	var n int64
	if err := json.Unmarshal([]byte(i4), &n); err != nil || n < 1 || n > 1<<31-1 {
		t.Errorf("int4 hash = %q, want a positive int4", i4)
	}

	for in, want := range map[string]string{"192.168.1.20": "4", "192.168.1.20/24": "4", "2001:db8::1": "6"} {
		f := Field{Type: ColumnType{Class: ClassNetwork, Name: "inet"}}
		out := mustMask(t, m, StrategyIP, f, in)
		addrPart, _, _ := strings.Cut(out, "/")
		a, err := netip.ParseAddr(addrPart)
		if err != nil || (want == "4") != a.Is4() || !a.IsPrivate() {
			t.Errorf("ip(%q) = %q, want a private IPv%s", in, out, want)
		}
		if strings.Contains(in, "/") != strings.Contains(out, "/") {
			t.Errorf("ip(%q) = %q: the prefix length is kept", in, out)
		}
	}
	cidr := mustMask(t, m, StrategyIP, Field{Type: ColumnType{Class: ClassNetwork, Name: "cidr"}}, "192.168.1.0/24")
	if p, err := netip.ParsePrefix(cidr); err != nil || p != p.Masked() {
		t.Errorf("cidr = %q, want a network with no host bits", cidr)
	}
}

func TestMask_JSONKeepsStructure(t *testing.T) {
	m := testMasker(t, "0123456789abcdef-json")
	in := `{"email":"ada@example.org","age":36,"admin":true,"tags":["vip",null],"nested":{"phone":"555"}}`
	out := mustMask(t, m, StrategyJSONRedact, Field{Type: ColumnType{Class: ClassJSON, Name: "jsonb"}}, in)
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json-redact output is not json: %q", out)
	}
	if strings.Contains(out, "ada@") || strings.Contains(out, "vip") || strings.Contains(out, "555") {
		t.Errorf("a string survived: %s", out)
	}
	if doc["age"] != float64(0) || doc["admin"] != true {
		t.Errorf("numbers become 0 and booleans stay: %s", out)
	}
	if tags := doc["tags"].([]any); len(tags) != 2 || tags[1] != nil || len(tags[0].(string)) != 3 {
		t.Errorf("tags = %v, want a 3-character string and the null", tags)
	}
	if _, ok := doc["nested"].(map[string]any)["phone"]; !ok {
		t.Errorf("keys are kept: %s", out)
	}
	if got := mustMask(t, m, StrategyRedact, Field{Type: ColumnType{Class: ClassJSON}}, in); got != "{}" {
		t.Errorf("json redact = %q", got)
	}
	if got := mustMask(t, m, StrategyJSONRedact, text, "not json at all"); strings.Contains(got, "json") {
		t.Errorf("json-redact on text that is not json masks it as text, got %q", got)
	}
}

// A varchar(n) cap is never exceeded, and a unique column's distinguishing
// tag survives the cut.
func TestMask_FitsTheColumn(t *testing.T) {
	m := testMasker(t, "0123456789abcdef-fit")
	for _, s := range []Strategy{StrategyEmail, StrategyName, StrategyAddress, StrategyText, StrategyHash, StrategyRedact} {
		for _, max := range []int{4, 12, 20} {
			f := Field{Type: ColumnType{Class: ClassText}, MaxChars: max}
			out := mustMask(t, m, s, f, "a long enough input value, with a comma, for every strategy")
			if utf8.RuneCountInString(out) > max {
				t.Errorf("%s into varchar(%d) = %q (%d chars)", s, max, out, utf8.RuneCountInString(out))
			}
		}
	}
	f := Field{Type: ColumnType{Class: ClassText}, MaxChars: 12, Unique: true}
	a, b := mustMask(t, m, StrategyName, f, "Ada Lovelace"), mustMask(t, m, StrategyName, f, "Ada Byron")
	if a == b {
		t.Errorf("two names on a unique column masked alike: %q", a)
	}
}

func TestCopyFieldCodec(t *testing.T) {
	for _, v := range []string{"", "plain", "tab\there", "line\nbreak\r\n", `back\slash`, "\b\f\v", "naïve ✓"} {
		f := copyField{value: v}
		if got := decodeCopyField(encodeCopyField(f)); got != f {
			t.Errorf("round trip of %q = %+v", v, got)
		}
	}
	if got := decodeCopyField(`\N`); !got.null {
		t.Error(`\N is NULL`)
	}
	if got := decodeCopyField(`\101\x42`); got.value != "AB" {
		t.Errorf("octal and hex escapes: %q", got.value)
	}
}

func TestWriteArrayLiteral(t *testing.T) {
	var elems any
	_ = json.Unmarshal([]byte(`[["a","b\"c"],[null,"d\\e"]]`), &elems)
	var b strings.Builder
	if err := writeArrayLiteral(&b, elems, func(s string) (string, error) { return strings.ToUpper(s), nil }); err != nil {
		t.Fatal(err)
	}
	if want := `{{"A","B\"C"},{NULL,"D\\E"}}`; b.String() != want {
		t.Errorf("array literal = %s, want %s", b.String(), want)
	}
}
