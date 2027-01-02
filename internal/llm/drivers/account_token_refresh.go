// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/semaphore"
	"golang.org/x/sync/singleflight"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers/antigravity"
	"github.com/reliant-labs/reliant/internal/llm/drivers/claude"
	"github.com/reliant-labs/reliant/internal/llm/drivers/codex"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/logging"
)

// One refresh coordinator for every OAuth provider, keyed by ACCOUNT.
//
// Claude and Codex refresh tokens are SINGLE-USE: every exchange rotates the refresh token and
// invalidates the previous one. Two uncoordinated refreshes with the same token therefore race:
// the first wins and the second gets invalid_grant, which used to surface as a terminal
// "session expired" even though a good token had just been persisted. Coordination happens at
// two levels:
//
//  1. In-process: refreshGroup collapses concurrent refreshes of one account, so losers wait for
//     the winner and share its result. Two different accounts refresh independently.
//  2. Cross-process (api and worker share the DB): before consuming the refresh token the store
//     is re-read and a newer rotation adopted; persistence is a compare-and-swap on the consumed
//     refresh token; and a failed refresh re-checks the store once before surfacing.
//
// Antigravity (Google) does not rotate its refresh token, which removes the single-use hazard
// but not the need for the rest. Codex has no stored expiry: it is the exp claim of the JWT.
//
// A store that cannot be read stops the exchange: the held refresh token may already be used.
// A rotation that cannot be saved is held in memory and saved in the background, because the
// store's refresh token is dead by then. Per account, a refresh and that saver never run at the
// same time (accountState.lock).
//
// A refresh the provider REJECTS (invalid_grant) while the store, read again, holds no newer
// lineage marks the account needs-sign-in. That removes it from AvailableDrivers.Accounts, so
// the account router moves the chat to another account instead of failing it forever. A refresh
// that merely fails (network, 5xx, an unreadable store) never does: the credential is not in
// question.

// ProviderRefresh is one provider's token exchange: refresh token in, the new credential out.
// It carries whatever identity the provider's response states (see core.AccountTokens).
type ProviderRefresh func(refreshToken string) (core.AccountTokens, error)

var refreshGroup singleflight.Group // key: accountKey

func accountKey(userID, accountID string) string { return userID + "/" + accountID }

// errAccountStoreUnavailable marks a refresh left undecided because the account store could not
// be read. It says nothing about the credential, so trying again later is right.
var errAccountStoreUnavailable = errors.New("account store temporarily unavailable")

// unsavedRotation is a rotation the store has not recorded. The provider has already replaced
// the refresh token the store holds, so this is the only live credential left.
type unsavedRotation struct {
	// superseded is every refresh token used up since the last confirmed save, oldest first. The
	// store holds one of them: the first, or a later one when a save given up on landed after all.
	superseded []string
	next       core.AccountTokens      // what the save writes over any of them
	account    core.AccountWithSecrets // the account as the store should hold it
}

// isBehind says the store's refresh token is one this rotation supersedes.
func (r *unsavedRotation) isBehind(stored string) bool {
	return slices.Contains(r.superseded, stored)
}

// over is the account to use when the store holds stored: this rotation's while the store is
// behind it. r may be nil. Load r before reading stored: a save landing between the two then
// shows in the read.
func (r *unsavedRotation) over(stored *core.AccountWithSecrets) *core.AccountWithSecrets {
	if r != nil && r.isBehind(stored.Secrets.Refresh) {
		return &r.account
	}
	return stored
}

// accountState is what this process keeps per account, and loses when it stops.
type accountState struct {
	// lock is held by a refresh from start to end and by the saver for each attempt. Without it
	// the saver could write the rotation an exchange in flight has just used up, and that
	// exchange's own save would then be refused. It is a semaphore rather than a sync.Mutex so
	// that testing/synctest sees a waiter as blocked.
	lock *semaphore.Weighted
	// unsaved changes only under lock; the reloader and the poller read it without.
	unsaved atomic.Pointer[unsavedRotation]
	// saving says a saver is running. It changes only under lock, except after a panic.
	saving atomic.Bool
}

var accountStates sync.Map // key: accountKey, value: *accountState

func newAccountState() *accountState {
	return &accountState{lock: semaphore.NewWeighted(1)}
}

func accountStateOf(key string) *accountState {
	v, _ := accountStates.LoadOrStore(key, newAccountState())
	return v.(*accountState)
}

