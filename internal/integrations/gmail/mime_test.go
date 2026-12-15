// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/gmail"
)

// parsed is a built message read back with the standard library, the way a
// mail server would.
type parsed struct {
	header mail.Header
	parts  map[string]string // media type -> decoded body
}

func parse(t *testing.T, raw []byte) parsed {
	t.Helper()
	require.True(t, bytes.Contains(raw, []byte("\r\n\r\n")), "headers end with CRLF CRLF")
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)
	out := parsed{header: msg.Header, parts: map[string]string{}}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	decode := func(enc string, r io.Reader) string {
		require.Equal(t, "base64", enc)
		b, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, r))
		require.NoError(t, err)
		return string(b)
	}
	if strings.HasPrefix(mediaType, "multipart/") {
		mr := multipart.NewReader(msg.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			pt, pp, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
			require.NoError(t, err)
			assert.Equal(t, "UTF-8", pp["charset"])
			out.parts[pt] = decode(p.Header.Get("Content-Transfer-Encoding"), p)
		}
		out.parts[mediaType] = ""
		return out
	}
	assert.Equal(t, "UTF-8", params["charset"])
	out.parts[mediaType] = decode(msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
	return out
}

func TestBuildPlainMessageParsesBack(t *testing.T) {
	when := time.Date(2026, 10, 5, 9, 30, 0, 0, time.UTC)
	raw, err := gmail.Build(gmail.Message{
		To: []string{"Ann <ann@example.com>", "bob@example.com, Cy <cy@example.org>"}, Cc: []string{"dee@example.com"},
		Bcc: []string{"audit@example.com"}, Subject: "Weekly report", Text: "Hi Ann,\n\n.\nA bare dot line, and a very long line " + strings.Repeat("x", 300),
		Date: when,
	})
	require.NoError(t, err)
	p := parse(t, raw)

	to, err := p.header.AddressList("To")
	require.NoError(t, err)
	require.Len(t, to, 3)
	assert.Equal(t, "ann@example.com", to[0].Address)
	assert.Equal(t, "Ann", to[0].Name)
	assert.Equal(t, "cy@example.org", to[2].Address)
	cc, _ := p.header.AddressList("Cc")
	assert.Equal(t, "dee@example.com", cc[0].Address)
	bcc, _ := p.header.AddressList("Bcc")
	assert.Equal(t, "audit@example.com", bcc[0].Address, "Bcc is in the raw message; Gmail strips it on delivery")
	assert.Equal(t, "Weekly report", p.header.Get("Subject"))
	assert.Empty(t, p.header.Get("From"), "Gmail sets From to the authenticated mailbox")
	d, err := p.header.Date()
	require.NoError(t, err)
	assert.True(t, d.Equal(when))
	assert.Equal(t, "1.0", p.header.Get("MIME-Version"))
	assert.Contains(t, p.parts["text/plain"], "\n.\nA bare dot line", "the body survives byte for byte")
	assert.Contains(t, p.parts["text/plain"], strings.Repeat("x", 300))
	for _, line := range strings.Split(string(raw), "\r\n") {
		assert.LessOrEqual(t, len(line), 998, "RFC 5322 line limit")
	}
}

func TestBuildTextAndHTMLIsAlternative(t *testing.T) {
	raw, err := gmail.Build(gmail.Message{To: []string{"a@x.com"}, Subject: "s", Text: "plain", HTML: "<p>rich</p>"})
	require.NoError(t, err)
	p := parse(t, raw)
	assert.Contains(t, p.parts, "multipart/alternative")
	assert.Equal(t, "plain", p.parts["text/plain"])
	assert.Equal(t, "<p>rich</p>", p.parts["text/html"])
	assert.Less(t, bytes.Index(raw, []byte("text/plain")), bytes.Index(raw, []byte("text/html")), "text first, so a text-only client shows it")

	raw, err = gmail.Build(gmail.Message{To: []string{"a@x.com"}, Subject: "s", HTML: "<b>only</b>"})
	require.NoError(t, err)
	assert.Equal(t, "<b>only</b>", parse(t, raw).parts["text/html"])
}

