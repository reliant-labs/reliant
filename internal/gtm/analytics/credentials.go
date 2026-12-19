// Copyright (c) 2026 Reliant Labs

package analytics

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"golang.org/x/sync/singleflight"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
)

// TokenSource is where the analytics read gets the control-plane access
// token it sends for one query: a token acting as userID (the person the
// query runs for, or the person an agent acts for) in orgID (the org it
// reads). Its errors carry fixed text only (the gtm.Analytics contract), and
// a token is never logged or put in an error.
type TokenSource interface {
	Token(ctx context.Context, userID, orgID string) (string, error)
}

// TokenForgetter is a TokenSource that caches what it hands out. Forget
// drops the cached token for (userID, orgID) if it is still token, and
// reports whether it did: the reader calls it when the control plane refuses
// a token (revoked, or rotated by another process), and asks again once only
// when it did.
type TokenForgetter interface {
	Forget(userID, orgID, token string) bool
}

// StaticToken is the one token get returns, for every user and org: the
// deprecated GtmConfig.analytics_token (GTM_ANALYTICS_TOKEN), read on every
// query. A blank token is ErrNoCredential.
func StaticToken(get func() string) TokenSource { return staticToken(get) }

type staticToken func() string

func (s staticToken) Token(context.Context, string, string) (string, error) {
	if s == nil {
		return "", errNoCredential
	}
	if tok := strings.TrimSpace(s()); tok != "" {
		return tok, nil
	}
	return "", errNoCredential
}

// WithOverride is override's token when it returns one, else next's: the
// deprecated GTM_ANALYTICS_TOKEN, when set, is sent as it was before tokens
// were minted per caller; unset, every query gets the caller's own.
func WithOverride(override func() string, next TokenSource) TokenSource {
	return overrideToken{override: override, next: next}
}

type overrideToken struct {
	override func() string
	next     TokenSource
}

var _ TokenForgetter = overrideToken{}

func (o overrideToken) Token(ctx context.Context, userID, orgID string) (string, error) {
	if o.override != nil {
		if tok := strings.TrimSpace(o.override()); tok != "" {
			return tok, nil
		}
	}
	if o.next == nil {
		return "", errNoCredential
	}
	return o.next.Token(ctx, userID, orgID)
}

// Forget implements TokenForgetter: the override is never forgotten (next
// never handed it out, so next does not forget it either).
func (o overrideToken) Forget(userID, orgID, token string) bool {
	f, ok := o.next.(TokenForgetter)
	return ok && f.Forget(userID, orgID, token)
}

// UnavailableTokens is a TokenSource that has no token for anyone: every
// call is gtm.ErrAnalyticsUnavailable with detail, which names what is
// missing. detail must be fixed text.
func UnavailableTokens(detail string) TokenSource {
	return unavailableTokens{err: unavailableError{detail: detail}}
}

type unavailableTokens struct{ err error }

func (u unavailableTokens) Token(context.Context, string, string) (string, error) {
	return "", u.err
}

// Minter mints a control-plane access token acting as a user in an org:
// control-plane's AccessTokenInternalService.MintForUser, authenticated with
// the internal-service secret (internal/accesstokenclient). The caller
// asserts which user; control-plane checks the user is a live member of the
// org and clips the scopes to what the user holds there. A hosted
// deployment's tokenauthority.Authority satisfies it.
type Minter interface {
	MintForUser(ctx context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error)
}

// MintScopes are the scopes a minted analytics token asks for: obs:read for
// the panel query, deploy:read for the environment filter's
// ListEnvironments. control-plane keeps only those the caller holds in the
// org: a member without deploy:read gets obs:read alone, and an environment
// filter then fails with ErrTokenNeedsDeployRead.
var MintScopes = []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead}

