// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
)

// Codex access tokens are JWTs whose exp claim IS the expiry, so these tests mint real
// (unsigned) JWTs. Nothing in the refresh path verifies the signature.
func mintCodexJWT(t *testing.T, accountID string, expiry time.Time) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, err := json.Marshal(map[string]any{
		"exp":                         expiry.Unix(),
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": accountID},
	})
	require.NoError(t, err)
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

// fakeAccountStore is an in-memory AccountTokenStore with hooks to simulate another process
// mutating the account between reads.
type fakeAccountStore struct {
	mu       sync.Mutex
	accounts map[string]*core.AccountWithSecrets
	getCalls int
	casCalls int
	patched  map[string]string
	upserts  []core.AccountUpsert
	// onGet runs (with the 1-based read count) before each read.
	onGet func(callNum int, s *fakeAccountStore)
	// getErr and casErr, while set, fail every read or save: the store is unavailable.
	getErr, casErr error
	// onSave runs before each save, outside mu so it may take time; an error fails that save.
	onSave func(next core.AccountTokens) error
	// onPatch runs before each patch.
	onPatch func(s *fakeAccountStore)
}

func newFakeStore(accts ...*core.AccountWithSecrets) *fakeAccountStore {
	s := &fakeAccountStore{accounts: map[string]*core.AccountWithSecrets{}, patched: map[string]string{}}
	for _, a := range accts {
		c := *a // the store owns its copy: tests keep the original as the caller's held view
		s.accounts[a.ID] = &c
	}
	return s
}

func (s *fakeAccountStore) GetProviderAccountWithSecrets(_ context.Context, _, accountID string) (*core.AccountWithSecrets, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCalls++
	if s.onGet != nil {
		s.onGet(s.getCalls, s)
	}
	if s.getErr != nil {
		return nil, s.getErr
	}
	a, ok := s.accounts[accountID]
	if !ok {
		return nil, core.ErrProviderAccountNotFound
	}
	c := *a
	return &c, nil
}

func (s *fakeAccountStore) CompareAndSwapAccountTokens(_ context.Context, _, accountID, expected string, next core.AccountTokens) (bool, error) {
	s.mu.Lock()
	onSave := s.onSave
	s.mu.Unlock()
	if onSave != nil {
		if err := onSave(next); err != nil {
			return false, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.casCalls++
	if s.casErr != nil {
		return false, s.casErr
	}
	a, ok := s.accounts[accountID]
	if !ok || a.Secrets.Refresh != expected {
		return false, nil
	}
	a.Secrets.Secret = next.Secret
	if next.Refresh != "" {
		a.Secrets.Refresh = next.Refresh
	}
	a.ExpiresAt = next.ExpiresAt
	a.NeedsReauthAt = nil // as the store does
	return true, nil
}

func (s *fakeAccountStore) PatchProviderAccount(_ context.Context, _, accountID string, p core.AccountPatch) (core.ProviderAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onPatch != nil {
		s.onPatch(s)
	}
	a, ok := s.accounts[accountID]
	if !ok {
		return core.ProviderAccount{}, core.ErrProviderAccountNotFound
	}
	if p.NeedsReauth != nil {
		s.patched[accountID] = *p.NeedsReauth
		if *p.NeedsReauth == "" {
			a.NeedsReauthAt = nil
		} else {
			now := time.Now()
			a.NeedsReauthAt = &now
		}
	}
	return a.ProviderAccount, nil
}

func (s *fakeAccountStore) UpsertProviderAccount(_ context.Context, u core.AccountUpsert) (core.ProviderAccount, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upserts = append(s.upserts, u)
	for _, a := range s.accounts {
		if a.IdentityKey == u.ReplaceIdentityOf {
			a.IdentityKey = u.IdentityKey
			a.Secrets = u.Secrets
		}
	}
	return core.ProviderAccount{}, false, nil
}

func (s *fakeAccountStore) set(id string, f func(a *core.AccountWithSecrets)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.accounts[id])
}

// fail makes reads and saves answer these errors from now on; nil means they work.
func (s *fakeAccountStore) fail(get, save error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getErr, s.casErr = get, save
}

// account is the stored account, or the zero value when it was removed.
func (s *fakeAccountStore) account(id string) core.AccountWithSecrets {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.accounts[id]; ok {
		return *a
	}
	return core.AccountWithSecrets{}
}

func (s *fakeAccountStore) saveCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.casCalls
}

func claudeAcct(id, access, refresh string, expires time.Time) *core.AccountWithSecrets {
	return &core.AccountWithSecrets{
		ProviderAccount: core.ProviderAccount{ID: id, UserID: "u1", Provider: "claude", AuthKind: core.AuthKindOAuth,
			IdentityKey: core.ClaudeIdentityKey("acct-"+id, "org"), ExpiresAt: expires},
		Secrets: core.AccountSecrets{Secret: access, Refresh: refresh},
	}
}

func expired() time.Time { return time.Now().Add(-time.Hour) }
func live() time.Time    { return time.Now().Add(8 * time.Hour) }

