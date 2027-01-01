// The parts of forge's generated harness (component_test_helpers.go.tmpl) a
// regression test uses; TestE2ERegressionTest runs against the real one.
package orders

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"

	"example.com/shop/internal/gateway"
	"example.com/shop/internal/middleware"
)

type TestOption func(*testConfig)

type testConfig struct {
	deps Deps
}

func WithOrdersDeps(deps Deps) TestOption { return func(c *testConfig) { c.deps = deps } }

func NewTestOrders(t *testing.T, opts ...TestOption) *Service {
	t.Helper()
	cfg := testkit.ApplyOptions(&testConfig{}, opts...)
	deps := cfg.deps
	if deps.Gateway == nil {
		deps.Gateway = &gateway.MockService{}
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