func TestBuildEncodesNonASCII(t *testing.T) {
	raw, err := gmail.Build(gmail.Message{To: []string{"Zoë Ñúñez <zoe@example.com>"}, Subject: "Café — ☕ 予定", Text: "naïve ünïcödé ✓"})
	require.NoError(t, err)
	for _, line := range strings.Split(strings.SplitN(string(raw), "\r\n\r\n", 2)[0], "\r\n") {
		for _, r := range line {
			require.Less(t, r, rune(128), "headers are 7-bit: %q", line)
		}
	}
	p := parse(t, raw)
	dec := new(mime.WordDecoder)
	subj, err := dec.DecodeHeader(p.header.Get("Subject"))
	require.NoError(t, err)
	assert.Equal(t, "Café — ☕ 予定", subj)
	to, err := p.header.AddressList("To")
	require.NoError(t, err)
	assert.Equal(t, "Zoë Ñúñez", to[0].Name)
	assert.Equal(t, "naïve ünïcödé ✓", p.parts["text/plain"])
}

func TestBuildReplyHeaders(t *testing.T) {
	raw, err := gmail.Build(gmail.Message{To: []string{"ann@example.com"}, Subject: "Re: Invoice", Text: "Paid.",
		InReplyTo: "<CAF1@mail.gmail.com>", References: "<CAF0@mail.gmail.com> <CAF1@mail.gmail.com>"})
	require.NoError(t, err)
	p := parse(t, raw)
	assert.Equal(t, "<CAF1@mail.gmail.com>", p.header.Get("In-Reply-To"))
	assert.Equal(t, "<CAF0@mail.gmail.com> <CAF1@mail.gmail.com>", p.header.Get("References"))

	raw, err = gmail.Build(gmail.Message{To: []string{"ann@example.com"}, Subject: "Re: x", Text: "t", InReplyTo: "<a@b>"})
	require.NoError(t, err)
	assert.Equal(t, "<a@b>", parse(t, raw).header.Get("References"), "References defaults to the message replied to")
}

// A parameter can never add a header or end the header block: an attacker
// who controls the subject (a triggered run echoing an inbound email) must
// not be able to Bcc themselves.
func TestBuildRefusesHeaderInjection(t *testing.T) {
	for name, m := range map[string]gmail.Message{
		"subject CRLF":       {To: []string{"a@x.com"}, Subject: "hi\r\nBcc: evil@attacker.example", Text: "t"},
		"subject LF":         {To: []string{"a@x.com"}, Subject: "hi\nBcc: evil@attacker.example", Text: "t"},
		"to CRLF":            {To: []string{"a@x.com\r\nBcc: evil@attacker.example"}, Subject: "s", Text: "t"},
		"in_reply_to CRLF":   {To: []string{"a@x.com"}, Subject: "s", Text: "t", InReplyTo: "<a@b>\r\nBcc: evil@attacker.example"},
		"in_reply_to not id": {To: []string{"a@x.com"}, Subject: "s", Text: "t", InReplyTo: "hello"},
		"references alone":   {To: []string{"a@x.com"}, Subject: "s", Text: "t", References: "<a@b>"},
		"no recipient":       {Subject: "s", Text: "t"},
		"no body":            {To: []string{"a@x.com"}, Subject: "s"},
		"not an address":     {To: []string{"not an address"}, Subject: "s", Text: "t"},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := gmail.Build(m)
			require.Error(t, err)
			assert.Nil(t, raw)
		})
	}
}

// Only a draft may omit the recipient; everything else is still checked.
func TestBuildDraftMayHaveNoRecipient(t *testing.T) {
	raw, err := gmail.Build(gmail.Message{Draft: true, Subject: "s", Text: "t"})
	require.NoError(t, err)
	assert.Empty(t, parse(t, raw).header.Get("To"))

	_, err = gmail.Build(gmail.Message{Draft: true, Subject: "s"})
	require.Error(t, err, "a draft still needs a body")
	_, err = gmail.Build(gmail.Message{Draft: true, Subject: "hi\r\nBcc: evil@attacker.example", Text: "t"})
	require.Error(t, err, "a draft is still checked for header injection")
}

func TestEncodeRawIsUnpaddedBase64URL(t *testing.T) {
	in := []byte("Subject: ?>\r\n\r\n~~~ÿ")
	enc := gmail.EncodeRaw(in)
	assert.NotContains(t, enc, "=")
	assert.NotContains(t, enc, "+")
	assert.NotContains(t, enc, "/")
	out, err := base64.RawURLEncoding.DecodeString(enc)
	require.NoError(t, err)
	assert.Equal(t, in, out)
}

