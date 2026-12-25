// The test harness for this package. forge generated it once and it is
// hand-owned since (.forge/disowned.json): forge's fills no required dependency.
package slackchannel

import (
	"log/slog"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// TestOption configures the cross-cutting test defaults (logger) every factory in this file shares.
//
// There is no per-component option INTERFACE here (the retired
// the single shared harness had one per service). That interface existed so
// that passing service A's `WithADeps` to service B's factory was a compile
// error rather than a silent no-op — a hazard that only existed because every
// component's helpers shared one file. One file per component makes the
// mistake unrepresentable, so the interface is gone rather than carried as
// ceremony.
type TestOption func(*testConfig)

type testConfig struct {
	logger *slog.Logger
	deps   *Deps
}

// WithLogger overrides the default test logger.
func WithLogger(l *slog.Logger) TestOption {
	return func(c *testConfig) { c.logger = l }
}

// WithNotifySlackchannelDeps overrides the NotifySlackchannel package dependencies.
func WithNotifySlackchannelDeps(deps Deps) TestOption {
	return func(c *testConfig) { c.deps = &deps }
}

// NewTestNotifySlackchannel creates a test instance of the NotifySlackchannel package with
// test defaults. By default, deps are minimal (just a testkit.Logger(t)
// logger, whose records print only if the test fails).
// Use options to override specific deps.
func NewTestNotifySlackchannel(t *testing.T, opts ...TestOption) Service {
	t.Helper()
	cfg := testkit.ApplyOptions(defaultTestConfig(t), opts...)
	if cfg.deps != nil {
		svc, err := New(*cfg.deps)
		if err != nil {
			t.Fatalf("creating notify/slackchannel package: %v", err)
		}
		return svc
	}
	svc, err := New(Deps{
		Runner:  &MockRunner{},
		Members: func(string, string) httpaction.CredentialSource { return nil },
	})
	if err != nil {
		t.Fatalf("creating notify/slackchannel package: %v", err)
	}
	return svc
}

func defaultTestConfig(t *testing.T) *testConfig {
	t.Helper()
	return &testConfig{
		// Kept, and printed with the test's output only if it fails — with the
		// server's "rpc failed" records and the cause svcerr withheld from the
		// client. WithLogger replaces it for the component's own records.
		logger: testkit.Logger(t),
	}
}
