package crud

import (
	"context"
	"slices"
	"testing"

	"github.com/uptrace/bun"

	"github.com/reliant-labs/forge/pkg/orm"
)

// immutableArrayRow carries a TEXT[] column tagged ,array,skipupdate — the
// projection of `forge:immutable` on a repeated string. A mask that names it
// takes the forced SET path (bun's SET builder drops ,skipupdate columns),
// which must write it as a Postgres array exactly as an ordinary masked
// column is written: binding the bare []string sends JSON `["x"]`, which
// Postgres refuses as a malformed array literal (SQLSTATE 22P02).
type immutableArrayRow struct {
	bun.BaseModel `bun:"table:immutable_array_rows,alias:immutable_array_rows"`

	ID           string   `bun:"id,pk"`
	Name         string   `bun:"name,notnull"`
	AllowedHosts []string `bun:"allowed_hosts,array,notnull,skipupdate"`
}

// hookedImmutableArrayRow is the same row with a bun model hook, which keeps
// the entity on bun's executor (no bind parameters): the forced path must
// render the array there too.
type hookedImmutableArrayRow struct {
	bun.BaseModel `bun:"table:immutable_array_rows,alias:immutable_array_rows"`

	ID           string   `bun:"id,pk"`
	Name         string   `bun:"name,notnull"`
	AllowedHosts []string `bun:"allowed_hosts,array,notnull,skipupdate"`
}

func (*hookedImmutableArrayRow) BeforeUpdate(context.Context, *bun.UpdateQuery) error { return nil }

func TestForcedArrayColumnWritesAsPostgresArray(t *testing.T) {
	ctx := context.Background()
	db := newRepoTestDB(t)
	if _, err := db.Exec(ctx, `
CREATE TABLE immutable_array_rows (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    allowed_hosts TEXT[] NOT NULL DEFAULT '{}'
)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	want := []string{"api.example.com", "evil.example.net"}

	stored := func(t *testing.T, id string) []string {
		t.Helper()
		got := &immutableArrayRow{}
		if err := db.Bun().NewSelect().Model(got).Where("id = ?", id).Scan(ctx); err != nil {
			t.Fatalf("select %s: %v", id, err)
		}
		return got.AllowedHosts
	}

	t.Run("bound", func(t *testing.T) {
		repo := NewRepo[immutableArrayRow]()
		for _, id := range []string{"b-masked", "b-where"} {
			if err := repo.Create(ctx, db, &immutableArrayRow{ID: id, Name: id, AllowedHosts: []string{"a"}}); err != nil {
				t.Fatalf("create %s: %v", id, err)
			}
		}
		// Set on first use, by the Creates above.
		if !repo.m.bindParams {
			t.Fatal("immutableArrayRow has no model hooks; its statements must bind")
		}

		if err := repo.UpdateMasked(ctx, db, &immutableArrayRow{ID: "b-masked", AllowedHosts: want}, []string{"allowed_hosts"}); err != nil {
			t.Fatalf("UpdateMasked naming an ,array,skipupdate column: %v", err)
		}
		if got := stored(t, "b-masked"); !slices.Equal(got, want) {
			t.Errorf("UpdateMasked allowed_hosts = %q, want %q", got, want)
		}

		n, err := repo.UpdateWhere(ctx, db, &immutableArrayRow{AllowedHosts: want}, []string{"allowed_hosts"}, orm.WhereEq("id", "b-where"))
		if err != nil {
			t.Fatalf("UpdateWhere naming an ,array,skipupdate column: %v", err)
		}
		if n != 1 {
			t.Fatalf("UpdateWhere rows = %d, want 1", n)
		}
		if got := stored(t, "b-where"); !slices.Equal(got, want) {
			t.Errorf("UpdateWhere allowed_hosts = %q, want %q", got, want)
		}
	})

	t.Run("bun executor", func(t *testing.T) {
		repo := NewRepo[hookedImmutableArrayRow]()
		for _, id := range []string{"h-masked", "h-where"} {
			if err := repo.Create(ctx, db, &hookedImmutableArrayRow{ID: id, Name: id, AllowedHosts: []string{"a"}}); err != nil {
				t.Fatalf("create %s: %v", id, err)
			}
		}
		// Set on first use, by the Creates above.
		if repo.m.bindParams {
			t.Fatal("hookedImmutableArrayRow has a model hook; it must stay on bun's executor")
		}

		if err := repo.UpdateMasked(ctx, db, &hookedImmutableArrayRow{ID: "h-masked", AllowedHosts: want}, []string{"allowed_hosts"}); err != nil {
			t.Fatalf("UpdateMasked naming an ,array,skipupdate column: %v", err)
		}
		if got := stored(t, "h-masked"); !slices.Equal(got, want) {
			t.Errorf("UpdateMasked allowed_hosts = %q, want %q", got, want)
		}

		n, err := repo.UpdateWhere(ctx, db, &hookedImmutableArrayRow{AllowedHosts: want}, []string{"allowed_hosts"}, orm.WhereEq("id", "h-where"))
		if err != nil {
			t.Fatalf("UpdateWhere naming an ,array,skipupdate column: %v", err)
		}
		if n != 1 {
			t.Fatalf("UpdateWhere rows = %d, want 1", n)
		}
		if got := stored(t, "h-where"); !slices.Equal(got, want) {
			t.Errorf("UpdateWhere allowed_hosts = %q, want %q", got, want)
		}
	})
}
