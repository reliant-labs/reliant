package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/storage"
)

// fakeMachine is a static site whose dependencies are installed, on a machine
// whose disk and TMPDIR report the readings the test chooses. Every other path
// (the per-user caches) reads as the disk.
type fakeMachine struct{ project, tmp string }

func newFakeMachine(t *testing.T, disk, tmp storage.Disk) fakeMachine {
	t.Helper()
	m := fakeMachine{project: t.TempDir(), tmp: t.TempDir()}
	for name, body := range map[string]string{
		"package.json":                    `{"name":"site","scripts":{"build":"vite build"}}`,
		"node_modules/.package-lock.json": `{}`,
		"dist/index.html":                 "<h1>hello</h1>",
	} {
		path := filepath.Join(m.project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FORGE_STORAGE_POLICY", filepath.Join(t.TempDir(), "storage.json"))
	t.Setenv(storage.ReserveOverrideEnv, "")
	t.Setenv(storageLaneEnv, "")
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} { // os.TempDir, per platform
		t.Setenv(name, m.tmp)
	}
	t.Setenv("GOTMPDIR", "")
	pinCI(t, false)
	t.Cleanup(storage.SetDiskSpaceForTest(func(path string) (storage.Disk, error) {
		if path == m.tmp || strings.HasPrefix(path, m.tmp+string(filepath.Separator)) {
			return tmp, nil
		}
		return disk, nil
	}))
	return m
}

func ext4(free uint64) storage.Disk {
	return storage.Disk{Available: free, Capacity: 500 * storage.GiB, FSType: "ext4"}
}

func tmpfs(free, size uint64) storage.Disk {
	return storage.Disk{Available: free, Capacity: size, FSType: "tmpfs"}
}

const mib = uint64(1) << 20

// A static site whose build writes a few MiB was refused with 3 GiB free
// (a fixed 5 GiB floor). It goes ahead, and says the disk is low.
func TestStaticSiteBuildGoesAheadWhenItFits(t *testing.T) {
	m := newFakeMachine(t, ext4(3*storage.GiB), ext4(3*storage.GiB))
	var warn bytes.Buffer
	if err := checkBuildStorageLane(m.project, &warn, laneLight); err != nil {
		t.Fatalf("a site that fits was refused: %v", err)
	}
	if !strings.Contains(warn.String(), "3.0 GiB free") || !strings.Contains(warn.String(), "building anyway") {
		t.Errorf("a low disk was not warned about: %q", warn.String())
	}
}

// An agent sandbox's /tmp is a small in-memory filesystem. It is judged by
// what the build writes to it, not by a disk reserve it can never meet.
func TestStaticSiteBuildAcceptsASmallTmpfsThatHoldsItsStagingTree(t *testing.T) {
	m := newFakeMachine(t, ext4(200*storage.GiB), tmpfs(100*mib, 256*mib))
	var warn bytes.Buffer
	if err := checkBuildStorageLane(m.project, &warn, laneLight); err != nil {
		t.Fatalf("a tmpfs with room for the site was refused: %v", err)
	}
	if warn.Len() != 0 {
		t.Errorf("a roomy-enough tmpfs warned: %q", warn.String())
	}
}

// With no room at all the build is still refused, and the refusal names the
// path, the free space, the need and the setting that gets past it.
func TestStaticSiteBuildIsRefusedOnlyWhenItWouldNotFit(t *testing.T) {
	m := newFakeMachine(t, ext4(200*storage.GiB), tmpfs(mib, 256*mib))
	err := checkBuildStorageLane(m.project, &bytes.Buffer{}, laneLight)
	if err == nil {
		t.Fatal("a build with 1 MiB of scratch was admitted")
	}
	for _, want := range []string{m.tmp, "1 MiB free", "needs about", "MiB there", storage.ReserveOverrideEnv + "=0", storage.TempDirEnv} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}
	t.Setenv(storage.ReserveOverrideEnv, "0")
	if err := checkBuildStorageLane(m.project, &bytes.Buffer{}, laneLight); err != nil {
		t.Errorf("%s=0 did not get past the refusal: %v", storage.ReserveOverrideEnv, err)
	}
}

