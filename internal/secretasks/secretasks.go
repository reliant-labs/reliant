// Copyright (c) 2025 Reliant Labs

// Package secretasks reads what a workflow asks for when it does not have a
// secret it declares: a workflow's `secrets:` entry may carry `mint:` (the
// control plane mints a control-plane access token into the secret and
// rotates it) or `request:` (an owner or admin lets the workflow use the
// secret, and for kind provide types its value). Each becomes one control-plane
// credential request (internal/secretrequests) once a person approves the
// workflow, enables it, or a run of it is refused the secret.
//
// It is the one reading of those blocks: validation reports what Of refuses,
// the authoring card shows what Of returns, and filing sends it. A
// declaration without either block asks for nothing, exactly as before.
//
//forge:exclude-contract: pure helpers shared by validation, the workflow tools and the request filers
package secretasks

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// The kinds of ask: control-plane's credential request kinds, lower case.
const (
	KindGrant   = "grant"
	KindProvide = "provide"
	KindMint    = "mint"
)

const (
	// MaxReason bounds a reason (control-plane's limit).
	MaxReason = 1000
	// MaxScopes bounds a minted token's scopes (control-plane's limit).
	MaxScopes = 64
	// MaxTTLDays bounds a minted token's lifetime (control-plane's limit).
	MaxTTLDays = 90
	// DefaultTTLDays is a minted token's lifetime when none is written.
	DefaultTTLDays = 30
)

// Ask is one secret a workflow asks for, normalized: hosts in hostlist's
// canonical form, scopes sorted, the TTL defaulted.
type Ask struct {
	// Name is the secret's name; Environment where it lives ("project/name"
	// or an environment id), always literal.
	Name        string
	Environment string
	Kind        string
	// Scopes and TTLDays are a mint's; empty and 0 otherwise.
	Scopes  []string
	TTLDays uint32
	// Hosts are where the secret may be sent, 1 to hostlist.MaxEntries.
	Hosts  []string
	Reason string
}

// Error is a refused declaration: Field names the part, relative to the
// secret's entry ("mint.access_token.scopes"), and Reason says why, never
// echoing a value that could be a credential.
type Error struct {
	Field  string
	Reason string
}

func (e *Error) Error() string { return e.Field + ": " + e.Reason }

func refuse(field, format string, args ...any) error {
	return &Error{Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Of is what name's declaration asks for, or nil when it carries neither
// mint: nor request:.
func Of(name string, d *reliantv1.SecretDeclaration) (*Ask, error) {
	mint, req := d.GetMint(), d.GetRequest()
	if mint == nil && req == nil {
		return nil, nil
	}
	if mint != nil && req != nil {
		return nil, refuse("mint", "a secret is either minted or requested: write mint: or request:, not both")
	}
	env := d.GetEnvironment()
	if !model.CelStringIsSet(env) || model.CelStringIsExpr(env) {
		field := "mint"
		if req != nil {
			field = "request"
		}
		return nil, refuse(field, "a secret that is minted or requested needs a literal environment, not an expression: an approval names one environment")
	}
	ask := &Ask{Name: name, Environment: strings.TrimSpace(model.CelStringRaw(env))}
	var hosts []string
	var reason, prefix string
	if mint != nil {
		prefix = "mint."
		ask.Kind = KindMint
		hosts, reason = mint.GetHosts(), mint.GetReason()
		at := mint.GetAccessToken()
		if at == nil {
			return nil, refuse("mint.access_token", "required: the access token to mint, {scopes: [...], ttl: 30d}")
		}
		scopes, err := mintScopes(at.GetScopes())
		if err != nil {
			return nil, err
		}
		ask.Scopes = scopes
		switch ttl := at.GetTtlDays(); {
		case ttl == 0:
			ask.TTLDays = DefaultTTLDays
		case ttl > MaxTTLDays:
			return nil, refuse("mint.access_token.ttl", "at most %dd", MaxTTLDays)
		default:
			ask.TTLDays = ttl
		}
	} else {
		prefix = "request."
		hosts, reason = req.GetHosts(), req.GetReason()
		switch k := strings.TrimSpace(req.GetKind()); k {
		case "", KindGrant:
			ask.Kind = KindGrant
		case KindProvide:
			ask.Kind = KindProvide
		default:
			return nil, refuse("request.kind", `"grant" (the default) or "provide"`)
		}
	}
	norm, err := hostlist.Normalize(hosts)
	if err != nil {
		return nil, refuse(prefix+"hosts", "%s", err.Error())
	}
	if len(norm) == 0 {
		return nil, refuse(prefix+"hosts", "name at least one host the secret may be sent to")
	}
	ask.Hosts = norm
	ask.Reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(ask.Reason) > MaxReason {
		return nil, refuse(prefix+"reason", "at most %d characters", MaxReason)
	}
	if strings.ContainsFunc(ask.Reason, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return nil, refuse(prefix+"reason", "has control characters")
	}
	return ask, nil
}

// mintScopes is the scopes a mint may name, sorted: known catalog scopes
// that do not act as a person (a standing token has no person), and never
// token:write (a token that mints tokens). control-plane judges them again,
// and the approver must hold each.
func mintScopes(raw []string) ([]string, error) {
	const field = "mint.access_token.scopes"
	if len(raw) == 0 {
		return nil, refuse(field, "name at least one scope")
	}
	if len(raw) > MaxScopes {
		return nil, refuse(field, "at most %d scopes", MaxScopes)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		scope, ok := fat.ParseScope(s)
		switch {
		case !ok:
			return nil, refuse(field, "%q is not a control-plane scope", s)
		case fat.RequiresActingUser(scope):
			return nil, refuse(field, "%q acts as a person, so a minted token cannot carry it", s)
		case scope == fat.ScopeTokenWrite:
			return nil, refuse(field, "%q would let the token mint tokens", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out, nil
}

// All is every ask wf's declarations make, by secret name, and the
// declarations Of refused (by name), which ask for nothing.
func All(wf *reliantv1.Workflow) (asks []Ask, refused map[string]error) {
	names := make([]string, 0, len(wf.GetSecrets()))
	for name := range wf.GetSecrets() {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		a, err := Of(name, wf.GetSecrets()[name])
		if err != nil {
			if refused == nil {
				refused = map[string]error{}
			}
			refused[name] = err
			continue
		}
		if a != nil {
			asks = append(asks, *a)
		}
	}
	return asks, refused
}

// Describe is one line saying what a is asking for, its hosts first: the
// line the authoring card and the tool results show.
func (a Ask) Describe() string {
	to := "sent only to " + strings.Join(a.Hosts, ", ")
	var what string
	switch a.Kind {
	case KindMint:
		what = fmt.Sprintf("the control plane mints a token with %s, replaced every %d days", strings.Join(a.Scopes, ", "), a.TTLDays)
	case KindProvide:
		what = "an owner or admin types its value when approving (or grants the current one)"
	default:
		what = "an owner or admin lets this workflow use it"
	}
	return fmt.Sprintf("%s in %s: %s; %s", a.Name, a.Environment, to, what)
}
