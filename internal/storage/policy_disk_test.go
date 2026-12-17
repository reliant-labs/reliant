package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDisks answers every statfs from readings, keyed by the directory read;
// a directory with no reading is healthy.
func fakeDisks(t *testing.T, readings map[string]Disk, errs map[string]error) *[]string {
	t.Helper()
	var read []string
	prev := diskSpaceFn
	diskSpaceFn = func(path string) (Disk, error) {
		read = append(read, path)
		if err := errs[path]; err != nil {
			return Disk{}, err
		}
		if d, ok := readings[path]; ok {
			d.Path = path
			return d, nil
		}
		return Disk{Path: path, Available: 500 * GiB, Capacity: 900 * GiB, FSType: "ext4"}, nil
	}
	t.Cleanup(func() { diskSpaceFn = prev })
	return &read
}

// userDirs points every per-user write location into a temp dir and creates
// them, so CheckSpace measures exactly these and not the host's.
func userDirs(t *testing.T) (home, cache, modcache string) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("GOPATH", filepath.Join(home, "go"))
	t.Setenv("GOMODCACHE", "")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	modcache = filepath.Join(home, "go", "pkg", "mod")
	for _, dir := range []string{cache, modcache} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home, cache, modcache
}

func reserveTestPolicy() Policy {
	p := DefaultPolicy()
	p.HostReserveGiB = 10
	return p
}

// obs 68c8a14e: a Reliant credentials:none shell masks the home directory
// with a 32 MiB tmpfs and binds the real directories back beneath it. The
// check measured the home directory itself and refused `forge env up` with
// "0.0 GiB free" beside 224 GiB on the disk it writes. The home directory is
// not where a build writes; the caches under it are.
func TestCheckSpaceMeasuresTheCachesABuildWritesNotTheHomeDirectory(t *testing.T) {
	home, cache, modcache := userDirs(t)
	project := t.TempDir()
	read := fakeDisks(t, map[string]Disk{home: {Available: 32 << 20, Capacity: 32 << 20, FSType: "tmpfs"}}, nil)

	disks, err := CheckSpace(reserveTestPolicy(), project)
	if err != nil {
		t.Fatalf("a masked home directory refused the run: %v", err)
	}
	for _, dir := range *read {
		if dir == home {
			t.Errorf("the home directory itself was measured: %v", *read)
		}
	}
	measured := map[string]bool{}
	for _, d := range disks {
		measured[d.Path] = true
	}
	for _, want := range []string{project, cache, modcache} {
		if !measured[want] {
			t.Errorf("%s was not measured: %+v", want, disks)
		}
	}
}

// A GOMODCACHE in the environment replaces the default module cache: the
// build measures that one (CheckBuildSpace), not ~/go/pkg/mod.
func TestCheckSpaceSkipsTheDefaultModuleCacheWhenGOMODCACHENamesOne(t *testing.T) {
	_, _, modcache := userDirs(t)
	t.Setenv("GOMODCACHE", t.TempDir())
	fakeDisks(t, nil, nil)
	disks, err := CheckSpace(reserveTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range disks {
		if d.Path == modcache {
			t.Errorf("default module cache measured although GOMODCACHE is set: %+v", disks)
		}
	}
}

// No reading is not a full disk: a statfs error and a zero-size filesystem
// are reported as unreadable and the run continues.
func TestCheckSpaceReportsAnUnreadableDiskInsteadOfRefusing(t *testing.T) {
	userDirs(t)
	zero, broken := t.TempDir(), t.TempDir()
	fakeDisks(t,
		map[string]Disk{zero: {Available: 0, Capacity: 0}},
		map[string]error{broken: errors.New("permission denied")})

	disks, err := CheckSpace(reserveTestPolicy(), zero, broken)
	if err != nil {
		t.Fatalf("an unreadable disk refused the run: %v", err)
	}
	got := map[string]Disk{}
	for _, d := range disks {
		got[d.Path] = d
	}
	if d := got[zero]; !strings.Contains(d.Unreadable, "zero-size") {
		t.Errorf("zero-size filesystem = %+v, want it unreadable", d)
	}
	if d := got[broken]; !strings.Contains(d.Unreadable, "permission denied") || d.Available != 0 {
		t.Errorf("statfs error = %+v, want it unreadable with the cause", d)
	}
}

// A real reading below the reserve still refuses, and the message names the
// path, how big the filesystem is and what it is, so a tiny mount is not
// mistaken for a full disk.
func TestCheckSpaceStillRefusesAMeasuredShortfall(t *testing.T) {
	userDirs(t)
	project := t.TempDir()
	output := filepath.Join(project, "not", "yet", "built")
	fakeDisks(t, map[string]Disk{project: {Available: 3 * GiB, Capacity: 50 * GiB, FSType: "ext4"}}, nil)

	_, err := CheckSpace(reserveTestPolicy(), output)
	var short *ReserveError
	if !errors.As(err, &short) {
		t.Fatalf("a 3 GiB disk under a 10 GiB reserve = %v, want a *ReserveError", err)
	}
	if short.Path != output || short.Measured != project || short.Capacity != 50*GiB || short.FSType != "ext4" {
		t.Errorf("shortfall = %+v", short)
	}
	for _, want := range []string{output, "3.0 GiB free of a 50.0 GiB ext4 filesystem", "measured at " + project, "10 GiB reserve"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
}

// A healthy disk is admitted and its reading returned.
func TestCheckSpaceAdmitsAHealthyDisk(t *testing.T) {
	userDirs(t)
	project := t.TempDir()
	fakeDisks(t, nil, nil)
	disks, err := CheckSpace(reserveTestPolicy(), project)
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) == 0 || disks[0].Path != project || disks[0].Available != 500*GiB || disks[0].Unreadable != "" {
		t.Errorf("disks = %+v", disks)
	}
}

// Below one GiB the size is shown in MiB: "0.0 GiB free" hid that the
// filesystem was a 32 MiB mount.
func TestReserveErrorShowsASmallFilesystemInMiB(t *testing.T) {
	msg := (&ReserveError{Path: "/home/u", Available: 32 << 20, Capacity: 32 << 20, FSType: "tmpfs", ReserveGiB: 10}).Error()
	if !strings.Contains(msg, "host disk /home/u has 32 MiB free of a 32 MiB tmpfs filesystem") {
		t.Errorf("message %q", msg)
	}
}