func held(a *core.AccountWithSecrets) llm.OAuthTokens {
	return llm.OAuthTokens{AccessToken: a.Secrets.Secret, RefreshToken: a.Secrets.Refresh, ExpiresAt: a.ExpiresAt}
}

func rotateTo(access, refresh string) ProviderRefresh {
	return func(string) (core.AccountTokens, error) {
		return core.AccountTokens{Secret: access, Refresh: refresh, ExpiresAt: live()}, nil
	}
}

// N concurrent callers of ONE account hold the same expired access token and the same
// single-use refresh token. Exactly one exchange happens and everyone shares its result.
func TestAccountRefresh_SingleFlightCollapsesConcurrentCallersOfOneAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct := claudeAcct("a1", "old", "rt-1", expired())
		store := newFakeStore(acct)
		var calls atomic.Int32
		release := make(chan struct{})
		refresh := func(rt string) (core.AccountTokens, error) {
			calls.Add(1)
			<-release
			if rt != "rt-1" {
				return core.AccountTokens{}, errors.New("claude session expired: please reconnect Claude")
			}
			return core.AccountTokens{Secret: "new", Refresh: "rt-2", ExpiresAt: live()}, nil
		}

		const n = 8
		var wg sync.WaitGroup
		results := make([]llm.OAuthTokens, n)
		errs := make([]error, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i], errs[i] = CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), refresh)
			}()
		}
		synctest.Wait() // every caller is parked: one in the exchange, the rest behind it
		close(release)
		wg.Wait()

		assert.EqualValues(t, 1, calls.Load(), "one account, one upstream exchange")
		for i := range n {
			require.NoError(t, errs[i])
			assert.Equal(t, "new", results[i].AccessToken)
			assert.Equal(t, "rt-2", results[i].RefreshToken)
		}
		assert.Equal(t, "rt-2", store.accounts["a1"].Secrets.Refresh, "the rotation is persisted")
	})
}

// Two accounts of the same provider refresh at the same time without waiting on each other.
func TestAccountRefresh_DifferentAccountsRefreshConcurrently(t *testing.T) {
	a1 := claudeAcct("a1", "old1", "rt-a1", expired())
	a2 := claudeAcct("a2", "old2", "rt-a2", expired())
	store := newFakeStore(a1, a2)

	var inFlight, peak atomic.Int32
	gate := make(chan struct{})
	refresh := func(rt string) (core.AccountTokens, error) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		select {
		case <-gate:
		case <-time.After(5 * time.Second):
		}
		inFlight.Add(-1)
		return core.AccountTokens{Secret: "new-" + rt, Refresh: rt + "-next", ExpiresAt: live()}, nil
	}

	var wg sync.WaitGroup
	got := make([]llm.OAuthTokens, 2)
	for i, a := range []*core.AccountWithSecrets{a1, a2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _ = CoordinatedAccountRefresh(context.Background(), store, "u1", a.ID, held(a), refresh)
		}()
	}
	require.Eventually(t, func() bool { return peak.Load() == 2 }, 30*time.Second, 5*time.Millisecond,
		"both accounts must be inside their exchange at the same time")
	close(gate)
	wg.Wait()

	assert.Equal(t, "new-rt-a1", got[0].AccessToken)
	assert.Equal(t, "new-rt-a2", got[1].AccessToken)
	assert.Equal(t, "rt-a1-next", store.accounts["a1"].Secrets.Refresh)
	assert.Equal(t, "rt-a2-next", store.accounts["a2"].Secrets.Refresh)
}

// Another process already rotated the tokens: adopt them, spend no refresh token.
func TestAccountRefresh_AdoptsTokensRotatedByAnotherProcess(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	store.set("a1", func(a *core.AccountWithSecrets) {
		a.Secrets = core.AccountSecrets{Secret: "fresh", Refresh: "rt-2"}
		a.ExpiresAt = live()
	})

	var calls atomic.Int32
	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		calls.Add(1)
		return core.AccountTokens{}, errors.New("must not be called")
	})
	require.NoError(t, err)
	assert.Equal(t, "fresh", got.AccessToken)
	assert.Zero(t, calls.Load())
}

// The store owns the lineage: if the persisted refresh token differs (rotated but already near
// expiry again), that one is consumed, not our stale copy.
func TestAccountRefresh_ConsumesPersistedRefreshTokenLineage(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-OLD", expired())
	store := newFakeStore(acct)
	store.set("a1", func(a *core.AccountWithSecrets) { a.Secrets.Refresh = "rt-NEW" })

	var used string
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(rt string) (core.AccountTokens, error) {
		used = rt
		return core.AccountTokens{Secret: "n", Refresh: "rt-3", ExpiresAt: live()}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "rt-NEW", used)
}

