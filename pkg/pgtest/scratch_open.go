package pgtest

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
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
// fresh server fixes (brokenServerError, lostServerError) is healed
// (healShared) and the scratch database made again on the server that then
// answers, as often as healBudget allows. Once was not enough: a server stuck
// shutting down answered the one retry's connect with 57P03 again
// (control-plane#5542), so healShared now waits until the server answers or is
// proven unusable and replaced, and the attempts go on until healPatience.

// scratchOpener makes a scratch database on the shared server and connects to
// it. Its steps are fields so a test can fail one without a server.
type scratchOpener struct {
	// connect opens a handle on dsn and waits for the database to answer.
	connect func(dsn string) (*sql.DB, error)
	// heal heals the shared server before another attempt (healShared),
	// returning nil when one is worth making.
	heal func(deadline time.Time) error
	// patience bounds the attempts (healBudget); 0 is healPatience.
	patience time.Duration
}

var sharedScratch = scratchOpener{connect: connectScratch, heal: healShared}

// open creates a database under a fresh scratch name with create, which
// returns the server it made it on, and connects to it. A connect the server
// fails for a reason a fresh server fixes drops the database, heals the
// server and makes a new database on the one that then answers, until the
// budget runs out; the error then names the server's last answer and why the
// attempts stopped. Any other failure, a create's included, is returned as it
// is.
func (o scratchOpener) open(create func(name string) (*server, error)) (*server, string, *sql.DB, error) {
	patience := o.patience
	if patience == 0 {
		patience = healPatience
	}
	budget := newHealBudget(patience)
	for {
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
		if !(brokenServerError(err) || lostServerError(err)) {
			return nil, "", nil, fmt.Errorf("pgtest: ping %s: %w", name, err)
		}
		if herr := budget.heal(o.heal); herr != nil {
			if errors.Is(herr, errNotHealable) {
				return nil, "", nil, fmt.Errorf("pgtest: ping %s: %w", name, err)
			}
			return nil, "", nil, fmt.Errorf("pgtest: ping %s: %w (%w)", name, err, herr)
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
