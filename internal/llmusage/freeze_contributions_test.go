package llmusage_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/llmusage"
)

// One link or contribution that keeps failing is reported on every pass and
// stops none of the others, on its page or a later one; nothing is read that
// is not an hour old.
func TestFreezeContributionsPassesAFailure(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	boom := errors.New("boom")
	// A full page of links and one more; the first always fails.
	page := make([]string, 500)
	for i := range page {
		page[i] = strconv.Itoa(1000 + i)
	}
	var recorded, frozen []string
	c := &llmusage.MockContributions{
		ListPRLinksToRecordFunc: func(_ context.Context, settled time.Time, after string, _ int) ([]string, error) {
			if want := now.Add(-time.Hour); !settled.Equal(want) {
				t.Errorf("settled = %s, want %s", settled, want)
			}
			switch after {
			case "":
				return page, nil
			case page[len(page)-1]:
				return []string{"last"}, nil
			}
			t.Errorf("listed after %q", after)
			return nil, nil
		},
		RecordChangeContributionFunc: func(_ context.Context, id string) error {
			if id == page[0] {
				return boom
			}
			recorded = append(recorded, id)
			return nil
		},
		ListContributionsToFreezeFunc: func(context.Context, time.Time, string, int) ([]string, error) {
			return []string{"bad", "good"}, nil
		},
		FreezeContributionCostFunc: func(_ context.Context, id string, through time.Time) error {
			if id == "bad" {
				return boom
			}
			frozen = append(frozen, id+" "+through.Format(time.TimeOnly))
			return nil
		},
	}
	svc, err := llmusage.New(llmusage.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Ledger: &llmusage.MockLedger{}, Tools: &llmusage.MockToolLedger{}, Contributions: c, Tx: &llmusage.MockTxRunner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := svc.FreezeContributions(context.Background(), now)
	if n != 1 || !errors.Is(err, boom) {
		t.Fatalf("FreezeContributions = %d, %v; want 1 frozen and the failures", n, err)
	}
	if len(recorded) != 500 || recorded[499] != "last" {
		t.Errorf("recorded %d links, want the 500 that do not fail", len(recorded))
	}
	if !slices.Equal(frozen, []string{"good 11:00:00"}) {
		t.Errorf("frozen = %v, want good, up to an hour before now", frozen)
	}
}
