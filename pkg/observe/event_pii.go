package observe

import (
	"context"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// The product-event PII guard. A property is a tag: an enum, a boolean, a
// count or a bucket, never free text. Track (and the CLI emitter, cliev)
// drop a property whose value looks like personal data or a credential
// before the record is written, and warn once per property key, naming the
// key and never the value. The patterns match the gateway's browser scrub
// (control-plane deploy/kcl/lib/observability/gateway.k,
// _BROWSER_SECRET_PATTERNS) plus emails and IP addresses; `forge lint`'s
// forgeconv-product-event-pii rule catches the property names that invite
// them (email, name, ip, url, path, token) at review time.
// Email addresses, including local parts ending in slash or punctuation and
// domains in any script. Bare handles (@name) have no local part.
var piiEmailPattern = regexp.MustCompile(`[^\s@<>()"',;:][<>()"',;:]*@(?:[\p{L}\p{M}\p{N}-]+\.)+(?:xn--|\p{L}[\p{L}\p{M}])`)

var piiPatterns = []*regexp.Regexp{
	// IPv4 addresses (IPv6 is checked with net.ParseIP below).
	regexp.MustCompile(`\b(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}\b`),
	// URL userinfo: postgres://user:password@host.
	regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s/@:]+:[^\s/@]+@`),
	// Credential-named key=value pairs.
	regexp.MustCompile(`(?i)\b(?:authorization|x-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|secret|password|passwd|token)["']?\s*[:=]`),
	// A bare authorization scheme.
	regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`),
	// JWTs.
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]*`),
	// Provider and platform key prefixes.
	regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{16,}|sk_(?:live|test)_[A-Za-z0-9]{8,}|(?:rlat|dpat|gho|ghp|ghu|ghs|ghr|github_pat|glpat|xox[abprs])[_-][A-Za-z0-9_-]{10,}|AIza[0-9A-Za-z_-]{20,}|ya29\.[0-9A-Za-z_-]+|AKIA[0-9A-Z]{16})`),
}

// Long opaque runs (digests, base64 blobs). '-', '/' and '.' are
// excluded so UUIDs, versions and dotted names survive.
var piiOpaqueRun = regexp.MustCompile(`[A-Za-z0-9+=_]{40,}`)

// LooksLikePII reports whether a product-event property value looks like
// personal data or a credential: an email, an IP address, a JWT, a bearer
// token, a provider key, URL userinfo, a credential key=value pair or a long
// opaque run. Track and cliev drop such values; an emitter of another kind
// can call it to apply the same rule.
func LooksLikePII(v string) bool { return looksLikePII(v) }

func looksLikePII(v string) bool {
	return LooksLikePIIExceptOpaqueRun(v) || piiOpaqueRun.MatchString(v)
}

// LooksLikePIIExceptOpaqueRun applies all LooksLikePII checks except the
// long-opaque-run heuristic. Readers of recorder-generated shapes and enum
// names can exempt those values from that heuristic without trusting their
// contents to be free of personal data or credentials.
func LooksLikePIIExceptOpaqueRun(v string) bool {
	if v == "" {
		return false
	}
	if strings.Contains(v, ":") && net.ParseIP(strings.Trim(v, "[]")) != nil {
		return true
	}
	var in urlToken
	for _, match := range piiEmailPattern.FindAllStringIndex(v, -1) {
		if !strings.HasPrefix(v[match[0]:], "/@") {
			return true
		}
		if match[0] >= in.end {
			in = urlTokenAt(v, match[0])
		}
		if match[0] < in.pathStart || match[0] >= in.pathEnd {
			return true
		}
	}
	for _, re := range piiPatterns {
		if re.MatchString(v) {
			return true
		}
	}
	return false
}

// urlToken is a run of text without spaces: where it ends in the value, and
// where the path of the HTTP URL it is lies. The path is empty for anything else.
type urlToken struct{ end, pathStart, pathEnd int }

// urlTokenAt reads the token around at. Only a slash immediately before @ in
// an actual HTTP URL path denotes a handle; a slash in an email local part, URL
// query or userinfo is not exempt. A token is parsed once however many handles it
// has: once per handle took seconds on a long value.
func urlTokenAt(v string, at int) urlToken {
	start := strings.LastIndexFunc(v[:at], unicode.IsSpace) + 1
	t := urlToken{end: len(v)}
	if n := strings.IndexFunc(v[at:], unicode.IsSpace); n >= 0 {
		t.end = at + n
	}
	token := v[start:t.end]
	u, err := url.Parse(token)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return t
	}
	// Keep boundaries in the original token's byte coordinates: parsing and
	// escaping can change the lengths of Unicode paths and escaped hosts.
	authorityStart := len(u.Scheme) + len("://")
	pathOffset := strings.IndexAny(token[authorityStart:], "/?#")
	if pathOffset < 0 || token[authorityStart+pathOffset] != '/' {
		return t
	}
	pathStart := authorityStart + pathOffset
	pathEnd := len(token)
	if end := strings.IndexAny(token[pathStart:], "?#"); end >= 0 {
		pathEnd = pathStart + end
	}
	t.pathStart, t.pathEnd = start+pathStart, start+pathEnd
	return t
}

// piiWarned holds the property keys already warned about, so a caller that
// sends PII on every event logs once per key per process.
var piiWarned sync.Map

func warnPIIDropped(ctx context.Context, event, key string) {
	if _, seen := piiWarned.LoadOrStore(key, struct{}{}); seen {
		return
	}
	FromContext(ctx).WarnContext(ctx, "product event property dropped: the value looks like personal data or a credential; tags are enums, booleans, counts or buckets",
		slog.String("event", event), slog.String("property", key))
}
