//go:build e2e

package cli

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/regressiontest"
)

// TestE2ERegressionTest generates regression tests inside real scaffolded
// projects, against the harness and mocks forge writes there, for a handler
// of each connect major and a component, and runs them.
func TestE2ERegressionTest(t *testing.T) {
	sharedTestPostgres(t)
	for _, major := range []string{"v1", "v2"} {
		t.Run(major, func(t *testing.T) {
			t.Parallel()
			forgeBin := buildforgeBinary(t)
			dir := t.TempDir()
			runCmd(t, dir, forgeBin, "project", "new", "regr", "--mod", "example.com/regr", "--service", "orders", "--connect", major)
			project := filepath.Join(dir, "regr")
			addCorpusForgePkgReplace(t, project)
			runCmd(t, project, forgeBin, "scaffold", "package", "pricing")
			writeFileE2E(t, filepath.Join(project, "internal", "pricing", "service.go"), `package pricing

import (
	"context"
	"errors"
	"log/slog"
)

type Deps struct{ Logger *slog.Logger }

//forge:contract
type service struct{ deps Deps }

// New creates the pricing service.
//
// forge:constructor
func New(deps Deps) (Service, error) { return &service{deps: deps}, nil }

// Quote prices an order.
func (s *service) Quote(ctx context.Context, orderID string, quantity int64) (int64, error) {
	if quantity < 0 {
		return 0, errors.New("negative quantity for " + orderID)
	}
	return quantity, nil
}
`)
			protoPath := filepath.Join(project, "proto", "services", "orders", "v1", "orders.proto")
			proto := readFileE2E(t, protoPath)
			i := strings.LastIndex(proto, "}")
			writeFileE2E(t, protoPath, proto[:i]+"  rpc Quote(QuoteRequest) returns (QuoteResponse);\n"+proto[i:]+
				"\nmessage QuoteRequest { string order_id = 1; optional int64 quantity = 2; }\nmessage QuoteResponse { int64 cents = 1; }\n")
			runCmd(t, project, forgeBin, "generate")

			args := map[string]string{"forensics.reason": "error", "forensics.arg.orderID": "ord_1042", "forensics.arg.quantity": "-5"}
			for name, tc := range map[string]struct {
				span  obsbackend.Span
				fails string
			}{
				"component": {
					obsbackend.Span{
						Attributes: map[string]string{"forge.op": "pricing.Quote", "code.function.name": "example.com/regr/internal/pricing.Service.Quote"},
						Events:     []obsbackend.SpanEvent{{Name: "forge.forensics", Attributes: args}},
					},
					"server fault: origin=- type=*errors.errorString",
				},
				// The scaffolded handler answers Unimplemented, a server fault.
				"handler": {
					obsbackend.Span{Attributes: map[string]string{"rpc.service": "services.orders.v1.OrdersService", "rpc.method": "Quote"}},
					"server fault: origin=",
				},
			} {
				tc.span.SpanID, tc.span.StatusCode = "s", "error"
				_, file, err := regressiontest.Generate(project, obsbackend.GetIssueResult{Issue: obsbackend.Issue{ID: "7f3a91c2"}},
					obsbackend.TraceResult{Spans: []obsbackend.Span{tc.span}})
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				writeFileE2E(t, filepath.Join(project, file.Path), string(file.Content))
				cmd := exec.Command("go", "test", "./"+filepath.Dir(file.Path), "-run", "^TestRegression_7f3a91c2$")
				cmd.Dir = project
				out, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(out), tc.fails) {
					t.Errorf("%s: want a failure with %q:\n%s\n%s", name, tc.fails, out, file.Content)
				}
			}
		})
	}
}
