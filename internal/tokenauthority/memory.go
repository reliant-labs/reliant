package tokenauthority

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
)

// Memory is an in-process Authority for tests. It applies the SAME grant rules
// as both production stores (forge/pkg/accesstoken.Grant.Validate) and the same
// liveness semantics, so a test exercising it exercises real behaviour — only
// persistence is fake.
type Memory struct {
	mu     sync.Mutex
	tokens map[string]*memToken // by hash
	now    func() time.Time
	// unavailable makes Introspect fail as an unreachable authority would.
	unavailable bool
}

// SetMemoryUnavailable makes m's Introspect fail with ErrMemoryUnavailable (a
// transport failure, NOT a credential rejection) until cleared.
//
// A function rather than a method on purpose: Memory implements Authority, and
// a test-only control knob in its method set would make it part of the
// Authority surface every caller sees (forge's contract rule flags exactly
// that). Tests in other packages still reach it by name.
func SetMemoryUnavailable(m *Memory, v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unavailable = v
}

// SetMemoryClock makes m read the time from now (nil: time.Now), so a test
// can expire a token. A test-only control, so a function (see
// SetMemoryUnavailable).
func SetMemoryClock(m *Memory, now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	m.now = now
}

type memToken struct {
	info      TokenInfo
	actingID  string
	hash      string
	revokedAt *time.Time
	// orgID is the token's org: its acting user's id, except for a
	// service-account key and its session tokens, which act in their org.
	orgID string
	// serviceAccount marks a service-account key (MintMemoryServiceAccountKey)
	// and every end-user session token minted from one.
	serviceAccount bool
	// endUserID binds an end-user session token; parentID is the key it was
	// minted from, which must stay live for it to be.
	endUserID string
	parentID  string
}

// NewMemory returns an empty in-memory Authority.
func NewMemory() *Memory {
	return &Memory{tokens: map[string]*memToken{}, now: time.Now}
}

func (m *Memory) live(t *memToken) bool {
	if t.revokedAt != nil || (t.info.ExpiresAt != nil && !t.info.ExpiresAt.After(m.now())) {
		return false
	}
	if t.parentID == "" {
		return true
	}
	// A session token lives only while the key it was minted from does.
	parent := m.byID(t.parentID)
	return parent != nil && m.live(parent)
}

// byID is the token with id, or nil. m.mu is held.
func (m *Memory) byID(id string) *memToken {
	for _, t := range m.tokens {
		if t.info.ID == id {
			return t
		}
	}
	return nil
}

// org is t's org.
func (t *memToken) org() string {
	if t.orgID != "" {
		return t.orgID
	}
	return t.actingID
}

// Introspect implements Authority.
func (m *Memory) Introspect(_ context.Context, token string) (*fat.Principal, error) {
	if !fat.HasFormat(token) {
		return nil, ErrInactive
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return nil, ErrMemoryUnavailable
	}
	t, ok := m.tokens[fat.Hash(token)]
	if !ok || !m.live(t) {
		return nil, ErrInactive
	}
	scopes, err := fat.NewSet(t.info.Scopes)
	if err != nil {
		return nil, err
	}
	return &fat.Principal{
		TokenID: t.info.ID, OrgID: t.org(), ActingUserID: t.actingID, Scopes: scopes,
		Resource: t.info.Resource, Ephemeral: t.info.Ephemeral, ExpiresAt: t.info.ExpiresAt,
	}, nil
}

