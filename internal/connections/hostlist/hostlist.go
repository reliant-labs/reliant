// Copyright (c) 2025 Reliant Labs

// Package hostlist defines which hosts a credential may be sent to.
//
// The grammar is deliberately small:
//
//   - A list holds exact host names, never patterns. Wildcards are refused.
//   - Entries are bare hosts: no scheme, path, query, userinfo or port.
//   - Requests may only use https on port 443 (an explicit ":443" is fine).
//   - IP addresses, single-label names, local and internal names, and public
//     suffixes on their own (com, co.uk, github.io) are refused.
//   - Internationalised names are stored and compared as ASCII (A-labels), so
//     a look-alike spelling is a different host and never matches unless it is
//     listed itself.
//
// [Normalize] validates a list when it is written and returns its canonical
// form. [Matches] compares a request URL against a canonical list and fails
// closed: anything that cannot be normalized never matches.
package hostlist

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

const (
	// MaxEntries is the largest list Normalize accepts.
	MaxEntries = 20

	maxHostLen  = 253
	maxLabelLen = 63

	allowedPort   = "443"
	allowedScheme = "https"
)

// Error reports the entry that was refused and the rule it broke. An entry is
// echoed (Entry, in its ASCII form) only for a name-policy refusal of a valid
// host: an IP address, localhost, .local, .internal, a metadata host or a
// public suffix. Anything else (wrong shape, odd characters, invalid IDNA, a
// single dotless label, a length limit) may be a pasted secret, so it is named
// by its 1-based position in the list (Index) and never quoted. Index is 0 for
// list-level rules.
type Error struct {
	Index int
	Entry string
	Rule  string
}

func (e *Error) Error() string {
	switch {
	case e.Entry != "":
		return fmt.Sprintf("allowed host %s: %s", quote(e.Entry), e.Rule)
	case e.Index > 0:
		return fmt.Sprintf("allowed host %d: %s", e.Index, e.Rule)
	}
	return "allowed hosts: " + e.Rule
}

func quote(s string) string {
	const max = 80
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "..."
	}
	return fmt.Sprintf("%q", s)
}

// violation is a refusal from normalizeHost. echo is the entry's ASCII form
// when it is safe to show, and empty otherwise.
type violation struct {
	rule string
	echo string
}

func (v *violation) Error() string { return v.rule }

func refuse(rule string) error { return &violation{rule: rule} }

func refuseHost(host, rule string) error { return &violation{rule: rule, echo: host} }

