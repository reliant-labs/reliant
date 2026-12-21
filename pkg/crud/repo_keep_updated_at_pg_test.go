package crud

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"github.com/reliant-labs/forge/pkg/orm"
)

// ledgerEntry is a published entry of an append-only ledger: it may be hidden
// once, and the trigger below refuses that write if it moves anything else,
// updated_at included. It is control-plane's status_updates in miniature, the
// table that had to bypass the generated store because every masked write
// stamped updated_at.
type ledgerEntry struct {
	bun.BaseModel `bun:"table:ledger_entries,alias:ledger_entries"`

	ID        string     `bun:"id,pk"`
	Body      string     `bun:"body,notnull"`
	HiddenAt  *time.Time `bun:"hidden_at"`
	CreatedAt time.Time  `bun:"created_at,notnull,default:now()"`
	UpdatedAt time.Time  `bun:"updated_at,notnull,default:now()"`
}

func ledgerSchema(ctx context.Context, t *testing.T, db orm.Context) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE TABLE ledger_entries (
			id TEXT PRIMARY KEY,
			body TEXT NOT NULL,
			hidden_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE FUNCTION ledger_entries_guard() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.hidden_at IS NULL AND NEW.hidden_at IS NOT NULL
			   AND ROW(NEW.body, NEW.updated_at) IS NOT DISTINCT FROM ROW(OLD.body, OLD.updated_at) THEN
				RETURN NEW;
			END IF;
			RAISE EXCEPTION 'ledger_entries is append-only: an entry may only be hidden';
		END $$`,
		`CREATE TRIGGER ledger_entries_guard BEFORE UPDATE ON ledger_entries
			FOR EACH ROW EXECUTE FUNCTION ledger_entries_guard()`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
}

// KeepUpdatedAt lets a masked write that is not an edit go through the
// generated store: it writes exactly the masked columns, the stored
// updated_at stays, and the entity reads it back.
func TestRepoUpdateMasked_KeepUpdatedAtWritesOnlyTheMask(t *testing.T) {
	db := newRepoTestDB(t)
	ctx := context.Background()
	ledgerSchema(ctx, t, db)
	repo := NewRepo[ledgerEntry]()

	published := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := repo.Create(ctx, db, &ledgerEntry{ID: "e1", Body: "investigating", CreatedAt: published, UpdatedAt: published}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// The default stamps updated_at, which this table refuses: the defect's
	// shape, kept as the baseline the option is measured against.
	hidden := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	e := &ledgerEntry{ID: "e1", HiddenAt: &hidden}
	err := repo.UpdateMasked(ctx, db, e, []string{"hidden_at"})
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("default masked write = %v; want the trigger to refuse the stamped updated_at", err)
	}

	e = &ledgerEntry{ID: "e1", HiddenAt: &hidden}
	if err := repo.UpdateMasked(ctx, db, e, []string{"hidden_at"}, KeepUpdatedAt()); err != nil {
		t.Fatalf("UpdateMasked KeepUpdatedAt: %v", err)
	}
	if !e.UpdatedAt.Equal(published) || e.Body != "investigating" {
		t.Errorf("entity after the write = %+v; want the stored updated_at %v and body read back", e, published)
	}
	stored, err := repo.Get(ctx, db, "e1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !stored.UpdatedAt.Equal(published) || stored.HiddenAt == nil || !stored.HiddenAt.Equal(hidden) {
		t.Errorf("stored row = %+v; want hidden_at %v written and updated_at %v untouched", stored, hidden, published)
	}

	// The option does not open updated_at to the mask: it is still
	// repo-managed, never a path a caller names.
	if err := repo.UpdateMasked(ctx, db, e, []string{"updated_at"}, KeepUpdatedAt()); err == nil {
		t.Error("a mask naming the managed updated_at was accepted")
	}
}

// The full replace honors it too, and without it both verbs still stamp.
func TestRepoUpdate_KeepUpdatedAt(t *testing.T) {
	db := newRepoTestDB(t)
	ctx := context.Background()
	createWidgetsTable(t, db)
	repo := NewRepo[widget]()

	at := time.Date(2021, 6, 7, 8, 9, 10, 0, time.UTC)
	w := &widget{Name: "a", Tags: []string{}, CreatedAt: at, UpdatedAt: at}
	if err := repo.Create(ctx, db, w); err != nil {
		t.Fatalf("Create: %v", err)
	}

	w.Name = "b"
	w.UpdatedAt = time.Time{} // whatever the caller holds, the stored value stays
	if err := repo.Update(ctx, db, w, KeepUpdatedAt()); err != nil {
		t.Fatalf("Update KeepUpdatedAt: %v", err)
	}
	got, err := repo.Get(ctx, db, w.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "b" || !got.UpdatedAt.Equal(at) || !w.UpdatedAt.Equal(at) {
		t.Fatalf("after Update KeepUpdatedAt: stored %+v, entity updated_at %v; want name b and updated_at %v kept", got, w.UpdatedAt, at)
	}

	before := time.Now().Add(-time.Second)
	got.Name = "c"
	if err := repo.UpdateMasked(ctx, db, got, []string{"name"}); err != nil {
		t.Fatalf("UpdateMasked: %v", err)
	}
	if !got.UpdatedAt.After(before) {
		t.Errorf("default masked write kept updated_at %v; want it stamped", got.UpdatedAt)
	}
}

// unmanagedStamp has an updated_at but no created_at, so forge does not
// manage it: it is a plain column, written when a mask names it and left
// alone when not, with or without the option.
type unmanagedStamp struct {
	bun.BaseModel `bun:"table:unmanaged_stamps,alias:unmanaged_stamps"`

	ID        string    `bun:"id,pk"`
	Note      string    `bun:"note,notnull"`
	UpdatedAt time.Time `bun:"updated_at,notnull"`
}

func TestRepoUpdateMasked_UnmanagedUpdatedAtIsAPlainColumn(t *testing.T) {
	db := newRepoTestDB(t)
	ctx := context.Background()
	if _, err := db.Bun().NewCreateTable().Model((*unmanagedStamp)(nil)).Exec(ctx); err != nil {
		t.Fatalf("create unmanaged_stamps: %v", err)
	}
	repo := NewRepo[unmanagedStamp]()

	at := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := repo.Create(ctx, db, &unmanagedStamp{ID: "u1", Note: "a", UpdatedAt: at}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.UpdateMasked(ctx, db, &unmanagedStamp{ID: "u1", Note: "b"}, []string{"note"}); err != nil {
		t.Fatalf("UpdateMasked note: %v", err)
	}
	got, err := repo.Get(ctx, db, "u1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Note != "b" || !got.UpdatedAt.Equal(at) {
		t.Fatalf("stored %+v; want note b and the unmanaged updated_at %v untouched", got, at)
	}

	later := at.Add(time.Hour)
	if err := repo.UpdateMasked(ctx, db, &unmanagedStamp{ID: "u1", UpdatedAt: later}, []string{"updated_at"}); err != nil {
		t.Fatalf("UpdateMasked updated_at: %v", err)
	}
	if got, err = repo.Get(ctx, db, "u1"); err != nil || !got.UpdatedAt.Equal(later) || got.Note != "b" {
		t.Fatalf("stored %+v, %v; want the caller's updated_at %v and note kept", got, err, later)
	}
}
