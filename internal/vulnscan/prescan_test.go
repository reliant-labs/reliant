package vulnscan

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/ledgerfile"
)

type prescanTestStore struct {
	FindingsStore
	records []ledgerfile.FindingsRecord
	listErr error
	lists   int
}

func (s *prescanTestStore) ListFindings(string) ([]ledgerfile.FindingsRecord, error) {
	s.lists++
	// A transient failure must not disappear in a second read by the pass.
	if s.lists == 1 && s.listErr != nil {
		return nil, s.listErr
	}
	return s.records, nil
}

func TestPrescanUsesValidatedHistory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		bodyAge time.Duration
		metaAge time.Duration
		want    int
	}{
		{"body older", 12 * time.Hour, time.Hour, 1},
		{"body newer", time.Hour, 12 * time.Hour, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			built := testNow.Add(-6 * time.Hour)
			db, g, _, _ := newTestDB(t, built, built)
			store, rel := testRelease(t)
			rec, err := Record(rel.Artifacts["api"].SBOM.Digest, &Scan{Schema: ScanSchema, DBBuiltAt: testNow.Add(-tc.bodyAge)})
			if err != nil {
				t.Fatal(err)
			}
			rec.DBBuiltAt = testNow.Add(-tc.metaAge)
			wrapped := &prescanTestStore{FindingsStore: store, records: []ledgerfile.FindingsRecord{rec}}
			local, err := db.Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			rs, err := ScanRelease(context.Background(), wrapped, &Scanner{DB: db}, local, rel, RescanIfNewer)
			if err != nil || rs.Rescanned != tc.want || int(g.scans.Load()) != tc.want || wrapped.lists != 1 {
				t.Fatalf("rescanned %d, scans %d, lists %d, err %v", rs.Rescanned, g.scans.Load(), wrapped.lists, err)
			}
		})
	}
}

func TestPrescanPreservesHistoryErrors(t *testing.T) {
	t.Parallel()
	for _, policy := range []Rescan{RescanIfNewer, RescanAlways} {
		for _, corrupt := range []bool{false, true} {
			built := testNow.Add(-6 * time.Hour)
			db, g, _, _ := newTestDB(t, built, built)
			store, rel := testRelease(t)
			wrapped := &prescanTestStore{FindingsStore: store, listErr: errors.New("list failed")}
			want := "list failed"
			if corrupt {
				wrapped.listErr = nil
				wrapped.records = []ledgerfile.FindingsRecord{{Body: []byte(`{"schema":"other/v1"}`)}}
				want = "other/v1"
			}
			local, err := db.Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			_, err = ScanRelease(context.Background(), wrapped, &Scanner{DB: db}, local, rel, policy)
			if err == nil || !strings.Contains(err.Error(), want) || wrapped.lists != 1 || g.scans.Load() != 0 {
				t.Fatalf("policy %d: lists %d, scans %d, err %v; want %s without scanning", policy, wrapped.lists, g.scans.Load(), err, want)
			}
		}
	}
}

func TestRescanAlwaysOverlapsRepeatedSBOMs(t *testing.T) {
	t.Parallel()
	built := testNow.Add(-6 * time.Hour)
	db, g, _, _ := newTestDB(t, built, built)
	store, rel := testRelease(t)
	rel.Artifacts["worker"] = rel.Artifacts["api"]
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	// Neither scan may finish until both have started. A serialized retry
	// hits the context deadline instead of depending on scheduler timing.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db.Run = func(ctx context.Context, c Command) error {
		if len(c.Args) > 3 && strings.HasPrefix(c.Args[3], "sbom:") {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return g.run(ctx, c)
	}
	go func() {
		for range 2 {
			select {
			case <-started:
			case <-ctx.Done():
				return
			}
		}
		close(release)
	}()
	local, err := db.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := ScanRelease(ctx, store, &Scanner{DB: db}, local, rel, RescanAlways)
	if err != nil || rs.Rescanned != 2 || g.scans.Load() != 2 {
		t.Fatalf("rescanned %d, scans %d, err %v", rs.Rescanned, g.scans.Load(), err)
	}
	if len(rs.Artifacts) != 3 || rs.Artifacts[0].Artifact != "api" || rs.Artifacts[2].Artifact != "worker" || len(rs.Artifacts[2].History) != 2 {
		t.Fatalf("ordered results: %+v", rs.Artifacts)
	}
}