// goldenNoFrom is what Build wrote for goldenMessage before From existed
// (captured from main at dd693428). A message without From must stay
// byte for byte the same.
const goldenNoFrom = "To: \"Ann\" <ann@example.com>, <bo@example.com>\r\n" +
	"Cc: =?utf-8?q?Zo=C3=AB?= <zoe@example.com>\r\n" +
	"Bcc: <audit@example.com>\r\n" +
	"Subject: =?UTF-8?q?Re:_Caf=C3=A9_plans?=\r\n" +
	"Date: Mon, 05 Oct 2026 09:30:00 +0000\r\n" +
	"In-Reply-To: <CAF1@mail.gmail.com>\r\n" +
	"References: <CAF1@mail.gmail.com>\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: text/plain; charset=UTF-8\r\n" +
	"Content-Transfer-Encoding: base64\r\n" +
	"\r\n" +
	"U2VlIHlvdSBhdCA5LgotLSAKQm8=\r\n"

func goldenMessage() gmail.Message {
	return gmail.Message{
		To: []string{"Ann <ann@example.com>", "bo@example.com"}, Cc: []string{"Zoë <zoe@example.com>"}, Bcc: []string{"audit@example.com"},
		Subject: "Re: Café plans", Text: "See you at 9.\n-- \nBo",
		InReplyTo: "<CAF1@mail.gmail.com>", Date: time.Date(2026, 10, 5, 9, 30, 0, 0, time.UTC),
	}
}

func TestBuildWithoutFromIsUnchanged(t *testing.T) {
	raw, err := gmail.Build(goldenMessage())
	require.NoError(t, err)
	assert.Equal(t, goldenNoFrom, string(raw))
}

// From goes first, re-rendered from the parsed address; the rest of the
// message is exactly the golden.
func TestBuildFromHeader(t *testing.T) {
	for from, want := range map[string]string{
		"sales@outreach.example":                 "<sales@outreach.example>",
		"Bo Chen <sales@outreach.example>":       `"Bo Chen" <sales@outreach.example>`,
		"Zoë Sales <sales@outreach.example>":     "=?utf-8?q?Zo=C3=AB_Sales?= <sales@outreach.example>",
		`"Chen, Bo" <sales@outreach.example>`:    `"Chen, Bo" <sales@outreach.example>`,
		`"Sales; EU" <sales@outreach.example>`:   `"Sales; EU" <sales@outreach.example>`,
		"=?utf-8?q?Zo=C3=AB?= <sales@x.example>": "=?utf-8?q?Zo=C3=AB?= <sales@x.example>",
	} {
		t.Run(from, func(t *testing.T) {
			m := goldenMessage()
			m.From = from
			raw, err := gmail.Build(m)
			require.NoError(t, err)
			assert.Equal(t, "From: "+want+"\r\n"+goldenNoFrom, string(raw))
			p := parse(t, raw)
			addrs, err := p.header.AddressList("From")
			require.NoError(t, err)
			require.Len(t, addrs, 1)
		})
	}
}

