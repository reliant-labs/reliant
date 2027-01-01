//go:build !windows

package pgtest

import (
	"database/sql"
	"testing"
)

// NewFromTemplate heals a shared server that has gone, as New does: whether it stopped
// before the template was looked up or after, the caller gets its clone from the server
// that replaced it, the template built again there.
func TestNewFromTemplate_SucceedsAfterTheSharedServerStopped(t *testing.T) {
	if testing.Short() {
		t.Skip("boots three embedded postgres servers; runs in task test")
	}
	privatePool(t)
	Shutdown()
	t.Cleanup(Shutdown)

	clone := func(key string) {
		t.Helper()
		db, _, cleanup, err := NewFromTemplate(key, func(db *sql.DB, _ string) error {
			_, err := db.Exec("CREATE TABLE built (id int)")
			return err
		})
		if err != nil {
			t.Fatalf("NewFromTemplate(%s): %v", key, err)
		}
		defer cleanup()
		if _, err := db.Exec("SELECT id FROM built"); err != nil {
			t.Errorf("NewFromTemplate(%s): the clone lacks what the build made: %v", key, err)
		}
	}
	stop := func() uint32 {
		t.Helper()
		st := readPoolState()
		if st.Port == 0 || !stopSharedByPort(st.Port) {
			t.Fatalf("stop the shared server on %d", st.Port)
		}
		return st.Port
	}
	clone("heal_a")
	for _, key := range []string{
		"heal_b", // not looked up yet: the template's own step meets the stopped server
		"heal_b", // known to this process: the clone's CREATE DATABASE does
	} {
		stopped := stop()
		clone(key)
		if now := readPoolState(); now.Port == stopped {
			t.Errorf("the pool still records the stopped server on %d", stopped)
		}
	}
}
