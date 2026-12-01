// Copyright (c) 2025 Reliant Labs

package gmail

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Message is an outgoing email, before it is RFC 2822 encoded.
type Message struct {
	// From is the From header: one address, optionally with a display name.
	// Empty leaves the header out, and Gmail sends as the mailbox's primary
	// address. Build only checks its shape; whether the mailbox may send as
	// it (an accepted sendAs alias) is the executor's check (resolveFrom).
	From        string
	To, Cc, Bcc []string
	Subject     string
	Text, HTML  string
	// InReplyTo and References thread a reply (RFC 5322 §3.6.4). Gmail also
	// requires the thread id on the send request and a matching subject.
	InReplyTo  string
	References string
	// Date is the Date header; zero means now.
	Date time.Time
	// Draft marks a message saved to Drafts rather than sent: it may have no
	// recipient yet.
	Draft bool
}

// maxHeaderValue bounds a header value: RFC 5322 caps a line at 998 octets,
// and folded header values beyond a few KiB are abuse, not mail.
const maxHeaderValue = 8000

// Build renders m as an RFC 2822 (5322) message, the bytes Gmail's
// messages.send and drafts.create take base64url-encoded in `raw`.
//
// Every header value is checked for CR and LF, so a parameter cannot inject a
// header (a Bcc smuggled into the subject) or end the header block. Addresses
// are parsed with net/mail and re-rendered, so what is sent is exactly the
// addresses given. Non-ASCII subjects and display names are RFC 2047
// encoded-words. Bodies are UTF-8 with base64 transfer encoding, which
// survives any content (long lines, a bare "." line, 8-bit text) unmangled.
// Text plus HTML is multipart/alternative with text first, so a client that
// cannot show HTML shows the text.
//
// From is written only when m.From is set. Without it Gmail sets the
// authenticated mailbox's primary address. Gmail honours a From only for one
// of the mailbox's accepted sendAs addresses and quietly rewrites any other to
// the primary, so the executors check m.From against users.settings.sendAs
// before building; Build checks only that it is one plain address.
func Build(m Message) ([]byte, error) {
	if len(m.To) == 0 && !m.Draft {
		return nil, fmt.Errorf("to: at least one recipient is required")
	}
	if m.Text == "" && m.HTML == "" {
		return nil, fmt.Errorf("a message needs text, html or both")
	}
	if !utf8.ValidString(m.Text) || !utf8.ValidString(m.HTML) {
		return nil, fmt.Errorf("the body must be valid UTF-8")
	}
	var h bytes.Buffer
	header := func(name, value string) error {
		if strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("%s: a header value may not contain a line break", strings.ToLower(name))
		}
		if len(value) > maxHeaderValue {
			return fmt.Errorf("%s: header value too long", strings.ToLower(name))
		}
		h.WriteString(name)
		h.WriteString(": ")
		h.WriteString(value)
		h.WriteString("\r\n")
		return nil
	}
	if m.From != "" {
		from, err := ParseFrom(m.From)
		if err != nil {
			return nil, err
		}
		if err := header("From", from.String()); err != nil {
			return nil, err
		}
	}
	for _, field := range []struct {
		name string
		list []string
	}{{"To", m.To}, {"Cc", m.Cc}, {"Bcc", m.Bcc}} {
		if len(field.list) == 0 {
			continue
		}
		rendered, err := addressList(field.list)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", strings.ToLower(field.name), err)
		}
		if err := header(field.name, rendered); err != nil {
			return nil, err
		}
	}
	// Checked raw: encoding would make a line break inert (=0D=0A inside an
	// encoded-word), but a subject with one is malformed input to refuse, not
	// to send.
	if strings.ContainsAny(m.Subject, "\r\n\x00") {
		return nil, fmt.Errorf("subject: a header value may not contain a line break")
	}
	if err := header("Subject", encodeWord(m.Subject)); err != nil {
		return nil, err
	}
	date := m.Date
	if date.IsZero() {
		date = time.Now()
	}
	if err := header("Date", date.Format(time.RFC1123Z)); err != nil {
		return nil, err
	}
	if m.InReplyTo != "" {
		if err := checkMsgIDs("in_reply_to", m.InReplyTo); err != nil {
			return nil, err
		}
		refs := m.References
		if refs == "" {
			refs = m.InReplyTo
		}
		if err := checkMsgIDs("references", refs); err != nil {
			return nil, err
		}
		if err := header("In-Reply-To", m.InReplyTo); err != nil {
			return nil, err
		}
		if err := header("References", refs); err != nil {
			return nil, err
		}
	} else if m.References != "" {
		return nil, fmt.Errorf("references: set in_reply_to too (the message replied to)")
	}
	if err := header("MIME-Version", "1.0"); err != nil {
		return nil, err
	}

	switch {
	case m.Text != "" && m.HTML != "":
		boundary, err := newBoundary()
		if err != nil {
			return nil, err
		}
		if err := header("Content-Type", `multipart/alternative; boundary="`+boundary+`"`); err != nil {
			return nil, err
		}
		h.WriteString("\r\n")
		for _, part := range []struct{ mediaType, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
			h.WriteString("--" + boundary + "\r\n")
			h.WriteString("Content-Type: " + part.mediaType + "; charset=UTF-8\r\n")
			h.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
			h.WriteString(wrapBase64(part.body))
		}
		h.WriteString("--" + boundary + "--\r\n")
	default:
		mediaType, body := "text/plain", m.Text
		if m.Text == "" {
			mediaType, body = "text/html", m.HTML
		}
		if err := header("Content-Type", mediaType+"; charset=UTF-8"); err != nil {
			return nil, err
		}
		if err := header("Content-Transfer-Encoding", "base64"); err != nil {
			return nil, err
		}
		h.WriteString("\r\n")
		h.WriteString(wrapBase64(body))
	}
	return h.Bytes(), nil
}

