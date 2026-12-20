package release

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Access protection: the platform's gate in front of a hosted workload's or
// frontend's URL (KCL forge.Protection on its forge.OnHosted binding). The
// render resolves each binding's gate — what it declares, else the preview
// default — and the shape records every protected one, so the control plane
// reads who may load an env's URLs from the release it serves.

// The modes a gate admits a visitor by. Any one suffices.
const (
	// ProtectionOrgMembers admits a visitor signed in to the platform as a
	// member of the org that owns the env.
	ProtectionOrgMembers = "org_members"
	// ProtectionBypassToken admits a request carrying a bypass token minted
	// for the env (CI, end-to-end tests, webhooks, probes).
	ProtectionBypassToken = "bypass_token"
	// ProtectionPassword admits a visitor who knows the env's shared
	// password, read from its secret store ([ShapeProtection.PasswordSecret]).
	ProtectionPassword = "password"
)

// ProtectionModes is every mode, in the order they are documented.
var ProtectionModes = []string{ProtectionOrgMembers, ProtectionBypassToken, ProtectionPassword}

// Where a [ShapeProtection] came from.
const (
	// ProtectionSourceDeclared is a gate the binding declares
	// (forge.OnHosted.protection).
	ProtectionSourceDeclared = "declared"
	// ProtectionSourcePreviewDefault is the gate an undeclared binding of a
	// preview instance (Shape.Preview) gets: org members and bypass tokens.
	ProtectionSourcePreviewDefault = "preview_default"
)

// MaxProtectionSessionHours bounds how long a visitor stays admitted after
// passing a gate: 30 days.
const MaxProtectionSessionHours = 720

// ShapeProtection is the gate in front of one hosted workload's or frontend's
// platform URL. An env records one per PROTECTED binding; a binding with no
// entry is public, which is what every binding was before the field existed.
//
// The gate is the platform's and sits in front of the app: it never reads,
// consumes or replaces the app's own sign-in.
type ShapeProtection struct {
	// Target is the hosted frontend's or workload's name.
	Target string `json:"target"`
	// Modes are the alternatives that admit a visitor ([ProtectionModes]),
	// sorted. Never empty: an empty declaration is public and has no entry.
	Modes []string `json:"modes"`
	// PasswordSecret names the value in the env's secret store that holds
	// the shared password. Set exactly when Modes includes
	// [ProtectionPassword]. A name, never a value.
	PasswordSecret string `json:"password_secret,omitempty"`
	// ExemptPaths are path prefixes served without the gate (a webhook
	// receiver, /.well-known), sorted. Never "/".
	ExemptPaths []string `json:"exempt_paths,omitempty"`
	// SessionHours is how long a visitor stays admitted after passing the
	// gate, 1..[MaxProtectionSessionHours].
	SessionHours int `json:"session_hours"`
	// Source is [ProtectionSourceDeclared] or [ProtectionSourcePreviewDefault].
	Source string `json:"source"`
}

// canonicalProtection sorts the entries by target and each entry's lists, so
// two producers that list the same gates hash the same. A copy: in is not
// modified.
func canonicalProtection(in []ShapeProtection) []ShapeProtection {
	if len(in) == 0 {
		return nil
	}
	out := make([]ShapeProtection, len(in))
	for i, p := range in {
		p.Modes = sortedStrings(p.Modes)
		p.ExemptPaths = sortedStrings(p.ExemptPaths)
		if len(p.ExemptPaths) == 0 {
			p.ExemptPaths = nil
		}
		out[i] = p
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Target < out[j].Target })
	return out
}

func validateProtection(in []ShapeProtection) error {
	seen := map[string]bool{}
	for _, p := range in {
		if !targetNameRE.MatchString(p.Target) {
			return fmt.Errorf("%w: shape protection target %q is not a workload or frontend name", ErrInvalid, p.Target)
		}
		if seen[p.Target] {
			return fmt.Errorf("%w: shape protection names %q twice", ErrInvalid, p.Target)
		}
		seen[p.Target] = true
		if len(p.Modes) == 0 {
			return fmt.Errorf("%w: shape protection %q has no modes (a public binding has no entry)", ErrInvalid, p.Target)
		}
		modes := map[string]bool{}
		for _, m := range p.Modes {
			if !slices.Contains(ProtectionModes, m) {
				return fmt.Errorf("%w: shape protection %q: mode %q (expected one of %s)", ErrInvalid, p.Target, m, strings.Join(ProtectionModes, ", "))
			}
			if modes[m] {
				return fmt.Errorf("%w: shape protection %q lists mode %q twice", ErrInvalid, p.Target, m)
			}
			modes[m] = true
		}
		if modes[ProtectionPassword] != (p.PasswordSecret != "") {
			return fmt.Errorf("%w: shape protection %q: password_secret is set exactly when modes includes %q", ErrInvalid, p.Target, ProtectionPassword)
		}
		for _, path := range p.ExemptPaths {
			if !strings.HasPrefix(path, "/") || path == "/" {
				return fmt.Errorf("%w: shape protection %q: exempt path %q must start with / and not be / itself", ErrInvalid, p.Target, path)
			}
		}
		if p.SessionHours < 1 || p.SessionHours > MaxProtectionSessionHours {
			return fmt.Errorf("%w: shape protection %q: session_hours %d must be 1..%d", ErrInvalid, p.Target, p.SessionHours, MaxProtectionSessionHours)
		}
		if p.Source != ProtectionSourceDeclared && p.Source != ProtectionSourcePreviewDefault {
			return fmt.Errorf("%w: shape protection %q: source %q (expected %q or %q)", ErrInvalid, p.Target, p.Source, ProtectionSourceDeclared, ProtectionSourcePreviewDefault)
		}
	}
	return nil
}
