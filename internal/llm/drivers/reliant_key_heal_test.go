package drivers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const legacyKey = "rlnt_abcdef0123456789"

// fakeMinter answers key, or with none a new one each time.
type fakeMinter struct {
	calls atomic.Int32
	err   error
	key   string
	// minting runs inside each mint.
	minting func(user string)

	mu       sync.Mutex
	requests []accesstokenclient.MintRequest
	last     map[string]string // user → the key minted last, the live one
}

func (f *fakeMinter) MintForUser(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
	n := f.calls.Add(1)
	if f.err != nil {
		return accesstokenclient.Minted{}, f.err
	}
	if f.minting != nil {
		f.minting(req.UserID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := f.key
	if key == "" {
		key = fmt.Sprintf("rlat_%0*d", len(validRlat)-len("rlat_"), n)
	}
	f.requests = append(f.requests, req)
	if f.last == nil {
		f.last = map[string]string{}
	}
	f.last[req.UserID] = key
	return accesstokenclient.Minted{Plaintext: key, Rotated: req.Rotate}, nil
}

func (f *fakeMinter) live(user string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last[user]
}

func newHealFixture(t *testing.T, minter *fakeMinter) (*db.TestDB, *ReliantKeyHealer) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	return repo, NewReliantKeyHealer(db.TestAccounts(t, repo), locks.NewFromORM(repo.ORM()), minter)
}

func storedReliantKey(t *testing.T, repo *db.TestDB, user string) string {
	t.Helper()
	accounts, err := db.TestAccounts(t, repo).ListProviderAccountsWithSecrets(context.Background(), user)
	require.NoError(t, err)
	for _, a := range accounts {
		if a.Provider == "reliant" {
			return a.Secrets.Secret
		}
	}
	return ""
}

func TestHeal_ReplacesLegacyKey(t *testing.T) {
	minter := &fakeMinter{key: validRlat}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()
	db.SeedProviderAccount(t, repo, "u1", "reliant", legacyKey)

	key, healed, err := h.Heal(ctx, "u1")
	require.NoError(t, err)
	assert.True(t, healed)
	assert.Equal(t, validRlat, key)
	assert.Equal(t, validRlat, storedReliantKey(t, repo, "u1"))

	_, healed, err = h.Heal(ctx, "u1")
	require.NoError(t, err)
	assert.False(t, healed, "second heal is a no-op")
	assert.EqualValues(t, 1, minter.calls.Load())
}

func TestHeal_FailureKeepsOldKeyAndReports(t *testing.T) {
	minter := &fakeMinter{err: errors.New("control-plane down")}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()
	db.SeedProviderAccount(t, repo, "u1", "reliant", legacyKey)

	_, healed, err := h.Heal(ctx, "u1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "control-plane down")
	assert.False(t, healed)
	assert.Equal(t, legacyKey, storedReliantKey(t, repo, "u1"), "old key must survive a failed heal")

	minter.err, minter.key = nil, "rlat_malformed"
	_, _, err = h.Heal(ctx, "u1")
	require.Error(t, err, "a malformed mint must not overwrite the key")
	assert.Equal(t, legacyKey, storedReliantKey(t, repo, "u1"))
}

func TestHeal_ConcurrentHealsMintOnce(t *testing.T) {
	minter := &fakeMinter{key: validRlat}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()
	db.SeedProviderAccount(t, repo, "u1", "reliant", legacyKey)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key, _, err := h.Heal(ctx, "u1")
			assert.NoError(t, err)
			assert.Equal(t, validRlat, key)
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, minter.calls.Load(), "concurrent heals must collapse to one mint")
	assert.Equal(t, validRlat, storedReliantKey(t, repo, "u1"))
}

// Sync replaces the key whatever is stored, a good one and none included, in
// the org the person has by default.
func TestSync_AlwaysReplacesTheKey(t *testing.T) {
	minter := &fakeMinter{key: validRlat}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()

	for i, stored := range []string{"", legacyKey, "rlat_" + strings.Repeat("o", len(validRlat)-len("rlat_"))} {
		user := fmt.Sprintf("u%d", i)
		if stored != "" {
			db.SeedProviderAccount(t, repo, user, "reliant", stored)
		}
		rotated, err := h.Sync(ctx, user)
		require.NoError(t, err)
		assert.True(t, rotated, "control-plane says whether it replaced one")
		assert.Equal(t, validRlat, storedReliantKey(t, repo, user))
	}
	for _, req := range minter.requests {
		assert.Empty(t, req.OrgID)
		assert.True(t, req.Rotate)
		assert.Equal(t, controlplane.ReliantProviderKeyName, req.Name)
		assert.Equal(t, []fat.Scope{fat.ScopeLLMInvoke}, req.Scopes)
	}

	minter.err = errors.New("control-plane down")
	_, err := h.Sync(ctx, "u0")
	require.Error(t, err)
	assert.Equal(t, validRlat, storedReliantKey(t, repo, "u0"), "a failed sync keeps the key")
}

// A key is minted and stored under one lock, so of a sync and a heal at the
// same time the last key minted, the only live one, is the one stored.
func TestSyncAndHealTogetherStoreTheLiveKey(t *testing.T) {
	minter := &fakeMinter{}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()
	for round := range 10 {
		user := fmt.Sprintf("u%d", round)
		db.SeedProviderAccount(t, repo, user, "reliant", legacyKey)
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Go(func() {
				var err error
				if i%2 == 0 {
					_, err = h.Sync(ctx, user)
				} else {
					_, _, err = h.Heal(ctx, user)
				}
				assert.NoError(t, err)
			})
		}
		wg.Wait()
		assert.Equal(t, minter.live(user), storedReliantKey(t, repo, user))
	}
}