// unsavedRotationOf is the account's unsaved rotation, or nil.
func unsavedRotationOf(key string) *unsavedRotation {
	v, ok := accountStates.Load(key)
	if !ok {
		return nil
	}
	return v.(*accountState).unsaved.Load()
}

// hold takes the account's lock and returns its release.
func (a *accountState) hold() func() {
	_ = a.lock.Acquire(context.Background(), 1) // never done, so the wait cannot fail
	return func() { a.lock.Release(1) }
}

const (
	// accountSaveFirstDelay doubles after each of the saver's attempts, up to accountSaveMaxDelay.
	// The maximum bounds how long a store that is back can still hold the replaced token.
	accountSaveFirstDelay = 250 * time.Millisecond
	accountSaveMaxDelay   = 15 * time.Second
	// accountSaveGiveUpAfter is when the saver stops retrying one rotation. It is meant to
	// outlast any outage that gets repaired, while a save that can never work does not run for
	// the life of the process. The rotation is kept, and the next refresh tries it again.
	accountSaveGiveUpAfter = 24 * time.Hour
)

// accountStoreTimeout bounds each step that waits for the account store. The refresh runs on a
// detached context, so a store that hangs would otherwise hold the account's lock for ever.
var accountStoreTimeout = 5 * time.Second

// providerRefreshers is a REGISTRY with no default on purpose: a driver id with no entry gets no
// refresher, which fails visibly and immediately instead of silently calling another provider's
// token endpoint an hour after sign-in appeared to work.
var providerRefreshers = map[models.DriverID]ProviderRefresh{
	models.DriverID("claude"): func(rt string) (core.AccountTokens, error) {
		t, err := claude.RefreshClaudeTokens(rt)
		if err != nil {
			return core.AccountTokens{}, err
		}
		out := core.AccountTokens{
			Secret: t.AccessToken, Refresh: t.RefreshToken, ExpiresAt: t.ExpiresAt,
			Email: t.AccountEmail, OrganizationName: t.OrganizationName,
			ExternalAccountID: t.AccountUUID, OrganizationID: t.OrganizationUUID,
		}
		if t.AccountUUID != "" {
			out.IdentityKey = core.ClaudeIdentityKey(t.AccountUUID, t.OrganizationUUID)
		}
		return out, nil
	},
	models.DriverID("codex"): func(rt string) (core.AccountTokens, error) {
		t, err := codex.RefreshCodexTokens(rt)
		if err != nil {
			return core.AccountTokens{}, err
		}
		out := core.AccountTokens{
			Secret: t.AccessToken, Refresh: t.RefreshToken, IDToken: t.IDToken,
			ExpiresAt: codexTokenExpiry(t.AccessToken), ExternalAccountID: t.AccountID,
		}
		if id, ok := core.CodexIdentityFromJWT(t.IDToken, t.AccessToken); ok {
			out.IdentityKey, out.Email, out.PlanRaw, out.Plan = id.IdentityKey, id.Email, id.PlanRaw, id.Plan
			out.ExternalAccountID = id.ExternalAccountID
		}
		return out, nil
	},
	models.DriverID(antigravity.DriverID): func(rt string) (core.AccountTokens, error) {
		t, err := antigravity.RefreshAntigravityTokens(rt)
		if err != nil {
			return core.AccountTokens{}, err
		}
		out := core.AccountTokens{Secret: t.AccessToken, Refresh: t.RefreshToken, IDToken: t.IDToken, ExpiresAt: t.ExpiresAt}
		if id, ok := core.GoogleIdentityFromIDToken(t.IDToken); ok {
			out.IdentityKey, out.Email, out.ExternalAccountID = id.IdentityKey, id.Email, id.ExternalAccountID
		}
		return out, nil
	},
}

// codexTokenExpiry returns the expiry embedded in a Codex JWT access token. An unparseable token
// yields the zero time, which every caller treats as expired.
func codexTokenExpiry(accessToken string) time.Time {
	exp, err := codex.GetTokenExpiry(accessToken)
	if err != nil {
		return time.Time{}
	}
	return exp
}

// tokenExpired reports whether an account's access token needs refreshing before use.
func tokenExpired(provider, accessToken string, storedExpiry time.Time) bool {
	switch models.DriverID(provider) {
	case "codex":
		return codex.IsTokenExpired(accessToken)
	case models.DriverID(antigravity.DriverID):
		return antigravity.IsTokenExpired(storedExpiry)
	default:
		return claude.IsTokenExpired(storedExpiry)
	}
}

