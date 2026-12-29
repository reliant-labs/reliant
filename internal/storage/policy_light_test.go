package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A host build (one binary for a process forge env up runs, and air's rebuild
// of it) is admitted under HostBuildReserveGiB, never above the policy's own
// reserve: a 60 GiB machine reserve refused a ~30 MB rebuild with 39 GiB free
// (Ranger friction #1).
func TestHostBuildCapsTheHostReserve(t *testing.T) {
	p := DefaultPolicy()
	p.HostReserveGiB = 60
	if got := p.HostBuild().HostReserveGiB; got != HostBuildReserveGiB {
		t.Errorf("host reserve = %d, want %d", got, HostBuildReserveGiB)
	}
	if p.HostReserveGiB != 60 {
		t.Errorf("HostBuild mutated the policy")
	}
	p.HostReserveGiB = 3
	if got := p.HostBuild().HostReserveGiB; got != 3 {
		t.Errorf("host reserve = %d, want the smaller policy reserve 3", got)
	}
}

func TestReserveOverride(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == ReserveOverrideEnv {
				return v
			}
			return ""
		}
	}
	if n, ok, err := ReserveOverride(env("")); n != 0 || ok || err != nil {
		t.Errorf("unset = %d %v %v, want no override", n, ok, err)
	}
	if n, ok, err := ReserveOverride(env(" 12 ")); n != 12 || !ok || err != nil {
		t.Errorf("12 = %d %v %v, want 12", n, ok, err)
	}
	if n, ok, err := ReserveOverride(env("0")); n != 0 || !ok || err != nil {
		t.Errorf("0 = %d %v %v, want the check turned off", n, ok, err)
	}
	for _, bad := range []string{"-1", "ten", "1.5", "10GiB"} {
		if _, _, err := ReserveOverride(env(bad)); err == nil || !strings.Contains(err.Error(), ReserveOverrideEnv) {
			t.Errorf("%q = %v, want an error naming %s", bad, err, ReserveOverrideEnv)
		}
	}
}

// The refusal names the per-run way out, not only the machine-wide cleanup.
func TestReserveErrorNamesTheOverride(t *testing.T) {
	msg := (&ReserveError{Path: "/x", Available: 39 * GiB, ReserveGiB: 60}).Error()
	for _, want := range []string{"39.0 GiB free", "60 GiB reserve", "forge storage gc --apply", ReserveOverrideEnv} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}

// An explicit 0 in the machine policy turns the check off, and survives a
// load: an absent key keeps the default.
func TestPolicyReserveOfZeroIsValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.json")
	if err := os.WriteFile(path, []byte(`{"host_reserve_gib":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path)
	if err != nil || p.HostReserveGiB != 0 {
		t.Fatalf("Load = reserve %d, %v; want 0", p.HostReserveGiB, err)
	}
	if _, err := CheckSpace(p, t.TempDir()); err != nil {
		t.Errorf("a reserve of 0 refused: %v", err)
	}
}

// Turning the reserve off leaves the Go cache's nearly-full-disk trim line.
func TestReserveOfZeroKeepsTheCachePressureLine(t *testing.T) {
	p := DefaultPolicy()
	p.HostReserveGiB = 0
	if _, hard := (Runner{Policy: p}).goCachePressureLines(100 * GiB); hard != DefaultPolicy().HostReserveGiB*GiB {
		t.Errorf("hard pressure line = %d, want the default reserve", hard)
	}
}
