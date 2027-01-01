// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/oauth2"
	"github.com/reliant-labs/reliant/internal/connections/mcpauth"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
	"golang.org/x/sync/singleflight"
)

// refreshWindow is how close to expiry a token is treated as expired.
const refreshWindow = 60 * time.Second

// tokenStore is what the token source needs from persistence. Every read is
// scoped to a core.ConnectionOwner, a person or an org, so a token is only
// ever read as its connection's owner's.
type tokenStore interface {
	GetOwnedConnection(ctx context.Context, owner core.ConnectionOwner, id string) (*core.Connection, error)
	GetOwnedSecrets(ctx context.Context, owner core.ConnectionOwner, id string) (map[string]core.ConnectionSecret, error)
	WithOwnedSecretsLock(ctx context.Context, owner core.ConnectionOwner, id string, fn func(*connectionvault.SecretsTx) error) error
	AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error
}

// tenantOf is the vault tenant a connection's secrets are sealed under: the
// org's for an org connection, never the creating admin's, so the org's
// connection does not die with that admin's account (org-sharing.md §7.2);
// the person's for their own.
func tenantOf(conn *core.Connection) vault.Tenant { return tenantFor(conn.Owner()) }

// tenantFor is the vault tenant of owner's connections.
func tenantFor(owner core.ConnectionOwner) vault.Tenant {
	if owner.Kind == core.ConnectionOwnerOrg {
		return vault.OrgTenant(owner.ID)
	}
	return vault.UserTenant(owner.ID)
}

type cacheKey struct {
	id         string
	generation int64
}

type cachedToken struct {
	secret  vault.Secret
	expires time.Time // zero: non-expiring
}

// TokenSource hands out the current access token for a connection, refreshing
// it when it is about to expire (§4.4).
//
// Two layers keep refresh safe. singleflight collapses concurrent callers in
// this process onto one provider call. A row lock plus the generation counter
// collapses callers across worker processes: providers that rotate refresh
// tokens (GitHub Apps among them) treat a replayed token as theft, so two
// replicas refreshing at once would otherwise knock the connection into
// needs_reauth.
type TokenSource struct {
	store     tokenStore
	vault     Sealer
	providers *Registry
	doer      HTTPDoer
	now       func() time.Time

	flight singleflight.Group

	mu    sync.Mutex
	cache map[cacheKey]cachedToken
}

// NewTokenSource builds a token source. doer may be nil (a bounded default is used).
func NewTokenSource(store tokenStore, v Sealer, providers *Registry, doer HTTPDoer) *TokenSource {
	if doer == nil {
		doer = NewHTTPClient()
	}
	return &TokenSource{store: store, vault: v, providers: providers, doer: doer, now: time.Now, cache: map[cacheKey]cachedToken{}}
}

// Token returns the access token (or, for api_key and basic connections, the
// stored credential) for a personal connection the user owns.
//
// It is the unaudited reader (a webhook receiver verifying a delivery, a git
// token lookup), so it refuses a grants-mode connection, whose every use must
// leave an audit row: those are read only through Resolver, which writes the
// row first.
func (s *TokenSource) Token(ctx context.Context, userID, connectionID string) (vault.Secret, error) {
	owner := core.UserConnectionOwner(userID)
	conn, err := s.activeConnection(ctx, owner, connectionID)
	if err != nil {
		return vault.Secret{}, err
	}
	if auditStrict(conn) {
		return vault.Secret{}, newError(CodeFailedPrecondition, "connection %q is grant-gated: its secret is read only through an audited use", conn.Name)
	}
	tok, _, err := s.token(ctx, owner, connectionID)
	return tok, err
}

// token is Token for owner's connection plus the access token's generation
// (0 for a static credential), which a later RefreshAfterRejection names. The
// caller has already decided the use is allowed (Resolver.lookup); owner only
// scopes the reads.
func (s *TokenSource) token(ctx context.Context, owner core.ConnectionOwner, connectionID string) (vault.Secret, int64, error) {
	conn, err := s.activeConnection(ctx, owner, connectionID)
	if err != nil {
		return vault.Secret{}, 0, err
	}
	if conn.AuthKind == core.ConnectionAuthOAuth2 {
		return s.oauthToken(ctx, conn)
	}
	secrets, err := s.store.GetOwnedSecrets(ctx, owner, connectionID)
	if err != nil {
		return vault.Secret{}, 0, mapStoreErr(err)
	}
	tok, err := s.openStatic(ctx, conn, secrets)
	return tok, 0, err
}

