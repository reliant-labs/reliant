package dbmask

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestPlan_RejectsDifferentReferenceCaps(t *testing.T) {
	requireRealPG(t)
	p := newPair(t)
	ctx := context.Background()
	if _, err := p.source.Exec(ctx, `
		CREATE TABLE capped_names (name varchar(60) PRIMARY KEY);
		COMMENT ON COLUMN capped_names.name IS 'forge:pii=name';
		CREATE TABLE capped_refs (name varchar(40) REFERENCES capped_names(name));
		INSERT INTO capped_names VALUES ('Ada Lovelace');
		INSERT INTO capped_refs VALUES ('Ada Lovelace');
	`); err != nil {
		t.Fatal(err)
	}
	schema, err := Inspect(ctx, p.sourceDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewPlan(schema, Policy{}); err == nil || !strings.Contains(err.Error(), "incompatible masking types or character caps") {
		t.Fatalf("accepted incompatible reference caps: %v", err)
	}
}

func TestPlan_PartitionPrivateMarkers(t *testing.T) {
	requireRealPG(t)
	p := newPair(t)
	ctx := context.Background()
	if _, err := p.source.Exec(ctx, `
		CREATE TABLE private_events (id int, phone bigint, token text NOT NULL) PARTITION BY RANGE (id);
		CREATE TABLE private_events_mid PARTITION OF private_events FOR VALUES FROM (0) TO (100) PARTITION BY RANGE (id);
		CREATE TABLE private_events_leaf PARTITION OF private_events_mid FOR VALUES FROM (0) TO (10);
		INSERT INTO private_events VALUES (1, 15551234567, 'CANARY-secret');
	`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ table, column, marker string }{
		{"private_events_leaf", "phone", "forge:pii=phone"},
		{"private_events_leaf", "token", "forge:secret"},
		{"private_events_mid", "phone", "forge:pii=phone"},
	} {
		t.Run(tc.table+"_"+tc.column, func(t *testing.T) {
			if _, err := p.source.Exec(ctx, "COMMENT ON COLUMN "+tc.table+"."+tc.column+" IS '"+tc.marker+"'"); err != nil {
				t.Fatal(err)
			}
			schema, err := Inspect(ctx, p.sourceDB)
			if err != nil {
				t.Fatal(err)
			}
			policy := Policy{Tables: map[string]TablePolicy{"private_events": {Columns: map[string]Strategy{tc.column: StrategyKeep}}}}
			if _, err := NewPlan(schema, policy); err == nil || !strings.Contains(err.Error(), "private classification incompatible with root") {
				t.Fatalf("accepted private partition under kept root: %v", err)
			}
			if tc.column == "phone" {
				if _, err := NewPlan(schema, Policy{}); err == nil {
					t.Fatal("accepted leaf PII under implicitly kept bigint root")
				}
			}
			policy.Tables["private_events"].Columns[tc.column] = StrategyHash
			mustPlan(t, schema, policy)
			if _, err := p.source.Exec(ctx, "COMMENT ON COLUMN "+tc.table+"."+tc.column+" IS NULL"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCopy_MaskingRegressions(t *testing.T) {
	requireRealPG(t)
	ctx := context.Background()
	p := newPair(t)
	const ddl = `
 CREATE TABLE private_arrays (id int PRIMARY KEY, phones bigint[], tokens bigint[] NOT NULL, small smallint NOT NULL, medium integer NOT NULL);
 COMMENT ON COLUMN private_arrays.phones IS 'forge:pii=phone';
 COMMENT ON COLUMN private_arrays.tokens IS 'forge:secret';
 COMMENT ON COLUMN private_arrays.small IS 'forge:secret';
 COMMENT ON COLUMN private_arrays.medium IS 'forge:secret';
 CREATE TABLE names (name text PRIMARY KEY);
 COMMENT ON COLUMN names.name IS 'forge:pii=name';
 CREATE TABLE name_refs (name text REFERENCES names(name));
 CREATE TABLE events (id int PRIMARY KEY, detail text) PARTITION BY RANGE (id);
 COMMENT ON COLUMN events.detail IS 'forge:pii=text';
 CREATE TABLE events_low PARTITION OF events FOR VALUES FROM (0) TO (10);
 CREATE TABLE events_high PARTITION OF events FOR VALUES FROM (10) TO (20);
 `
	for _, c := range []*pgx.Conn{p.source, p.target} {
		if _, err := c.Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.source.Exec(ctx, `
 INSERT INTO private_arrays VALUES (1, ARRAY[9007199254740993,9007199254740992,NULL], ARRAY[9007199254740993,9007199254740992], 123, 456);
 INSERT INTO names VALUES ('Ada Lovelace'), ('Grace Hopper');
 INSERT INTO name_refs VALUES ('Ada Lovelace'), ('Ada Lovelace'), ('Grace Hopper');
 INSERT INTO events VALUES (1, 'CANARY-low'), (11, 'CANARY-high');
 INSERT INTO users(email, handle, password_hash) VALUES ('Ada@example.org', 'case-upper', 'secret'), ('ada@example.org', 'case-lower', 'secret'), (' ada@example.org ', 'spaces', 'secret');
 `); err != nil {
		t.Fatal(err)
	}
	schema, err := Inspect(ctx, p.sourceDB)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the documented catalog-free integer path in the real copy.
	for ref := range schema.Types {
		if ref.Table == "private_arrays" {
			delete(schema.Types, ref)
		}
	}
	plan, err := NewPlan(schema, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"events_low", "events_high"} {
		if _, ok := plan.Table(name); ok {
			t.Fatalf("partition %s planned twice", name)
		}
	}
	salt := []byte("0123456789abcdef-regression")
	res, err := Copy(ctx, p.source, p.target, plan, Options{Salt: salt})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows() != 19 {
		t.Fatalf("copied %d rows, want 19", res.Rows())
	}
	if got := queryStrings(t, p.target, "SELECT count(*)::text FROM name_refs r JOIN names n USING (name)"); got[0] != "3" {
		t.Fatalf("broken name references: %v", got)
	}
	if got := queryStrings(t, p.target, "SELECT count(*)::text FROM events"); got[0] != "2" {
		t.Fatalf("partition rows: %v", got)
	}
	if got := queryStrings(t, p.target, "SELECT detail FROM events ORDER BY id"); strings.Contains(strings.Join(got, ","), "CANARY") {
		t.Fatalf("partition PII leaked: %v", got)
	}
	m, err := NewMasker(salt)
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"phones", "tokens"} {
		got := queryStrings(t, p.target, "SELECT "+column+"::text FROM private_arrays")[0]
		c := planned(t, plan, "private_arrays", column)
		c.Type.Array = false
		for _, value := range []string{"9007199254740993", "9007199254740992"} {
			want, err := m.Mask(c.Strategy, c.field(), value)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, value) || !strings.Contains(got, want) {
				t.Fatalf("%s: leaked or rounded element %s: %s (want %s)", column, value, got, want)
			}
		}
	}
	if got := queryStrings(t, p.target, "SELECT count(DISTINCT email)::text FROM users"); got[0] != "6" {
		t.Fatalf("email identities collapsed: %v", got)
	}
}