// Our exchange fails with invalid_grant because another process consumed the token first and
// persisted a rotation: adopt it rather than report a dead session.
func TestAccountRefresh_RefreshFailureAdoptsConcurrentRotation(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	reads := 0
	store.onGet = func(n int, s *fakeAccountStore) {
		reads = n
		if n == 2 { // the re-read after our exchange failed
			a := s.accounts["a1"]
			a.Secrets = core.AccountSecrets{Secret: "winner", Refresh: "rt-2"}
			a.ExpiresAt = live()
		}
	}
	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
	})
	require.NoError(t, err)
	assert.Equal(t, "winner", got.AccessToken)
	assert.Empty(t, store.patched, "a recovered session is not marked needing sign-in")
	assert.GreaterOrEqual(t, reads, 2)
}

// Our exchange wins but another writer persisted first: the CAS loses and the persisted live
// lineage wins.
func TestAccountRefresh_CASLoserAdoptsPersistedTokens(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	refresh := func(string) (core.AccountTokens, error) {
		// Another process persists between our exchange and our CAS.
		store.set("a1", func(a *core.AccountWithSecrets) {
			a.Secrets = core.AccountSecrets{Secret: "theirs", Refresh: "rt-X"}
			a.ExpiresAt = live()
		})
		return core.AccountTokens{Secret: "ours", Refresh: "rt-2", ExpiresAt: live()}, nil
	}
	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), refresh)
	require.NoError(t, err)
	assert.Equal(t, "theirs", got.AccessToken)
	assert.Equal(t, "rt-X", store.accounts["a1"].Secrets.Refresh, "their lineage is not clobbered")
}

// invalid_grant with no newer lineage anywhere: the account needs sign-in, which takes it out of
// resolution so a chat moves to another account instead of failing forever.
func TestAccountRefresh_RejectedGrantWithNoNewerLineageMarksNeedsSignIn(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reconnect Claude", "the reconnect message still reaches the caller")
	assert.ErrorIs(t, err, llm.ErrRefreshRejected)
	assert.Contains(t, store.patched["a1"], "rejected", "the account is marked needing sign-in")
}

// A refresh that merely FAILS (network, 5xx) says nothing about the credential and must not
// sign the user out.
func TestAccountRefresh_TransientFailureDoesNotMarkNeedsSignIn(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{}, errors.New("dial tcp: connection reset")
	})
	require.Error(t, err)
	assert.Empty(t, store.patched)
}

func TestAccountRefresh_NoRefreshTokenIsATerminalError(t *testing.T) {
	acct := claudeAcct("a1", "stale", "", expired())
	store := newFakeStore(acct)
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), rotateTo("x", "y"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no refresh token")
}

// A concurrent disconnect deleted the account: the refresh must not resurrect it.
func TestAccountRefresh_DoesNotResurrectARemovedAccount(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	refresh := func(string) (core.AccountTokens, error) {
		store.mu.Lock()
		delete(store.accounts, "a1")
		store.mu.Unlock()
		return core.AccountTokens{Secret: "ours", Refresh: "rt-2", ExpiresAt: live()}, nil
	}
	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), refresh)
	require.NoError(t, err, "the request that triggered the refresh still gets its token")
	assert.Equal(t, "ours", got.AccessToken)
	_, exists := store.accounts["a1"]
	assert.False(t, exists)
}

// The first refresh response states the account's real identity: a placeholder is
// rewritten in place (design §3.3).
func TestAccountRefresh_RewritesPlaceholderIdentity(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	acct.IdentityKey = core.PlaceholderIdentityKey("row-1")
	store := newFakeStore(acct)
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{Secret: "n", Refresh: "rt-2", ExpiresAt: live(),
			IdentityKey: core.ClaudeIdentityKey("real", "org"), ExternalAccountID: "real", OrganizationID: "org", Email: "a@x.com"}, nil
	})
	require.NoError(t, err)
	require.Len(t, store.upserts, 1)
	assert.Equal(t, core.PlaceholderIdentityKey("row-1"), store.upserts[0].ReplaceIdentityOf)
	assert.Equal(t, core.ClaudeIdentityKey("real", "org"), store.upserts[0].IdentityKey)
	assert.Equal(t, core.ClaudeIdentityKey("real", "org"), store.accounts["a1"].IdentityKey)
}

// An account whose identity is already real is never rewritten.
func TestAccountRefresh_RealIdentityIsLeftAlone(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{Secret: "n", Refresh: "rt-2", ExpiresAt: live(), IdentityKey: core.ClaudeIdentityKey("other", "org")}, nil
	})
	require.NoError(t, err)
	assert.Empty(t, store.upserts)
}

// Google does not rotate the refresh token: a response without one keeps the grant we consumed.
func TestAccountRefresh_KeepsRefreshTokenWhenProviderDoesNotRotate(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{Secret: "n", ExpiresAt: live()}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "rt-1", got.RefreshToken)
	assert.Equal(t, "rt-1", store.accounts["a1"].Secrets.Refresh)
}

