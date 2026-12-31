// Copyright (c) 2026 Reliant Labs

// Package personaldata replaces personal data and credentials in text with
// short typed placeholders, so text derived from production telemetry (an
// error message, an alert label, a report written from them) can leave for a
// place other people read, such as an issue tracker.
//
// It is built to run over prose, markdown and code that must stay useful:
// commit ids, digests, trace ids, UUIDs, fingerprints, versions, timestamps,
// file:line references, metric values and identifiers are kept. That is why it
// does not call forge/pkg/redact, whose bar is a bug report: its long-run rule
// takes any 40 characters (a sha256 digest, a Go test name) and its key rule
// takes `token: refused`. The credential shapes themselves are the same ones,
// and the tests hold the two together.
//
// It is a filter over shapes, a backstop and not a guarantee: a person's name,
// an address, or a customer described in words has no shape to match. Neither
// has a bare hex string, which cannot be told from a commit id, or a bare run
// of digits, which cannot be told from a count or a timestamp.
//
// Workflow code evaluates this (the CEL function redactPersonal), so Redact is
// a pure function of its input: no clock, no randomness, no map order.
//
//forge:exclude-contract: pure string functions with no collaborator or second implementation
package personaldata

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The placeholders. Each says what was there and nothing about its value.
const (
	Email      = "[email]"
	IP         = "[ip]"
	Phone      = "[phone]"
	Credential = "[credential]" //nolint:gosec // G101: the placeholder, not a credential
)

// Redact returns s with every email address, IP address, phone-like number and
// credential replaced in place by its placeholder. Applying it twice changes
// nothing more. It runs in time linear in len(s).
func Redact(s string) string {
	for _, r := range rules {
		s = r.apply(s)
	}
	return s
}

// Value is Redact over a decoded JSON-like value: every string in it, map keys
// included, at any depth. A string or number under a key that names a
// credential (password, api_key) or a phone number is replaced whole, because
// the key says what the value's shape may not. Other values are returned as
// they are, and v itself is not modified.
func Value(v any) any {
	switch v := v.(type) {
	case string:
		return Redact(v)
	case []byte:
		return []byte(Redact(string(v)))
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = Value(item)
		}
		return out
	case map[string]any:
		return redactMap(v)
	default:
		return v
	}
}

func redactMap(m map[string]any) map[string]any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make(map[string]any, len(m))
	for _, k := range keys {
		name := Redact(k)
		// Two keys that were both an address stay two entries.
		for n := 2; ; n++ {
			if _, taken := out[name]; !taken {
				break
			}
			name = fmt.Sprintf("%s %d", Redact(k), n)
		}
		out[name] = keyedValue(k, m[k])
	}
	return out
}

func keyedValue(key string, v any) any {
	var placeholder string
	switch {
	case credentialKey.MatchString(key):
		placeholder = Credential
	case phoneKey.MatchString(key):
		placeholder = Phone
	default:
		return Value(v)
	}
	switch v := v.(type) {
	case string:
		if v == "" || notASecret(v) {
			return Redact(v)
		}
		return placeholder
	case int, int64, uint64, float64:
		return placeholder
	default:
		return Value(v)
	}
}

// A rule finds candidates with re and decides each one in repl, which gets the
// whole text and the match's submatch indexes and returns the replacement of
// the whole match, or ok false to leave it. RE2 has no lookaround, so what must
// stand beside a match is checked there.
//
// needs are strings one of which every match holds. Text with none of them
// skips the pattern, which is most text and most of the cost. Empty: always run.
type rule struct {
	needs []string
	re    *regexp.Regexp
	repl  func(s string, m []int) (string, bool)
}