const (
	// DefaultMintTTL is how long a minted analytics token lives.
	DefaultMintTTL = 15 * time.Minute
	// DefaultMintName names the minted token in the user's token list.
	DefaultMintName = "Reliant GTM analytics (server)"
	// mintTimeout bounds one MintForUser call, which runs detached from the
	// first caller's context so a caller that gives up does not fail the
	// others waiting on the same mint.
	mintTimeout = 30 * time.Second
	// maxMintCacheEntries bounds the cache; past it, entries due for
	// refresh are dropped, and if that is not enough the cache is emptied.
	maxMintCacheEntries = 4096
)

// MintedTokensDeps are what NewMintedTokens reads through.
type MintedTokensDeps struct {
	// Minter mints the token (MintForUser). nil: every call is
	// ErrMintUnavailable.
	Minter Minter
	// Name is the minted token's name; "" is DefaultMintName. Each mint
	// rotates: control-plane revokes the user's live token of the same name
	// in the org, so a (user, org) holds one live analytics token per name.
	// Give each process its own name (NewMintedTokens's caller appends the
	// host), or two processes revoke each other's tokens.
	Name string
	// TTL is the minted token's lifetime; 0 is DefaultMintTTL.
	TTL time.Duration
	// Scopes are the scopes each mint asks for; nil is MintScopes.
	Scopes []fat.Scope
	// CheckScopes validates the granted scopes before caching a token. nil
	// preserves analytics' obs:read requirement (and accepts an empty list
	// from older servers that do not report scopes). Errors must be fixed text.
	CheckScopes func([]string) error
	// Purpose names the reader in the warnings it logs; "" is
	// "gtm analytics".
	Purpose string
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Log receives the causes the returned errors leave out; nil is
	// slog.Default().
	Log *slog.Logger
}

// MintedTokens is the TokenSource that mints a short-lived token per
// caller (user, org) and reuses it until two thirds of its life has passed.
// Concurrent calls for the same (user, org) share one mint.
type MintedTokens struct {
	minter      Minter
	name        string
	ttl         time.Duration
	scopes      []fat.Scope
	purpose     string
	checkScopes func([]string) error
	now         func() time.Time
	log         *slog.Logger

	flights singleflight.Group
	mu      sync.Mutex
	cache   map[mintKey]mintEntry

	// onMiss, when set (tests), runs after a cache miss, before the call
	// joins or starts the (user, org)'s mint.
	onMiss func()
}

var (
	_ TokenSource    = (*MintedTokens)(nil)
	_ TokenForgetter = (*MintedTokens)(nil)
)

// NewMintedTokens is MintedTokens over d.
func NewMintedTokens(d MintedTokensDeps) *MintedTokens {
	m := &MintedTokens{minter: d.Minter, name: strings.TrimSpace(d.Name), ttl: d.TTL, scopes: slices.Clone(d.Scopes),
		purpose: strings.TrimSpace(d.Purpose), checkScopes: d.CheckScopes, now: d.Now, log: d.Log, cache: map[mintKey]mintEntry{}}
	if m.checkScopes == nil {
		m.checkScopes = func(scopes []string) error {
			if len(scopes) > 0 && !slices.Contains(scopes, string(fat.ScopeObsRead)) {
				return errCallerLacksObsRead
			}
			return nil
		}
	}
	if m.name == "" {
		m.name = DefaultMintName
	}
	if len(m.scopes) == 0 {
		m.scopes = slices.Clone(MintScopes)
	}
	if m.purpose == "" {
		m.purpose = "gtm analytics"
	}
	if m.ttl <= 0 {
		m.ttl = DefaultMintTTL
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.log == nil {
		m.log = slog.Default()
	}
	return m
}

type mintKey struct{ user, org string }

func (k mintKey) flight() string { return k.user + "\x00" + k.org }

type mintEntry struct {
	token string
	// refresh is when the token is minted afresh: two thirds of its life.
	refresh time.Time
}

// Token implements TokenSource.
func (m *MintedTokens) Token(ctx context.Context, userID, orgID string) (string, error) {
	key := mintKey{strings.TrimSpace(userID), strings.TrimSpace(orgID)}
	switch {
	case key.org == "":
		return "", errNoOrg
	case key.user == "":
		return "", errNoUser
	case m.minter == nil:
		return "", errMintUnavailable
	}
	if tok, ok := m.cached(key); ok {
		return tok, nil
	}
	if m.onMiss != nil {
		m.onMiss()
	}
	// The mint outlives a caller that gives up: the others waiting on it,
	// and the next read, still get its token.
	detached := context.WithoutCancel(ctx)
	ch := m.flights.DoChan(key.flight(), func() (any, error) { return m.mint(detached, key) })
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	}
}