// accountExpiry is when an account's access token expires: derived for Codex, stored otherwise.
func accountExpiry(provider, accessToken string, storedExpiry time.Time) time.Time {
	if models.DriverID(provider) == "codex" {
		return codexTokenExpiry(accessToken)
	}
	return storedExpiry
}

func oauthTokensOf(a *core.AccountWithSecrets) llm.OAuthTokens {
	return llm.OAuthTokens{
		AccessToken:  a.Secrets.Secret,
		RefreshToken: a.Secrets.Refresh,
		ExpiresAt:    accountExpiry(a.Provider, a.Secrets.Secret, a.ExpiresAt),
	}
}

// CoordinatedAccountRefresh refreshes one account's OAuth tokens: single-flighted per
// (user, account), coordinated with other processes through the store, persisted with a
// compare-and-swap, and the result shared with every concurrent caller. held is the credential
// the caller used. The poller (accountlimits) and the LLM drivers both go through here, so a
// poll never consumes a refresh token a live request is about to consume.
func CoordinatedAccountRefresh(ctx context.Context, store AccountTokenStore, userID, accountID string, held llm.OAuthTokens, refresh ProviderRefresh) (llm.OAuthTokens, error) {
	// Detach from the caller's context: the exchange consumes a single-use refresh token, so once
	// started it must run to completion and persist. A cancelled workflow activity must not
	// orphan the rotation (which would permanently invalidate the session), and the result is
	// shared with concurrent callers, so it must not be tied to any one caller's lifetime.
	ctx = context.WithoutCancel(ctx)
	key := accountKey(userID, accountID)
	v, err, _ := refreshGroup.Do(key, func() (any, error) {
		a := accountStateOf(key)
		defer a.hold()()
		return refreshAndPersistAccount(ctx, a, store, userID, accountID, held, refresh)
	})
	if err != nil {
		return llm.OAuthTokens{}, err
	}
	return v.(llm.OAuthTokens), nil
}

// loadAccount returns the persisted account. A removed account is (nil, nil): an error means the
// store could not be read, so nothing is known about the account. dbconn.Unavailable tells whether
// that was the database not answering.
func loadAccount(ctx context.Context, store AccountTokenStore, userID, accountID string) (*core.AccountWithSecrets, error) {
	ctx, cancel := context.WithTimeout(ctx, accountStoreTimeout)
	defer cancel()
	a, err := store.GetProviderAccountWithSecrets(ctx, userID, accountID)
	if errors.Is(err, core.ErrProviderAccountNotFound) {
		return nil, nil
	}
	if err != nil {
		// Time and connections are the database's alone: the vault opens the secrets in this
		// process, with a key it reads from the same database.
		if ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", dbconn.ErrNoAnswer, err)
		} else {
			err = dbconn.MarkNoAnswer(err)
		}
		logging.WarnContext(ctx, "Failed to read persisted account tokens", "user_id", userID, "account_id", accountID, "error", err)
		return nil, err
	}
	return a, nil
}

// newerLive returns the stored tokens when they are a live credential other than the one held.
func newerLive(a *core.AccountWithSecrets, held llm.OAuthTokens) (llm.OAuthTokens, bool) {
	if a == nil || a.Secrets.Secret == "" || a.Secrets.Secret == held.AccessToken {
		return llm.OAuthTokens{}, false
	}
	if tokenExpired(a.Provider, a.Secrets.Secret, a.ExpiresAt) {
		return llm.OAuthTokens{}, false
	}
	return oauthTokensOf(a), true
}

// swapTokens is one attempt to save next over whichever of superseded the store holds. They are
// tried oldest first, the direction in which a save landing meanwhile moves the store.
func swapTokens(ctx context.Context, store AccountTokenStore, userID, accountID string, superseded []string, next core.AccountTokens) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, accountStoreTimeout)
	defer cancel()
	for _, expected := range superseded {
		if swapped, err := store.CompareAndSwapAccountTokens(ctx, userID, accountID, expected, next); err != nil || swapped {
			return swapped, err
		}
	}
	return false, nil
}

