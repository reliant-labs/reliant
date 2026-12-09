// Copyright (c) 2025 Reliant Labs

package hostlist

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestNormalizeAccepts(t *testing.T) {
	long63 := strings.Repeat("a", 63)
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"empty list", nil, []string{}},
		{"plain", []string{"api.attio.com"}, []string{"api.attio.com"}},
		{"upper case", []string{"API.ATTIO.COM"}, []string{"api.attio.com"}},
		{"trimmed", []string{"  api.attio.com\t\n"}, []string{"api.attio.com"}},
		{"one trailing dot", []string{"api.attio.com."}, []string{"api.attio.com"}},
		{"idna", []string{"bücher.example"}, []string{"xn--bcher-kva.example"}},
		{"idna upper case", []string{"BÜCHER.example"}, []string{"xn--bcher-kva.example"}},
		{"ascii form of idna", []string{"xn--bcher-kva.example"}, []string{"xn--bcher-kva.example"}},
		{"cyrillic homoglyph stays distinct", []string{"аpi.attio.com", "api.attio.com"}, []string{"api.attio.com", "xn--pi-6kc.attio.com"}},
		{"dotted capital I with dot", []string{"apİ.attİo.com"}, []string{"xn--api-bec.xn--attio-bgd.com"}},
		{"dotted capital I lower-cased ascii", []string{"API.ATTİO.COM"}, []string{"api.xn--attio-bgd.com"}},
		{"duplicates collapse", []string{"b.example.com", "A.example.com", "a.example.com.", "b.example.com"}, []string{"a.example.com", "b.example.com"}},
		{"sorted", []string{"z.example.com", "a.example.com"}, []string{"a.example.com", "z.example.com"}},
		{"host under a private suffix", []string{"me.github.io"}, []string{"me.github.io"}},
		{"host under a multi-label suffix", []string{"example.co.uk"}, []string{"example.co.uk"}},
		{"hyphen inside a label", []string{"my-api.example.com"}, []string{"my-api.example.com"}},
		{"numeric label that is not last", []string{"1.example.com"}, []string{"1.example.com"}},
		{"63 char label", []string{long63 + ".example.com"}, []string{long63 + ".example.com"}},
		{"internal-looking but not a suffix", []string{"internal.example.com", "localhost.example.com", "local.example.com"}, []string{"internal.example.com", "local.example.com", "localhost.example.com"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Normalize(tc.in)
			if err != nil {
				t.Fatalf("Normalize(%q): %v", tc.in, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeRefuses(t *testing.T) {
	tests := []struct {
		name string
		in   string
		rule string
	}{
		{"empty", "", "empty entry"},
		{"blank", "   ", "empty entry"},
		{"scheme", "https://api.attio.com", "scheme"},
		{"scheme http", "http://api.attio.com", "scheme"},
		{"path", "api.attio.com/v2", "path"},
		{"backslash", `api.attio.com\v2`, "path"},
		{"query", "api.attio.com?x=1", "query"},
		{"fragment", "api.attio.com#x", "fragment"},
		{"userinfo", "user@api.attio.com", "userinfo"},
		{"at sign", "api.attio.com@evil.com", "userinfo"},
		{"space inside", "api attio.com", "whitespace"},
		{"newline", "api.attio.com\nevil.com", "whitespace"},
		{"tab inside", "api.attio\t.com", "whitespace"},
		{"nul", "api.attio.com\x00", "control"},
		{"zero width space", "api.attio\u200b.com", "invisible"},
		{"percent", "api.attio%2ecom", "percent"},
		{"percent dot", "api%2eattio.com", "percent"},
		{"port", "api.attio.com:443", "port"},
		{"port other", "api.attio.com:8443", "port"},
		{"empty port", "api.attio.com:", "port"},
		{"ipv4", "203.0.113.7", "IP"},
		{"ipv4 loopback", "127.0.0.1", "IP"},
		{"ipv4 shorthand", "127.1", "IP"},
		{"ipv4 hex", "0x7f.1", "IP"},
		{"ipv4 hex whole", "0x7f000001", "IP"},
		{"ipv4 decimal", "2130706433", "IP"},
		{"ipv4 octal", "0177.0.0.1", "IP"},
		{"ipv4 numeric last label", "example.123", "IP"},
		{"ipv4 trailing dot", "127.0.0.1.", "IP"},
		{"ipv4 fullwidth", "１２７．０．０．１", "IP"},
		{"ipv4 with port", "127.0.0.1:443", "port"},
		{"ipv4-mapped ipv6", "::ffff:127.0.0.1", "IP"},
		{"ipv6", "2001:db8::1", "IP"},
		{"ipv6 loopback", "::1", "IP"},
		{"ipv6 bracketed", "[2001:db8::1]", "IP"},
		{"ipv6 bracketed port", "[2001:db8::1]:443", "IP"},
		{"ipv6 zone", "fe80::1%eth0", "IP"},
		{"ipv6 zone encoded", "[fe80::1%25eth0]", "IP"},
		{"single label", "intranet", "single-label"},
		{"single label dot", "intranet.", "single-label"},
		{"localhost", "localhost", "localhost"},
		{"localhost dot", "LOCALHOST.", "localhost"},
		{"sub localhost", "api.localhost", "localhost"},
		{"local", "printer.local", ".local"},
		{"internal", "svc.internal", ".internal"},
		{"deep internal", "a.b.internal", ".internal"},
		{"metadata", "metadata.google.internal", "metadata"},
		{"bare internal", "internal", "single-label"},
		{"tld", "com", "single-label"},
		{"etld", "co.uk", "public suffix"},
		{"private suffix", "github.io", "public suffix"},
		{"wildcard", "*.attio.com", "wildcard"},
		{"wildcard middle", "api.*.com", "wildcard"},
		{"wildcard star", "*", "wildcard"},
		{"wildcard suffix", "attio.*", "wildcard"},
		{"empty label", "api..attio.com", "empty label"},
		{"two trailing dots", "api.attio.com..", "empty label"},
		{"leading dot", ".attio.com", "empty label"},
		{"leading hyphen", "-a.attio.com", "not a valid"},
		{"trailing hyphen", "a-.attio.com", "not a valid"},
		{"underscore", "a_b.attio.com", "not a valid"},
		{"unicode slash lookalike", "api.attio.com／evil.com", ""},
		{"fullwidth at", "api.attio.com＠evil.com", ""},
		{"dotted capital I in an invalid host", "apİ.attio.com/v2", "path"},
		{"idna maps to an invalid label", "fa\u2135.de", "not a valid host name"},
		{"label too long", strings.Repeat("a", 64) + ".example.com", "label"},
		{"host too long", strings.Repeat(strings.Repeat("a", 60)+".", 5) + "example.com", "253"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Normalize([]string{"ok.example.com", tc.in})
			if err == nil {
				t.Fatalf("Normalize(%q) = %q, want an error", tc.in, got)
			}
			var he *Error
			if !errors.As(err, &he) {
				t.Fatalf("error %T is not *Error", err)
			}
			if he.Index != 2 {
				t.Errorf("Index = %d, want 2", he.Index)
			}
			if !strings.Contains(err.Error(), tc.rule) {
				t.Errorf("error %q does not mention %q", err, tc.rule)
			}
			if he.Entry != "" {
				// Only a valid host that fails a name-policy rule is echoed.
				if checkDNS(he.Entry) != nil || !isASCII(he.Entry) {
					t.Errorf("echoed entry %q is not a valid ASCII host", he.Entry)
				}
			} else if tc.in != "" && strings.Contains(err.Error(), tc.in) && len(tc.in) > 2 {
				t.Errorf("error %q repeats the entry %q", err, tc.in)
			}
			if strings.Contains(err.Error(), "idna") || strings.Contains(err.Error(), "invalid label") {
				t.Errorf("error %q leaks the IDNA library's text", err)
			}
			if got != nil {
				t.Errorf("got %q alongside an error", got)
			}
		})
	}
}

func TestNormalizeErrorEchoesOnlyPolicyRefusals(t *testing.T) {
	echoed := []struct{ in, shown string }{
		{"127.0.0.1", `"127.0.0.1"`},
		{"127.1", `"127.1"`},
		{"example.123", `"example.123"`},
		{"LOCALHOST.", `"localhost"`},
		{"printer.local", `"printer.local"`},
		{"svc.internal", `"svc.internal"`},
		{"metadata.google.internal", `"metadata.google.internal"`},
		{"co.uk", `"co.uk"`},
		{"github.io", `"github.io"`},
	}
	for _, tc := range echoed {
		_, err := Normalize([]string{tc.in})
		if err == nil || !strings.Contains(err.Error(), tc.shown) {
			t.Errorf("Normalize(%q): err = %v, want it to show %s", tc.in, err, tc.shown)
		}
	}
	// Anything else is named by position only, whatever was pasted. The
	// token-shaped fixtures are assembled at run time so secret scanners do
	// not read them as credentials: they are synthetic.
	secrets := []string{
		"sk_" + "live_51HxQabcdefSECRET",
		"Bearer sk-" + "ant-abc123SECRET",
		"ghp_" + "ABCDEFsecretTOKEN1234",
		"xox" + "b-1234-SECRETvalue",
		"sk-" + "proj-abcDEF123SECRET",
		"sk-" + "live-abcdef0123456789",
		"AKIA" + "IOSFODNN7EXAMPLE",
		"https://api.attio.com/?key=SECRETKEYVALUE",
		"SECRETKEYVALUE@api.attio.com",
		"api.attio.com:SECRETKEYVALUE",
		"SECRET\u0130KEY.example.com/x",
		"SECRET\u2135.example.com",
		strings.Repeat("SECRETKEYVALUE", 30),
		"a." + strings.Repeat("SECRETKEYVALUE", 5) + ".example.com",
		"*.SECRETKEYVALUE.example.com",
		"SECRET%2eKEY.example.com",
		"xn--SECRETKEYVALUE.example.com",
	}
	for _, in := range secrets {
		_, err := Normalize([]string{"ok.example.com", in})
		if err == nil {
			t.Errorf("Normalize(%q) accepted", in)
			continue
		}
		msg := strings.ToLower(err.Error())
		for _, frag := range []string{"secret", "sk_live", "sk-ant", "ghp_", "xoxb", "sk-proj", "akiai", "sk-live"} {
			if strings.Contains(msg, frag) {
				t.Errorf("error for a pasted secret contains %q: %.200s", frag, err)
			}
		}
		if !strings.HasPrefix(err.Error(), "allowed host 2:") {
			t.Errorf("error %.100q does not name the entry by position", err)
		}
	}
}

func TestNormalizeRefusesTooManyEntries(t *testing.T) {
	mk := func(n int) []string {
		l := make([]string, n)
		for i := range l {
			l[i] = fmt.Sprintf("h%d.example.com", i)
		}
		return l
	}
	if _, err := Normalize(mk(MaxEntries)); err != nil {
		t.Fatalf("%d entries refused: %v", MaxEntries, err)
	}
	_, err := Normalize(mk(MaxEntries + 1))
	if err == nil || !strings.Contains(err.Error(), "at most 20") {
		t.Fatalf("21 entries: err = %v", err)
	}
	dups := slices.Repeat([]string{"a.example.com"}, MaxEntries+1)
	if _, err := Normalize(dups); err == nil {
		t.Fatal("21 duplicate entries accepted; the cap applies to the input")
	}
}

func TestNormalizeIdempotent(t *testing.T) {
	first, err := Normalize([]string{"Bücher.Example.", "api.attio.com"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Normalize(first)
	if err != nil || !slices.Equal(first, second) {
		t.Fatalf("second pass = %q, %v; want %q", second, err, first)
	}
}

func TestNormalizeDoesNotModifyInput(t *testing.T) {
	in := []string{"B.example.com", "a.example.com"}
	if _, err := Normalize(in); err != nil {
		t.Fatal(err)
	}
	if in[0] != "B.example.com" || in[1] != "a.example.com" {
		t.Fatalf("input modified: %q", in)
	}
}

func mustParse(t testing.TB, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return u
}

func TestMatches(t *testing.T) {
	list, err := Normalize([]string{"api.attio.com", "bücher.example"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"api.attio.com", "xn--bcher-kva.example"}; !slices.Equal(list, want) {
		t.Fatalf("list = %q, want %q", list, want)
	}
	tests := []struct {
		url  string
		want bool
	}{
		{"https://api.attio.com/v2/objects", true},
		{"https://api.attio.com", true},
		{"https://api.attio.com:443/v2", true},
		{"https://API.ATTIO.COM/v2", true},
		{"https://api.attio.com./v2", true},
		{"https://API.Attio.Com.:443/", true},
		{"https://api.attio.com/v2?x=1#f", true},
		{"https://xn--bcher-kva.example/", true},
		{"https://XN--BCHER-KVA.example./", true},

		{"https://bücher.example/", false},
		{"https://BÜCHER.example./", false},
		{"https://apİ.attİo.com/", false},
		{"https://api.attİo.com/", false},
		{"https://xn--api-bec.xn--attio-bgd.com/", false},
		{"https://ａｐｉ.attio.com/", false},
		{"https://api。attio。com/", false},
		{"https://api.attio.com。/", false},

		{"http://api.attio.com/", false},
		{"HTTP://api.attio.com/", false},
		{"ftp://api.attio.com/", false},
		{"//api.attio.com/", false},
		{"api.attio.com/v2", false},
		{"https://api.attio.com:8443/", false},
		{"https://api.attio.com:80/", false},
		{"https://api.attio.com:0443/", false},
		{"https://api.attio.com:4430/", false},
		{"https://user@api.attio.com/", false},
		{"https://user:pw@api.attio.com/", false},
		{"https://:@api.attio.com/", false},
		{"https://api.attio.com@evil.com/", false},
		{"https://evil.com@api.attio.com/", false},
		{"https://evil.com/api.attio.com", false},
		{"https://evil.com/?h=api.attio.com", false},
		{"https://evil.com#@api.attio.com", false},
		{"https://api.attio.com.evil.com/", false},
		{"https://evil.api.attio.com/", false},
		{"https://xapi.attio.com/", false},
		{"https://attio.com/", false},
		{"https://аpi.attio.com/", false},
		{"https://xn--pi-6kc.attio.com/", false},
		{"https://api.attio.com%2e/", false},
		{"https://api%2eattio.com/", false},
		{"https://%61pi.attio.com/", false},
		{"https://api.attio.com%00/", false},
		{"https://[::1]/", false},
		{"https://[fe80::1%25eth0]/", false},
		{"https://[fe80::1%25eth0]:443/", false},
		{"https://127.0.0.1/", false},
		{"https://127.1/", false},
		{"https://2130706433/", false},
		{"https://localhost/", false},
		{"https://api.attio.com..//", false},
		{"https://*.attio.com/", false},
		{"https:///", false},
		{"https:api.attio.com", false},
		{"mailto:x@api.attio.com", false},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			u, err := url.Parse(tc.url)
			if err != nil {
				// Go refused it; a transport would refuse it too.
				if tc.want {
					t.Fatalf("parse: %v", err)
				}
				return
			}
			if got := Matches(list, u); got != tc.want {
				t.Fatalf("Matches(%q) = %v, want %v (hostname %q, port %q)", tc.url, got, tc.want, u.Hostname(), u.Port())
			}
		})
	}
}

func TestMatchesNilAndEmpty(t *testing.T) {
	list := []string{"api.attio.com"}
	if Matches(list, nil) {
		t.Error("nil URL matched")
	}
	if Matches(nil, mustParse(t, "https://api.attio.com/")) {
		t.Error("nil list matched")
	}
	if Matches([]string{}, mustParse(t, "https://api.attio.com/")) {
		t.Error("empty list matched")
	}
	if Matches(list, &url.URL{Scheme: "https", Host: "api.attio.com", Opaque: "x"}) {
		t.Error("opaque URL matched")
	}
	if Matches(list, &url.URL{Scheme: "https", Host: ""}) {
		t.Error("empty host matched")
	}
}

var errStopDial = errors.New("stop before dialing")

// dialTarget returns the host and port net/http would dial for req, found by
// failing the dial. ok is false when the transport refuses the request before
// dialing.
func dialTarget(req *http.Request) (host, port string, ok bool) {
	var addr string
	record := func(_ context.Context, _, a string) (net.Conn, error) {
		addr = a
		return nil, errStopDial
	}
	tr := &http.Transport{DialContext: record, DialTLSContext: record}
	defer tr.CloseIdleConnections()
	if resp, err := tr.RoundTrip(req); err == nil {
		_ = resp.Body.Close()
	}
	if addr == "" {
		return "", "", false
	}
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", false
	}
	return strings.TrimSuffix(strings.ToLower(h), "."), p, true
}

func requestFor(u *url.URL) *http.Request {
	return &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}
}

// assertTransportOracle fails when Matches accepts u but the host net/http
// would dial is not a list entry on port 443.
func assertTransportOracle(t *testing.T, list []string, u *url.URL) {
	t.Helper()
	if !Matches(list, u) {
		return
	}
	host, port, ok := dialTarget(requestFor(u))
	if !ok {
		return
	}
	if !slices.Contains(list, host) || port != "443" {
		t.Fatalf("Matches(%q, %q) is true but the transport dials %s:%s", list, u, host, port)
	}
}

func FuzzMatches(f *testing.F) {
	seeds := []struct {
		list string
		url  string
	}{
		{"api.attio.com", "https://api.attio.com/v2"},
		{"api.attio.com", "https://API.ATTIO.COM./v2"},
		{"api.attio.com", "https://api.attio.com:8443/"},
		{"api.attio.com", "https://api.attio.com@evil.com/"},
		{"api.attio.com", "https://evil.com@api.attio.com/"},
		{"api.attio.com", "https://аpi.attio.com/"},
		{"api.attio.com", "https://apİ.attİo.com/"},
		{"apİ.attİo.com", "https://apİ.attİo.com/"},
		{"apİ.attİo.com", "https://xn--api-bec.xn--attio-bgd.com/"},
		{"api.attio.com", "https://api.attio.com%2e/"},
		{"api.attio.com", "https://[fe80::1%25eth0]/"},
		{"api.attio.com", "https://127.1/"},
		{"bücher.example", "https://xn--bcher-kva.example/"},
		{"bücher.example", "https://BÜCHER.example./"},
		{"faß.de", "https://xn--fa-hia.de/"},
		{"faß.de", "https://fass.de/"},
		{"a.example.com,b.example.com", "https://b.example.com:443/"},
		{"*.attio.com", "https://x.attio.com/"},
		{"127.0.0.1", "https://127.0.0.1/"},
		{"api.attio.com", "https://api.attio.com\t/"},
		{"api.attio.com", "https://api。attio。com/"},
		{"api.attio.com", "https://ａｐｉ.attio.com/"},
		{"api.attio.com", "https://api.attio.com\\@evil.com/"},
	}
	for _, s := range seeds {
		f.Add(s.list, s.url)
	}
	f.Fuzz(func(t *testing.T, rawList, rawURL string) {
		list, err := Normalize(strings.Split(rawList, ","))
		if err != nil {
			return
		}
		u, err := url.Parse(rawURL)
		if err != nil {
			return
		}
		assertTransportOracle(t, list, u)
		if Matches(list, u) && (u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443")) {
			t.Fatalf("Matches(%q, %q) accepted scheme %q user %v port %q", list, rawURL, u.Scheme, u.User, u.Port())
		}
	})
}

// A stored entry must be the host the transport dials when it is given the
// same name, and a URL carrying that A-label must be accepted while the same
// name written in Unicode is not.
func TestUnicodeSweepAgreesWithTransport(t *testing.T) {
	testkit.Slow(t, "sweeps every Unicode code point through net/http")
	sweepUnicode(t, 0x80, utf8.MaxRune, 1)
}

// The ranges where case folding and compatibility mappings differ most: Latin
// and Greek letters, fullwidth forms, and the dotted capital I.
func TestUnicodeSweepAgreesWithTransportQuick(t *testing.T) {
	sweepUnicode(t, 0x80, 0x3ff, 3)
	sweepUnicode(t, 0x1e00, 0x1fff, 3)
	sweepUnicode(t, 0x2100, 0x218f, 3)
	sweepUnicode(t, 0xfb00, 0xfb4f, 3)
	sweepUnicode(t, 0xff00, 0xffef, 3)
}

func sweepUnicode(t *testing.T, from, to rune, shapes int) {
	t.Helper()
	checked := 0
	for r := from; r <= to; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		for _, host := range []string{"fa" + string(r) + ".de", string(r) + ".example.com", "api.att" + string(r) + "o.com"}[:shapes] {
			list, err := Normalize([]string{host})
			if err != nil {
				continue
			}
			checked++
			raw := &url.URL{Scheme: "https", Host: host, Path: "/"}
			if Matches(list, raw) {
				t.Fatalf("U+%04X: Matches accepted the non-ASCII URL host %q", r, host)
			}
			if dialed, port, ok := dialTarget(requestFor(raw)); ok && (dialed != list[0] || port != "443") {
				t.Fatalf("U+%04X: Normalize(%q) = %q but the transport dials %s:%s", r, host, list[0], dialed, port)
			}
			ascii := &url.URL{Scheme: "https", Host: list[0], Path: "/"}
			if !Matches(list, ascii) {
				t.Fatalf("U+%04X: stored entry %q does not match its own URL", r, list[0])
			}
			assertTransportOracle(t, list, ascii)
		}
	}
	t.Logf("checked %d accepted hosts", checked)
}

func TestDottedCapitalIDoesNotMatchAscii(t *testing.T) {
	list, err := Normalize([]string{"api.attio.com"})
	if err != nil {
		t.Fatal(err)
	}
	u := mustParse(t, "https://apİ.attİo.com/")
	if Matches(list, u) {
		t.Fatal("U+0130 host matched the ASCII entry")
	}
	if host, _, ok := dialTarget(requestFor(u)); !ok || host != "xn--api-bec.xn--attio-bgd.com" {
		t.Fatalf("transport dials %q (ok=%v); the test's premise changed", host, ok)
	}
}

func TestMatchesRefusesBracketedHosts(t *testing.T) {
	list := []string{"api.attio.com"}
	for _, host := range []string{"[api.attio.com]", "[api.attio.com]:443", "[::1]", "[fe80::1%25eth0]", "api.attio.com[", "[a]pi.attio.com"} {
		if Matches(list, &url.URL{Scheme: "https", Host: host}) {
			t.Errorf("Host %q matched", host)
		}
	}
}

func TestMatchesRequest(t *testing.T) {
	list := []string{"api.attio.com"}
	req := func(rawURL, host string) *http.Request {
		r := &http.Request{Method: http.MethodGet, URL: mustParse(t, rawURL), Header: http.Header{}, Host: host}
		return r
	}
	for _, tc := range []struct {
		name string
		req  *http.Request
		want bool
	}{
		{"no Host override", req("https://api.attio.com/v2", ""), true},
		{"same Host", req("https://api.attio.com/v2", "api.attio.com"), true},
		{"same Host, other case", req("https://api.attio.com/v2", "API.Attio.com"), true},
		{"same Host with the port the URL has", req("https://api.attio.com:443/v2", "api.attio.com:443"), true},
		{"Host names another site", req("https://api.attio.com/v2", "evil.example.net"), false},
		{"Host adds a port", req("https://api.attio.com/v2", "api.attio.com:8443"), false},
		{"Host is a listed name, URL is not", req("https://evil.example.net/v2", "api.attio.com"), false},
		{"URL not listed", req("https://evil.example.net/v2", ""), false},
		{"http", req("http://api.attio.com/v2", ""), false},
		{"nil request", nil, false},
		{"nil URL", &http.Request{}, false},
	} {
		if got := MatchesRequest(list, tc.req); got != tc.want {
			t.Errorf("%s: MatchesRequest = %v, want %v", tc.name, got, tc.want)
		}
	}
}
