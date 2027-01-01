// Package redact removes credential shapes and personal paths from text that
// leaves the process: a bug report, a log line, an error string sent to
// telemetry.
//
// It is pattern-based, so it is a backstop, not a guarantee: it catches the
// shapes credentials are usually written in (URL userinfo, key=value pairs
// with a credential-named key, bearer and basic schemes, cookie headers,
// JWTs, presigned-URL signatures, driver DSNs, the key prefixes of the common
// providers, AWS secret access keys, Reliant claim links, long opaque runs)
// and home directories, which name the person. Text that must never leave the process must not be
// handed to anything that sends it, redacted or not.
//
// The credential patterns are the ones reliant redacts its agent bug reports
// with (reliant internal/telemetry), held here so forge, reliant and the
// control plane share one bar.
//
//forge:exclude-contract: a pure-function library over strings, stdlib only, with nothing to substitute
package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// Marker replaces a redacted credential.
	Marker = "[redacted]"
	// TruncatedMarker ends text Bounded cut.
	TruncatedMarker = " [truncated]"
)

// A pattern replaces every match of re with repl, or, when fn is set, with
// fn(groups): groups[0] is the whole match and groups[i] submatch i ("" when
// it did not participate). fn decides what a match becomes, including leaving
// it as it was, for the shapes a regular expression alone cannot tell apart
// (RE2 has no lookaround).
//
// need names what text must hold for re to match at all (see hintsOf); a
// pattern whose need is absent is not run. keep, consulted by ErrorText only,
// reports a match that is ordinary error text rather than a credential: after
// is the text that follows the match. The search then goes on from the last
// group: the value, which may be the next match's key, or an empty group at the
// end of a match that holds no other, so that it is not searched again.
type pattern struct {
	need hint
	re   *regexp.Regexp
	repl string
	fn   func(groups []string) string
	keep func(groups []string, after string) bool
}