// saveUnsaved tries once to save the account's unsaved rotation. The caller holds a.lock and has
// seen that there is one. An error leaves it for another attempt; otherwise it is dropped: it is
// saved, or the store holds another sign-in, or the account is gone.
//
// It saves the tokens only. A placeholder identity is left to the next refresh that saves at
// once: an upsert this late could overwrite a newer sign-in or bring back a removed account.
func (a *accountState) saveUnsaved(ctx context.Context, store AccountTokenStore, userID, accountID string) error {
	r := a.unsaved.Load()
	swapped, err := swapTokens(ctx, store, userID, accountID, r.superseded, r.next)
	if err != nil {
		return err
	}
	a.unsaved.Store(nil)
	if !swapped {
		logging.WarnContext(ctx, "Dropped an unsaved account token rotation: an earlier attempt saved it, or the store holds another sign-in, or the account was removed",
			"user_id", userID, "account_id", accountID)
		return nil
	}
	logging.InfoContext(ctx, "Account OAuth tokens from an earlier refresh persisted", "user_id", userID, "account_id", accountID)
	return nil
}

// saveLater starts the account's saver unless it is running. The caller holds a.lock.
func (a *accountState) saveLater(ctx context.Context, store AccountTokenStore, userID, accountID string) {
	if a.saving.CompareAndSwap(false, true) {
		go a.runSaver(ctx, store, userID, accountID)
	}
}

// runSaver retries the unsaved rotation, backing off, until there is nothing left to save or it
// gives up. ctx is detached from the request that started it.
func (a *accountState) runSaver(ctx context.Context, store AccountTokenStore, userID, accountID string) {
	defer func() {
		if p := recover(); p != nil {
			a.saving.Store(false)
			logging.ErrorContext(ctx, "Saving refreshed account tokens panicked", "user_id", userID, "account_id", accountID, "panic", p)
		}
	}()
	var (
		trying   *unsavedRotation
		giveUpAt time.Time
	)
	// turn makes one attempt and reports that the saver is finished.
	turn := func() bool {
		defer a.hold()()
		r := a.unsaved.Load()
		if r != nil {
			if r != trying { // a later refresh replaced it: it gets its own time
				trying, giveUpAt = r, time.Now().Add(accountSaveGiveUpAfter)
			}
			err := a.saveUnsaved(ctx, store, userID, accountID)
			if err != nil && time.Now().Before(giveUpAt) {
				return false
			}
			if err != nil {
				logging.WarnContext(ctx, "Giving up saving refreshed account tokens until the next refresh",
					"user_id", userID, "account_id", accountID, "error", err)
			}
		}
		// Under the lock, so a rotation stored from now on starts a new saver.
		a.saving.Store(false)
		return true
	}
	for delay := accountSaveFirstDelay; ; delay = min(2*delay, accountSaveMaxDelay) {
		time.Sleep(delay)
		if turn() {
			return
		}
	}
}

