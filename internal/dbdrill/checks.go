package dbdrill

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// connectWindow is how long the drill retries signing in: the operator sets
// the owner's password once the restored primary is up.
const connectWindow = 2 * time.Minute

// inspect connects to the restored cluster as its owner and runs the checks.
//
// The server is authenticated by SCRAM channel binding rather than by its CA,
// which lives in a Secret this program does not read: the exchange proves the
// far end of THIS TLS connection knows the password minted for this run.
func (d *Drill) inspect(ctx context.Context, password string, reference time.Time, r *Report) error {
	cfg, err := inspectionConfig(d.Config, password)
	if err != nil {
		return err
	}
	return d.inspectDatabase(ctx, cfg, reference, r)
}

// inspectionConfig is shared by the drill and its connection-level tests.
func inspectionConfig(c Config, password string) (*pgx.ConnConfig, error) {
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.Owner, password),
		Host:     net.JoinHostPort(c.Cluster.Name+"-rw."+c.Namespace+".svc", "5432"),
		Path:     "/" + c.Database,
		RawQuery: "sslmode=require&channel_binding=require&default_transaction_read_only=on",
	}
	return pgx.ParseConfig(dsn.String())
}

func (d *Drill) inspectDatabase(ctx context.Context, cfg *pgx.ConnConfig, reference time.Time, r *Report) error {
	var conn *pgx.Conn
	wait, cancel := context.WithTimeout(ctx, connectWindow)
	defer cancel()
	var last error
	if err := d.until(wait, func() (bool, error) {
		conn, last = pgx.ConnectConfig(wait, cfg)
		return last == nil, nil
	}, func() string { return fmt.Sprintf("connect to the restored database: %v", last) }); err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return verify(ctx, conn, d.Config.Checks, reference, r)
}

// verify runs every check, so one failure does not hide the next.
func verify(ctx context.Context, conn *pgx.Conn, checks Checks, reference time.Time, r *Report) error {
	failed := 0
	add := func(check string, ok bool, format string, a ...any) {
		if !ok {
			failed++
		}
		r.Checks = append(r.Checks, CheckResult{Check: check, OK: ok, Detail: fmt.Sprintf(format, a...)})
	}

	if m := checks.SchemaMigrations; m != nil {
		var version int64
		var dirty bool
		table, err := identifier(m.Table)
		if err == nil {
			err = conn.QueryRow(ctx, "SELECT version, dirty FROM "+table+" LIMIT 1").Scan(&version, &dirty)
		}
		switch {
		case err != nil:
			add("schema_migrations", false, "%v", err)
		default:
			r.SchemaVersion = &version
			add("schema_migrations", !dirty && version >= m.MinVersion, "version %d, dirty %t, at least %d wanted", version, dirty, m.MinVersion)
		}
	}
	for _, rc := range checks.Rows {
		var n int64
		table, err := identifier(rc.Table)
		if err == nil {
			err = conn.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
		}
		if err != nil {
			add("rows "+rc.Table, false, "%v", err)
			continue
		}
		add("rows "+rc.Table, n >= rc.Min, "%d rows, at least %d wanted", n, rc.Min)
	}
	var newest time.Time
	for _, f := range checks.Freshness {
		name := "freshness " + f.Table + "." + f.Column
		var at *time.Time
		table, err := identifier(f.Table)
		if err == nil {
			err = conn.QueryRow(ctx, "SELECT max("+pgx.Identifier{f.Column}.Sanitize()+") FROM "+table).Scan(&at)
		}
		switch {
		case err != nil:
			add(name, false, "%v", err)
		case at == nil:
			add(name, false, "no rows")
		default:
			if at.After(newest) {
				newest = *at
			}
			age := reference.Sub(*at)
			add(name, age <= f.maxAge, "newest row is %s old, at most %s wanted", age.Round(time.Second), f.maxAge)
		}
	}
	if !newest.IsZero() {
		newest = newest.UTC()
		r.RecoveredTo = &newest
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d checks failed", failed, len(r.Checks))
	}
	return nil
}

// identifier quotes "table" or "schema.table" for a statement.
func identifier(name string) (string, error) {
	parts := strings.Split(name, ".")
	if len(parts) > 2 {
		return "", fmt.Errorf("table %q must be table or schema.table", name)
	}
	for _, p := range parts {
		if p == "" {
			return "", fmt.Errorf("table %q must be table or schema.table", name)
		}
	}
	return pgx.Identifier(parts).Sanitize(), nil
}