// EncodeRaw is the `raw` field messages.send takes: base64url, unpadded.
func EncodeRaw(rfc2822 []byte) string { return base64.RawURLEncoding.EncodeToString(rfc2822) }

// addressList parses each address and renders the list as a header value.
// One entry may itself be a comma-separated list ("a@x, b@y"), which is how a
// person (or a model) often writes recipients.
func addressList(entries []string) (string, error) {
	var out []string
	for _, entry := range entries {
		if strings.ContainsAny(entry, "\r\n\x00") {
			return "", fmt.Errorf("%q: an address may not contain a line break", entry)
		}
		list, err := mail.ParseAddressList(entry)
		if err != nil {
			return "", fmt.Errorf("%q is not an email address: %w", entry, err)
		}
		for _, a := range list {
			// (*mail.Address).String RFC 2047-encodes a non-ASCII name and
			// quotes one that needs it.
			out = append(out, a.String())
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("no addresses")
	}
	return strings.Join(out, ", "), nil
}

// bareAddress is the addr-spec a From may carry: a dot-atom local part (no
// quoted string, no comment) and a hostname. Narrower than RFC 5322 on
// purpose: a sendAs address is always this shape, and anything outside it
// (quotes, brackets, commas, whitespace, control characters) is either not an
// alias or an attempt to smuggle a header.
var bareAddress = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+/=?^_` + "`" + `{|}~-]+(\.[A-Za-z0-9!#$%&'*+/=?^_` + "`" + `{|}~-]+)*@[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)

// ParseFrom parses a From value: exactly one address, "alias@example.com" or
// "Display Name <alias@example.com>". Line breaks, NULs, a list of addresses,
// a group and a quoted local part are refused. Nothing given is written
// verbatim: the header is re-rendered from the parsed address (String), which
// quotes the display name where it needs it and RFC 2047-encodes it when it
// is not ASCII.
func ParseFrom(s string) (*mail.Address, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return nil, fmt.Errorf("from: a header value may not contain a line break")
	}
	if len(s) > maxFromLen || !utf8.ValidString(s) {
		return nil, fmt.Errorf("from: not a valid address")
	}
	if strings.ContainsAny(unquoted(s), ";") {
		// net/mail reads "team: a@example.com;" as a group and returns its
		// one member; a From is never a group.
		return nil, fmt.Errorf("from: %q is not a single email address", s)
	}
	a, err := mail.ParseAddress(s)
	if err != nil {
		return nil, fmt.Errorf("from: %q is not a single email address: %w", s, err)
	}
	if len(a.Address) > 320 || !bareAddress.MatchString(a.Address) {
		return nil, fmt.Errorf("from: %q is not a plain email address", a.Address)
	}
	// net/mail has decoded any encoded-word in the name, so check what it
	// decoded to.
	if err := checkDisplayName(a.Name); err != nil {
		return nil, err
	}
	return a, nil
}

// maxDisplayName bounds a From display name, in characters.
const maxDisplayName = 100

