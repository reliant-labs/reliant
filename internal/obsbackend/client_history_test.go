package obsbackend

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/symbolicate"
)

type historySymbols struct{}

func (historySymbols) Apps() []string                                        { return []string{"shop"} }
func (historySymbols) Open(string, string) (*symbolicate.Build, bool, error) { return nil, false, nil }

func TestLocalClientRekeyFullHistoryWithSymbols(t *testing.T) {
	n := rng()
	n.Range.From = n.Range.To.Add(-30 * 24 * time.Hour)
	runner := &fakeRunner{}
	local := Local{Env: "dev", Runner: runner, Symbols: historySymbols{}}
	_, stmts, err := local.ClientRekey(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 1 || len(runner.ran) != 1 {
		t.Fatal("symbolicated history was not read")
	}
}

type truncatedCrashBackend struct{ Backend }

func (truncatedCrashBackend) Query(context.Context, QueryRequest) (QueryResult, error) {
	// A frequent judged-build crash fills the cap; its rare older occurrence
	// is the next row, omitted by the backend. Absence is not proof of newness.
	return QueryResult{Truncated: true}, nil
}
func TestClientCrashHistoryTruncationIsInconclusive(t *testing.T) {
	res, err := ClientCrashIssues(context.Background(), truncatedCrashBackend{}, ClientBuildsRequest{Narrow: rng(), App: "shop"})
	if err == nil || !strings.Contains(err.Error(), "incomplete history") {
		t.Fatalf("err = %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatal("partial history used for judging")
	}
}
