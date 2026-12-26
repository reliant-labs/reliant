// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from the database; mock_gen.go mocks them.
// credentials/provideraccounts.Service satisfies the account roles, and
// rowreads.Reads SettingsStore.
package drivers

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// AccountLister lists the user's provider accounts with their secrets open:
// what HasStaleReliantKey reads.
type AccountLister interface {
	ListProviderAccountsWithSecrets(ctx context.Context, userID string) ([]core.AccountWithSecrets, error)
}

// AvailabilityStore is what BuildAvailableDrivers reads: the user's accounts
// and their limit state, and in an org's run the org's accounts.
type AvailabilityStore interface {
	AccountLister
	ListAccountLimits(ctx context.Context, userID string) (map[string]core.LimitState, error)
	OrgAccountStore
}

// OrgAccountStore is what the loader reads of an org's accounts in a run of
// that org: the org's own accounts (owner core.OrgAccountOwner), their limit
// state, and which of them were granted to the member by hand.
type OrgAccountStore interface {
	ListOwnedProviderAccountsWithSecrets(ctx context.Context, owner core.AccountOwner) ([]core.AccountWithSecrets, error)
	ListOwnedAccountLimits(ctx context.Context, owner core.AccountOwner) (map[string]core.LimitState, error)
	ListMemberAccountGrants(ctx context.Context, orgID, userID string) (map[string]time.Time, error)
}

// AccountTokenStore is the slice of the account store the refresh
// coordinator (CoordinatedAccountRefresh) needs.
type AccountTokenStore interface {
	GetProviderAccountWithSecrets(ctx context.Context, userID, accountID string) (*core.AccountWithSecrets, error)
	CompareAndSwapAccountTokens(ctx context.Context, userID, accountID, expectedRefresh string, next core.AccountTokens) (bool, error)
	PatchProviderAccount(ctx context.Context, userID, accountID string, p core.AccountPatch) (core.ProviderAccount, error)
	UpsertProviderAccount(ctx context.Context, u core.AccountUpsert) (core.ProviderAccount, bool, error)
}

// AccountStore is what the global API key provider reads of accounts: driver
// availability and account token refresh. credentials/provideraccounts.Service
// satisfies it.
type AccountStore interface {
	AvailabilityStore
	AccountTokenStore
}

// SettingsStore is the user's per-tag model preferences' reader
// (modelprefs.SettingsReader): it is handed to modelprefs.LoadAll.
// rowreads.Reads satisfies it.
type SettingsStore interface {
	ListSettingsByKey(ctx context.Context, userID string, keyPattern string) ([]*db.Setting, error)
}