// secretPatterns are the credential shapes Secrets removes, in order: an
// earlier pattern's replacement is never re-matched by a later one.
var secretPatterns = []pattern{
	// URL userinfo: postgres://user:password@host, redis://:password@host. The
	// password runs to the last '@' before the path, so one written unescaped
	// (p@ss) goes whole.
	{need: hintURL, re: regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^\s/@:]*:[^\s/]+@`), repl: "${1}" + Marker + "@"},
	// A go-sql-driver DSN, which has no scheme: user:password@tcp(host:3306)/db
	{need: hintDriverDSN, re: regexp.MustCompile(`([A-Za-z0-9_.\-]+:)[^\s"']+(@(?:tcp[46]?|unix)\()`), repl: "${1}" + Marker + "${2}"},
	// A PEM private key block, whole. It goes first so a JSON "private_key"
	// value is not cut at its first space. An unterminated block (truncated
	// evidence) is redacted to the end of the text.
	{need: hintPEM, re: regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|.*)`), repl: Marker},
	// A Reliant claim link, https://<app>/claim#rcl_<token>: the fragment is
	// the claim token, and whoever holds it takes the deploy over. The whole
	// fragment goes, whatever its shape.
	{need: hintClaim, re: regexp.MustCompile(`(?i)(/claim/?#)[^\s"'<>()\[\]…]+`), repl: "${1}" + Marker},
	// A Cookie or Set-Cookie header (curl -v, a HAR, `"cookie": "..."`, a
	// JSON header list `"set-cookie": ["..."]`): the value runs to the end of
	// the line or the closing quote, so every name=value pair of a Cookie
	// header goes, not just the first.
	{need: hintPair, re: regexp.MustCompile(`(?i)\b((?:set-)?cookie["']?[ \t]*:[ \t]*(?:\[[ \t]*["']|["']?))([^\r\n"']+)()`), repl: "${1}" + Marker,
		keep: func(g []string, _ string) bool { return !strings.Contains(g[2], "=") }},
	// curl --cookie 'a=b; c=d' / --cookie=a=b. --cookie-jar <file> is kept.
	{need: hintFlag, re: regexp.MustCompile(`(?i)(--cookie(?:=|[ \t]+))(?:"[^"]*"|'[^']*'|[^\s"'…]+)`), repl: "${1}" + Marker},
	// An AWS secret access key after its key name with only whitespace
	// between (a table row: `aws_secret_access_key   wJalr...`). The
	// key=value forms are the credential-named key rule's.
	{need: hintAWSName, re: regexp.MustCompile(`(?i)\b((?:aws_?)?secret_?(?:access_?)?key[ \t]+)([A-Za-z0-9/+]{40})([^A-Za-z0-9/+=]|$)`), fn: func(g []string) string { return g[1] + Marker + g[3] }},
	// --flag value / --flag=value for a credential-named flag.
	{need: hintFlag, re: regexp.MustCompile(`(?i)(--[A-Za-z0-9_-]*(?:password|passwd|secret|token|api[_-]?key|private[_-]?key|access[_-]?key)(?:[_-]?key)?)(=|[ \t]+)(["']?)[^\s"'&,;…-][^\s"'&,;…]*`), repl: "${1}${2}${3}" + Marker},
	// key=value / "key": "value" for credential-named keys, including an
	// Authorization header's scheme so the whole credential goes at once. The
	// keyword may sit inside an identifier (DATABASE_PASSWORD, MY_API_TOKEN,
	// STRIPE_SECRET_KEY, SESSION_COOKIE); the value runs to whitespace, so '/',
	// '+' and '=' stay in it. A JSON list of strings loses its first element.
	{need: hintPair, re: regexp.MustCompile(`(?i)([A-Za-z0-9_]*(?:authorization|password|passwd|secret|token|cookie|api[_-]?key|private[_-]?key|access[_-]?key|account[_-]?key|passphrase)[A-Za-z0-9_]*)(["']?\s*[:=]\s*(?:\[\s*["']|["']?))((?:bearer|basic|token)\s+)?([^\s"'&,;…]+)`), repl: "${1}${2}" + Marker, keep: proseAfterKey},
	// The signature of a presigned URL: S3's and GCS's X-…-Signature, Azure's sig.
	{need: hintSignature, re: regexp.MustCompile(`(?i)([?&](?:X-(?:Amz|Goog)-Signature|Signature|sig)=)[^\s"'&,;…]+`), repl: "${1}" + Marker},
	// A bare authorization scheme outside a key=value pair.
	{need: hintScheme, re: regexp.MustCompile(`(?i)\b(bearer|basic)\s+([A-Za-z0-9._~+/=\-]+)`), repl: "${1} " + Marker,
		keep: func(g []string, _ string) bool { return ordinaryWord(g[2]) }},
	// JWTs.
	{need: hintJWT, re: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]*`), repl: Marker},
	// Provider and platform key prefixes. rcl_ is a Reliant claim token,
	// base64url, so it may hold '-' and '_'.
	{need: hintPrefix, re: regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_\-]{8,}|sk-[A-Za-z0-9_\-]{16,}|(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{8,}|whsec_[A-Za-z0-9+/=]{16,}|npm_[A-Za-z0-9]{30,}|hf_[A-Za-z0-9]{30,}|SG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}|(?:rlat|dpat|rcl|gho|ghp|ghu|ghs|ghr|github_pat|glpat|xox[abeprs]|xapp)[_\-][A-Za-z0-9_\-]{10,}|AIza[0-9A-Za-z_\-]{20,}|ya29\.[0-9A-Za-z_\-]+|(?:AKIA|ASIA)[0-9A-Z]{16})`), repl: Marker},
	// A bare AWS secret access key (`aws configure get`, a credentials file
	// line without its key name): exactly 40 base64 characters, '/' and '+'
	// included, which the long-run rule below cannot take because it excludes
	// '/'. A random key holds an upper-case letter, a lower-case letter and a
	// digit all but always; requiring all three keeps paths and words of the
	// same length, and lower-case hex such as a git commit id, intact.
	{need: hintRun, re: regexp.MustCompile(`[A-Za-z0-9/+]+`), fn: func(g []string) string {
		if len(g[0]) == 40 && hasUpperLowerDigit(g[0]) {
			return Marker
		}
		return g[0]
	}},
	// Long opaque runs (digests, base64 blobs). '-', '/' and '.' are excluded
	// so UUIDs, paths and dotted names are not swallowed, and a git commit id
	// (exactly 40 lower-case hex) is kept: it names a commit, not a secret,
	// and a bug report without it cannot say which build failed.
	{need: hintRun, re: regexp.MustCompile(`(sha256:)?([A-Za-z0-9+=_]{40,})()`), fn: func(g []string) string {
		if isGitCommitID(g[2]) {
			return g[0]
		}
		return g[1] + Marker
	}, keep: func(g []string, _ string) bool {
		return isIdentifier(g[2]) || g[1] != "" && isLowerHex(g[2], 64)
	}},
}

