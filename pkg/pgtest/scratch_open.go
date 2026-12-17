package pgtest

import (
	"database/sql"
	"fmt"
)

// A scratch database can be created on the shared server and then fail its
// first connection: the server began shutting down in between, and refuses
// every new connection with 57P03 "the database system is shutting down"
// until it is gone, taking the new database with it. The ping used to retry
// that answer for 15s and then fail the caller, although createOnShared heals
// the same failure of the CREATE DATABASE itself. reliant's main went red on
// it twice on 2026-12-16 (control-plane#5222 and #5252, a `forge generate`
// shadow database on the loaded gate host), and its integration tests before
// that (`test database (template reliant_…): pgtest: ping …: 57P03`).
//
// So the connect is healed like the create: a server failing it for a reason a
// fresh server fixes (brokenServerError, lostServerError) has its binding
// healed (healShared) and the scratch database made again, ONCE, on the
// re-attached server.

// scratchOpener makes a scratch database on the shared server and connects to
// it. Its steps are fields so a test can fail one without a server.
type scratchOpener struct {
	// connect opens a handle on dsn and waits for the database to answer.
	connect func(dsn string) (*sql.DB, error)
	// heal drops a broken binding so the next boot re-attaches (healShared),
	// reporting whether a retry is worth making.
	heal func() bool
}

var sharedScratch = scratchOpener{connect: connectScratch, heal: healShared}

// open creates a database under a fresh scratch name with create, which
// returns the server it made it on, and connects to it. A connect the server
// fails for a reason a fresh server fixes drops the database, heals the
// binding and makes a new database on the re-attached server, once; any other
// failure, a create's included, is returned as it is.
func (o scratchOpener) open(create func(name string) (*server, error)) (*server, string, *sql.DB, error) {
	for attempt := 0; ; attempt++ {
		name := scratchName(scratchTestPrefix)
		s, err := create(name)
		if err != nil {
			return nil, "", nil, err
		}
		db, err := o.connect(replaceDBName(s.baseURL, name))
		if err == nil {
			return s, name, db, nil
		}
		if s.baseDB != nil {
			_, _ = s.baseDB.Exec("DROP DATABASE IF EXISTS " + name)
		}
		if attempt > 0 || !(brokenServerError(err) || lostServerError(err)) || !o.heal() {
			return nil, "", nil, fmt.Errorf("pgtest: ping %s: %w", name, err)
		}
	}
}

// connectScratch opens a handle on the scratch database at dsn and pings it
// until it answers. A server that answers that it cannot serve it
// (brokenServerError) is not pinged again: the database was just created on
// it, so the server is shutting down or recovering from a crash, and deciding
// which, and waiting for a recovery, is healShared's under the pool lock.
func connectScratch(dsn string) (*sql.DB, error) {
	db, err := open(dsn)
	if err != nil {
		return nil, err
	}
	if err := pingUntil(db, brokenServerError); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
