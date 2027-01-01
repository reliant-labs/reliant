package lint

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/internal/linter/contract"
)

// Keep the actual backend implementations under the contract analyzer: a
// compile-time interface assertion cannot detect an extra exported method.
func TestObsbackendContracts(t *testing.T) {
	if testing.Short() {
		t.Skip("loads repository source with go/packages; runs in task test")
	}
	diags, err := runContractAnalysisInProcess(context.Background(), []string{"../../obsbackend"}, nil, contract.ExcludeGateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if !d.Warning {
			t.Error(d.String())
		}
	}
}
