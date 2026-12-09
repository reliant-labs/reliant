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
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"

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
// a host name, not a secret, so it is safe to show. Entry is empty for
// list-level rules.
type Error struct {
	Entry string
	Rule  string
}

func (e *Error) Error() string {
	if e.Entry == "" {
		return "allowed hosts: " + e.Rule
	}
	return fmt.Sprintf("allowed host %s: %s", quote(e.Entry), e.Rule)
}

func quote(s string) string {
	const max = 80
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "..."
	}
	return fmt.Sprintf("%q", s)
}

// Normalize validates in and returns its canonical form: lower-case ASCII
// (IDNA A-labels), without a trailing dot, de-duplicated and sorted. An empty
// list is valid; whether one is acceptable is the caller's decision.
func Normalize(in []string) ([]string, error) {
	if len(in) > MaxEntries {
		return nil, &Error{Rule: fmt.Sprintf("at most %d hosts are allowed, got %d", MaxEntries, len(in))}
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		host, err := normalizeHost(strings.TrimSpace(raw))
		if err != nil {
			return nil, &Error{Entry: raw, Rule: err.Error()}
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
func Matches(list []string, u *url.URL) bool {
	if u == nil || u.Scheme != allowedScheme || u.User != nil || u.Opaque != "" {
		return false
	}
	if p := u.Port(); p != "" && p != allowedPort {
		return false
	}
	host, err := normalizeHost(u.Hostname())
	if err != nil {
		return false
	}
	return slices.Contains(list, host)
}

// normalizeHost canonicalizes one bare host or returns the rule it breaks.
func normalizeHost(s string) (string, error) {
	if s == "" {
		return "", ruleErr("empty entry")
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", ruleErr("whitespace, control and invisible characters are not allowed")
		}
	}
	if err := checkShape(s); err != nil {
		return "", err
	}

	s = strings.ToLower(s)
	s = strings.TrimSuffix(s, ".")
	ascii, err := idna.Lookup.ToASCII(s)
	if err != nil {
		return "", ruleErr("not a valid host name: " + err.Error())
	}
	if err := checkDNS(ascii); err != nil {
		return "", err
	}
	if isIPLike(ascii) {
		return "", ruleErr("IP addresses are not allowed; use a DNS name")
	}
	return ascii, checkName(ascii)
}

// checkShape refuses everything that is not a bare host name, before any
// mapping can reinterpret it.
func checkShape(s string) error {
	switch {
	case strings.Contains(s, "://"):
		return ruleErr("a scheme is not allowed; list bare host names")
	case strings.Contains(s, "@"):
		return ruleErr("userinfo (@) is not allowed")
	case strings.ContainsAny(s, "/\\"):
		return ruleErr("a path is not allowed; list bare host names")
	case strings.Contains(s, "?"):
		return ruleErr("a query is not allowed")
	case strings.Contains(s, "#"):
		return ruleErr("a fragment is not allowed")
	case strings.Contains(s, "*"):
		return ruleErr("wildcards are not allowed; list each host")
	case strings.ContainsAny(s, "[]") || strings.Count(s, ":") > 1 || parsesAsAddr(s):
		return ruleErr("IP addresses are not allowed; use a DNS name")
	case strings.Contains(s, "%"):
		return ruleErr("percent-encoding is not allowed")
	case strings.Contains(s, ":"):
		return ruleErr("a port or scheme is not allowed; only port 443 is used")
	}
	return nil
}

// checkDNS verifies the ASCII form is a plain LDH host within DNS limits.
func checkDNS(host string) error {
	if len(host) > maxHostLen {
		return ruleErr(fmt.Sprintf("host is longer than %d characters", maxHostLen))
	}
	for _, label := range strings.Split(host, ".") {
		switch {
		case label == "":
			return ruleErr("empty label")
		case len(label) > maxLabelLen:
			return ruleErr(fmt.Sprintf("label is longer than %d characters", maxLabelLen))
		case label[0] == '-' || label[len(label)-1] == '-':
			return ruleErr("a label cannot start or end with a hyphen")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return ruleErr("only letters, digits, hyphens and dots are allowed")
			}
		}
	}
	return nil
}

func checkName(host string) error {
	switch {
	case host == "localhost" || strings.HasSuffix(host, ".localhost"):
		return ruleErr("localhost names are not allowed")
	case !strings.Contains(host, "."):
		return ruleErr("single-label host names are not allowed")
	case strings.HasSuffix(host, ".local"):
		return ruleErr("*.local names are not allowed")
	case host == "metadata.google.internal":
		return ruleErr("cloud metadata hosts are not allowed")
	case strings.HasSuffix(host, ".internal"):
		return ruleErr("*.internal names are not allowed")
	}
	if suffix, _ := publicsuffix.PublicSuffix(host); suffix == host {
		return ruleErr("a public suffix on its own is not allowed; list a host under it")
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

func ruleErr(s string) error { return errors.New(s) }
