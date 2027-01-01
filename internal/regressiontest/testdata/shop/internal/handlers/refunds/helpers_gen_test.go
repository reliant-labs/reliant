// The parts of forge's generated harness (component_test_helpers.go.tmpl) a
// regression test uses; TestE2ERegressionTest runs against the real one.
package refunds

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"

	"example.com/shop/internal/gateway"
	"example.com/shop/internal/middleware"
)

type TestOption func(*testConfig)

type testConfig struct {
	deps         Deps
	placeholders bool
}

func WithRefundsDeps(deps Deps) TestOption { return func(c *testConfig) { c.deps = deps } }

func NewTestRefunds(t *testing.T, opts ...TestOption) *Service {
	t.Helper()
	cfg := testkit.ApplyOptions(&testConfig{}, opts...)
	deps := cfg.deps
	if deps.Gateway == nil {
		deps.Gateway = &gateway.MockService{}
	}
	if cfg.placeholders {
		testkit.Placeholder(&deps.Vault, "Deps.Vault")
	}
	svc, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func AuthedContext(t *testing.T, opts ...testkit.ClaimsOption) context.Context {
	return testkit.AuthedContext(t, middleware.ContextWithClaims, opts...)
}