// Codex has no stored expiry: it is the JWT's exp claim, for the refresh decision and the result.
func TestAccountRefresh_CodexExpiryIsDerivedFromTheJWT(t *testing.T) {
	exp := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	fresh := mintCodexJWT(t, "chatgpt-1", exp)
	acct := &core.AccountWithSecrets{
		ProviderAccount: core.ProviderAccount{ID: "c1", UserID: "u1", Provider: "codex", AuthKind: core.AuthKindOAuth},
		Secrets:         core.AccountSecrets{Secret: mintCodexJWT(t, "chatgpt-1", expired()), Refresh: "rt-1"},
	}
	store := newFakeStore(acct)
	require.True(t, tokenExpired("codex", acct.Secrets.Secret, acct.ExpiresAt))

	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "c1", oauthTokensOf(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{Secret: fresh, Refresh: "rt-2", ExpiresAt: codexTokenExpiry(fresh)}, nil
	})
	require.NoError(t, err)
	assert.True(t, exp.Equal(got.ExpiresAt))
	assert.False(t, tokenExpired("codex", fresh, time.Time{}))
}

func TestProviderRefreshersHaveNoDefault(t *testing.T) {
	for _, id := range []string{"claude", "codex", "antigravity"} {
		assert.Contains(t, providerRefreshers, models.DriverID(id))
	}
	assert.NotContains(t, providerRefreshers, models.DriverID("anthropic"), "an API key has no OAuth refresher")
	assert.NotContains(t, providerRefreshers, models.DriverID("copilot"))
	assert.Len(t, providerRefreshers, 3, fmt.Sprint(providerRefreshers))
}

var errStoreDown = errors.New("store unavailable")

// freshAccountState gives a test its own process memory for the account u1/a1.
func freshAccountState(t *testing.T) {
	t.Helper()
	accountStates.Delete(accountKey("u1", "a1"))
	t.Cleanup(func() { accountStates.Delete(accountKey("u1", "a1")) })
}

// advance moves a synctest bubble's fake clock and waits for the saver to be idle again.
func advance(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// requireSettled asserts that nothing is left unsaved and no saver is running for u1/a1.
func requireSettled(t *testing.T) {
	t.Helper()
	a := accountStateOf(accountKey("u1", "a1"))
	assert.Nil(t, a.unsaved.Load(), "nothing left unsaved")
	assert.False(t, a.saving.Load(), "no saver left running")
}

// exchangeOnce rotates the refresh token want and rejects any other. used records what was
// presented, which is how a test sees a token presented twice. lifetime is the returned access
// token's: one shorter than the refresh buffer is due again at once.
func exchangeOnce(used *[]string, want, access, refresh string, lifetime time.Duration) ProviderRefresh {
	return func(rt string) (core.AccountTokens, error) {
		*used = append(*used, rt)
		if rt != want {
			return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
		}
		return core.AccountTokens{Secret: access, Refresh: refresh, ExpiresAt: time.Now().Add(lifetime)}, nil
	}
}

// unsavedAccount refreshes u1/a1 against a store that takes no saves, leaving the rotation
// rt-1 -> rt-2 unsaved and the saver running. Call it inside a synctest bubble.
func unsavedAccount(t *testing.T, lifetime time.Duration) (*core.AccountWithSecrets, *fakeAccountStore) {
	t.Helper()
	freshAccountState(t)
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	store.fail(nil, errStoreDown)
	// Also after a failed assertion: a saver still asleep when a bubble ends is a panic that
	// hides the failure.
	t.Cleanup(func() {
		store.fail(nil, nil)
		advance(accountSaveMaxDelay)
	})
	var used []string
	got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), exchangeOnce(&used, "rt-1", "new", "rt-2", lifetime))
	require.NoError(t, err)
	require.Equal(t, "new", got.AccessToken)
	return acct, store
}

// An unreadable store may hold a newer refresh token than ours: ours is not presented.
func TestAccountRefresh_UnreadableStoreSkipsTheExchange(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	store.getErr = errStoreDown

	var used []string
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), exchangeOnce(&used, "rt-1", "new", "rt-2", time.Hour))

	require.ErrorIs(t, err, errStoreDown)
	assert.ErrorIs(t, err, errAccountStoreUnavailable)
	assert.NotErrorIs(t, err, llm.ErrRefreshRejected)
	assert.Empty(t, used, "no exchange")
	assert.Empty(t, store.patched)
}

// The request does not wait for a save that fails, and the rotation reaches the store after a
// longer outage with no further refresh.
func TestAccountRefresh_SaverPersistsTheRotationOnceTheStoreIsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // fake clock
		start := time.Now()
		_, store := unsavedAccount(t, time.Hour)
		assert.Zero(t, time.Since(start), "the request does not wait")

		advance(5 * time.Minute)
		assert.Equal(t, "rt-1", store.account("a1").Secrets.Refresh)
		assert.Less(t, store.saveCalls(), 40, "the saver backs off")

		store.fail(nil, nil)
		advance(accountSaveMaxDelay)

		assert.Equal(t, "rt-2", store.account("a1").Secrets.Refresh)
		assert.Empty(t, store.patched)
		requireSettled(t)
	})
}

