package settings

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"

	"github.com/reliant-labs/reliant/internal/db/core"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/drivers"

	"github.com/reliant-labs/reliant/internal/logging"
)

// errSignInNotTheirs is the logged cause when control-plane's account for the
// sign-in held for a person is somebody else's, or nobody's.
var errSignInNotTheirs = errors.New("the control-plane account of the sign-in is not the caller's")

// SyncReliantProvider mints the user's LLM gateway key via control-plane and
// persists it locally as the "reliant" provider credential.
//
// The key is an `rlat_` access token (llm:invoke, acting as the user) for the
// device controlplane.ReliantProviderKeyName. Control-plane returns a NEW
// plaintext on every call and revokes this device's previous key in the same
// transaction — it never re-serves a stored plaintext — so created/rotated
// come from whether a previous key was replaced, not from comparing strings.
//
// The caller must be signed in, and then the server mints the key for them
// (syncManagedKey): an account without an email may have this one key, which
// stays on the server, and none it could take away.
func (s *Service) SyncReliantProvider(ctx context.Context, req *connect.Request[reliantv1.SyncReliantProviderRequest]) (*connect.Response[reliantv1.SyncReliantProviderResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if s.deps.ControlPlane == nil {
		return nil, svcerr.Internal("control-plane client not configured")
	}

	jwt, ok := auth.SessionFor(ctx, userID)
	if !ok || strings.TrimSpace(jwt) == "" {
		return nil, svcerr.Unauthenticated("missing user JWT for control-plane call")
	}

	rotated, err := s.syncManagedKey(ctx, userID, jwt)
	if err != nil {
		return nil, err
	}

	// A re-sync rotates the managed keys minted in each org too (per-org keys,
	// ControlPlaneConfig.managed_keys_per_org). One that fails keeps its
	// current key, which still serves; the org-less key above is the sync.
	if err := drivers.RotateOrgReliantKeys(ctx, userID); err != nil {
		logging.WarnContext(ctx, "Could not rotate every org's managed Reliant key after SyncReliantProvider", "user_id", userID, "error", err)
	}

	if err := s.deps.Refetch.EmitUserRefetch(ctx, userID, core.RefetchConfigHealth, core.RefetchOpts{}); err != nil {
		logging.WarnContext(ctx, "Failed to emit config_health refetch after SyncReliantProvider", "error", err)
	}
	// The web app syncs after a top-up or a credit coupon, so this is also how
	// the chats that paused on spent Reliant credit go on: the server is told
	// of the new credit no other way.
	s.wakeChats(ctx, userID, "the Reliant provider key was synced")

	return connect.NewResponse(&reliantv1.SyncReliantProviderResponse{
		Success:    true,
		Message:    "Reliant provider synced",
		Synced:     true,
		CreatedKey: !rotated,
		RotatedKey: rotated,
		Provider: &reliantv1.ProviderStatus{
			Provider:     "reliant",
			DisplayName:  "Reliant",
			Configured:   true,
			AccountCount: 1,
		},
	}), nil
}

// syncManagedKey mints and stores userID's key and reports whether it replaced
// one. It is minted in their default org either way.
func (s *Service) syncManagedKey(ctx context.Context, userID, jwt string) (rotated bool, err error) {
	mintFailed := func(err error) error {
		// A remote Connect client's error describes control-plane's failure,
		// not this rpc's: it is the logged cause, never the verdict.
		return svcerr.WithCause(svcerr.Internal("failed to mint Reliant LLM key"), err)
	}
	if drivers.ReliantKeyHealerInstalled() {
		// Control-plane makes an account on its first call with a person's
		// sign-in, and mints for nobody it does not know. This is also where
		// it refuses a sign-in that is no longer good.
		account, err := s.deps.ControlPlane.GetCurrentAccount(ctx, jwt)
		if err != nil {
			return false, mintFailed(err)
		}
		// The sign-in held for userID can be another person's
		// (auth.OfferUserJWT), which proves nothing about userID.
		if account == nil || account.ExternalID != userID {
			return false, mintFailed(errSignInNotTheirs)
		}
		rotated, configured, err := drivers.SyncReliantKey(ctx, userID)
		if err != nil {
			return false, mintFailed(err)
		}
		if configured {
			return rotated, nil
		}
	}

	key, err := s.deps.ControlPlane.MintLLMKey(ctx, jwt, controlplane.ReliantProviderKeyName)
	if err != nil {
		return false, mintFailed(err)
	}
	plaintext := strings.TrimSpace(key.Plaintext)
	if plaintext == "" {
		return false, svcerr.Internal("control-plane returned an empty Reliant LLM key")
	}
	if _, _, err := s.deps.Accounts.UpsertProviderAccount(ctx, core.AccountUpsert{
		UserID: userID, Provider: "reliant", AuthKind: core.AuthKindManaged, IdentityKey: core.ManagedIdentityKey,
		KeyHint: core.KeyHint(plaintext), Secrets: core.AccountSecrets{Secret: plaintext},
	}); err != nil {
		return false, svcerr.WrapOr(err, svcerr.Internal("failed to persist Reliant API key"))
	}
	return key.Rotated, nil
}
