package storage

import (
	"errors"
	"testing"
)

func TestDiskSpacePreservesSpaceWithoutVolumeGUID(t *testing.T) {
	path := t.TempDir()
	called := false
	d, err := diskSpaceWindows(path, func(_, _ *uint16, _ uint32) error {
		called = true
		return errors.New("volume GUID unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("volume GUID lookup was not attempted")
	}
	if d.Path != path || d.Capacity == 0 || d.Available == 0 {
		t.Fatalf("successful space reading lost: %+v", d)
	}
	if d.FilesystemID != "" {
		t.Fatalf("expected explicit unknown identity for a local volume without a GUID, got %q", d.FilesystemID)
	}
}

func TestNetworkVolumeIdentity(t *testing.T) {
	for _, path := range []string{
		`\\server\share\project`,
		`\\SERVER\SHARE\cache`,
		`\\?\UNC\server\share\project`,
	} {
		if got := networkVolumeIdentity(path); got != `unc:\\server\share` {
			t.Errorf("networkVolumeIdentity(%q) = %q", path, got)
		}
	}
	for _, path := range []string{`C:\project`, `\\?\C:\project`, `\\?\Volume{abc}\project`} {
		if got := networkVolumeIdentity(path); got != "" {
			t.Errorf("local path %q has network identity %q", path, got)
		}
	}
}