// A save that hangs is cut off, and saved by the saver.
func TestAccountRefresh_HungSaveIsCutOffAndRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		freshAccountState(t)
		acct := claudeAcct("a1", "stale", "rt-1", expired())
		store := newFakeStore(acct)
		hanging := &hangFirstSave{fakeAccountStore: store}
		t.Cleanup(func() { advance(accountSaveMaxDelay) })

		var used []string
		start := time.Now()
		_, err := CoordinatedAccountRefresh(context.Background(), hanging, "u1", "a1", held(acct), exchangeOnce(&used, "rt-1", "new", "rt-2", time.Hour))
		require.NoError(t, err)
		assert.Equal(t, accountStoreTimeout, time.Since(start))

		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-2", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// A store that hangs on a read must not keep the refresh from the rotation this process holds.
func TestAccountRefresh_HungReadIsCutOffAndAnsweredFromMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, 3*time.Hour)

		start := time.Now()
		got, err := CoordinatedAccountRefresh(context.Background(), hangReads{store}, "u1", "a1", held(acct), rotateTo("unused", "unused"))
		require.NoError(t, err)
		assert.Equal(t, "new", got.AccessToken)
		assert.Equal(t, accountStoreTimeout, time.Since(start))
	})
}

// Marking the account waits for the store no longer than a read does.
func TestAccountRefresh_HungMarkIsCutOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct := claudeAcct("a1", "stale", "rt-1", expired())
		store := hangPatches{newFakeStore(acct)}

		start := time.Now()
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
			return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
		})
		require.ErrorIs(t, err, llm.ErrRefreshRejected)
		assert.Equal(t, accountStoreTimeout, time.Since(start))
	})
}

// So does rewriting a placeholder identity, and the tokens are returned all the same.
func TestAccountRefresh_HungIdentityRewriteIsCutOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct := claudeAcct("a1", "stale", "rt-1", expired())
		acct.IdentityKey = core.PlaceholderIdentityKey("row-1")
		store := hangUpserts{newFakeStore(acct)}

		start := time.Now()
		got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
			return core.AccountTokens{Secret: "new", Refresh: "rt-2", ExpiresAt: live(), IdentityKey: core.ClaudeIdentityKey("real", "org")}, nil
		})
		require.NoError(t, err)
		assert.Equal(t, "new", got.AccessToken)
		assert.Equal(t, accountStoreTimeout, time.Since(start))
	})
}

// The next refresh uses the rotation this process holds, also when the store cannot be read,
// and saves it itself when the store is back before the saver's next attempt.
func TestAccountRefresh_UnsavedRotationIsUsedAndSavedByTheNextRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Hour)
		var used []string
		next := func() llm.OAuthTokens {
			got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), exchangeOnce(&used, "rt-2", "unused", "rt-3", time.Hour))
			require.NoError(t, err)
			return got
		}

		assert.Equal(t, "rt-2", next().RefreshToken)
		store.fail(errStoreDown, errStoreDown)
		assert.Equal(t, "new", next().AccessToken)

		store.fail(nil, nil)
		assert.Equal(t, "new", next().AccessToken)
		assert.Equal(t, "rt-2", store.account("a1").Secrets.Refresh)
		assert.Empty(t, used, "no further exchange")

		advance(accountSaveMaxDelay)
		requireSettled(t)
	})
}

// The unsaved rotation is due again before the store has taken it: the next exchange presents
// its refresh token, and the save still replaces the one the store holds.
func TestAccountRefresh_UnsavedRotationIsTheLineageOfTheNextExchange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)
		store.fail(nil, nil)
		// The save at the start of the refresh fails once more, so the exchange runs ahead of
		// the store.
		failing := &failFirstSave{fakeAccountStore: store}

		// The caller still holds the consumed token, as a driver built from the store would.
		var used []string
		got, err := CoordinatedAccountRefresh(context.Background(), failing, "u1", "a1", held(acct), exchangeOnce(&used, "rt-2", "newer", "rt-3", time.Hour))
		require.NoError(t, err)
		assert.Equal(t, "newer", got.AccessToken)
		assert.Equal(t, []string{"rt-2"}, used)
		assert.Equal(t, "rt-3", store.account("a1").Secrets.Refresh)

		advance(accountSaveMaxDelay)
		requireSettled(t)
	})
}

// The store comes back while an exchange that started from the unsaved rotation is in flight.
// The saver waits: it must not write the rotation that exchange is using up.
func TestAccountRefresh_SaverWaitsForTheExchangeInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)

		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(rt string) (core.AccountTokens, error) {
			assert.Equal(t, "rt-2", rt)
			store.fail(nil, nil)
			advance(2 * accountSaveMaxDelay) // the saver is due
			assert.Equal(t, "rt-1", store.account("a1").Secrets.Refresh, "the saver waits for the exchange")
			return core.AccountTokens{Secret: "newer", Refresh: "rt-3", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		require.NoError(t, err)

		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-3", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// The saver's attempt is slow, and a refresh arrives that rotates again and cannot save. Were
// the two to run together, the attempt ending late would drop the newer rotation, and leave the
// store with a used token.
func TestAccountRefresh_RefreshWaitsForTheSaversAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)
		var slowed, failed atomic.Bool
		store.mu.Lock()
		store.casErr = nil
		store.onSave = func(next core.AccountTokens) error {
			if next.Refresh == "rt-2" && slowed.CompareAndSwap(false, true) {
				time.Sleep(accountStoreTimeout / 2)
			}
			if next.Refresh == "rt-3" && failed.CompareAndSwap(false, true) {
				return errStoreDown
			}
			return nil
		}
		store.mu.Unlock()
		advance(accountSaveFirstDelay + time.Millisecond) // the saver is inside its attempt

		var used []string
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), exchangeOnce(&used, "rt-2", "newer", "rt-3", time.Hour))
		require.NoError(t, err)
		assert.Equal(t, []string{"rt-2"}, used)

		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-3", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// A save given up on can still land, here while the next exchange is in flight: the store then
