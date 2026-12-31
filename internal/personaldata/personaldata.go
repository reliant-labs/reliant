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
// takes any 40 characters (a sha256 digest, a Go test name), its key rule takes
// `token: refused`, and its flag rule `--token is required`. The shapes that
// package knows are all here, and the tests hold the two together.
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
func Redact(s string) string { return apply(s, nil, credentialRules, personalRules) }

// RedactAdded is Redact over a revision of base: what lies wholly in lines base
// already has is kept, so a document keeps its own contacts and examples. The
// revision is read whole, so a value over several lines (a private key) is
// found even where some of those lines are in base.
func RedactAdded(s, base string) string {
	known := map[string]bool{}
	for line := range strings.SplitSeq(base, "\n") {
		known[strings.TrimSuffix(line, "\r")] = true
	}
	return apply(s, known, credentialRules, personalRules)
}

// RedactCredentials is Redact for credentials only: email addresses, IP
// addresses and phone numbers are kept.
func RedactCredentials(s string) string { return apply(s, nil, credentialRules) }

func apply(s string, known map[string]bool, sets ...[]rule) string {
	for _, rules := range sets {
		for _, r := range rules {
			s = r.apply(s, known)
		}
	}
	return s
}

// Value is Redact over a decoded JSON-like value: every string in it, map keys
// included, at any depth. Under a key that names a credential (password,
// api_key) or a phone number, every string and number at any depth is replaced
// whole, because the key says what the value's shape may not. So is the value
// beside such a name in a header pair or an argument list. Other values are
// returned as they are, and v itself is not modified.
func Value(v any) any { return value(v, named{}) }

// named is what the key a value stands under says about it: the placeholder it
// calls for, "" for none.
type named struct{ name, placeholder string }

func nameOf(name string) named {
	switch {
	case credentialKey.MatchString(name):
		return named{name, Credential}
	case phoneKey.MatchString(name):
		return named{name, Phone}
	}
	return named{}
}

// keeps reports whether v says there is no such value, or counts them.
func (n named) keeps(v string) bool {
	if n.placeholder == Phone && strings.HasSuffix(strings.ToLower(n.name), "s") && digits(v) < 7 {
		return true
	}
	return v == "" || notASecret(v) || isCount(n.name, v)
}

func value(v any, under named) any {
	switch v := v.(type) {
	case string:
		if under.placeholder == "" || under.keeps(v) {
			return Redact(v)
		}
		return under.placeholder
	case []byte:
		return []byte(value(string(v), under).(string))
	case int, int64, uint64, float64:
		if under.placeholder == "" || under.keeps(fmt.Sprint(v)) {
			return v
		}
		return under.placeholder
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			if under.placeholder == "" && isArgument(v, i) {
				out[i] = value(item, named{"", Credential})
			} else {
				out[i] = value(item, under)
			}
		}
		return out
	case map[string]any:
		return mapValue(v, under)
	default:
		return v
	}
}

// isArgument reports whether list[i] is a credential the item before it names:
// a flag's value in an argument list, a header's in a [name, value] pair.
func isArgument(list []any, i int) bool {
	if i == 0 {
		return false
	}
	name, _ := list[i-1].(string)
	v, ok := list[i].(string)
	switch {
	case !ok:
		return false
	case credentialFlag.MatchString(name):
		return !keepsFlagValue(name, v)
	case len(list) == 2 && credentialPair.MatchString(name):
		return !headerName.MatchString(v)
	case commandFlagStart.MatchString(name):
		var command strings.Builder
		for _, item := range list[max(0, i-20):i] {
			if s, ok := item.(string); ok {
				command.WriteString(s + " ")
			}
		}
		return !strings.HasSuffix(Redact(command.String()+v), " "+v)
	}
	return false
}