// Both hold the person's provider-key lock while the key is minted and until it
// is stored.
func TestSyncAndHealHoldTheLock(t *testing.T) {
	minter := &fakeMinter{}
	repo, _ := newHealFixture(t, minter)
	lock := locks.NewFromORM(repo.ORM())
	ctx := context.Background()
	held := map[string]bool{}
	check := func(user, when string) {
		waits, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		release, err := lock.LockProviderKey(waits, user, "reliant")
		if err == nil {
			release()
		}
		held[user+" "+when] = err != nil
	}
	minter.minting = func(user string) { check(user, "minting") }
	h := NewReliantKeyHealer(checkedStore{db.TestAccounts(t, repo), func(user string) { check(user, "storing") }}, lock, minter)

	_, err := h.Sync(ctx, "sync")
	require.NoError(t, err)
	db.SeedProviderAccount(t, repo, "heal", "reliant", legacyKey)
	_, _, err = h.Heal(ctx, "heal")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"sync minting": true, "sync storing": true, "heal minting": true, "heal storing": true}, held)
}

type checkedStore struct {
	reliantKeyAccounts
	storing func(user string)
}

func (s checkedStore) UpsertProviderAccount(ctx context.Context, u core.AccountUpsert) (core.ProviderAccount, bool, error) {
	s.storing(u.UserID)
	return s.reliantKeyAccounts.UpsertProviderAccount(ctx, u)
}

func TestHeal_NoKeyAndValidKeyAreUntouched(t *testing.T) {
	minter := &fakeMinter{key: validRlat}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()

	key, healed, err := h.Heal(ctx, "nobody")
	require.NoError(t, err)
	assert.False(t, healed)
	assert.Empty(t, key)

	db.SeedProviderAccount(t, repo, "u2", "reliant", validRlat)
	_, healed, err = h.Heal(ctx, "u2")
	require.NoError(t, err)
	assert.False(t, healed)
	assert.EqualValues(t, 0, minter.calls.Load())
}

func TestSweep_HealsAllAndContinuesPastFailures(t *testing.T) {
	minter := &fakeMinter{key: validRlat}
	repo, h := newHealFixture(t, minter)
	ctx := context.Background()
	for _, u := range []string{"a", "b", "c"} {
		db.SeedProviderAccount(t, repo, u, "reliant", legacyKey)
	}
	db.SeedProviderAccount(t, repo, "ok", "reliant", validRlat)

	healed, failed, err := h.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, healed)
	assert.Equal(t, 0, failed)
	for _, u := range []string{"a", "b", "c"} {
		assert.Equal(t, validRlat, storedReliantKey(t, repo, u))
	}

	db.SeedProviderAccount(t, repo, "d", "reliant", legacyKey)
	minter.err = errors.New("boom")
	healed, failed, err = h.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, healed)
	assert.Equal(t, 1, failed)
	assert.Equal(t, legacyKey, storedReliantKey(t, repo, "d"))
}

func TestBuildAvailableDrivers_HealsLegacyKeyOnRead(t *testing.T) {
	minter := &fakeMinter{key: validRlat}
	repo, h := newHealFixture(t, minter)
	SetReliantKeyHealer(h)
	t.Cleanup(func() { SetReliantKeyHealer(nil) })
	ctx := context.Background()
	db.SeedProviderAccount(t, repo, "u1", "reliant", legacyKey)

	available, err := BuildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope("u1"))
	require.NoError(t, err)
	cfg, ok := available.Drivers["reliant"]
	require.True(t, ok, "legacy key must be healed and the driver registered")
	assert.Equal(t, validRlat, cfg.APIKey)
}