// Two people set the reserve to 0 to get past it, and that was refused too.
func TestAnExplicitZeroTurnsTheReserveOff(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, m fakeMachine) []string{
		"env": func(t *testing.T, _ fakeMachine) []string {
			t.Setenv(storage.ReserveOverrideEnv, "0")
			return nil
		},
		"flag": func(*testing.T, fakeMachine) []string { return []string{"--reserve", "0"} },
		"policy": func(t *testing.T, _ fakeMachine) []string {
			if err := os.WriteFile(os.Getenv("FORGE_STORAGE_POLICY"), []byte(`{"host_reserve_gib":0}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newFakeMachine(t, ext4(storage.GiB), ext4(storage.GiB))
			args := set(t, m)
			cmd := newStorageCmd()
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(append([]string{"check", m.project}, args...))
			if err := cmd.Execute(); err != nil {
				t.Fatalf("an image build with the reserve off was refused: %v", err)
			}
		})
	}
}

// Fedora and many sandboxes mount /tmp in memory, at half the RAM: smaller
// than the 20 GiB reserve however empty, so no image could ever be built.
// The disk the build fills is still held to the reserve.
func TestImageBuildDoesNotHoldMemoryScratchToTheDiskReserve(t *testing.T) {
	m := newFakeMachine(t, ext4(200*storage.GiB), tmpfs(8*storage.GiB, 8*storage.GiB))
	if err := checkBuildStorageLane(m.project, &bytes.Buffer{}, laneHeavy); err != nil {
		t.Fatalf("an empty 8 GiB tmpfs /tmp refused an image build: %v", err)
	}
}

func TestImageBuildIsStillRefusedBelowTheReserve(t *testing.T) {
	for name, tc := range map[string]struct{ disk, tmp storage.Disk }{
		"disk":            {ext4(10 * storage.GiB), ext4(200 * storage.GiB)},
		"disk-backed tmp": {ext4(200 * storage.GiB), ext4(10 * storage.GiB)},
		"full tmpfs":      {ext4(200 * storage.GiB), tmpfs(100*mib, 8*storage.GiB)},
	} {
		t.Run(name, func(t *testing.T) {
			m := newFakeMachine(t, tc.disk, tc.tmp)
			var short *storage.ReserveError
			err := checkBuildStorageLane(m.project, &bytes.Buffer{}, laneHeavy)
			if !errors.As(err, &short) {
				t.Fatalf("image build = %v, want the reserve refusal", err)
			}
			if !strings.Contains(err.Error(), storage.ReserveOverrideEnv+"=0") {
				t.Errorf("refusal %q does not name the setting that gets past it", err)
			}
		})
	}
}

// The estimate follows the project: a big built site needs room for it twice
// over (the output, and the staging tree), and missing dependencies add an
// install.
func TestStaticSiteNeedFollowsTheProject(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site := siteBuild{dir: dir, publicDir: "dist"}
	write("package.json", 2)
	empty, _ := site.outputBytes()
	// Before the first build the assets copied through are what there is to
	// measure; after it, the output.
	write("public/hero.png", 3000)
	if got, built := site.outputBytes(); got != empty+3000 || built {
		t.Errorf("unbuilt output = %d, want the public assets (%d)", got, empty+3000)
	}
	write("dist/video.mp4", 5000)
	if got, built := site.outputBytes(); got != empty+5000 || !built {
		t.Errorf("built output = %d, want the output (%d)", got, empty+5000)
	}
	// The next build replaces that output: only the staging tree needs it all.
	needs := map[string]uint64{}
	for _, n := range siteNeeds([]siteBuild{site}) {
		needs[n.Path] += n.Bytes
	}
	if needs[dir] != empty || needs[os.TempDir()] != empty+5000 {
		t.Errorf("needs = %v, want %d in the project and %d staged", needs, empty, empty+5000)
	}
	if site.needsInstall() {
		t.Error("a site that declares no dependencies needs an install")
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"devDependencies":{"vite":"^6"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !site.needsInstall() {
		t.Error("declared dependencies and no node_modules need an install")
	}
	write("node_modules/vite/index.js", 10)
	if site.needsInstall() {
		t.Error("an installed site needs an install")
	}
}

// `env up` of a static site builds no host binary, so it is not held to the
// host lane's floor; a Go project's still is.
func TestEnvUpOfAStaticSiteIsAdmittedByWhatItWrites(t *testing.T) {
	m := newFakeMachine(t, ext4(3*storage.GiB), ext4(3*storage.GiB))
	// TestMain stubs the host check; this test is about which one runs.
	old := checkHostBuildStorageFn
	checkHostBuildStorageFn = func(project string) error {
		return checkBuildStorageLane(project, &bytes.Buffer{}, laneHost)
	}
	t.Cleanup(func() { checkHostBuildStorageFn = old })
	if err := checkEnvUpStorage(m.project); err != nil {
		t.Fatalf("env up of a static site with 3 GiB free: %v", err)
	}
	if err := os.WriteFile(filepath.Join(m.project, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEnvUpStorage(m.project); err == nil {
		t.Error("a Go host build with 3 GiB free was admitted")
	}
}

// A rendered env's frontends are what a light build writes, resolved against
// the project.
func TestSiteBuildsReadTheRenderedFrontends(t *testing.T) {
	got := siteBuilds("/p", &KCLEntities{Frontends: []FrontendEntity{{Name: "web", Path: "frontends/web", PublicDir: "out"}}})
	if len(got) != 1 || got[0].dir != filepath.Join("/p", "frontends/web") || got[0].publicDir != "out" {
		t.Errorf("siteBuilds = %+v", got)
	}
}
