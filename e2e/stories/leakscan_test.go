// Copyright (c) 2025 Reliant Labs

package stories

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// leakScanner finds one secret value, and the encodings a program or a
// transport commonly turns it into, in the bytes of a sink. It is written
// independently of internal/secretmask on purpose: the masker is the thing
// under test, so the check that it worked must not share its logic.
//
// Beyond the plain forms it looks inside base64: every base64-looking token
// in a sink is decoded (to depth leakScanDepth) and the decoded bytes are
// scanned again, so a value wrapped in a transport's own base64 of a JSON
// payload is still found.
type leakScanner struct {
	forms []leakForm
}

type leakForm struct{ name, text string }

// leakSink is the bytes one place the value must never reach.
type leakSink struct {
	Name string
	Data []byte
}

// leak is one form of the value found in one sink.
type leak struct{ Sink, Form string }

func (l leak) String() string { return l.Sink + " carries the value as " + l.Form }

const leakScanDepth = 3

var base64Token = regexp.MustCompile(`[A-Za-z0-9+/_-]{16,}={0,2}`)

func newLeakScanner(value string) *leakScanner {
	v := []byte(value)
	var forms []leakForm
	add := func(name, text string) {
		if len(text) >= 8 {
			forms = append(forms, leakForm{name, text})
		}
	}
	add("raw", value)
	for name, enc := range map[string]*base64.Encoding{
		"base64": base64.StdEncoding, "base64url": base64.URLEncoding,
		"base64-unpadded": base64.RawStdEncoding, "base64url-unpadded": base64.RawURLEncoding,
	} {
		add(name, enc.EncodeToString(v))
	}
	// The value embedded in a longer base64 stream starts at byte offset 1 or
	// 2 of a group: only the characters wholly inside the value are stable.
	for align := 1; align < 3; align++ {
		shifted := append(make([]byte, align), v...)
		first, end := (8*align+5)/6, 8*(align+len(v))/6
		add("base64-offset", base64.RawStdEncoding.EncodeToString(shifted)[first:end])
		add("base64url-offset", base64.RawURLEncoding.EncodeToString(shifted)[first:end])
	}
	add("hex", hex.EncodeToString(v))
	add("HEX", strings.ToUpper(hex.EncodeToString(v)))
	if q := url.QueryEscape(value); q != value {
		add("url-query", q)
	}
	if p := url.PathEscape(value); p != value {
		add("url-path", p)
	}
	for _, html := range []bool{true, false} {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(html)
		if enc.Encode(value) == nil {
			quoted := strings.TrimSuffix(b.String(), "\n")
			if j := quoted[1 : len(quoted)-1]; j != value {
				add("json-escaped", j)
			}
		}
	}
	sort.SliceStable(forms, func(i, j int) bool { return forms[i].name < forms[j].name })
	return &leakScanner{forms: forms}
}

// scan reports every form found in data, directly or inside base64.
func (s *leakScanner) scan(sink string, data []byte) []leak {
	var out []leak
	seen := map[string]bool{}
	var walk func(b []byte, depth int)
	walk = func(b []byte, depth int) {
		for _, f := range s.forms {
			if bytes.Contains(b, []byte(f.text)) && !seen[f.name] {
				seen[f.name] = true
				out = append(out, leak{Sink: sink, Form: f.name})
			}
		}
		if depth >= leakScanDepth {
			return
		}
		for _, tok := range base64Token.FindAll(b, -1) {
			for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
				if dec, err := enc.DecodeString(string(tok)); err == nil && len(dec) > 0 {
					walk(dec, depth+1)
					break
				}
			}
		}
	}
	walk(data, 0)
	return out
}

// scanAll scans every sink.
func (s *leakScanner) scanAll(sinks []leakSink) []leak {
	var out []leak
	for _, sink := range sinks {
		out = append(out, s.scan(sink.Name, sink.Data)...)
	}
	return out
}

// containsDeep reports whether needle is in data or in base64 inside it: how
// a test proves a sink is not empty of the traffic it is meant to watch.
func containsDeep(data []byte, needle string) bool {
	found := false
	var walk func(b []byte, depth int)
	walk = func(b []byte, depth int) {
		if found {
			return
		}
		if bytes.Contains(b, []byte(needle)) {
			found = true
			return
		}
		if depth >= leakScanDepth {
			return
		}
		for _, tok := range base64Token.FindAll(b, -1) {
			if dec, err := base64.StdEncoding.DecodeString(string(tok)); err == nil {
				walk(dec, depth+1)
			} else if dec, err := base64.RawStdEncoding.DecodeString(string(tok)); err == nil {
				walk(dec, depth+1)
			}
		}
	}
	walk(data, 0)
	return found
}

const scanTestValue = "cfk_live_e2e/Tok+en=7f3a9&z!"

func TestLeakScannerFindsEveryForm(t *testing.T) {
	s := newLeakScanner(scanTestValue)
	v := []byte(scanTestValue)
	cases := map[string]string{
		"raw":                scanTestValue,
		"base64":             base64.StdEncoding.EncodeToString(v),
		"base64url":          base64.URLEncoding.EncodeToString(v),
		"base64-unpadded":    base64.RawStdEncoding.EncodeToString(v),
		"hex":                hex.EncodeToString(v),
		"HEX":                strings.ToUpper(hex.EncodeToString(v)),
		"url-query":          url.QueryEscape(scanTestValue),
		"url-path":           url.PathEscape(scanTestValue),
		"json-escaped":       `{"t":"cfk_live_e2e/Tok+en=7f3a9\u0026z!"}`,
		"inside a set -x":    "+ : " + scanTestValue + "\n",
		"in a long base64":   base64.StdEncoding.EncodeToString([]byte("xx" + scanTestValue + "yy")),
		"base64 of a base64": base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(v))),
		"base64 of json":     base64.StdEncoding.EncodeToString([]byte(`{"payload":"` + scanTestValue + `"}`)),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			require.NotEmpty(t, s.scan("sink", []byte(data)), "the scanner missed %q", data)
		})
	}
}

func TestLeakScannerPassesCleanSinks(t *testing.T) {
	s := newLeakScanner(scanTestValue)
	clean := []string{
		"", "[secret:API_TOKEN]", "injected: API_TOKEN (reliant/prod, v7)",
		`{"sealed":"` + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x9d, 0x31, 0x77}, 40)) + `"}`,
		"cfk_live_e2e", "Tok+en=7f3a9",
	}
	for _, data := range clean {
		require.Empty(t, s.scan("sink", []byte(data)), "false positive on %q", data)
	}
}

func TestLeakScannerNamesTheSink(t *testing.T) {
	s := newLeakScanner(scanTestValue)
	got := s.scanAll([]leakSink{{"a", []byte("clean")}, {"b", []byte("x " + scanTestValue)}, {"c", nil}})
	require.Len(t, got, 1)
	require.Equal(t, "b", got[0].Sink)
}