// Forget implements TokenForgetter.
func (m *MintedTokens) Forget(userID, orgID, token string) bool {
	key := mintKey{strings.TrimSpace(userID), strings.TrimSpace(orgID)}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.cache[key]; ok && e.token == token {
		delete(m.cache, key)
		return true
	}
	return false
}

// mint is one MintForUser call for key, cached on success.
func (m *MintedTokens) mint(ctx context.Context, key mintKey) (string, error) {
	// A flight that finished just before this one began may have cached it.
	if tok, ok := m.cached(key); ok {
		return tok, nil
	}
	ctx, cancel := context.WithTimeout(ctx, mintTimeout)
	defer cancel()
	now := m.now()
	expires := now.Add(m.ttl)
	minted, err := m.minter.MintForUser(ctx, accesstokenclient.MintRequest{
		UserID:    key.user,
		OrgID:     key.org,
		Name:      m.name,
		Scopes:    m.scopes,
		ExpiresAt: &expires,
		Rotate:    true,
	})
	if err != nil {
		m.log.WarnContext(ctx, m.purpose+": minting the caller's credential failed",
			"user_id", key.user, "org_id", key.org, "error", err)
		return "", mintError(err)
	}
	tok := strings.TrimSpace(minted.Plaintext)
	if tok == "" {
		m.log.WarnContext(ctx, m.purpose+": MintForUser returned no token", "user_id", key.user, "org_id", key.org)
		return "", errMintFailed
	}
	// Validate the scopes control-plane kept after clipping to the caller's
	// grants, using this reader's requirements rather than another's.
	if err := m.checkScopes(minted.Scopes); err != nil {
		m.log.WarnContext(ctx, m.purpose+": the caller lacks the required scopes in the org",
			"user_id", key.user, "org_id", key.org, "scopes", minted.Scopes)
		return "", err
	}
	if minted.ExpiresAt != nil && minted.ExpiresAt.Before(expires) {
		expires = *minted.ExpiresAt
	}
	m.store(key, mintEntry{token: tok, refresh: now.Add(expires.Sub(now) * 2 / 3)})
	return tok, nil
}

func (m *MintedTokens) cached(key mintKey) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.cache[key]
	if !ok || !m.now().Before(e.refresh) {
		return "", false
	}
	return e.token, true
}

func (m *MintedTokens) store(key mintKey, e mintEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.cache) >= maxMintCacheEntries {
		now := m.now()
		for k, old := range m.cache {
			if !now.Before(old.refresh) {
				delete(m.cache, k)
			}
		}
		if len(m.cache) >= maxMintCacheEntries {
			m.cache = map[mintKey]mintEntry{}
		}
	}
	m.cache[key] = e
}

// mintError is a MintForUser failure as a fixed-text error: a refusal
// (the user is not a live member of the org, or may not hold the token) is
// errMintRefused; anything else errMintFailed.
func mintError(err error) error {
	var rpc *accesstokenclient.RPCError
	if errors.As(err, &rpc) {
		switch rpc.Code {
		case "permission_denied", "invalid_argument", "not_found", "failed_precondition":
			return errMintRefused
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errTimedOut
	}
	return errMintFailed
}