func refreshAndPersistAccount(ctx context.Context, a *accountState, store AccountTokenStore, userID, accountID string, held llm.OAuthTokens, refresh ProviderRefresh) (llm.OAuthTokens, error) {
	provider := "account"
	// A rotation still unsaved from an earlier refresh is tried once more before anything else.
	pending := a.unsaved.Load()
	if pending != nil {
		if err := a.saveUnsaved(ctx, store, userID, accountID); err != nil {
			a.saveLater(ctx, store, userID, accountID) // in case it had given up
		}
	}
	stored, err := loadAccount(ctx, store, userID, accountID)
	if err != nil {
		if pending != nil {
			if live, ok := newerLive(&pending.account, held); ok {
				return live, nil
			}
		}
		// No exchange: presenting a refresh token that was already used can end the sign-in.
		return llm.OAuthTokens{}, fmt.Errorf("%s token refresh postponed: %w: %w", provider, errAccountStoreUnavailable, err)
	}
	pending = a.unsaved.Load()
	if pending != nil && (stored == nil || !pending.isBehind(stored.Secrets.Refresh)) {
		a.unsaved.Store(nil)
		pending = nil
	}
	switch {
	case pending != nil:
		// The store is behind this process: what it holds has already been replaced.
		provider = stored.Provider
		if live, ok := newerLive(&pending.account, held); ok {
			return live, nil
		}
		held.RefreshToken = pending.next.Refresh
	case stored != nil:
		provider = stored.Provider
		if live, ok := newerLive(stored, held); ok {
			logging.InfoContext(ctx, "Account tokens already rotated elsewhere; adopting persisted tokens instead of refreshing",
				"user_id", userID, "account_id", accountID, "expires_at", live.ExpiresAt)
			return live, nil
		}
		// The store owns the refresh-token lineage: if a different refresh token is persisted
		// (rotated, but already near expiry again), consume that one rather than our stale copy.
		if stored.Secrets.Refresh != "" {
			held.RefreshToken = stored.Secrets.Refresh
		}
	}
	if held.RefreshToken == "" {
		return llm.OAuthTokens{}, fmt.Errorf("%s token refresh failed: no refresh token available", provider)
	}

	consumed := held.RefreshToken
	// superseded is what the save replaces: the token presented and, while this process is ahead
	// of the store, every one before it.
	superseded := []string{consumed}
	if pending != nil {
		superseded = append(slices.Clone(pending.superseded), consumed)
	}
	var (
		next    core.AccountTokens
		rerr    error
		retried bool
	)
	for {
		next, rerr = refresh(consumed)
		if rerr == nil {
			break
		}
		// The refresh token may have been consumed elsewhere in the window since our re-read
		// (the store now holds a newer rotation from another process). Adopt that lineage
		// rather than surface a terminal error for a session that is actually fine.
		adopted, retryWith, readErr := adoptNewerLineage(ctx, store, userID, accountID, held, superseded)
		if adopted != nil {
			a.unsaved.Store(nil)
			logging.WarnContext(ctx, "Account token refresh failed but another writer rotated the tokens; adopting them",
				"user_id", userID, "account_id", accountID, "error", rerr)
			return *adopted, nil
		}
		if retryWith != "" && !retried {
			a.unsaved.Store(nil)
			pending, retried = nil, true
			consumed, superseded = retryWith, []string{retryWith}
			continue
		}
		if readErr != nil && errors.Is(rerr, llm.ErrRefreshRejected) {
			// The rejection may only mean another process used the token first, which the store
			// would show. The provider's wording is logged, not returned: it asks for a sign-in.
			logging.WarnContext(ctx, "Account refresh token rejected but the store cannot be checked for a newer one",
				"user_id", userID, "account_id", accountID, "error", rerr)
			return llm.OAuthTokens{}, fmt.Errorf("%s token refresh undecided: %w: %w", provider, errAccountStoreUnavailable, readErr)
		}
		if errors.Is(rerr, llm.ErrRefreshRejected) && retryWith == "" {
			a.unsaved.Store(nil)
			markNeedsReauth(ctx, store, userID, accountID, superseded, rerr)
		}
		return llm.OAuthTokens{}, fmt.Errorf("%s token refresh failed: %w", provider, rerr)
	}

	// A provider that does not rotate answers without a refresh token: the one presented stays
	// good, and is written when the store does not have it yet.
	if next.Refresh == "" && pending != nil {
		next.Refresh = consumed
	}
	newState := llm.OAuthTokens{AccessToken: next.Secret, RefreshToken: next.Refresh, ExpiresAt: next.ExpiresAt}
	if newState.RefreshToken == "" {
		newState.RefreshToken = consumed
	}
	// Once rotated, the stored refresh token is dead and losing this one ends the sign-in.
	rotated := pending != nil || newState.RefreshToken != consumed

	// Persist with compare-and-swap: only overwrite the row if the stored refresh token is still
	// one we replaced. If a concurrent rotation won, its lineage is live and must not be
	// clobbered.
	swapped, casErr := swapTokens(ctx, store, userID, accountID, superseded, next)
	switch {
	case casErr != nil:
		// Still return the fresh tokens: a persistence failure must not fail the request that
		// triggered the refresh.
		if rotated && stored != nil {
			account := *stored
			account.Secrets.Secret, account.Secrets.Refresh, account.ExpiresAt = next.Secret, next.Refresh, next.ExpiresAt
			a.unsaved.Store(&unsavedRotation{superseded: superseded, next: next, account: account})
			a.saveLater(ctx, store, userID, accountID)
		}
		logging.WarnContext(ctx, "Failed to persist refreshed account tokens; continuing with in-memory tokens",
			"user_id", userID, "account_id", accountID, "error", casErr)
	case !swapped:
		// A concurrent rotation was persisted first (or the account was removed). Prefer the
		// persisted lineage when it is live; otherwise use ours in memory only.
		a.unsaved.Store(nil)
		current, _ := loadAccount(ctx, store, userID, accountID) // unreadable: ours will do
		if live, ok := newerLive(current, llm.OAuthTokens{}); ok {
			logging.WarnContext(ctx, "Account token refresh raced a concurrent rotation; adopting persisted tokens",
				"user_id", userID, "account_id", accountID)
			return live, nil
		}
		logging.WarnContext(ctx, "Account token rotation not persisted (stored refresh token changed or account removed); continuing with in-memory tokens",
			"user_id", userID, "account_id", accountID)
	default:
		a.unsaved.Store(nil)
		logging.InfoContext(ctx, "Account OAuth tokens refreshed and persisted", "user_id", userID, "account_id", accountID, "expires_at", next.ExpiresAt)
		rewriteIdentity(ctx, store, stored, next, newState)
	}
	return newState, nil
}