// Normalize validates in and returns its canonical form: lower-case ASCII
// (IDNA A-labels), without a trailing dot, de-duplicated and sorted. An empty
// list is valid; whether one is acceptable is the caller's decision.
func Normalize(in []string) ([]string, error) {
	if len(in) > MaxEntries {
		return nil, &Error{Rule: fmt.Sprintf("at most %d hosts are allowed, got %d", MaxEntries, len(in))}
	}
	out := make([]string, 0, len(in))
	for i, raw := range in {
		host, err := normalizeHost(strings.TrimSpace(raw))
		if err != nil {
			e := &Error{Index: i + 1, Rule: err.Error()}
			var v *violation
			if errors.As(err, &v) {
				e.Entry = v.echo
			}
			return nil, e
		}
		out = append(out, host)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Matches reports whether a request to u may carry a credential pinned to
// list, which must come from [Normalize]. It requires https, no userinfo,
// port 443 (or none) and a host equal to a list entry after the same
// normalization.
//
// The host of u must already be ASCII: request URLs and redirect Locations
// carry A-labels (xn--...), and a URL written with raw Unicode never matches,
// because different IDNA implementations can disagree about how to map it.
//
// Matches judges the URL only. A caller that sends a request must also make
// sure req.Host is empty or equal to the URL's host, because a CDN or proxy
// routes on the Host header, not on the address that was dialed.
func Matches(list []string, u *url.URL) bool {
	if u == nil || u.Scheme != allowedScheme || u.User != nil || u.Opaque != "" {
		return false
	}
	// An IP literal (or a zone) is never a listed name, and Hostname() would
	// strip the brackets and hide it from the checks below.
	if strings.Contains(u.Host, "[") {
		return false
	}
	if p := u.Port(); p != "" && p != allowedPort {
		return false
	}
	hostname := u.Hostname()
	if !isASCII(hostname) {
		return false
	}
	host, err := normalizeHost(hostname)
	if err != nil {
		return false
	}
	return slices.Contains(list, host)
}

// MatchesRequest is Matches for a request about to carry a credential: the
// URL must match, and req.Host, which the transport sends as the Host header
// instead of the URL's host when set, must be empty or name the same host.
// A CDN or proxy routes on that header, so a listed address with another
// site's Host header would deliver the credential to the other site.
func MatchesRequest(list []string, req *http.Request) bool {
	if req == nil || !Matches(list, req.URL) {
		return false
	}
	return req.Host == "" || strings.EqualFold(req.Host, req.URL.Host)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// normalizeHost canonicalizes one bare host or returns the violation. IDNA
// runs on the input as given and lower-casing happens afterwards on the ASCII
// result: Go's ToLower and IDNA's mapping disagree for some characters
// (U+0130), and the transport uses IDNA.
func normalizeHost(s string) (string, error) {
	if s == "" {
		return "", refuse("empty entry")
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", refuse("whitespace, control and invisible characters are not allowed")
		}
	}
	if err := checkShape(s); err != nil {
		return "", err
	}

	ascii, err := idna.Lookup.ToASCII(s)
	if err != nil {
		return "", refuse("not a valid host name")
	}
	ascii = strings.TrimSuffix(strings.ToLower(ascii), ".")
	// An A-label must itself be a valid IDNA host, or it could never match a
	// request URL that carries it (some mappings produce labels IDNA then
	// rejects, such as a right-to-left letter mixed with Latin ones).
	if again, err := idna.Lookup.ToASCII(ascii); err != nil || strings.ToLower(again) != ascii {
		return "", refuse("not a valid host name")
	}
	if err := checkDNS(ascii); err != nil {
		return "", err
	}
	if isIPLike(ascii) {
		return "", refuseHost(ascii, "IP addresses are not allowed; use a DNS name")
	}
	if err := checkName(ascii); err != nil {
		return "", err
	}
	return ascii, nil
}

// checkShape refuses everything that is not a bare host name, before any
// mapping can reinterpret it.
func checkShape(s string) error {
	switch {
	case strings.Contains(s, "://"):
		return refuse("a scheme is not allowed; list bare host names")
	case strings.Contains(s, "@"):
		return refuse("userinfo (@) is not allowed")
	case strings.ContainsAny(s, "/\\"):
		return refuse("a path is not allowed; list bare host names")
	case strings.Contains(s, "?"):
		return refuse("a query is not allowed")
	case strings.Contains(s, "#"):
		return refuse("a fragment is not allowed")
	case strings.Contains(s, "*"):
		return refuse("wildcards are not allowed; list each host")
	case strings.ContainsAny(s, "[]") || strings.Count(s, ":") > 1:
		return refuse("IP addresses are not allowed; use a DNS name")
	case strings.Contains(s, "%"):
		return refuse("percent-encoding is not allowed")
	case strings.Contains(s, ":"):
		return refuse("a port or scheme is not allowed; only port 443 is used")
	}
	return nil
}

// checkDNS verifies the ASCII form is a plain LDH host within DNS limits.
func checkDNS(host string) error {
	labels := strings.Split(host, ".")
	for _, label := range labels {
		switch {
		case label == "":
			return refuse("empty label")
		case label[0] == '-' || label[len(label)-1] == '-':
			return refuse("a label cannot start or end with a hyphen")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return refuse("only letters, digits, hyphens and dots are allowed")
			}
		}
	}
	if len(host) > maxHostLen {
		return refuse(fmt.Sprintf("host is longer than %d characters", maxHostLen))
	}
	for _, label := range labels {
		if len(label) > maxLabelLen {
			return refuse(fmt.Sprintf("label is longer than %d characters", maxLabelLen))
		}
	}
	return nil
}

func checkName(host string) error {
	switch {
	case host == "localhost" || strings.HasSuffix(host, ".localhost"):
		return refuseHost(host, "localhost names are not allowed")
	case !strings.Contains(host, "."):
		return refuse("single-label host names are not allowed")
	case strings.HasSuffix(host, ".local"):
		return refuseHost(host, "*.local names are not allowed")
	case host == "metadata.google.internal":
		return refuseHost(host, "cloud metadata hosts are not allowed")
	case strings.HasSuffix(host, ".internal"):
		return refuseHost(host, "*.internal names are not allowed")
	}
	if suffix, _ := publicsuffix.PublicSuffix(host); suffix == host {
		return refuseHost(host, "a public suffix on its own is not allowed; list a host under it")
	}
	return nil
}

// isIPLike reports names a resolver or HTTP client could read as an address:
// anything net.ParseIP accepts, plus shorthand, decimal, octal and hex IPv4
// spellings, which all end in a numeric label.
func isIPLike(host string) bool {
	if parsesAsAddr(host) {
		return true
	}
	last := host[strings.LastIndexByte(host, '.')+1:]
	if last == "" {
		return false
	}
	if rest, ok := strings.CutPrefix(last, "0x"); ok {
		return strings.Trim(rest, "0123456789abcdef") == ""
	}
	return strings.Trim(last, "0123456789") == ""
}

func parsesAsAddr(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}
