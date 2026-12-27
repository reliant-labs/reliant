package settings

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/locks"

	"github.com/reliant-labs/reliant/internal/db"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeControlPlaneClient is the LLMKeyMinter the settings tests drive.
type fakeControlPlaneClient struct {
	issueKey       string
	issueRotated   bool
	issueErr       error
	issueCallCount int
	lastIssueJWT   string
	lastDevice     string

	accountErr   error
	accountCalls int
	onAccount    func()
}

func (f *fakeControlPlaneClient) GetCurrentAccount(_ context.Context, jwt string) (*controlplane.Account, error) {
	f.accountCalls++
	f.lastIssueJWT = jwt
	if f.onAccount != nil {
		f.onAccount()
	}
	return &controlplane.Account{}, f.accountErr
}

func (f *fakeControlPlaneClient) MintLLMKey(_ context.Context, jwt, deviceName string) (controlplane.LLMKey, error) {
	f.issueCallCount++
	f.lastIssueJWT, f.lastDevice = jwt, deviceName
	if f.issueErr != nil {
		return controlplane.LLMKey{}, f.issueErr
	}
	return controlplane.LLMKey{Plaintext: f.issueKey, Rotated: f.issueRotated}, nil
}

func TestSettingsService_SyncReliantProvider_PersistsKeyAndEmitsRefetch(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	userID := "test-user"
	jwt := "test-jwt-token"
	auth.SetUserJWT(userID, jwt)

	fake := &fakeControlPlaneClient{issueKey: "rlat_abcdef0123456789abcdef0123456789"}
	wakes := &chatWakes{}
	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo), ControlPlane: fake, ChatWaker: wakes})

	ctx := newSettingsServiceTestContext()

	resp, err := svc.SyncReliantProvider(ctx, connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success)
	assert.True(t, resp.Msg.Synced)
	assert.True(t, resp.Msg.CreatedKey)
	assert.False(t, resp.Msg.RotatedKey)
	require.NotNil(t, resp.Msg.Provider)
	assert.Equal(t, "reliant", resp.Msg.Provider.Provider)
	assert.True(t, resp.Msg.Provider.Configured)

	assert.Equal(t, "rlat_abcdef0123456789abcdef0123456789", managedKey(t, ctx, repo, userID))

	assert.Equal(t, 1, fake.issueCallCount)
	assert.Equal(t, jwt, fake.lastIssueJWT)
	assert.Equal(t, controlplane.ReliantProviderKeyName, fake.lastDevice)

	// The web app syncs after a top-up, which is how the chats that paused on
	// spent credit are woken: only the syncing user's.
	assert.Equal(t, []string{userID}, wakes.users)
}

// TestSettingsService_SyncReliantProvider_RotationComesFromControlPlane: each
// sync mints a NEW plaintext, so "rotated" is what control-plane reports (a
// previous key for this device was replaced) — never a plaintext comparison.
// The previous-plaintext heuristic would call every re-sync "rotated", even the
// first sync after a local DB reset.
func TestSettingsService_SyncReliantProvider_RotationComesFromControlPlane(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	userID := "test-user"
	auth.SetUserJWT(userID, "test-jwt-token")
	_, _, err := db.TestAccounts(t, repo).UpsertProviderAccount(context.Background(), core.AccountUpsert{
		UserID: userID, Provider: "reliant", AuthKind: core.AuthKindManaged, IdentityKey: core.ManagedIdentityKey,
		Secrets: core.AccountSecrets{Secret: "rlat_previous0000000000000000000000000"},
	})
	require.NoError(t, err)

	fake := &fakeControlPlaneClient{issueKey: "rlat_next000000000000000000000000000000", issueRotated: true}
	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo), ControlPlane: fake})
	resp, err := svc.SyncReliantProvider(newSettingsServiceTestContext(), connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.RotatedKey)
	assert.False(t, resp.Msg.CreatedKey)

	assert.Equal(t, "rlat_next000000000000000000000000000000", managedKey(t, context.Background(), repo, userID))
	assert.Len(t, accountsOfProvider(t, context.Background(), repo, userID, "reliant"), 1)

	// A local store holding a key does NOT make a fresh control-plane mint a
	// rotation: control-plane is the authority on whether one was replaced.
	fake.issueRotated = false
	resp, err = svc.SyncReliantProvider(newSettingsServiceTestContext(), connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.CreatedKey)
	assert.False(t, resp.Msg.RotatedKey)
}

func TestSettingsService_SyncReliantProvider_MissingJWTUnauthenticated(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	// Different user, no JWT registered.
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "user-without-jwt")

	fake := &fakeControlPlaneClient{issueKey: "rlat_should_not_be_used"}
	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo), ControlPlane: fake})

	_, err := svc.SyncReliantProvider(ctx, connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err))
	assert.Equal(t, 0, fake.issueCallCount)
}

