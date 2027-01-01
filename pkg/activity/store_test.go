package activity

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// recordingDB is a [DB] that records the statements Exec is given.
type recordingDB struct {
	query string
	args  []any
}

func (r *recordingDB) Exec(_ context.Context, q string, args ...any) (sql.Result, error) {
	r.query, r.args = q, args
	return nil, nil
}

func (r *recordingDB) Query(context.Context, string, ...any) (*sql.Rows, error) { return nil, nil }

func TestStoreWriteHonoursACallerSetID(t *testing.T) {
	ctx := context.Background()
	ev := Event{Actor: User("sean", "sean"), Verb: "rotate", Target: Target{Kind: "secret", ID: "s1"}}

	db := &recordingDB{}
	if err := NewStore(db).Write(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(db.query, "ON CONFLICT") || len(db.args) != 14 {
		t.Errorf("an event with no id: %q with %d args; want a plain insert of 14", db.query, len(db.args))
	}

	ev.ID = "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b"
	if err := NewStore(db).Write(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(db.query, ", id)") || !strings.HasSuffix(db.query, "ON CONFLICT (id) DO NOTHING") || len(db.args) != 15 || db.args[14] != ev.ID {
		t.Errorf("an event with an id: %q with args %v; want the id inserted, ON CONFLICT (id) DO NOTHING", db.query, db.args)
	}

	db = &recordingDB{}
	ev.ID = "not-a-uuid"
	if err := NewStore(db).Write(ctx, ev); err == nil || !strings.Contains(err.Error(), "is not a uuid") {
		t.Errorf("a malformed id: err = %v, want it refused", err)
	}
	if db.query != "" {
		t.Errorf("a malformed id reached the database: %q", db.query)
	}
}
