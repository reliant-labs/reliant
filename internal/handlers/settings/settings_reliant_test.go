package settings

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"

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
	svc := newTestService(t, Deps{Repo: rowreads.WithRepo(repo), ControlPlane: fake})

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
	svc := newTestService(t, Deps{Repo: rowreads.WithRepo(repo), ControlPlane: fake})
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
	svc := newTestService(t, Deps{Repo: rowreads.WithRepo(repo), ControlPlane: fake})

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
	svc := newTestService(t, Deps{Repo: rowreads.WithRepo(repo), ControlPlane: fake})

	_, err := svc.SyncReliantProvider(newSettingsServiceTestContext(), connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, svcerr.Code(err))
}

type chatWakes struct{ users []string }

func (w *chatWakes) WakeUserChats(_ context.Context, userID, _ string) int {
	w.users = append(w.users, userID)
	return 1
}

// The web app syncs after a top-up, which is how the chats that paused on spent
// credit are woken: only the syncing user's, and only once a key was minted.
func TestSettingsService_SyncReliantProvider_WakesTheUsersBlockedChats(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	auth.SetUserJWT("test-user", "test-jwt-token")

	wakes := &chatWakes{}
	fake := &fakeControlPlaneClient{issueErr: errors.New("control-plane down")}
	svc := newTestService(t, Deps{Repo: rowreads.WithRepo(repo), ControlPlane: fake, ChatWaker: wakes})
	ctx := newSettingsServiceTestContext()

	_, err := svc.SyncReliantProvider(ctx, connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.Error(t, err)
	assert.Empty(t, wakes.users)

	fake.issueErr, fake.issueKey = nil, "rlat_abcdef0123456789abcdef0123456789"
	_, err = svc.SyncReliantProvider(ctx, connect.NewRequest(&reliantv1.SyncReliantProviderRequest{}))
	require.NoError(t, err)
	assert.Equal(t, []string{"test-user"}, wakes.users)
}