// holds the token that exchange uses up, and its result must still replace it.
func TestAccountRefresh_EarlierSaveLandingDuringTheExchange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)

		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
			store.set("a1", func(a *core.AccountWithSecrets) {
				a.Secrets = core.AccountSecrets{Secret: "new", Refresh: "rt-2"}
			})
			store.fail(nil, nil)
			return core.AccountTokens{Secret: "newer", Refresh: "rt-3", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		require.NoError(t, err)
		assert.Equal(t, "rt-3", store.account("a1").Secrets.Refresh)

		advance(accountSaveMaxDelay)
		requireSettled(t)
	})
}

// As above, and the exchange's own save fails too: the saver must still replace the token the
// late save left behind.
func TestAccountRefresh_SaverReplacesATokenAnEarlierSaveLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)

		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
			store.set("a1", func(a *core.AccountWithSecrets) {
				a.Secrets = core.AccountSecrets{Secret: "new", Refresh: "rt-2"}
			})
			return core.AccountTokens{Secret: "newer", Refresh: "rt-3", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		require.NoError(t, err)

		store.fail(nil, nil)
		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-3", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// unsavedGenerations is unsavedAccount after a second exchange that could not be saved either:
// rt-1 is stored, rt-2 is used up too, and rt-3 is live.
func unsavedGenerations(t *testing.T) (*core.AccountWithSecrets, *fakeAccountStore) {
	t.Helper()
	acct, store := unsavedAccount(t, time.Minute)
	var used []string
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), exchangeOnce(&used, "rt-2", "newer", "rt-3", time.Minute))
	require.NoError(t, err)
	return acct, store
}

// landFirstSave is the first save (rt-1 -> rt-2) taking effect long after it was given up on.
func landFirstSave(store *fakeAccountStore) {
	store.set("a1", func(a *core.AccountWithSecrets) {
		a.Secrets = core.AccountSecrets{Secret: "new", Refresh: "rt-2"}
	})
}

// Three exchanges went unsaved and the first save lands last. The store then holds neither the
// oldest token nor the one just presented, and the live one must still replace it.
func TestAccountRefresh_FirstOfThreeSavesLandingLast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedGenerations(t)
		var used []string
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), exchangeOnce(&used, "rt-3", "newest", "rt-4", time.Hour))
		require.NoError(t, err)

		landFirstSave(store)
		store.fail(nil, nil)
		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-4", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// The same save lands during an exchange that fails: the token it left is used up, not a newer
// lineage to retry with.
func TestAccountRefresh_FailedExchangeIgnoresATokenAnEarlierSaveLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedGenerations(t)
		var used []string
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(rt string) (core.AccountTokens, error) {
			used = append(used, rt)
			landFirstSave(store)
			return core.AccountTokens{}, errors.New("dial tcp: connection reset")
		})
		require.Error(t, err)
		assert.Equal(t, []string{"rt-3"}, used)

		store.fail(nil, nil)
		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-3", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// A driver reloading after a 401 must not be handed back the credential that was replaced.
func TestAccountRefresh_ReloaderServesTheUnsavedRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := unsavedAccount(t, time.Hour)

		providerMu.Lock()
		previous := globalAPIKeyProvider
		globalAPIKeyProvider = &APIKeyProvider{repo: struct {
			AvailabilityStore // not read here
			*fakeAccountStore
		}{fakeAccountStore: store}}
		providerMu.Unlock()
		t.Cleanup(func() {
			providerMu.Lock()
			defer providerMu.Unlock()
			globalAPIKeyProvider = previous
		})

		_, reloader := buildAccountRefresher(context.Background(), "claude", "u1", "a1", rotateTo("unused", "unused"))
		got, err := reloader()
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "new", got.AccessToken)
		assert.Equal(t, "rt-2", got.RefreshToken)

		store.fail(nil, nil)
		advance(accountSaveMaxDelay)
		requireSettled(t)
	})
}

