package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoveStaleTemp_TakesOnlyAnOldTempFile(t *testing.T) {
	dir := t.TempDir()
	// A fixed instant: the ages below are set against it, so the test never
	// reads the wall clock.
	now := time.Date(2026, time.March, 4, 12, 0, 0, 0, time.UTC)
	write := func(name string, age time.Duration) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := write(tempPrefix+"abc", 2*StaleTempAge)
	live := write(tempPrefix+"def", StaleTempAge/2)
	source := write("store_gen.go", 2*StaleTempAge)
	if err := os.Mkdir(filepath.Join(dir, tempPrefix+"dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	backdate := now.Add(-2 * StaleTempAge)
	if err := os.Chtimes(filepath.Join(dir, tempPrefix+"dir"), backdate, backdate); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path string
		want bool
	}{
		{stale, true},
		{live, false},   // a write in flight: its writer renames or removes it
		{source, false}, // not a temp file
		{filepath.Join(dir, tempPrefix+"dir"), false},
		{filepath.Join(dir, tempPrefix+"gone"), false},
	} {
		got, err := RemoveStaleTemp(tc.path, StaleTempAge, now)
		if err != nil {
			t.Fatalf("RemoveStaleTemp(%s): %v", filepath.Base(tc.path), err)
		}
		if got != tc.want {
			t.Errorf("RemoveStaleTemp(%s) = %v, want %v", filepath.Base(tc.path), got, tc.want)
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the stale temp file is still there (%v)", err)
	}
	for _, p := range []string{live, source} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}
}

func TestIsTempName(t *testing.T) {
	for name, want := range map[string]bool{
		tempPrefix + "iobui6kq4n9n": true,
		tempPrefix:                  false,
		"store_gen.go":              false,
		"x" + tempPrefix + "abc":    false,
	} {
		if got := IsTempName(name); got != want {
			t.Errorf("IsTempName(%q) = %v, want %v", name, got, want)
		}
	}
}