func mapValue(m map[string]any, under named) map[string]any {
	keys := make([]string, 0, len(m))
	var pair named // {"name": "Authorization", "value": ...}
	for k, v := range m {
		keys = append(keys, k)
		if name, ok := v.(string); ok && pairName.MatchString(k) && credentialKey.MatchString(name) {
			pair = named{"", Credential}
		}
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
		inner := under
		if inner.placeholder == "" {
			inner = nameOf(k)
		}
		if inner.placeholder == "" && pairValue.MatchString(k) {
			inner = pair
		}
		out[name] = value(m[k], inner)
	}
	return out
}

// A rule finds candidates with re and decides each one in repl, which gets the
// whole text and the match's submatch indexes and returns the replacement of
// the whole match, or ok false to leave it. RE2 has no lookaround, so what must
// stand beside a match is checked there; repl may move m[0] and m[1] to take
// more or less than re matched.
//
// needs are strings one of which every match holds. Text with none of them
// skips the pattern, which is most text and most of the cost. Empty: always run.
type rule struct {
	needs []string
	re    *regexp.Regexp
	repl  func(s string, m []int) (string, bool)
}

// apply replaces the rule's matches in s, but not one wholly in known lines.
func (r rule) apply(s string, known map[string]bool) string {
	if len(r.needs) > 0 && !slices.ContainsFunc(r.needs, func(n string) bool { return strings.Contains(s, n) }) {
		return s
	}
	matches := r.re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	lines := indexLines(s, known)
	var b strings.Builder
	last := 0
	for _, m := range matches {
		if m[0] < last {
			continue // inside what an earlier match took
		}
		out, ok := r.repl(s, m)
		if !ok || !lines.addedIn(s, m) {
			continue
		}
		m[0] = max(m[0], last)
		b.WriteString(s[last:m[0]])
		b.WriteString(out)
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// lineIndex is where each line of a text starts and whether it is a known one.
// It is empty when there are none.
type lineIndex struct {
	start []int
	known []bool
}

func indexLines(s string, known map[string]bool) lineIndex {
	var x lineIndex
	if len(known) == 0 {
		return x
	}
	at := 0
	for line := range strings.SplitSeq(s, "\n") {
		x.start = append(x.start, at)
		x.known = append(x.known, known[strings.TrimSuffix(line, "\r")])
		at += len(line) + 1
	}
	return x
}

// addedIn reports whether the match holds a line that is not known. A private
// key with no end runs on to the end of the text, so it is cut back to where
// the known text resumes.
func (x lineIndex) addedIn(s string, m []int) bool {
	if len(x.start) == 0 {
		return true
	}
	line := func(at int) int {
		i, found := slices.BinarySearch(x.start, at)
		if !found {
			i--
		}
		return i
	}
	first, last := line(m[0]), line(max(m[0], m[1]-1))
	added := slices.Index(x.known[first:last+1], false)
	if added < 0 {
		return false
	}
	if match := s[m[0]:m[1]]; strings.HasPrefix(match, "-----BEGIN ") && !strings.HasSuffix(match, "-----") {
		for i := first + added + 1; i <= last; i++ {
			if x.known[i] && strings.TrimSpace(s[x.start[i]:min(len(s), x.start[i]+80)]) != "" {
				m[1] = x.start[i] - 1
				break
			}
		}
	}
	return true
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

var (
	phoneKey  = regexp.MustCompile(`(?i)(?:^|[_.-])(?:phone|telephone|tel|mobile|msisdn|fax)(?:[_-]?(?:number|no|num))?s?$|phone(?:number)?s?$`)
	pairName  = regexp.MustCompile(`(?i)^(?:name|key|header|field)$`)
	pairValue = regexp.MustCompile(`(?i)^values?$`)
)

// personalRules run after credentialRules, because a password may hold an '@'
// and a connection string a host: addresses, then numbers.
var personalRules = []rule{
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

func isAlnum(c byte) bool { return isDigit(c) || c|0x20 >= 'a' && c|0x20 <= 'z' }

func hasLetter(s string) bool { return hasUpper(s) || hasLower(s) }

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