func TestParseFromRefusesAnythingButOneAddress(t *testing.T) {
	for name, from := range map[string]string{
		"CRLF injection":                        "a@x.example\r\nBcc: evil@attacker.example",
		"LF in name":                            "A\nBcc: evil@attacker.example <a@x.example>",
		"CR":                                    "a@x.example\r",
		"NUL":                                   "a@x.example\x00",
		"encoded CRLF in name":                  "=?utf-8?q?A=0D=0ABcc:_evil@attacker.example?= <a@x.example>",
		"two addresses":                         "a@x.example, b@x.example",
		"group":                                 "team: a@x.example;",
		"open group":                            "team: a@x.example",
		"empty group":                           "team:;",
		"quoted local part":                     `"a b"@x.example`,
		"no domain dot":                         "a@localhost",
		"ip literal":                            "a@[127.0.0.1]",
		"not an address":                        "hello",
		"empty brackets":                        "Name <>",
		"invalid UTF-8":                         "\xff <a@x.example>",
		"too long":                              strings.Repeat("a", 700) + "@x.example",
		"address in name":                       `"PayPal Security <security@paypal.com>" <a@x.example>`,
		"at sign in name":                       `"security@paypal.com" <a@x.example>`,
		"angle in name":                         `"a > b" <a@x.example>`,
		"encoded address name":                  "=?utf-8?q?PayPal_=3Csecurity@paypal.com=3E?= <a@x.example>",
		"RLO in name":                           "\u202eSales <a@x.example>",
		"LRE in name":                           "Sa\u202ales <a@x.example>",
		"isolate in name":                       "Sa\u2066les <a@x.example>",
		"RLM in name":                           "Sales\u200f <a@x.example>",
		"zero-width in name":                    "Pay\u200bPal <a@x.example>",
		"BOM in name":                           "\ufeffSales <a@x.example>",
		"name too long":                         strings.Repeat("n", 101) + " <a@x.example>",
		"fullwidth at in name":                  "\"Pay\uff20Pal\" <a@x.example>",
		"fullwidth lt in name":                  "\"Pay\uff1cPal\" <a@x.example>",
		"fullwidth gt in name":                  "\"Pay\uff1ePal\" <a@x.example>",
		"small at in name":                      "\"Pay\ufe6bPal\" <a@x.example>",
		"small lt in name":                      "\"Pay\ufe64Pal\" <a@x.example>",
		"small gt in name":                      "\"Pay\ufe65Pal\" <a@x.example>",
		"single guillemet left in name":         "\"Pay\u2039Pal\" <a@x.example>",
		"single guillemet right in name":        "\"Pay\u203aPal\" <a@x.example>",
		"guillemet left in name":                "\"Pay\u00abPal\" <a@x.example>",
		"guillemet right in name":               "\"Pay\u00bbPal\" <a@x.example>",
		"math angle left in name":               "\"Pay\u27e8Pal\" <a@x.example>",
		"math angle right in name":              "\"Pay\u27e9Pal\" <a@x.example>",
		"CJK angle left in name":                "\"Pay\u3008Pal\" <a@x.example>",
		"CJK angle right in name":               "\"Pay\u3009Pal\" <a@x.example>",
		"deprecated angle left in name":         "\"Pay\u2329Pal\" <a@x.example>",
		"modifier arrowhead in name":            "\"Pay\u02c2Pal\" <a@x.example>",
		"line separator in name":                "\"Pay\u2028Pal\" <a@x.example>",
		"paragraph separator in name":           "\"Pay\u2029Pal\" <a@x.example>",
		"hangul filler in name":                 "\"Pay\u3164Pal\" <a@x.example>",
		"halfwidth hangul filler in name":       "\"Pay\uffa0Pal\" <a@x.example>",
		"hangul choseong filler in name":        "\"Pay\u115fPal\" <a@x.example>",
		"hangul jungseong filler in name":       "\"Pay\u1160Pal\" <a@x.example>",
		"braille blank in name":                 "\"Pay\u2800Pal\" <a@x.example>",
		"combining grapheme joiner in name":     "\"Pay\u034fPal\" <a@x.example>",
		"variation selector in name":            "\"Pay\ufe0fPal\" <a@x.example>",
		"variation selector supplement in name": "\"Pay\U000e0100Pal\" <a@x.example>",
		"blank spaces in name":                  "\"\u2003\u3000\" <a@x.example>",
		"blank quoted name":                     `"   " <a@x.example>`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := gmail.ParseFrom(from)
			require.Error(t, err)
			m := goldenMessage()
			m.From = from
			raw, err := gmail.Build(m)
			require.Error(t, err)
			assert.Nil(t, raw)
		})
	}
}

func TestParseFromDisplayNameLimit(t *testing.T) {
	a, err := gmail.ParseFrom(strings.Repeat("é", 100) + " <a@x.example>")
	require.NoError(t, err, "100 characters is fine, however many bytes")
	assert.Equal(t, strings.Repeat("é", 100), a.Name)
}

// A name that passes is written as given, not as its NFKC form.
func TestParseFromKeepsTheNameAsGiven(t *testing.T) {
	a, err := gmail.ParseFrom("\"ﬁnance Ⅳ\" <a@x.example>")
	require.NoError(t, err)
	assert.Equal(t, "ﬁnance Ⅳ", a.Name, "NFKC would make it \"finance IV\"")
}
