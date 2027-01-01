package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckNeedsGroupsFilesystems(t *testing.T) {
	const mib = uint64(1 << 20)
	for _, sameFilesystem := range []bool{true, false} {
		name := "separate filesystems"
		if sameFilesystem {
			name = "shared filesystem"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			frontend := filepath.Join(root, "frontend")
			cache := filepath.Join(root, "cache")
			for _, path := range []string{frontend, cache} {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(SetDiskSpaceForTest(func(path string) (Disk, error) {
				id := "frontend-volume"
				if path == cache && !sameFilesystem {
					id = "cache-volume"
				}
				return Disk{Available: 100 * mib, Capacity: GiB, FilesystemID: id}, nil
			}))
			// Include a repeated path and a destination not created yet.
			disks, err := CheckNeeds([]Need{
				{Path: frontend, Bytes: 40 * mib},
				{Path: frontend, Bytes: 40 * mib},
				{Path: filepath.Join(cache, "new"), Bytes: 80 * mib},
			})
			if len(disks) != 2 || disks[1].Measured != cache {
				t.Fatalf("measurements = %+v", disks)
			}
			if !sameFilesystem {
				if err != nil {
					t.Fatalf("independent volumes should fit: %v", err)
				}
				return
			}
			var short *ReserveError
			if !errors.As(err, &short) || short.Path != frontend || short.NeedBytes != 160*mib || short.Available != 100*mib {
				t.Fatalf("shared volume refusal = %v, want first destination and combined 160 MiB", err)
			}
		})
	}
}

func TestDiskSpaceIdentifiesSharedFilesystem(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := DiskSpace(root)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DiskSpace(child)
	if err != nil {
		t.Fatal(err)
	}
	if a.FilesystemID == "" || a.FilesystemID != b.FilesystemID {
		t.Fatalf("parent and child filesystem identities = %q, %q", a.FilesystemID, b.FilesystemID)
	}
}