func TestSettingsService_SyncReliantProvider_ControlPlaneErrorPropagates(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	userID := "test-user"
	auth.SetUserJWT(userID, "test-jwt")

	fake := &fakeControlPlaneClient{issueErr: errors.New("boom")}
	wakes := &chatWakes{}
	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo), ControlPlane: fake, ChatWaker: wakes})

	_, err := svc.SyncReliantProvider(newSettingsServiceTestContext(), connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, svcerr.Code(err))
	assert.Empty(t, wakes.users, "no key was minted, so nothing is woken")
}

// Where the server can mint for a person, it does: their sign-in only shows
// control-plane who asks, and the key goes from control-plane to the store and
// nowhere else.
func TestSettingsService_SyncReliantProvider_TheServerMintsTheKey(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	const userID = "test-user"
	auth.SetUserJWT(userID, "test-jwt")
	fake := &fakeControlPlaneClient{issueErr: errors.New("an account without an email gets no token of its own")}
	key := fat.Prefix + strings.Repeat("k", fat.TokenLen-len(fat.Prefix))
	minter := &keyMinter{key: key}
	drivers.SetReliantKeyHealer(drivers.NewReliantKeyHealer(db.TestAccounts(t, repo), locks.NewFromORM(repo.ORM()), minter))
	t.Cleanup(func() { drivers.SetReliantKeyHealer(nil) })
	var logs strings.Builder
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(was) })
	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo), ControlPlane: fake})
	sync := func(ctx context.Context) (*connect.Response[reliantv1.SyncReliantProviderResponse], error) {
		return svc.SyncReliantProvider(ctx, connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	}
	for _, rotated := range []bool{false, true} {
		minter.rotated = rotated
		resp, err := sync(newSettingsServiceTestContext())
		require.NoError(t, err)
		assert.Equal(t, rotated, resp.Msg.RotatedKey)
		assert.Equal(t, !rotated, resp.Msg.CreatedKey)
		assert.NotContains(t, resp.Msg.String(), key)
		assert.NotContains(t, resp.Msg.String(), core.KeyHint(key))
	}
	assert.Equal(t, key, managedKey(t, context.Background(), repo, userID))
	assert.Len(t, accountsOfProvider(t, context.Background(), repo, userID, "reliant"), 1)
	assert.Zero(t, fake.issueCallCount, "nothing is minted with their sign-in")
	assert.Equal(t, "test-jwt", fake.lastIssueJWT)

	_, err := sync(context.WithValue(context.Background(), auth.UserIDContextKey, "user-without-jwt"))
	assert.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err), "nobody is signed in")
	assert.Equal(t, 2, minter.calls)

	fake.accountErr = errors.New("this sign-in was ended")
	_, err = sync(newSettingsServiceTestContext())
	require.Error(t, err)
	assert.Equal(t, 2, minter.calls, "control-plane refused their sign-in, so nothing is minted")
	fake.accountErr = nil

	// A key that is minted and then cannot be stored is in no error either.
	_, err = repo.ORM().Exec(context.Background(), `ALTER TABLE provider_accounts RENAME TO provider_accounts_gone`)
	require.NoError(t, err)
	_, err = sync(newSettingsServiceTestContext())
	require.Error(t, err)
	assert.Equal(t, 3, minter.calls)
	assert.NotContains(t, err.Error(), key)
	require.Error(t, svcerr.Cause(err), "what the log of the failed call says")
	assert.NotContains(t, svcerr.Cause(err).Error(), key)
	assert.NotContains(t, logs.String(), key)
}

// "Synced" is only said of a key that is stored: with the server's mint gone
// after it was chosen, the key is minted with their sign-in.
func TestSettingsService_SyncReliantProvider_NoServerMintIsNotASync(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	const userID = "test-user"
	auth.SetUserJWT(userID, "test-jwt")
	minter := &keyMinter{}
	drivers.SetReliantKeyHealer(drivers.NewReliantKeyHealer(db.TestAccounts(t, repo), locks.NewFromORM(repo.ORM()), minter))
	t.Cleanup(func() { drivers.SetReliantKeyHealer(nil) })
	fake := &fakeControlPlaneClient{
		issueKey:  "rlat_theirs",
		onAccount: func() { drivers.SetReliantKeyHealer(nil) },
	}
	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo), ControlPlane: fake})

	resp, err := svc.SyncReliantProvider(newSettingsServiceTestContext(), connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Synced)
	assert.Zero(t, minter.calls)
	assert.Equal(t, 1, fake.issueCallCount)
	assert.Equal(t, "rlat_theirs", managedKey(t, context.Background(), repo, userID))
}

type keyMinter struct {
	key     string
	rotated bool
	calls   int
}

func (m *keyMinter) MintForUser(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
	m.calls++
	return accesstokenclient.Minted{Plaintext: m.key, Rotated: m.rotated}, nil
}

type chatWakes struct{ users []string }

func (w *chatWakes) WakeUserChats(_ context.Context, userID, _ string) int {
	w.users = append(w.users, userID)
	return 1
}