func (r rule) apply(s string) string {
	if len(r.needs) > 0 && !slices.ContainsFunc(r.needs, func(n string) bool { return strings.Contains(s, n) }) {
		return s
	}
	matches := r.re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		out, ok := r.repl(s, m)
		if !ok {
			continue
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(out)
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// always replaces every match with text.
func always(text string) func(string, []int) (string, bool) {
	return func(string, []int) (string, bool) { return text, true }
}

func group(s string, m []int, i int) string {
	if m[2*i] < 0 {
		return ""
	}
	return s[m[2*i]:m[2*i+1]]
}

// credentialWords are the names whose value is a secret. Each must END the key
// (max_tokens, token_count and tokenizer name numbers, not credentials).
const credentialWords = `(?:password|passwd|passphrase|passcode|pwd|otp|secret|token|credentials?|authorization|(?:api|access|private|secret|signing|encryption)[_-]?key)`

var (
	credentialKey = regexp.MustCompile(`(?i)(?:` + credentialWords + `|cookie)$`)
	phoneKey      = regexp.MustCompile(`(?i)(?:^|[_.-])(?:phone|telephone|tel|mobile|msisdn|fax)(?:[_-]?(?:number|no|num))?$|phone(?:number)?$`)
)

// rules run in order: credentials first, because a password may hold an '@'
// and a connection string a host, then addresses, then numbers.
var rules = []rule{
	// A PEM private key. A block with no end (cut text) goes to the end.
	{[]string{"PRIVATE KEY-----"}, regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|.*)`), always(Credential)},

	// URL userinfo: postgres://user:password@host, https://token@host.
	{[]string{"://"}, regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)([^\s/@:"'<>]+:[^\s"'<>@]*(?:@[^\s/"'<>@]+)*|[^\s/?#:"'<>@]+)@`), redactUserinfo},

	// A Cookie or Set-Cookie header, to the end of the line or the closing
	// quote. It must hold a name=value pair, or it is a sentence.
	{[]string{":"}, regexp.MustCompile(`(?i)\b((?:set-)?cookie\\?["']?[ \t]*:[ \t]*\[?\\?["']?)[^\s"'=;]+=[^\r\n"']+`), func(s string, m []int) (string, bool) {
		return group(s, m, 1) + Credential, true
	}},

	// A credential-named key and its value: password=x, "api_key": "x",
	// Authorization: Bearer x, STRIPE_SECRET_KEY=x.
	{[]string{"=", ":"}, regexp.MustCompile(`(?i)(` + credentialWords + `)(\\*["']?)(\s*)(:=|=>|[:=])(\s*)(\[\s*)?((?:(?:bearer|basic|digest|token)\s+)?)(\\+"[^"\\\r\n]*|"(?:\\.|[^"\\\r\n])*"?|'(?:\\.|[^'\\\r\n])*'?|[^\s"'` + "`" + `&,;<>|]+)`), redactKeyValue},

	// An authorization scheme with its credential.
	{nil, regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)([A-Za-z0-9._~+/\-]{8,}={0,2})`), func(s string, m []int) (string, bool) {
		v := group(s, m, 3)
		if strings.EqualFold(group(s, m, 1), "bearer") {
			if !hasDigit(v) && !strings.HasSuffix(v, "=") && !randomLooking(v) {
				return "", false // "bearer authentication"
			}
		} else if !strings.HasSuffix(v, "=") && (!randomLooking(v) || !hasUpper(v[1:]) || !hasLower(v)) {
			return "", false // "basic functionality"
		}
		return group(s, m, 1) + group(s, m, 2) + Credential, true
	}},

	// JWTs and other base64url JSON objects, cut ones included.
	{[]string{"eyJ"}, regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]*){0,2}`), always(Credential)},

	// Provider and platform key prefixes.
	{nil, regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_\-]{8,}|sk-[A-Za-z0-9_\-]{16,}|(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{8,}|(?:rlat|dpat|rcl|rlnt_pat|gho|ghp|ghu|ghs|ghr|github_pat|glpat|xox[abeprs]|xapp|whsec|GOCSPX)[_\-][A-Za-z0-9_\-]{10,}|(?:npm|hf)_[A-Za-z0-9]{30,}|SG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}|AIza[0-9A-Za-z_\-]{20,}|ya29\.[0-9A-Za-z_\-]+|(?:AKIA|ASIA)[0-9A-Z]{16})`), always(Credential)},

	// The signature or one-time code of a signed URL. The value must be long
	// enough not to be a status (?code=404).
	{[]string{"?", "&"}, regexp.MustCompile(`(?i)([?&](?:x-(?:amz|goog)-(?:signature|credential|security-token)|signature|sig|code|key)=)([^&\s"'<>)\]]{16,})`), func(s string, m []int) (string, bool) {
		return group(s, m, 1) + Credential, true
	}},

	// A long run that looks random, whatever it is called.
	{nil, regexp.MustCompile(`[A-Za-z0-9_\-+/]+={0,2}`), redactOpaque},

	// Email addresses, their URL-encoded form, and one cut short with "…".
	{[]string{"@", "＠", "%40", "&#64;"}, regexp.MustCompile(emailLocal + emailAt + `(` + emailLabel + `(?:\.` + emailLabel + `)*\.\p{L}{2,})`), redactEmail},
	{[]string{"…"}, regexp.MustCompile(emailLocal + emailAt + `[\p{L}\p{N}.\-]*…`), always(Email + "…")},

	// IP addresses: IPv6 before IPv4, which it may embed.
	{[]string{":"}, regexp.MustCompile(`[0-9A-Fa-f]*:[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*`), redactIPv6},
	{[]string{"."}, regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`), redactIPv4},
	{[]string{"-"}, regexp.MustCompile(`(?i)\b(ip|ec2)-(\d{1,3}-\d{1,3}-\d{1,3}-\d{1,3})\b`), func(s string, m []int) (string, bool) {
		if _, err := netip.ParseAddr(strings.ReplaceAll(group(s, m, 2), "-", ".")); err != nil {
			return "", false
		}
		return group(s, m, 1) + "-" + IP, true
	}},

	// Phone numbers: named as one, international, North American, and
	// national with a trunk 0. A bare run of digits needs the name.
	{nil, regexp.MustCompile(`(?i)\b(phone|telephone|tel|mobile|cellphone|sms|whatsapp|msisdn|fax|call|called|calling|caller|dial|dialed|texted)((?:[_ \-]?(?:number|num|no\.?))?\\*["']?(?:\s+(?:is|was|at|on|to|from))?\s*[:=#]?\s*\\*["']?)(\(?\d[\d ().\-]{5,20}\d)`), redactNamedPhone},
	{[]string{"+", "＋", "%2B", "%2b"}, regexp.MustCompile(`(?:\+|＋|%2[Bb])([1-9]\d{0,14}(?:[ .\-\x{00A0}\x{2010}-\x{2015}]?(?:\(\d{1,4}\)[ .\-]?)?\d{1,14})*)`), redactInternationalPhone},
	{nil, regexp.MustCompile(`(?:1[ .\-])?(?:\([2-9]\d{2}\)[ .\-]?\d{3}[ .\-]?\d{4}|[2-9]\d{2}[.\-][2-9]\d{2}[.\-]\d{4})`), func(s string, m []int) (string, bool) {
		return Phone, standsAlone(s, m[0], m[1])
	}},
	{nil, regexp.MustCompile(`\(?0[1-9]\d{0,3}\)?(?:[ .\-]\d{2,8}){1,4}`), func(s string, m []int) (string, bool) {
		n := digits(s[m[0]:m[1]])
		// 20:01:03 2026-10-14 is a time and a date.
		if m[0] > 0 && s[m[0]-1] == ':' || date.MatchString(s[m[0]:m[1]]) {
			return "", false
		}
		return Phone, n >= 10 && n <= 11 && standsAlone(s, m[0], m[1])
	}},
}

const (
	// \p{Cf} is in the classes so an invisible character does not hide an
	// address.
	emailLabel = `[\p{L}\p{N}\p{M}\p{Cf}_\-]+`
	emailChars = `[\p{L}\p{N}\p{M}\p{Cf}._%+\-]+`
	emailLocal = `(` + emailChars + `(?:'` + emailChars + `)*)`
	emailAt    = `(?:@|＠|%40|&#64;)`
)

var (
	// versionStart is a package's version after '@': forge@1.61.4-rc.next.
	versionStart = regexp.MustCompile(`^v?\d+\.\d+(?:[.\-]|$)`)
	// notADomain are endings no address has: systemd units and images
	// (getty@tty1.service, logo@2x.png).
	notADomain = regexp.MustCompile(`(?i)\.(?:service|socket|timer|target|mount|png|jpe?g|gif|svg|webp)$`)
)

func redactEmail(s string, m []int) (string, bool) {
	domain := group(s, m, 2)
	switch group(s, m, 1) {
	case "git": // git@github.com:owner/repo names a repository
		return "", false
	case "this", "super", "return": // Kotlin labels: this@MainActivity.onCreate
		return "", false
	}
	if versionStart.MatchString(domain) || notADomain.MatchString(domain) {
		return "", false
	}
	return Email, true
}

func redactUserinfo(s string, m []int) (string, bool) {
	user := group(s, m, 2)
	if user == "git" {
		return "", false
	}
	// https://host:8080/path@x: a port and a path, not a password.
	if _, rest, ok := strings.Cut(user, ":"); ok {
		if port, _, hasPath := strings.Cut(rest, "/"); hasPath && allDigits(port) {
			return "", false
		}
	}
	return group(s, m, 1) + Credential + "@", true
}

var (
	// notASecretWord is what a credential-named key holds when it holds no
	// credential.
	notASecretWord = regexp.MustCompile(`(?i)^(?:true|false|null|nil|none|undefined|empty|missing|required|optional|invalid|expired|string|str|bytes?|any|unknown|redacted|include|omit|inherit|same-origin|(?:bearer|basic|token)\s*|\*+|x{3,}|\.{3,}|…)$`)
	// template is a value filled in elsewhere: ${X}, $X, {{ x }}, <token>,
	// with or without an authorization scheme before it.
	template = regexp.MustCompile(`^(?:(?i:bearer|basic|token)\s+)?(?:\$[A-Za-z_{(]|\{|<|%[A-Za-z]|\[(?:credential|email|ip|phone|redacted|REDACTED)\])`)
	// codeValue is an expression: os.Getenv(, cfg.APIKey, r.Header["x"],
	// []byte(x), Credentials{}. A digit in it makes it a value.
	codeValue = regexp.MustCompile(`^[&!]?[A-Za-z_]+(?:\.[A-Za-z_]+)*[(\[{]|^\]|^&?[A-Za-z_]+(?:\.[A-Za-z_]+)+$`)
	wordValue = regexp.MustCompile(`^[A-Za-z_\-]+$`)
	pathValue = regexp.MustCompile(`^\.{0,2}/[\w./\-]*$`)
)

func notASecret(v string) bool { return notASecretWord.MatchString(v) || template.MatchString(v) }

func redactKeyValue(s string, m []int) (string, bool) {
	key, op, raw := group(s, m, 1), group(s, m, 4), group(s, m, 8)
	prefix := s[m[0]:m[2*8]]
	if m[2*6] >= 0 && template.MatchString(s[m[2*6]:]) {
		return "", false // already a placeholder
	}

	// A quoted value is a literal: it goes whatever it looks like, spaces
	// included.
	if q := strings.IndexAny(raw, `"'`); q == 0 || q > 0 && raw[0] == '\\' {
		quote := raw[:q+1]
		value := raw[q+1:]
		closing := ""
		if strings.HasSuffix(value, quote) {
			value, closing = strings.TrimSuffix(value, quote), quote
		}
		if value == "" || notASecret(value) {
			return "", false
		}
		return prefix + quote + Credential + closing, true
	}

	value := strings.TrimRight(raw, ".)]}*:")
	rest := raw[len(value):]
	tight := op == "=" && group(s, m, 3) == "" && group(s, m, 5) == ""
	switch {
	case value == "" || value[0] == '=', op == ":=", notASecret(value), template.MatchString(raw), codeValue.MatchString(raw), codeValue.MatchString(value), pathValue.MatchString(value):
		return "", false
	case allDigits(value):
		// token: 4096 is a count, password=483920 is not.
		if len(value) < 4 || len(value) < 6 && !tight {
			return "", false
		}
	case wordValue.MatchString(value):
		// "token: refused" is a sentence, token=refused may be a value.
		// password=password is an argument passed by name.
		if group(s, m, 7) == "" && (!tight || strings.EqualFold(value, identifierEnding(s[:m[0]])+key)) {
			return "", false
		}
		if group(s, m, 7) != "" && !randomLooking(value) {
			return "", false // "authorization: bearer token"
		}
	case utf8.RuneCountInString(value) < 4:
		return "", false
	}
	return prefix + Credential + rest, true
}

// identifierEnding is the part of an identifier s ends with: db_ of "x, db_".
func identifierEnding(s string) string {
	i := len(s)
	for i > 0 && (s[i-1] == '_' || isDigit(s[i-1]) || s[i-1]|0x20 >= 'a' && s[i-1]|0x20 <= 'z') {
		i--
	}
	return s[i:]
}

// checksumPrefix introduces a published digest: h1:…= in go.sum, sha512-…==.
var checksumPrefix = regexp.MustCompile(`(?:h1:|sha(?:256|384|512)[-:])$`)

func redactOpaque(s string, m []int) (string, bool) {
	run := s[m[0]:m[1]]
	if len(run) < minOpaque {
		return "", false
	}
	if checksumPrefix.MatchString(s[max(0, m[0]-8):m[0]]) || strings.HasPrefix(run, "sha256-") || strings.HasPrefix(run, "sha384-") || strings.HasPrefix(run, "sha512-") {
		return "", false
	}
	// Base64 with '+' or padding in it, and an AWS secret access key (exactly
	// 40), are judged whole. A path is judged one segment at a time.
	if (strings.ContainsAny(run, "+=") || len(run) == 40) && opaque(run) {
		return Credential, true
	}
	if !strings.Contains(run, "/") {
		return Credential, opaque(run)
	}
	parts := strings.Split(run, "/")
	found := false
	for i, p := range parts {
		if len(p) >= minOpaque && opaque(p) {
			parts[i], found = Credential, true
		}
	}
	return strings.Join(parts, "/"), found
}

// opaque reports whether run looks like a random token. Parts that are ids on
// their own (hex, digits) say nothing, so resp_<hex>, a UUID and a pod name are
// not opaque.
func opaque(run string) bool {
	var rest []string
	longest := 0
	for _, p := range strings.FieldsFunc(run, func(r rune) bool { return strings.ContainsRune("_-+/=", r) }) {
		if allHex(p) {
			continue
		}
		rest = append(rest, p)
		longest = max(longest, len(p))
	}
	joined := strings.Join(rest, "-")
	if !hasDigit(joined) || !randomLooking(joined) {
		return false
	}
	if hasUpper(joined) && hasLower(joined) {
		return len(joined) >= 24
	}
	return longest >= minOpaque
}

// minOpaque is the shortest run judged by its look alone.
const minOpaque = 32

// maxRandomRun is the longest average run of one character class (lower,
// Capitalized, UPPER, digit) a random token has. Base62 averages 1.9 and stays
// under 3 in 99% of 32-character draws; names in code (this repository's were
// measured) start at 3.3.
const maxRandomRun = 3.2

// randomLooking reports whether s changes character class as often as a random
// token does. A capital followed by lower case is one word, as in CamelCase.
func randomLooking(s string) bool {
	const (
		none = iota
		lower
		upper
		digit
	)
	chars, runs, prev, capitals := 0, 0, none, 0
	for i := 0; i < len(s); i++ {
		class := none
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			class = lower
		case c >= 'A' && c <= 'Z':
			class = upper
		case c >= '0' && c <= '9':
			class = digit
		}
		if class == none {
			prev = none
			continue
		}
		chars++
		switch {
		case class == lower && prev == upper:
			if capitals > 1 {
				runs++ // HTTPServer: HTTP, Server
			}
		case class != prev:
			runs++
		}
		if class == upper {
			if prev != upper {
				capitals = 0
			}
			capitals++
		}
		prev = class
	}
	return runs > 0 && float64(chars) <= maxRandomRun*float64(runs)
}

// redactIPv6 takes a run of hex and colons that parses as an address of the
// ranges in use (a first group of 2xxx, 3xxx or fxxx, or an embedded IPv4), so
// a::b in code, a time and file.go:12:5 are kept.
func redactIPv6(s string, m []int) (string, bool) {
	run := strings.TrimRight(s[m[0]:m[1]], ".")
	if strings.HasSuffix(run, ":") && !strings.HasSuffix(run, "::") {
		run = run[:len(run)-1]
	}
	if prev, _ := utf8.DecodeLastRuneInString(s[:m[0]]); isWord(prev) {
		return "", false
	}
	if next, _ := utf8.DecodeRuneInString(s[m[0]+len(run):]); isWord(next) {
		return "", false
	}
	addr, err := netip.ParseAddr(run)
	if err != nil || addr.IsUnspecified() || addr.Unmap().IsLoopback() {
		return "", false
	}
	first, _, _ := strings.Cut(run, ":")
	if !addr.Is4In6() && (len(first) != 4 || !strings.ContainsRune("23fF", rune(first[0]))) {
		return "", false
	}
	return IP + s[m[0]+len(run):m[1]], true
}

var versionWord = regexp.MustCompile(`(?i)(?:\bversion|\brelease|\bbuild|\bv)["']?[ :=]*["']?$`)

// redactIPv4 leaves what is a version (v1.2.3.4, version 1.2.3.4, 1.2.3.4.5,
// 120.0.0.0) and the addresses that are nobody's: loopback, unspecified, and
// the link-local range that holds the cloud metadata address.
func redactIPv4(s string, m []int) (string, bool) {
	addr, err := netip.ParseAddr(s[m[0]:m[1]])
	if err != nil || addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() {
		return "", false
	}
	if o := addr.As4(); o[0] == 0 || o[2] == 0 && o[3] == 0 {
		return "", false
	}
	before, after := s[:m[0]], s[m[1]:]
	prev, size := utf8.DecodeLastRuneInString(before)
	if unicode.IsDigit(prev) || unicode.IsLetter(prev) {
		return "", false
	}
	if prev == '.' {
		if p, _ := utf8.DecodeLastRuneInString(before[:len(before)-size]); unicode.IsDigit(p) {
			return "", false
		}
	}
	if next, _ := utf8.DecodeRuneInString(after); isWord(next) || len(after) > 1 && next == '.' && isDigit(after[1]) {
		return "", false
	}
	if versionWord.MatchString(before[max(0, len(before)-24):]) {
		return "", false
	}
	return IP, true
}

func redactNamedPhone(s string, m []int) (string, bool) {
	word, number := strings.ToLower(group(s, m, 1)), group(s, m, 3)
	if next, _ := utf8.DecodeRuneInString(s[m[1]:]); isWord(next) {
		return "", false
	}
	n := digits(number)
	least := 9 // "mobile 1200 1400", "sms 1204000" are measurements
	switch word {
	case "phone", "telephone", "tel", "cellphone", "msisdn", "fax", "whatsapp":
		least = 7
	case "call", "called", "calling", "caller", "dial", "dialed", "texted":
		if allDigits(number) {
			return "", false // "called 1760472000"
		}
	}
	if n < least || n > 15 || strings.Contains(number, "  ") {
		return "", false
	}
	return s[m[0]:m[2*3]] + Phone, true
}

var (
	phoneGroup = regexp.MustCompile(`\d+`)
	dateStart  = regexp.MustCompile(`^(?:19|20)\d{2}-\d{2}-\d{2}`)
	date       = regexp.MustCompile(`(?:19|20)\d{2}[\-.]\d{2}[\-.]\d{2}|\d{2}[\-.]\d{2}[\-.](?:19|20)\d{2}`)
)

// redactInternationalPhone takes the number after a plus sign, and stops where
// it ends: text such as "+14155550123 2026-10-14" is one candidate.
func redactInternationalPhone(s string, m []int) (string, bool) {
	if prev, _ := utf8.DecodeLastRuneInString(s[:m[0]]); isWord(prev) {
		return "", false // 1e+10, a+b
	}
	number := group(s, m, 1)
	n, end, groups := 0, 0, 0
	for _, g := range phoneGroup.FindAllStringIndex(number, -1) {
		size := g[1] - g[0]
		done := groups == 1 && n >= 10 || n == 11 && number[0] == '1'
		if done || n+size > 15 || groups > 0 && dateStart.MatchString(number[g[0]:]) {
			break
		}
		n, end, groups = n+size, g[1], groups+1
	}
	if end == 0 {
		return "", false
	}
	if next, _ := utf8.DecodeRuneInString(s[m[2]+end:]); isWord(next) {
		return "", false
	}
	switch {
	case groups == 1 && n < 10: // +12345678 bytes
		return "", false
	case groups == 2 && strings.Contains(number[:end], "."): // +1234.567890
		return "", false
	case n < 8:
		return "", false
	}
	return Phone + number[end:], true
}

// standsAlone reports whether s[i:j] is not part of a longer id, version or
// number.
func standsAlone(s string, i, j int) bool {
	prev, size := utf8.DecodeLastRuneInString(s[:i])
	if isWord(prev) || prev == '-' {
		return false
	}
	if prev == '.' || prev == ' ' || prev == ',' {
		p, _ := utf8.DecodeLastRuneInString(s[:i-size])
		if prev != ' ' && unicode.IsDigit(p) {
			return false
		}
	}
	next, size := utf8.DecodeRuneInString(s[j:])
	if isWord(next) {
		return false
	}
	if next == '-' || next == '.' || next == ':' {
		after, _ := utf8.DecodeRuneInString(s[j+size:])
		return !isWord(after)
	}
	return true
}

func isWord(r rune) bool {
	return r == '_' || r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func digits(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			n++
		}
	}
	return n
}

func allDigits(s string) bool { return s != "" && digits(s) == len(s) }

func hasDigit(s string) bool { return digits(s) > 0 }

func hasUpper(s string) bool { return strings.ToLower(s) != s }

func hasLower(s string) bool { return strings.ToUpper(s) != s }

func allHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if _, err := strconv.ParseUint(s[i:i+1], 16, 8); err != nil {
			return false
		}
	}
	return s != ""
}