// homePatterns are the home-directory prefixes HomeDirs replaces with "~".
var homePatterns = []pattern{
	{re: regexp.MustCompile(`(/home/|/Users/)[^/\s"':]+`), repl: "~"},
	{re: regexp.MustCompile(`(?i)\b[A-Z]:\\Users\\[^\\\s"':]+`), repl: "~"},
}

// Secrets replaces every credential shape in s with Marker.
func Secrets(s string) string {
	return apply(s, secretPatterns, false)
}

// ErrorText is Secrets for the text of an error, a panic or a log message: the
// same credential shapes, minus the matches that are how errors are written.
// Go wraps errors as "refresh token: dial tcp …" and drivers quote long
// constraint names, which Secrets, meant for text a person pastes, redacts.
// ErrorText keeps
//
//   - an ordinary word after a bare "token: ", "secret: " or "password: "
//     (letters only, or a status code; after "password: " only when more text
//     follows it), and after "bearer" or "basic";
//   - a number after a key that ends in "tokens" (max_tokens: 4096);
//   - "cookie: …" with no name=value pair in it;
//   - an identifier of 40 characters or more: letters, or snake_case;
//   - an image digest, sha256:<64 hex>.
//
// A password that is one ordinary word followed by more text is therefore
// missed in that form. Like Secrets it is a backstop, not a guarantee.
func ErrorText(s string) string {
	return apply(s, secretPatterns, true)
}

// HomeDirs replaces every home directory in s (/home/<user>, /Users/<user>,
// C:\Users\<user>) with "~", keeping the rest of each path, so text still
// says which file without saying whose.
func HomeDirs(s string) string {
	return apply(s, homePatterns, false)
}

// Text is Secrets and HomeDirs: what text bound for someone else's eyes
// needs.
func Text(s string) string {
	return HomeDirs(Secrets(s))
}

// Bounded is Text, cut to at most maxBytes UTF-8 bytes, including
// TruncatedMarker. Invalid UTF-8 is replaced before measuring; cuts never
// split a rune. A bound smaller than the marker retains only its ASCII
// prefix. maxBytes <= 0 means no bound. JSON escaping may expand the encoded
// representation; this bounds the decoded text, not the enclosing JSON.
func Bounded(s string, maxBytes int) string {
	s = Text(strings.ToValidUTF8(s, "\uFFFD"))
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(TruncatedMarker) {
		return TruncatedMarker[:maxBytes]
	}
	end := maxBytes - len(TruncatedMarker)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + TruncatedMarker
}

func apply(s string, patterns []pattern, errorText bool) string {
	hints := hintsOf(s)
	for _, p := range patterns {
		switch {
		case p.need&hints != p.need:
		case errorText && p.keep != nil:
			s = replaceUnlessKept(p, s)
		case p.fn != nil:
			s = replaceFunc(p.re, s, p.fn)
		default:
			s = p.re.ReplaceAllString(s, p.repl)
		}
	}
	return s
}

// replaceUnlessKept applies p to s, leaving the matches p.keep reports. After
// one it goes on from the last group, not from the end of the match: in "token:
// password: x" the kept value is the next match's key.
func replaceUnlessKept(p pattern, s string) string {
	var b strings.Builder
	last, from := 0, 0
	for from < len(s) {
		m := p.re.FindStringSubmatchIndex(s[from:])
		if m == nil {
			break
		}
		for i := range m {
			if m[i] >= 0 {
				m[i] += from
			}
		}
		groups := submatches(s, m)
		if p.keep(groups, s[m[1]:]) {
			from = max(m[len(m)-2], from+1)
			continue
		}
		b.WriteString(s[last:m[0]])
		if p.fn != nil {
			b.WriteString(p.fn(groups))
		} else {
			b.Write(p.re.ExpandString(nil, p.repl, s, m))
		}
		last, from = m[1], m[1]
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// replaceFunc is ReplaceAllStringFunc with the submatches handed to fn.
func replaceFunc(re *regexp.Regexp, s string, fn func(groups []string) string) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		b.WriteString(fn(submatches(s, m)))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// submatches are the groups of a match's index pairs; "" for one that did not
// participate.
func submatches(s string, m []int) []string {
	groups := make([]string, len(m)/2)
	for i := range groups {
		if m[2*i] >= 0 {
			groups[i] = s[m[2*i]:m[2*i+1]]
		}
	}
	return groups
}

func hasUpperLowerDigit(s string) bool {
	var upper, lower, digit bool
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= '0' && c <= '9':
			digit = true
		}
	}
	return upper && lower && digit
}

func isGitCommitID(s string) bool { return isLowerHex(s, 40) }

func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
