//go:build !windows

package pgtest

import (
	"net/url"
	"os"
	"testing"
)

// Each server has a password of its own: one server's opens no other, nor does
// the fixed one of an older forge. Only the pool's state file, this user's
// alone, says what it is.
func TestEmbeddedPasswordIsTheServersOwn(t *testing.T) {
	if testing.Short() {
		t.Skip("boots two embedded postgres servers; runs in task test")
	}
	privatePool(t)
	_, pooled, _ := sharedPostmaster(t)
	other, port, ep, claim, err := bootEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	claim.release()
	retainEmbedded(ep)
	t.Cleanup(func() { stopSharedByPort(port) })

	passwordOf := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		pass, _ := u.User.Password()
		return pass
	}
	for _, pass := range []string{passwordOf(other), "forge", ""} {
		u, err := url.Parse(pooled)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword(u.User.Username(), pass)
		db, err := open(u.String())
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Ping(); err == nil {
			t.Errorf("the shared server accepts a password that is not its own (%d characters)", len(pass))
		}
		_ = db.Close()
	}

	// What another process of the pool connects with.
	db, err := openBase(readPoolState().URL)
	if err != nil {
		t.Fatalf("connect with the recorded URL: %v", err)
	}
	_ = db.Close()

	// A file an older forge, or a killed process, left with wider permissions.
	if err := os.WriteFile(poolStatePath()+".tmp", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writePoolState(readPoolState()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(poolStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("the pool state file has mode %v, want 0600", st.Mode().Perm())
	}
}