func (s *TokenSource) activeConnection(ctx context.Context, owner core.ConnectionOwner, connectionID string) (*core.Connection, error) {
	conn, err := s.store.GetOwnedConnection(ctx, owner, connectionID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	switch conn.Status {
	case core.ConnectionStatusNeedsReauth:
		return nil, newError(CodeNeedsReauth, "connection %q needs to be reconnected", conn.Name)
	case core.ConnectionStatusActive:
		return conn, nil
	default:
		return nil, newError(CodeFailedPrecondition, "connection %q is not active", conn.Name)
	}
}

// RefreshAfterRejection is called when the provider refused an access token
// that had not expired (revoked at the provider, or invalidated early).
// rejectedGeneration is the generation that token was issued at.
//
// An OAuth connection is refreshed through the same single-flight, row lock
// and generation check as an expiry refresh: if another caller already
// replaced the rejected token, its replacement is returned without a second
// provider call; a refused refresh grant marks the connection needs_reauth.
// A credential that cannot be refreshed (an API key, or OAuth with no refresh
// token) was simply refused, so it is marked needs_reauth: the user must
// supply a new one, and retrying the same one would only be refused again.
func (s *TokenSource) RefreshAfterRejection(ctx context.Context, userID, connectionID string, rejectedGeneration int64) (vault.Secret, int64, error) {
	return s.refreshAfterRejection(ctx, core.UserConnectionOwner(userID), connectionID, rejectedGeneration)
}

// refreshAfterRejection is RefreshAfterRejection for owner's connection.
func (s *TokenSource) refreshAfterRejection(ctx context.Context, owner core.ConnectionOwner, connectionID string, rejectedGeneration int64) (vault.Secret, int64, error) {
	conn, err := s.activeConnection(ctx, owner, connectionID)
	if err != nil {
		return vault.Secret{}, 0, err
	}
	s.Forget(connectionID)
	if conn.AuthKind != core.ConnectionAuthOAuth2 {
		var marked error
		if err := s.store.WithOwnedSecretsLock(ctx, conn.Owner(), conn.ID, func(tx *connectionvault.SecretsTx) error {
			marked = s.markNeedsReauth(ctx, tx, conn, "rejected")
			return nil
		}); err != nil {
			return vault.Secret{}, 0, mapStoreErr(err)
		}
		return vault.Secret{}, 0, marked
	}
	return s.refresh(ctx, conn, rejectedGeneration)
}

func (s *TokenSource) openStatic(ctx context.Context, conn *core.Connection, secrets map[string]core.ConnectionSecret) (vault.Secret, error) {
	switch conn.AuthKind {
	case core.ConnectionAuthAPIKey:
		return s.open(ctx, conn, secrets[core.SecretFieldAPIKey])
	case core.ConnectionAuthBasic:
		user, err := s.open(ctx, conn, secrets[core.SecretFieldAPIKey]) // username is stored in the api_key field
		if err != nil {
			return vault.Secret{}, err
		}
		pass, err := s.open(ctx, conn, secrets[core.SecretFieldPassword])
		if err != nil {
			return vault.Secret{}, err
		}
		var joined []byte
		_ = user.Use(func(u []byte) error {
			return pass.Use(func(p []byte) error {
				joined = append(append(append([]byte{}, u...), 0), p...)
				return nil
			})
		})
		defer clear(joined)
		return vault.NewSecret(joined), nil
	default:
		return vault.Secret{}, newError(CodeFailedPrecondition, "auth kind %q holds no static credential", conn.AuthKind)
	}
}

func (s *TokenSource) open(ctx context.Context, conn *core.Connection, sec core.ConnectionSecret) (vault.Secret, error) {
	if len(sec.Ciphertext) == 0 {
		return vault.Secret{}, newError(CodeInternal, "connection %q has no stored credential", conn.Name)
	}
	secret, err := s.vault.OpenSecret(ctx, tenantOf(conn), sec.Ciphertext, PinnedSecretAAD(conn.ID, sec.Field, conn.AllowedHosts))
	if err != nil {
		return vault.Secret{}, &Error{Code: CodeInternal, Message: "stored credential could not be opened", Err: err}
	}
	return secret, nil
}

func (s *TokenSource) oauthToken(ctx context.Context, conn *core.Connection) (vault.Secret, int64, error) {
	secrets, err := s.store.GetOwnedSecrets(ctx, conn.Owner(), conn.ID)
	if err != nil {
		return vault.Secret{}, 0, mapStoreErr(err)
	}
	access, ok := secrets[core.SecretFieldAccessToken]
	if !ok {
		return vault.Secret{}, 0, newError(CodeInternal, "connection %q has no access token", conn.Name)
	}
	if tok, ok := s.cached(conn.ID, access.Generation); ok {
		return tok, access.Generation, nil
	}
	if !s.expiring(conn.AccessExpiresAt) {
		tok, err := s.open(ctx, conn, access)
		if err != nil {
			return vault.Secret{}, 0, err
		}
		s.store2cache(conn.ID, access.Generation, tok, conn.AccessExpiresAt)
		return tok, access.Generation, nil
	}
	return s.refresh(ctx, conn, access.Generation)
}

// sameInstant reports whether two optional timestamps name the same instant
// (both unset counts as the same).
func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (s *TokenSource) expiring(exp *time.Time) bool {
	return exp != nil && !s.now().Add(refreshWindow).Before(*exp)
}

func (s *TokenSource) cached(id string, gen int64) (vault.Secret, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cache[cacheKey{id, gen}]
	if !ok {
		return vault.Secret{}, false
	}
	if !c.expires.IsZero() && !s.now().Add(refreshWindow).Before(c.expires) {
		delete(s.cache, cacheKey{id, gen})
		return vault.Secret{}, false
	}
	return c.secret, true
}

func (s *TokenSource) store2cache(id string, gen int64, tok vault.Secret, exp *time.Time) {
	c := cachedToken{secret: tok}
	if exp != nil {
		c.expires = *exp
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.cache {
		if k.id == id && k.generation != gen {
			delete(s.cache, k)
		}
	}
	s.cache[cacheKey{id, gen}] = c
}

// Forget drops cached tokens for a connection (it was deleted or changed).
func (s *TokenSource) Forget(connectionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.cache {
		if k.id == connectionID {
			delete(s.cache, k)
		}
	}
}

// refreshed is a refresh's outcome: the token and its generation.
type refreshed struct {
	tok vault.Secret
	gen int64
}

func (s *TokenSource) refresh(ctx context.Context, conn *core.Connection, seenGeneration int64) (vault.Secret, int64, error) {
	key := fmt.Sprintf("%s@%d", conn.ID, seenGeneration)
	v, err, _ := s.flight.Do(key, func() (any, error) {
		// The shared call must not die with the first caller's context, or one
		// cancelled caller fails every waiter.
		ctx := context.WithoutCancel(ctx)
		if r, ok, err := s.alreadyReplaced(ctx, conn, seenGeneration); err != nil || ok {
			return r, err
		}
		return s.refreshLocked(ctx, conn, seenGeneration)
	})
	if err != nil {
		return vault.Secret{}, 0, err
	}
	r := v.(refreshed)
	return r.tok, r.gen, nil
}

// alreadyReplaced re-reads the access token, without the row lock, before a
// refresh takes it. A caller's read of seenGeneration can be stale by the time
// it reaches the single-flight: a flight keyed on that generation may have
// refreshed, committed and ended in between (the caller was descheduled after
// its read), so it starts a new flight. If the token was replaced and the
// replacement is not expiring, that is the answer, and no refresh transaction
// is opened. The locked generation check in refreshLocked still decides when
// this read races a refresh in another process.
func (s *TokenSource) alreadyReplaced(ctx context.Context, conn *core.Connection, seenGeneration int64) (refreshed, bool, error) {
	secrets, err := s.store.GetOwnedSecrets(ctx, conn.Owner(), conn.ID)
	if err != nil {
		return refreshed{}, false, mapStoreErr(err)
	}
	access, ok := secrets[core.SecretFieldAccessToken]
	if !ok || access.Generation == seenGeneration {
		return refreshed{}, false, nil
	}
	fresh, err := s.store.GetOwnedConnection(ctx, conn.Owner(), conn.ID)
	if err != nil {
		return refreshed{}, false, mapStoreErr(err)
	}
	if fresh.Status != core.ConnectionStatusActive || s.expiring(fresh.AccessExpiresAt) {
		return refreshed{}, false, nil
	}
	tok, err := s.open(ctx, fresh, access)
	if err != nil {
		return refreshed{}, false, err
	}
	s.store2cache(fresh.ID, access.Generation, tok, fresh.AccessExpiresAt)
	return refreshed{tok: tok, gen: access.Generation}, true, nil
}

func (s *TokenSource) refreshLocked(ctx context.Context, conn *core.Connection, seenGeneration int64) (refreshed, error) {
	provider, ok := s.providers.Get(conn.IntegrationID)
	if !ok || !provider.signInAvailable() {
		return refreshed{}, newError(CodeFailedPrecondition, "integration %q is not configured on this deployment", conn.IntegrationID)
	}
	rc, err := s.refreshClient(ctx, provider, conn)
	if err != nil {
		return refreshed{}, err
	}
	var result refreshed
	// permanent and transient leave the callback here, not as its error: an
	// error rolls the lock's transaction back, and the event with it.
	var permanent, transient error
	err = s.store.WithOwnedSecretsLock(ctx, conn.Owner(), conn.ID, func(tx *connectionvault.SecretsTx) error {
		secrets := tx.Secrets()
		access := secrets[core.SecretFieldAccessToken]
		// Another worker may have refreshed while we waited for the lock: use
		// its token rather than spending (and possibly invalidating) ours.
		//
		// The generation alone does not always show it. A caller reads the
		// connection (whose expiry it judged) and then, separately, the
		// secrets (whose generation it hands over as seenGeneration); a
		// refresh that commits between the two reads leaves it holding that
		// refresh's NEW generation beside the OLD expiry. Under the lock both
		// are read together, so an expiry that is no longer the one the
		// caller judged also means the token was replaced after its read.
		fresh := tx.Connection()
		replaced := access.Generation != seenGeneration || !sameInstant(fresh.AccessExpiresAt, conn.AccessExpiresAt)
		if replaced {
			if !s.expiring(fresh.AccessExpiresAt) {
				tok, err := s.open(ctx, fresh, access)
				if err != nil {
					return err
				}
				result = refreshed{tok: tok, gen: access.Generation}
				s.store2cache(fresh.ID, access.Generation, tok, fresh.AccessExpiresAt)
				return nil
			}
		}
		if rc.retired {
			// The client the refresh token is bound to is gone: only a new
			// sign-in, which moves the connection to a live client, helps.
			permanent = s.markNeedsReauth(ctx, tx, conn, oauth2.ErrCodeInvalidClient)
			return nil
		}
		refreshSecret, ok := secrets[core.SecretFieldRefreshToken]
		if !ok {
			// No refresh token: nothing can renew this. Treat as reauth.
			permanent = s.markNeedsReauth(ctx, tx, conn, "no_refresh_token")
			return nil
		}
		rt, err := s.vault.Open(ctx, tenantOf(conn), refreshSecret.Ciphertext, SecretAAD(conn.ID, core.SecretFieldRefreshToken))
		if err != nil {
			return &Error{Code: CodeInternal, Message: "stored refresh token could not be opened", Err: err}
		}
		token, err := oauth2.NewRefreshToken(string(rt))
		clear(rt)
		if err != nil {
			permanent = s.markNeedsReauth(ctx, tx, conn, "no_refresh_token")
			return nil
		}
		ex := &oauth2.Exchanger{Client: rc.doer, UserAgent: "reliant-connections"}
		spec := oauthSpec(provider)
		req := oauth2.RefreshRequest{
			Endpoint:     rc.endpoint,
			ClientID:     rc.clientID,
			ClientSecret: rc.clientSecret,
			RefreshToken: token,
			Extra:        rc.extra,
		}
		// A comma-scoped provider (Slack) is sent the scopes it granted,
		// joined its way, so a refresh can never be read as a request to
		// widen or blank the grant. Space-scoped providers keep RFC 6749's
		// default of omitting scope, which means "what was granted".
		if spec.GetScopeSeparator() == "," && len(conn.Scopes) > 0 {
			req.Scopes, req.ScopeSeparator = conn.Scopes, scopeSeparator(spec)
		}
		next, err := ex.Refresh(ctx, req)
		if err != nil {
			var oerr *oauth2.Error
			if errors.As(err, &oerr) && isPermanentRefreshFailure(oerr) {
				permanent = s.markNeedsReauth(ctx, tx, conn, "invalid_grant")
				return nil
			}
			// An mcp_oauth client the server no longer knows is retired, and
			// the connection, whose refresh token is bound to it, must be
			// reconnected (which moves it to the next registered client).
			// For oauth2 invalid_client stays transient: it is the
			// deployment's client, not the user's grant.
			if errors.As(err, &oerr) && oerr.Code == oauth2.ErrCodeInvalidClient && rc.reg != nil {
				provider.invalidateRegistration(ctx, rc.reg)
				permanent = s.markNeedsReauth(ctx, tx, conn, oauth2.ErrCodeInvalidClient)
				return nil
			}
			// Transient (5xx, timeout, network): leave the status alone and let
			// the caller retry. Only a class is logged: the provider's body
			// could echo a credential.
			slog.WarnContext(ctx, "connection token refresh failed", "connection_id", conn.ID, "class", refreshFailureClass(err))
			transient = newError(CodeUnavailable, "token refresh for connection %q is temporarily unavailable", conn.Name)
			return tx.AppendEvent(ctx, workerEvent(core.ConnectionEventRefreshFailed, conn.UserID))
		}

		nextAccess, err := s.vault.Seal(ctx, tenantOf(conn), []byte(next.Token.AccessToken), SecretAAD(conn.ID, core.SecretFieldAccessToken))
		if err != nil {
			return err
		}
		nextAccessID, err := vault.KeyIDOf(nextAccess)
		if err != nil {
			return err
		}
		updates := []core.ConnectionSecret{{Field: core.SecretFieldAccessToken, VaultKeyID: nextAccessID, Ciphertext: nextAccess}}
		// next.RefreshToken is always the token to present next: the
		// rotated one when the provider sent one, else the one just used.
		if next.Rotated {
			nextRefresh, err := s.vault.Seal(ctx, tenantOf(conn), []byte(next.RefreshToken.Secret()), SecretAAD(conn.ID, core.SecretFieldRefreshToken))
			if err != nil {
				return err
			}
			id, err := vault.KeyIDOf(nextRefresh)
			if err != nil {
				return err
			}
			updates = append(updates, core.ConnectionSecret{Field: core.SecretFieldRefreshToken, VaultKeyID: id, Ciphertext: nextRefresh})
		}
		var expires *time.Time
		if exp := next.Token.Expiry(s.now()); !exp.IsZero() {
			expires = &exp
		}
		if err := tx.Replace(ctx, access.Generation, updates, expires); err != nil {
			return err
		}
		if err := tx.AppendEvent(ctx, workerEvent(core.ConnectionEventRefreshed, conn.UserID)); err != nil {
			return err
		}
		result = refreshed{tok: vault.NewSecret([]byte(next.Token.AccessToken)), gen: access.Generation + 1}
		s.store2cache(conn.ID, result.gen, result.tok, expires)
		return nil
	})
	if transient != nil {
		// Retryable whether or not the event could be stored.
		if err != nil {
			slog.WarnContext(ctx, "recording a failed token refresh failed", "connection_id", conn.ID, "err", err)
		}
		return refreshed{}, transient
	}
	if err != nil {
		return refreshed{}, err
	}
	if permanent != nil {
		return refreshed{}, permanent
	}
	return result, nil
}

// markNeedsReauth records the permanent failure inside the refresh transaction
// and returns the typed error. status_reason is a class, never the provider's body.
func (s *TokenSource) markNeedsReauth(ctx context.Context, tx *connectionvault.SecretsTx, conn *core.Connection, reason string) error {
	if err := tx.MarkStatus(ctx, core.ConnectionStatusNeedsReauth, reason); err != nil {
		return err
	}
	if err := tx.AppendEvent(ctx, workerEvent(core.ConnectionEventNeedsReauth, conn.UserID)); err != nil {
		return err
	}
	return newError(CodeNeedsReauth, "connection %q needs to be reconnected", conn.Name)
}

// refreshTarget is where a connection's refresh token is redeemed, and as
// which client.
type refreshTarget struct {
	endpoint, clientID, clientSecret string
	doer                             HTTPDoer
	extra                            url.Values
	// reg is the mcp_oauth client (nil for oauth2), invalidated when the
	// server answers invalid_client.
	reg *mcpauth.Registration
	// retired: the client the refresh token is bound to can no longer be
	// used (its registration was invalidated, or it is unknown).
	retired bool
}

// refreshClient resolves the refresh target: the oauth2 method's token_url
// with the deployment's client; for mcp_oauth (design §7.2 step 3) the token
// endpoint and client auth of the registration matching the connection's
// oauth_client, with the RFC 8707 resource.
func (s *TokenSource) refreshClient(ctx context.Context, provider *Provider, conn *core.Connection) (refreshTarget, error) {
	if provider.mcpOAuth() == nil {
		tokenURL, err := provider.endpoint(oauthSpec(provider).GetTokenUrl(), conn.Params)
		if err != nil {
			return refreshTarget{}, err
		}
		var clientSecret string
		_ = provider.ClientSecret.Use(func(b []byte) error { clientSecret = string(b); return nil })
		return refreshTarget{endpoint: tokenURL, clientID: provider.ClientID, clientSecret: clientSecret, doer: s.doer}, nil
	}
	var clientID string
	if conn.OAuthClient != nil {
		clientID = *conn.OAuthClient
	}
	reg, retired, err := provider.mcpClientFor(ctx, clientID, conn.Params)
	if err != nil {
		slog.WarnContext(ctx, "resolving the connection's oauth client failed", "connection_id", conn.ID, "err", err)
		return refreshTarget{}, newError(CodeUnavailable, "token refresh for connection %q is temporarily unavailable", conn.Name)
	}
	if retired {
		return refreshTarget{retired: true}, nil
	}
	resource, err := provider.mcpResource(conn.Params)
	if err != nil {
		return refreshTarget{}, err
	}
	secret, doer := clientAuth(reg, provider.mcp.client)
	return refreshTarget{
		endpoint: reg.TokenEndpoint, clientID: reg.ClientID, clientSecret: secret, doer: doer,
		extra: resource, reg: reg,
	}, nil
}

// isPermanentRefreshFailure: RFC 6749 §5.2 invalid_grant, GitHub's
// bad_refresh_token, and Slack's invalid_refresh_token / token_revoked (sent
// as HTTP 200 {"ok": false, "error": ...}) mean the grant is dead. Anything
// else (invalid_client, a 5xx) is a deployment or transient problem and must
// not condemn the user's connection.
func isPermanentRefreshFailure(e *oauth2.Error) bool {
	switch e.Code {
	case oauth2.ErrCodeInvalidGrant, "bad_refresh_token", "invalid_refresh_token", "token_revoked":
		return true
	}
	return false
}

func refreshFailureClass(err error) string {
	var oerr *oauth2.Error
	if errors.As(err, &oerr) {
		if oerr.Code != "" {
			return oerr.Code
		}
		return fmt.Sprintf("http_%d", oerr.StatusCode)
	}
	return "network"
}

func mapStoreErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, core.ErrConnectionNotFound):
		return newError(CodeNotFound, "connection not found")
	case errors.Is(err, core.ErrConnectionNameTaken):
		return newError(CodeAlreadyExists, "a connection with that name already exists")
	case errors.Is(err, core.ErrGrantsModeNeedsPastedKey):
		return newError(CodeFailedPrecondition, "only an api_key or basic connection can be created with grants access")
	case errors.Is(err, core.ErrConnectionPinnedNotDefault):
		return newError(CodeFailedPrecondition, "a connection with allowed hosts is used only where a step names it")
	case errors.Is(err, core.ErrGenerationConflict):
		return newError(CodeUnavailable, "connection was updated concurrently; retry")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		var te *Error
		if errors.As(err, &te) {
			return err
		}
		return &Error{Code: CodeInternal, Message: "connection store error", Err: err}
	}
}
