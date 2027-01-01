package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// retiredMigrations is a source only the oldest seeded release carried, so a
// read that overlooks that release admits what it refuses.
const retiredMigrations = "github.com/acme/retired/db/migrations"

const historyEnvID = "env-prod-uuid"

// seedPromotedReleases gives prod n releases, promoted oldest first, each
// carrying one migration more than the last; every tenth records none. The
// older half was cut before releases carried a project. A release never
// promoted to prod sits beside them.
func seedPromotedReleases(fake *fakeDeployService, n int) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var files []string
	for i := range n {
		v := fmt.Sprintf("v%04d", i)
		files = append(files, fmt.Sprintf("%014d_step.up.sql", 20260101000000+i))
		row := wireRelease{ID: "rel-" + v, Version: v, CreatedAt: base.Add(time.Duration(i) * time.Minute), Artifacts: []wireArtifact{}, RecordOnly: true}
		if i%10 != 5 {
			row.Migrations = migrationManifestOf(files...)
		}
		if i == 0 {
			row.Migrations.Sets = append(row.Migrations.Sets, release.NewMigrationSet(retiredMigrations, "", []string{"20250601000000_last.up.sql"}))
		}
		fake.releases[v] = row
		if i >= n/2 {
			fake.releaseProjects[v] = "acme"
		}
		promoteSeeded(fake, v, row.ID)
	}
	fake.releases["v9999"] = wireRelease{ID: "rel-v9999", Version: "v9999", CreatedAt: base.Add(-time.Hour), Artifacts: []wireArtifact{}, RecordOnly: true}
}

func promoteSeeded(fake *fakeDeployService, version, releaseID string) {
	list := fake.promotions[historyEnvID]
	fake.promotions[historyEnvID] = append(list, wirePromotion{
		ID: fmt.Sprintf("prm-%04d", len(list)), EnvironmentID: historyEnvID, ReleaseID: releaseID, ReleaseVersion: version, Kind: wireKindPromote,
	})
}