// checkDisplayName refuses a From display name that could pass for another
// sender or hide what it says:
//
//   - one that carries an address of its own
//     ("PayPal <security@paypal.com>" <alias@example.com>): "@", "<" and ">"
//     are refused after NFKC normalization, which folds the fullwidth and
//     small forms (＠ ＜ ＞ ﹫ ﹤ ﹥) onto them, and so are the angle-bracket
//     lookalikes NFKC leaves alone (angleLookalikes);
//   - one with control or format characters (Unicode Cc and Cf: the bidi
//     overrides U+202A–U+202E and isolates U+2066–U+2069, the marks
//     U+200E/U+200F, zero-width characters), line or paragraph separators
//     (Zl, Zp), or characters that render as nothing (blankRunes, variation
//     selectors), which can reorder, break or hide text;
//   - one that renders blank: nothing is left once its spaces are removed;
//   - one longer than maxDisplayName.
//
// Only the check uses the normalized form; a name that passes is written as
// given.
func checkDisplayName(name string) error {
	if !utf8.ValidString(name) {
		return fmt.Errorf("from: the display name is not valid UTF-8")
	}
	if utf8.RuneCountInString(name) > maxDisplayName {
		return fmt.Errorf("from: the display name is longer than %d characters", maxDisplayName)
	}
	// Both forms: NFKC folds some lookalikes onto others (U+2329 onto
	// U+3008), and a name that passes is written unnormalized.
	nfkc := norm.NFKC.String(name)
	if strings.ContainsAny(nfkc, "@<>") || strings.ContainsFunc(nfkc, angleLookalike) || strings.ContainsFunc(name, angleLookalike) {
		return fmt.Errorf("from: the display name may not contain @, < or > or a character that looks like one")
	}
	if strings.ContainsFunc(name, invisible) {
		return fmt.Errorf("from: the display name has a control, line-breaking or invisible character")
	}
	if name != "" && strings.TrimFunc(name, func(r rune) bool { return unicode.In(r, unicode.Z) }) == "" {
		return fmt.Errorf("from: the display name is blank")
	}
	return nil
}

// angleLookalike reports the angle brackets NFKC does not fold onto < or >.
func angleLookalike(r rune) bool {
	switch r {
	case '‹', '›', // U+2039, U+203A single guillemets
		'«', '»', // U+00AB, U+00BB
		'⟨', '⟩', '⟪', '⟫', // U+27E8–U+27EB mathematical angle brackets
		'〈', '〉', '《', '》', // U+3008–U+300B CJK angle brackets
		'\u2329', '\u232a', // U+2329, U+232A (NFKC folds them onto U+3008/U+3009)
		'❬', '❭', '❮', '❯', '❰', '❱', // U+276C–U+2771 ornamental
		'⧼', '⧽', // U+29FC, U+29FD curved angle brackets
		'⦑', '⦒', // U+2991, U+2992 angle brackets with dot
		'˂', '˃', // U+02C2, U+02C3 modifier arrowheads
		'ᐸ', 'ᐳ': // U+1438, U+1433 Canadian syllabics
		return true
	}
	return false
}

// invisible reports a character that reorders, breaks or hides text: Cc,
// Cf, Zl and Zp, the Hangul and Braille blanks, the combining grapheme
// joiner and the variation selectors.
func invisible(r rune) bool {
	switch {
	case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
		return true
	case r == 0x3164, r == 0xFFA0, r == 0x115F, r == 0x1160, // Hangul fillers
		r == 0x2800,                                              // Braille blank
		r == 0x034F,                                              // combining grapheme joiner
		r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF: // variation selectors
		return true
	}
	return false
}

// unquoted is s without its quoted strings, so a ";" inside a quoted display
// name is not mistaken for a group's end.
func unquoted(s string) string {
	var b strings.Builder
	in, esc := false, false
	for _, r := range s {
		switch {
		case esc:
			esc = false
		case in && r == '\\':
			esc = true
		case r == '"':
			in = !in
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// maxFromLen bounds a From value: a 320-octet address plus a display name.
const maxFromLen = 600

// encodeWord RFC 2047-encodes s when it is not plain printable ASCII.
func encodeWord(s string) string {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return mime.QEncoding.Encode("UTF-8", s)
		}
	}
	return s
}

// checkMsgIDs accepts a space-separated list of RFC 5322 msg-ids
// (<left@right>). A reply whose threading headers are not msg-ids does not
// thread, and an unchecked value is a header-injection vector.
func checkMsgIDs(field, value string) error {
	ids := strings.Fields(value)
	if len(ids) == 0 {
		return fmt.Errorf("%s: empty", field)
	}
	for _, id := range ids {
		if len(id) < 5 || id[0] != '<' || id[len(id)-1] != '>' || !strings.Contains(id, "@") ||
			strings.ContainsAny(id[1:len(id)-1], "<> \t\r\n") {
			return fmt.Errorf("%s: %q is not a Message-ID (expected <id@host>)", field, id)
		}
	}
	return nil
}

func newBoundary() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "reliant-" + hex.EncodeToString(b), nil
}

// wrapBase64 base64-encodes s in 76-character lines (RFC 2045 §6.8).
func wrapBase64(s string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(s))
	var b strings.Builder
	for len(enc) > 76 {
		b.WriteString(enc[:76])
		b.WriteString("\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc)
	b.WriteString("\r\n")
	return b.String()
}
