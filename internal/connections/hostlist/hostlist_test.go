// Copyright (c) 2025 Reliant Labs

package hostlist

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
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
			if he.Entry != tc.in {
				t.Errorf("Entry = %q, want %q", he.Entry, tc.in)
			}
			if !strings.Contains(err.Error(), tc.rule) {
				t.Errorf("error %q does not mention %q", err, tc.rule)
			}
			if got != nil {
				t.Errorf("got %q alongside an error", got)
			}
		})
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
		{"https://bücher.example/", true},
		{"https://xn--bcher-kva.example/", true},
		{"https://BÜCHER.example./", true},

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
		{"api.attio.com", "https://api.attio.com%2e/"},
		{"api.attio.com", "https://[fe80::1%25eth0]/"},
		{"api.attio.com", "https://127.1/"},
		{"bücher.example", "https://xn--bcher-kva.example/"},
		{"bücher.example", "https://BÜCHER.example./"},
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
		in := strings.Split(rawList, ",")
		list, err := Normalize(in)
		if err != nil {
			// Nothing was accepted; an unnormalized list must not match either.
			if u, perr := url.Parse(rawURL); perr == nil && Matches(nil, u) {
				t.Fatalf("nil list matched %q", rawURL)
			}
			return
		}
		again, err := Normalize(list)
		if err != nil || !slices.Equal(list, again) {
			t.Fatalf("Normalize not idempotent: %q -> %q (%v)", list, again, err)
		}
		u, err := url.Parse(rawURL)
		if err != nil || !Matches(list, u) {
			return
		}
		if u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
			t.Fatalf("Matches(%q, %q) accepted scheme %q user %v port %q", list, rawURL, u.Scheme, u.User, u.Port())
		}
		host, err := normalizeHost(u.Hostname())
		if err != nil {
			t.Fatalf("Matches(%q, %q) true but hostname %q does not normalize: %v", list, rawURL, u.Hostname(), err)
		}
		if !slices.Contains(list, host) {
			t.Fatalf("Matches(%q, %q) true but %q is not in the list", list, rawURL, host)
		}
		// The accepted host is also reachable through the public Normalize path.
		viaNormalize, err := Normalize([]string{u.Hostname()})
		if err != nil || len(viaNormalize) != 1 || viaNormalize[0] != host {
			t.Fatalf("hostname %q normalizes differently via Normalize: %q, %v", u.Hostname(), viaNormalize, err)
		}
	})
}