// adoptNewerLineage looks for a rotation someone else persisted. It returns the live tokens to
// adopt, or the refresh token to retry with when the lineage moved but its access token is not
// usable yet. An error means the store could not be read, so neither is known. superseded ends
// with the refresh token just presented; the ones before it are older than what this process has.
func adoptNewerLineage(ctx context.Context, store AccountTokenStore, userID, accountID string, held llm.OAuthTokens, superseded []string) (*llm.OAuthTokens, string, error) {
	older, consumed := superseded[:len(superseded)-1], superseded[len(superseded)-1]
	stored, err := loadAccount(ctx, store, userID, accountID)
	if err != nil {
		return nil, "", err
	}
	if stored != nil && slices.Contains(older, stored.Secrets.Refresh) {
		return nil, "", nil
	}
	if live, ok := newerLive(stored, held); ok {
		return &live, "", nil
	}
	if stored != nil && stored.Secrets.Refresh != "" && stored.Secrets.Refresh != consumed {
		return nil, stored.Secrets.Refresh, nil
	}
	return nil, "", nil
}

// markNeedsReauth marks the account after the provider rejected the last of superseded. Another
// process can save a newer token between our check of the store and the mark, so the store is read
// once more, and a mark that no longer fits what it holds is lifted.
func markNeedsReauth(ctx context.Context, store AccountTokenStore, userID, accountID string, superseded []string, cause error) {
	if err := patchNeedsReauth(ctx, store, userID, accountID, "the provider rejected the saved sign-in: "+cause.Error()); err != nil {
		if !errors.Is(err, core.ErrProviderAccountNotFound) {
			logging.WarnContext(ctx, "Failed to mark an account as needing sign-in", "user_id", userID, "account_id", accountID, "error", err)
		}
		return
	}
	stored, err := loadAccount(ctx, store, userID, accountID)
	if err == nil && stored != nil && stored.Secrets.Refresh != "" && !slices.Contains(superseded, stored.Secrets.Refresh) {
		if err := patchNeedsReauth(ctx, store, userID, accountID, ""); err != nil {
			logging.WarnContext(ctx, "Failed to lift an account's needs-sign-in mark", "user_id", userID, "account_id", accountID, "error", err)
		}
		return
	}
	logging.WarnContext(ctx, "Account refresh token rejected and no newer lineage exists; account needs sign-in",
		"user_id", userID, "account_id", accountID)
}

// patchNeedsReauth sets the account's needs-sign-in mark, or lifts it when reason is empty.
func patchNeedsReauth(ctx context.Context, store AccountTokenStore, userID, accountID, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, accountStoreTimeout)
	defer cancel()
	_, err := store.PatchProviderAccount(ctx, userID, accountID, core.AccountPatch{NeedsReauth: &reason})
	return err
}