// An exchange that fails while this process is ahead of the store keeps the rotation: the store's
// refresh token is the consumed one, not a newer lineage to fall back to.
func TestAccountRefresh_FailedExchangeKeepsTheUnsavedRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)

		var used []string
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(rt string) (core.AccountTokens, error) {
			used = append(used, rt)
			return core.AccountTokens{}, errors.New("dial tcp: connection reset")
		})
		require.Error(t, err)
		assert.Equal(t, []string{"rt-2"}, used, "the consumed token is not presented again")
		assert.Empty(t, store.patched)

		store.fail(nil, nil)
		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-2", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// Someone signed in again while a rotation was unsaved: theirs wins and the saver ends.
func TestAccountRefresh_SaverStopsWhenTheStoreHoldsAnotherSignIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := unsavedAccount(t, time.Hour)
		store.set("a1", func(a *core.AccountWithSecrets) {
			a.Secrets = core.AccountSecrets{Secret: "theirs", Refresh: "rt-X"}
			a.ExpiresAt = live()
		})
		store.fail(nil, nil)

		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-X", store.account("a1").Secrets.Refresh, "their lineage is not clobbered")
		assert.Equal(t, "theirs", store.account("a1").Secrets.Secret)
		requireSettled(t)
	})
}

// The account was disconnected while a rotation was unsaved: the saver ends. That nothing brings
// the account back is shown on the real store (TestLateSaveDoesNotBringBackARemovedAccount).
func TestAccountRefresh_SaverEndsForARemovedAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := unsavedAccount(t, time.Hour)
		store.mu.Lock()
		delete(store.accounts, "a1")
		store.mu.Unlock()
		store.fail(nil, nil)

		advance(accountSaveMaxDelay)
		requireSettled(t)
	})
}

// Saves fail but reads work, and the store holds another sign-in: the refresh takes theirs and
// forgets ours.
func TestAccountRefresh_NextRefreshDropsTheUnsavedRotationForAnotherSignIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Hour)
		store.set("a1", func(a *core.AccountWithSecrets) {
			a.Secrets = core.AccountSecrets{Secret: "theirs", Refresh: "rt-X"}
			a.ExpiresAt = live()
		})

		got, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), rotateTo("unused", "unused"))
		require.NoError(t, err)
		assert.Equal(t, "theirs", got.AccessToken)
		assert.Nil(t, accountStateOf(accountKey("u1", "a1")).unsaved.Load())

		advance(accountSaveMaxDelay)
		requireSettled(t)
	})
}

// A save that never works is not retried for ever. The rotation stays for the next refresh,
// which starts the saver again.
func TestAccountRefresh_SaverGivesUpAndTheNextRefreshRestartsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, 2*accountSaveGiveUpAfter) // still live afterwards

		advance(accountSaveGiveUpAfter + 2*accountSaveMaxDelay)
		a := accountStateOf(accountKey("u1", "a1"))
		assert.False(t, a.saving.Load(), "the saver gave up")
		require.NotNil(t, a.unsaved.Load(), "the rotation is kept")

		// Still failing at this refresh, working afterwards.
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), rotateTo("unused", "unused"))
		require.NoError(t, err)
		store.fail(nil, nil)
		advance(accountSaveMaxDelay)

		assert.Equal(t, "rt-2", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// The store took a save and the answer was lost: repeating it is refused, and the saver ends.
func TestAccountRefresh_SaverEndsAfterASaveWithALostAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := unsavedAccount(t, time.Hour)
		landFirstSave(store)
		store.fail(nil, nil)

		advance(accountSaveMaxDelay)
		assert.Equal(t, "rt-2", store.account("a1").Secrets.Refresh)
		requireSettled(t)
	})
}

// Another process saves a newer token after our check of the store and before our mark: the mark
// answers a token the store no longer holds, and is lifted.
func TestAccountRefresh_MarkSetAfterAnotherProcessSavedIsLifted(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	store.onPatch = func(s *fakeAccountStore) {
		a := s.accounts["a1"]
		a.Secrets = core.AccountSecrets{Secret: "theirs", Refresh: "rt-X"}
		a.ExpiresAt = live()
	}
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
	})
	require.ErrorIs(t, err, llm.ErrRefreshRejected)
	assert.Contains(t, store.patched, "a1", "it was marked")
	assert.Nil(t, store.account("a1").NeedsReauthAt)
}

// The rejected token was ahead of the store. What the store holds is not the rejected token, but
// it is older and used up, so the mark stays.
func TestAccountRefresh_MarkStaysWhenTheStoreHoldsAnOlderToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		acct, store := unsavedAccount(t, time.Minute)
		_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
			return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
		})
		require.ErrorIs(t, err, llm.ErrRefreshRejected)
		assert.NotNil(t, store.account("a1").NeedsReauthAt)
	})
}

// failFirstSave fails the first save it is asked for.
type failFirstSave struct {
	*fakeAccountStore
	saves int
}

func (s *failFirstSave) CompareAndSwapAccountTokens(ctx context.Context, userID, accountID, expected string, next core.AccountTokens) (bool, error) {
	s.saves++
	if s.saves == 1 {
		return false, errStoreDown
	}
	return s.fakeAccountStore.CompareAndSwapAccountTokens(ctx, userID, accountID, expected, next)
}

