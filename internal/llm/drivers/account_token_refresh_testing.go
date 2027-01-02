// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/llm/models"
)

// SetAccountStoreTimeoutForTest sets how long the coordinator waits for the account store, for the
// length of a test.
func SetAccountStoreTimeoutForTest(tb testing.TB, d time.Duration) {
	tb.Helper()
	prev := accountStoreTimeout
	accountStoreTimeout = d
	tb.Cleanup(func() { accountStoreTimeout = prev })
}

// SetProviderRefreshForTest replaces a provider's token exchange for the length of a test.
func SetProviderRefreshForTest(tb testing.TB, driverID models.DriverID, refresh ProviderRefresh) {
	tb.Helper()
	prev := providerRefreshers[driverID]
	providerRefreshers[driverID] = refresh
	tb.Cleanup(func() { providerRefreshers[driverID] = prev })
}