// rewriteIdentity replaces a placeholder identity with the one the refresh response
// states (design §3.3). The store merges with an account that already owns that identity.
func rewriteIdentity(ctx context.Context, store AccountTokenStore, before *core.AccountWithSecrets, next core.AccountTokens, state llm.OAuthTokens) {
	if before == nil || next.IdentityKey == "" || next.IdentityKey == before.IdentityKey || !core.IsPlaceholderIdentityKey(before.IdentityKey) {
		return
	}
	first := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	ctx, cancel := context.WithTimeout(ctx, accountStoreTimeout)
	defer cancel()
	_, _, err := store.UpsertProviderAccount(ctx, core.AccountUpsert{
		UserID: before.UserID, Provider: before.Provider, AuthKind: before.AuthKind,
		IdentityKey:       next.IdentityKey,
		Email:             first(next.Email, before.Email),
		ExternalAccountID: first(next.ExternalAccountID, before.ExternalAccountID),
		OrganizationID:    first(next.OrganizationID, before.OrganizationID),
		OrganizationName:  first(next.OrganizationName, before.OrganizationName),
		Plan:              first(next.Plan, before.Plan),
		PlanRaw:           first(next.PlanRaw, before.PlanRaw),
		KeyHint:           before.KeyHint,
		Scope:             before.Scope,
		Secrets:           core.AccountSecrets{Secret: next.Secret, Refresh: state.RefreshToken, IDToken: next.IDToken},
		ExpiresAt:         next.ExpiresAt,
		ReplaceIdentityOf: before.IdentityKey,
	})
	if err != nil {
		logging.WarnContext(ctx, "Failed to rewrite the account's placeholder identity after refresh",
			"user_id", before.UserID, "account_id", before.ID, "error", err)
	}
}

// accountTokenRepo returns the store backing the global API key provider.
func accountTokenRepo() (AccountTokenStore, error) {
	providerMu.Lock()
	defer providerMu.Unlock()
	if globalAPIKeyProvider == nil || globalAPIKeyProvider.repo == nil {
		return nil, fmt.Errorf("API key provider not initialized")
	}
	return globalAPIKeyProvider.repo, nil
}

// buildAccountRefresher returns the refresher/reloader pair for one account. The transport
// interceptor calls them without any database knowledge.
func buildAccountRefresher(ctx context.Context, driverID models.DriverID, userID, accountID string, refresh ProviderRefresh) (func(llm.OAuthTokens) (llm.OAuthTokens, error), func() (*llm.OAuthTokens, error)) {
	refresher := func(held llm.OAuthTokens) (llm.OAuthTokens, error) {
		repo, err := accountTokenRepo()
		if err != nil {
			return llm.OAuthTokens{}, fmt.Errorf("%s token refresh failed: %w", driverID, err)
		}
		return CoordinatedAccountRefresh(ctx, repo, userID, accountID, held, refresh)
	}
	// The reloader re-reads the persisted tokens so a driver can recover from a 401 caused by
	// another process rotating them after this driver loaded its credentials.
	reloader := func() (*llm.OAuthTokens, error) {
		repo, err := accountTokenRepo()
		if err != nil {
			return nil, err
		}
		unsaved := unsavedRotationOf(accountKey(userID, accountID))
		stored, err := loadAccount(context.WithoutCancel(ctx), repo, userID, accountID)
		if err != nil || stored == nil {
			return nil, err
		}
		tokens := oauthTokensOf(unsaved.over(stored))
		return &tokens, nil
	}
	return refresher, reloader
}

// RefreshingTokens hands out a usable access token for one account, refreshing it first through
// the coordinator when it has expired. It is the accountlimits.TokenSource the usage poller runs
// on. An account whose provider has no OAuth refresh path (an API key) just returns its secret.
type RefreshingTokens struct {
	Store AccountTokenStore
	// Exchange overrides the provider's token exchange (nil = the provider's real endpoint). It
	// exists so a caller's tests never reach a vendor.
	Exchange func(provider string) ProviderRefresh
}

// AccessToken implements accountlimits.TokenSource.
func (s RefreshingTokens) AccessToken(ctx context.Context, userID, accountID string) (string, error) {
	unsaved := unsavedRotationOf(accountKey(userID, accountID))
	acct, err := s.Store.GetProviderAccountWithSecrets(ctx, userID, accountID)
	if err != nil {
		return "", err
	}
	acct = unsaved.over(acct)
	refresh, ok := providerRefreshers[models.DriverID(acct.Provider)]
	if ok && s.Exchange != nil {
		refresh = s.Exchange(acct.Provider)
	}
	if !ok || acct.Secrets.Refresh == "" || !tokenExpired(acct.Provider, acct.Secrets.Secret, acct.ExpiresAt) {
		return acct.Secrets.Secret, nil
	}
	tokens, err := CoordinatedAccountRefresh(ctx, s.Store, userID, accountID, oauthTokensOf(acct), refresh)
	if err != nil {
		return "", err
	}
	return tokens.AccessToken, nil
}
