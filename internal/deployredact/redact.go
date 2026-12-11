// Package deployredact removes secrets from text forge persists or uploads
// about a deploy: a deploy log, a deploy record, the output and --json
// document a deploy attempt sends to the control plane.
//
// WHY NOT pkg/redact.Secrets. That is the bar for a bug report, and it
// replaces every long opaque run (digests, base64) as well: run over a deploy
// log it would erase the image, bundle and release digests the record exists
// to keep. This package removes the secrets a deploy actually prints, and
// nothing else.
//
// WHY ONE PASS, AT THE SINK. A claimable deploy prints its one-time claim link
// (https://<app>/claim#rcl_<token>, a password in all but name) for the person
// at the terminal, and the same output was teed into the attempt record the
// control plane stores. Redacting where each secret is printed would miss the
// next print site; redacting where text leaves the process (Text) catches all
// of them. The terminal, and the --json document on stdout, still show the
// link: they are where the user is meant to read it.
//
// It finds secrets two ways: by shape (claim links and tokens, bearer
// credentials, FORGE_CONTROL_PLANE_TOKEN=…), and by value (Secret registers a
// value this process holds, such as the claimable deploy's access token, and
// FORGE_CONTROL_PLANE_TOKEN's value is always looked for).
//
//forge:exclude-contract: a process-wide text filter (Text, Secret) with no state to substitute; tests call it directly
package deployredact

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Placeholders the redacted text carries, so a reader knows something was
// there and what kind.
const (
	// ClaimLink replaces a whole claim link.
	ClaimLink = "https://…/claim#<redacted>"
	// Redacted replaces any other secret value.
	Redacted = "<redacted>"
)

// ControlPlaneTokenEnv is the variable forge reads a control-plane token
// from; its value is never written anywhere.
const ControlPlaneTokenEnv = "FORGE_CONTROL_PLANE_TOKEN"

// minSecret is the shortest registered value Text replaces: a shorter one
// would match ordinary words.
const minSecret = 8

var (
	// claimLinkRe is a claim link: any URL whose fragment is a claim token.
	claimLinkRe = regexp.MustCompile(`(?:https?://[^\s"'<>\\]*)?/claim#rcl_[A-Za-z0-9_-]+`)
	// claimTokenRe is a claim token on its own (rcl_ + base64url, 256 bits).
	claimTokenRe = regexp.MustCompile(`\brcl_[A-Za-z0-9_-]{16,}`)
	// bearerRe is a bearer credential, as a header value or in prose.
	bearerRe = regexp.MustCompile(`(?i)\b(bearer)(\s+)[A-Za-z0-9._~+/=-]{8,}`)
	// tokenEnvRe is an assignment of the control-plane token variable.
	tokenEnvRe = regexp.MustCompile(ControlPlaneTokenEnv + `(\s*[=:]\s*)["']?[^\s"']+["']?`)
)

var (
	mu      sync.RWMutex
	secrets = map[string]bool{}
)

// Secret registers value as a secret this process holds: Text replaces it
// wherever it appears. Values shorter than 8 bytes are ignored.
func Secret(value string) {
	value = strings.TrimSpace(value)
	if len(value) < minSecret {
		return
	}
	mu.Lock()
	secrets[value] = true
	mu.Unlock()
}

// Text is s with every secret forge knows of replaced.
func Text(s string) string {
	if s == "" {
		return s
	}
	s = claimLinkRe.ReplaceAllString(s, ClaimLink)
	s = claimTokenRe.ReplaceAllString(s, "rcl_"+Redacted)
	s = bearerRe.ReplaceAllString(s, "${1}${2}"+Redacted)
	s = tokenEnvRe.ReplaceAllString(s, ControlPlaneTokenEnv+"${1}"+Redacted)
	for _, v := range values() {
		s = strings.ReplaceAll(s, v, Redacted)
	}
	return s
}

// values is every registered secret plus the control-plane token's current
// value, longest first, so a secret that contains another is replaced whole.
func values() []string {
	mu.RLock()
	out := make([]string, 0, len(secrets)+1)
	for v := range secrets {
		out = append(out, v)
	}
	mu.RUnlock()
	if v := strings.TrimSpace(os.Getenv(ControlPlaneTokenEnv)); len(v) >= minSecret {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}