// historyOneByOne is appliedMigrationHistory as it was before it read pages of
// releases: a Get per promoted release.
func historyOneByOne(t *testing.T, projectDir, env string, ledger envLedger) (applied []release.AppliedManifest, unrecorded []string) {
	t.Helper()
	ctx := context.Background()
	seen := map[string]bool{}
	q := historyQuery{Limit: maxHistoryLimit}
	for {
		page, err := ledger.Bindings.(bindingHistoryReader).HistoryPage(ctx, env, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range page.Promotions {
			if seen[p.Release] || applyOf(projectDir, env, p).Failed {
				continue
			}
			seen[p.Release] = true
			rel, err := ledger.Releases.Get(ctx, p.Release)
			if err != nil {
				t.Fatal(err)
			}
			if rel == nil || rel.Migrations == nil {
				unrecorded = append(unrecorded, p.Release)
				continue
			}
			applied = append(applied, release.AppliedManifest{Release: p.Release, Manifest: *rel.Migrations})
		}
		if page.Next == "" {
			return applied, unrecorded
		}
		q.Before = page.Next
	}
}

// The history is read in pages: how many calls it takes depends on the pages,
// not on the releases, and it is what a Get per release gives, whatever the
// pages leave out. The one difference is a version two releases hold of which
// prod applied only the older: Get cannot tell, the pages can.
func TestAppliedMigrationHistoryReadsPages(t *testing.T) {
	// twice is a version both this project and the pre-project namespace hold,
	// each promoted; Get answers the project's.
	legacy := migrationManifestOf("20240101000000_legacy.up.sql")
	addLegacy := func(fake *fakeDeployService, age time.Duration) {
		fake.legacyReleases = map[string]wireRelease{"v0149": {
			ID: "rel-legacy", Version: "v0149", CreatedAt: fake.releases["v0149"].CreatedAt.Add(-age), Artifacts: []wireArtifact{}, RecordOnly: true,
			Migrations: legacy,
		}}
	}
	twice := func(age time.Duration) func(*fakeDeployService) {
		return func(fake *fakeDeployService) {
			addLegacy(fake, age)
			promoteSeeded(fake, "v0149", "rel-legacy")
		}
	}
	for _, tc := range []struct {
		name        string
		releases    int
		change      func(*fakeDeployService)
		pages, gets int
		// newest, when set, is the manifest the newest release must have where
		// a Get per release gives another.
		newest *release.MigrationManifest
	}{
		{name: "150 releases", releases: 150, pages: 2},
		{name: "650 releases, past List's newest 500", releases: 650, pages: 7},
		{name: "short pages that are not the last", releases: 150, pages: 4,
			change: func(fake *fakeDeployService) { fake.shortReleasePages = 40 }},
		{name: "a release the pages leave out is asked for", releases: 150, pages: 2, gets: 1,
			change: func(fake *fakeDeployService) { fake.promotions[historyEnvID][7].ReleaseID = "rel-unlisted" }},
		{name: "a failed promotion does not count", releases: 150, pages: 2,
			change: func(fake *fakeDeployService) {
				fake.promotions[historyEnvID][149].RecordedGates = []wireGate{{Name: applyGateName, Status: string(release.GateStatusFailed)}}
			}},
		{name: "one version in the project and before projects, the project's newer", releases: 150, pages: 2, change: twice(time.Hour)},
		{name: "one version in the project and before projects, the project's older", releases: 150, pages: 2, change: twice(-time.Hour)},
		{name: "one version in the project and before projects, only the older release promoted", releases: 150, pages: 2, newest: legacy,
			change: func(fake *fakeDeployService) {
				addLegacy(fake, time.Hour)
				fake.promotions[historyEnvID][149].ReleaseID = "rel-legacy"
			}},
		{name: "pages that cannot be read", releases: 150, pages: 0, gets: 150,
			change: func(fake *fakeDeployService) { fake.failListReleases = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDeployService(map[string]string{"prod": historyEnvID})
			seedPromotedReleases(fake, tc.releases)
			if tc.change != nil {
				tc.change(fake)
			}
			store, _ := newHostedTestStore(t, fake)
			ledger := envLedger{Bindings: store, Releases: store, Hosted: true}
			dir := t.TempDir()

			applied, unrecorded, ok, err := appliedMigrationHistory(context.Background(), dir, "prod", ledger)
			if err != nil || !ok {
				t.Fatalf("appliedMigrationHistory: ok %v, %v", ok, err)
			}
			if got := len(fake.listReleasesLimits); got != tc.pages {
				t.Errorf("read %d release pages, want %d", got, tc.pages)
			}
			if got := fake.callCount(procGetRelease); got != tc.gets {
				t.Errorf("made %d GetRelease calls, want %d", got, tc.gets)
			}
			wantApplied, wantUnrecorded := historyOneByOne(t, dir, "prod", ledger)
			if tc.newest != nil {
				if wantApplied[0].Release != "v0149" || reflect.DeepEqual(wantApplied[0].Manifest, *tc.newest) {
					t.Fatalf("a Get of v0149 answers the promoted release, so this case proves nothing")
				}
				wantApplied[0].Manifest = *tc.newest
			}
			if !reflect.DeepEqual(applied, wantApplied) {
				t.Errorf("applied (%d releases) is not what prod applied (%d)", len(applied), len(wantApplied))
			}
			if !reflect.DeepEqual(unrecorded, wantUnrecorded) {
				t.Errorf("unrecorded = %v, want %v", unrecorded, wantUnrecorded)
			}

			// Only the oldest release tells that this migration is passed.
			target := &release.MigrationManifest{Sets: []release.MigrationSet{
				release.NewMigrationSet(retiredMigrations, "", []string{"20250101000000_late.up.sql"})}}
			var out bytes.Buffer
			err = checkPassedMigrations(context.Background(), &out, "[deploy]", releaseRef{dir, "prod", "v1"}, target, ledger, false)
			var coded exitCodeError
			if !errors.As(err, &coded) || coded.code != exitRefused {
				t.Fatalf("err = %v; want an exitRefused refusal", err)
			}
			if want := passedMigrationsMessage("prod", "v1", release.PassedMigrations(*target, wantApplied)); !strings.HasPrefix(coded.msg, want) || !strings.Contains(want, "v0000") {
				t.Errorf("refusal = %q, want %q naming v0000", coded.msg, want)
			}
			if want := fmt.Sprintf("%d release(s) prod applied record no migrations", len(wantUnrecorded)); !strings.Contains(out.String(), want) {
				t.Errorf("note = %q, want %q", out.String(), want)
			}
		})
	}
}