// hang is a store call that gets no answer. It ends with its context, or after an hour of the fake
// clock so that a call with no deadline fails a test rather than blocking it.
func hang(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Hour):
		return errStoreDown
	}
}

// hangFirstSave hangs on the first save it is asked for.
type hangFirstSave struct {
	*fakeAccountStore
	saves int
}

func (s *hangFirstSave) CompareAndSwapAccountTokens(ctx context.Context, userID, accountID, expected string, next core.AccountTokens) (bool, error) {
	s.saves++
	if s.saves == 1 {
		return false, hang(ctx)
	}
	return s.fakeAccountStore.CompareAndSwapAccountTokens(ctx, userID, accountID, expected, next)
}

// hangReads, hangPatches and hangUpserts hang on every call of their kind.
type (
	hangReads   struct{ *fakeAccountStore }
	hangPatches struct{ *fakeAccountStore }
	hangUpserts struct{ *fakeAccountStore }
)

func (hangReads) GetProviderAccountWithSecrets(ctx context.Context, _, _ string) (*core.AccountWithSecrets, error) {
	return nil, hang(ctx)
}

func (hangPatches) PatchProviderAccount(ctx context.Context, _, _ string, _ core.AccountPatch) (core.ProviderAccount, error) {
	return core.ProviderAccount{}, hang(ctx)
}

func (hangUpserts) UpsertProviderAccount(ctx context.Context, _ core.AccountUpsert) (core.ProviderAccount, bool, error) {
	return core.ProviderAccount{}, false, hang(ctx)
}

// A rejection with no way to look for a newer rotation decides nothing.
func TestAccountRefresh_RejectionWithAnUnreadableStoreDoesNotMarkNeedsSignIn(t *testing.T) {
	acct := claudeAcct("a1", "stale", "rt-1", expired())
	store := newFakeStore(acct)
	_, err := CoordinatedAccountRefresh(context.Background(), store, "u1", "a1", held(acct), func(string) (core.AccountTokens, error) {
		store.fail(errStoreDown, nil) // from the re-check on
		return core.AccountTokens{}, &llm.RefreshRejectedError{Message: "claude session expired: please reconnect Claude"}
	})

	require.ErrorIs(t, err, errAccountStoreUnavailable)
	assert.NotErrorIs(t, err, llm.ErrRefreshRejected)
	assert.NotContains(t, err.Error(), "reconnect", "no request to sign in again")
	assert.Empty(t, store.patched)
}

// RefreshingTokens is what the usage poller (accountlimits) runs on.
func TestRefreshingTokens_ExpiredAccountGetsARefreshedToken(t *testing.T) {
	acct := claudeAcct("a1", "expired-access", "rt-1", expired())
	store := newFakeStore(acct)
	orig := providerRefreshers["claude"]
	providerRefreshers["claude"] = rotateTo("refreshed-access", "rt-2")
	t.Cleanup(func() { providerRefreshers["claude"] = orig })

	tok, err := RefreshingTokens{Store: store}.AccessToken(context.Background(), "u1", "a1")
	require.NoError(t, err)
	assert.Equal(t, "refreshed-access", tok)
	assert.Equal(t, "rt-2", store.accounts["a1"].Secrets.Refresh, "persisted through the coordinator")
}

func TestRefreshingTokens_LiveTokenIsReturnedUntouched(t *testing.T) {
	acct := claudeAcct("a1", "live-access", "rt-1", live())
	store := newFakeStore(acct)
	orig := providerRefreshers["claude"]
	providerRefreshers["claude"] = func(string) (core.AccountTokens, error) {
		return core.AccountTokens{}, errors.New("must not refresh a live token")
	}
	t.Cleanup(func() { providerRefreshers["claude"] = orig })

	tok, err := RefreshingTokens{Store: store}.AccessToken(context.Background(), "u1", "a1")
	require.NoError(t, err)
	assert.Equal(t, "live-access", tok)
}

// The stored access token is still valid by its expiry, but its rotation is unsaved: the poller
// gets the one that replaced it.
func TestRefreshingTokens_UnsavedRotationIsHandedOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := unsavedAccount(t, time.Hour)
		store.set("a1", func(a *core.AccountWithSecrets) { a.ExpiresAt = live() })

		tok, err := RefreshingTokens{Store: store, Exchange: func(string) ProviderRefresh {
			return rotateTo("unused", "unused")
		}}.AccessToken(context.Background(), "u1", "a1")
		require.NoError(t, err)
		assert.Equal(t, "new", tok)
	})
}

func TestRefreshingTokens_APIKeyAccountNeedsNoRefresh(t *testing.T) {
	store := newFakeStore(&core.AccountWithSecrets{
		ProviderAccount: core.ProviderAccount{ID: "k1", UserID: "u1", Provider: "anthropic", AuthKind: core.AuthKindAPIKey},
		Secrets:         core.AccountSecrets{Secret: "sk-ant-key"},
	})
	tok, err := RefreshingTokens{Store: store}.AccessToken(context.Background(), "u1", "k1")
	require.NoError(t, err)
	assert.Equal(t, "sk-ant-key", tok)
}