// IntrospectAccount implements Authority. Like LocalStore, Memory keeps no
// user records, so it names no email. It names a service-account key
// (MintMemoryServiceAccountKey) and an end-user session token's binding, as
// control-plane does.
func (m *Memory) IntrospectAccount(ctx context.Context, token string) (auth.AccessTokenAccount, error) {
	p, err := m.Introspect(ctx, token)
	if err != nil {
		return auth.AccessTokenAccount{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tokens[fat.Hash(token)]
	if t == nil {
		return auth.AccessTokenAccount{}, ErrInactive
	}
	return auth.AccessTokenAccount{Principal: p, ServiceAccount: t.serviceAccount, EndUserID: t.endUserID}, nil
}

// MintMemoryServiceAccountKey mints, in m, a service-account key: an access
// token acting as the service-account user userID in orgID, with scopes, as
// control-plane's ServiceAccountService does. A test-only control, so a
// function rather than a method (see SetMemoryUnavailable).
func MintMemoryServiceAccountKey(m *Memory, orgID, userID string, scopes ...fat.Scope) (Minted, error) {
	if orgID == "" || userID == "" || len(scopes) == 0 {
		return Minted{}, fmt.Errorf("%w: a service-account key needs an org, a user and scopes", fat.ErrInvalidGrant)
	}
	minted, err := fat.Mint()
	if err != nil {
		return Minted{}, err
	}
	set := fat.SetOf(scopes...)
	m.mu.Lock()
	defer m.mu.Unlock()
	id := uuid.NewString()
	m.tokens[minted.Hash] = &memToken{
		info:     TokenInfo{ID: id, Name: "app key", DisplayPrefix: minted.DisplayPrefix, Scopes: set.Strings(), CreatedAt: m.now()},
		actingID: userID, hash: minted.Hash, orgID: orgID, serviceAccount: true,
	}
	return Minted{TokenID: id, Plaintext: minted.Plaintext, DisplayPrefix: minted.DisplayPrefix, Scopes: set.Strings()}, nil
}

// ExchangeEndUserSessionToken implements Authority with control-plane's
// rules: only a live, unbound service-account key of req.OrgID mints; the
// scopes are a non-empty subset of the session scopes, runs:read only when
// the key holds it; the lifetime is 1s to 1h (0 is 1h); and the token lives
// only while its key does.
func (m *Memory) ExchangeEndUserSessionToken(_ context.Context, req EndUserSessionRequest) (EndUserSession, error) {
	if req.EndUserID == "" || len(req.EndUserID) > accesstokenclient.MaxEndUserIDLen {
		return EndUserSession{}, svcerr.InvalidArgument("end_user_id is required, at most 128 characters")
	}
	ttl := req.TTL
	if ttl == 0 {
		ttl = accesstokenclient.MaxEndUserSessionTTL
	}
	if ttl < accesstokenclient.MinEndUserSessionTTL || ttl > accesstokenclient.MaxEndUserSessionTTL {
		return EndUserSession{}, svcerr.InvalidArgument("ttl must be between 1s and 1h")
	}
	if len(req.Scopes) == 0 {
		return EndUserSession{}, svcerr.InvalidArgument("scopes must name at least one end-user session scope")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	subject := m.byID(req.SubjectTokenID)
	switch {
	case subject == nil || !m.live(subject):
		return EndUserSession{}, svcerr.WithReason(svcerr.PermissionDenied("the app key is not live"), accesstokenclient.ReasonSubjectInactive)
	case subject.endUserID != "":
		return EndUserSession{}, svcerr.WithReason(svcerr.PermissionDenied("an end-user session token cannot mint a token"), accesstokenclient.ReasonSessionTokenCannotMint)
	case !subject.serviceAccount:
		return EndUserSession{}, svcerr.WithReason(svcerr.PermissionDenied("only a service-account key mints end-user session tokens"), accesstokenclient.ReasonServiceAccountRequired)
	case subject.org() != req.OrgID:
		return EndUserSession{}, svcerr.WithReason(svcerr.PermissionDenied("the org is not the app key's"), accesstokenclient.ReasonOrgMismatch)
	}
	held := map[string]bool{}
	for _, s := range subject.info.Scopes {
		held[s] = true
	}
	var granted []fat.Scope
	for _, s := range req.Scopes {
		if !contains(scopeNames(accesstokenclient.EndUserSessionScopes), string(s)) {
			return EndUserSession{}, svcerr.InvalidArgument(fmt.Sprintf("%s is not an end-user session scope", s))
		}
		if s == fat.ScopeRunsRead && !held[string(s)] {
			return EndUserSession{}, svcerr.InvalidArgument("runs:read needs the app key to hold runs:read")
		}
		granted = append(granted, s)
	}
	minted, err := fat.Mint()
	if err != nil {
		return EndUserSession{}, err
	}
	set := fat.SetOf(granted...)
	expires := m.now().Add(ttl).UTC()
	id := uuid.NewString()
	m.tokens[minted.Hash] = &memToken{
		info: TokenInfo{ID: id, Name: "end-user session", DisplayPrefix: minted.DisplayPrefix, Scopes: set.Strings(),
			CreatedAt: m.now(), ExpiresAt: &expires},
		actingID: subject.actingID, hash: minted.Hash, orgID: req.OrgID, serviceAccount: true,
		endUserID: req.EndUserID, parentID: subject.info.ID,
	}
	return EndUserSession{TokenID: id, Plaintext: minted.Plaintext, DisplayPrefix: minted.DisplayPrefix,
		ExpiresAt: expires, Scopes: set.Strings(), EndUserID: req.EndUserID}, nil
}

// RevokeEndUserTokens implements Authority.
func (m *Memory) RevokeEndUserTokens(_ context.Context, orgID, endUserID string) (int64, error) {
	if endUserID == "" {
		return 0, svcerr.InvalidArgument("end_user_id is required")
	}
	return m.revokeWhere(func(t *memToken) bool { return t.endUserID == endUserID && t.org() == orgID }), nil
}

func scopeNames(scopes []fat.Scope) []string {
	out := make([]string, len(scopes))
	for i, s := range scopes {
		out[i] = string(s)
	}
	return out
}

// MintForUser implements Authority.
func (m *Memory) MintForUser(_ context.Context, req MintRequest) (Minted, error) {
	if strings.TrimSpace(req.UserID) == "" {
		return Minted{}, fmt.Errorf("%w: user id is required", fat.ErrInvalidGrant)
	}
	if req.OrgID != "" && req.OrgID != req.UserID {
		return Minted{}, fmt.Errorf("%w: a self-hosted server has no organizations to mint in", fat.ErrInvalidGrant)
	}
	scopes := fat.SetOf(req.Scopes...)
	g := fat.Grant{OrgID: req.UserID, Name: strings.TrimSpace(req.Name), Scopes: scopes, ActingUserID: req.UserID,
		Resource: req.Resource, Ephemeral: req.Ephemeral, ExpiresAt: req.ExpiresAt}
	if err := g.Validate(m.now()); err != nil {
		return Minted{}, err
	}
	minted, err := fat.Mint()
	if err != nil {
		return Minted{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rotated := false
	if req.Rotate {
		now := m.now()
		for _, t := range m.tokens {
			if t.actingID == req.UserID && t.info.Name == g.Name && t.revokedAt == nil &&
				strings.Join(t.info.Scopes, ",") == strings.Join(scopes.Strings(), ",") {
				t.revokedAt, rotated = &now, true
			}
		}
	}
	id := uuid.NewString()
	m.tokens[minted.Hash] = &memToken{
		info: TokenInfo{ID: id, Name: g.Name, DisplayPrefix: minted.DisplayPrefix, Scopes: scopes.Strings(),
			Resource: req.Resource, Ephemeral: req.Ephemeral, CreatedAt: m.now(), ExpiresAt: req.ExpiresAt},
		actingID: req.UserID, hash: minted.Hash,
	}
	return Minted{TokenID: id, Plaintext: minted.Plaintext, DisplayPrefix: minted.DisplayPrefix,
		ExpiresAt: req.ExpiresAt, Rotated: rotated, Scopes: scopes.Strings()}, nil
}

// ListForUser implements Authority.
func (m *Memory) ListForUser(_ context.Context, userID string, scope fat.Scope) ([]TokenInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []TokenInfo
	for _, t := range m.tokens {
		if t.actingID != userID || t.revokedAt != nil {
			continue
		}
		if scope != "" && !contains(t.info.Scopes, string(scope)) {
			continue
		}
		out = append(out, t.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// UpdateForUser implements Authority. The hash is the map key and is never
// touched, which is exactly what "the secret is not reissued" means here.
func (m *Memory) UpdateForUser(
	_ context.Context, userID, tokenID string, name *string, scopes fat.Set,
) (TokenInfo, error) {
	if strings.TrimSpace(tokenID) == "" {
		return TokenInfo{}, fmt.Errorf("%w: token id is required", fat.ErrInvalidGrant)
	}
	if name == nil && scopes == nil {
		return TokenInfo{}, fmt.Errorf("%w: an update must change the name or the scopes", fat.ErrInvalidGrant)
	}
	if scopes != nil && len(scopes) == 0 {
		return TokenInfo{}, fmt.Errorf("%w: a token must keep at least one scope; revoke it instead", fat.ErrInvalidGrant)
	}
	if err := refuseMobileScopes(scopes); err != nil {
		return TokenInfo{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if t.info.ID != tokenID || t.actingID != userID || t.revokedAt != nil {
			continue
		}
		if name != nil {
			if strings.TrimSpace(*name) == "" {
				return TokenInfo{}, fmt.Errorf("%w: a token's name cannot be blank", fat.ErrInvalidGrant)
			}
			t.info.Name = strings.TrimSpace(*name)
		}
		if scopes != nil {
			t.info.Scopes = scopes.Strings()
		}
		return t.info, nil
	}
	// Collapses no-such-token, not-yours and already-revoked into one answer,
	// so a caller cannot probe for other people's token ids.
	return TokenInfo{}, ErrNotFound
}

// RevokeForUser implements Authority.
func (m *Memory) RevokeForUser(_ context.Context, userID, tokenID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if t.info.ID == tokenID && t.actingID == userID {
			if t.revokedAt == nil {
				now := m.now()
				t.revokedAt = &now
			}
			return nil
		}
	}
	return ErrNotFound
}

// RevokeResource implements Authority.
func (m *Memory) RevokeResource(_ context.Context, resource fat.Resource) (int64, error) {
	return m.revokeWhere(func(t *memToken) bool {
		return t.info.Resource != nil && *t.info.Resource == resource
	}), nil
}

// RevokeEphemeral implements Authority.
func (m *Memory) RevokeEphemeral(_ context.Context, userID string) (int64, error) {
	return m.revokeWhere(func(t *memToken) bool { return t.actingID == userID && t.info.Ephemeral }), nil
}

func (m *Memory) revokeWhere(match func(*memToken) bool) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	now := m.now()
	for _, t := range m.tokens {
		if t.revokedAt == nil && match(t) {
			t.revokedAt = &now
			n++
		}
	}
	return n
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// ErrMemoryUnavailable lets a test simulate an unreachable authority.
var ErrMemoryUnavailable = errors.New("tokenauthority: memory authority unavailable")
