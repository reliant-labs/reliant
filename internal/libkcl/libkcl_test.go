package libkcl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"kcl-lang.io/lib/go/install"
	lib "kcl-lang.io/lib/go/lib"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/toolfetch"
	"github.com/reliant-labs/forge/pkg/testkit"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// The pins are the library the pinned kcl-lang.io/lib module embeds: a
// kcl-lang.io/lib bump that forgets toolfetch.LibKCL fails here, on every
// platform CI runs, with no network. This test binary is built without
// no_libembed, so lib.CliLib is this platform's embedded library.
func TestPinsAreTheModulesLibrary(t *testing.T) {
	t.Parallel()
	if toolfetch.LibKCL.Version != install.KCL_VERSION {
		t.Fatalf("toolfetch.LibKCL pins KCL %s, but kcl-lang.io/lib is %s: re-derive the pins (see toolfetch.LibKCL)",
			toolfetch.LibKCL.Version, install.KCL_VERSION)
	}
	if len(lib.CliLib) == 0 {
		t.Skip("built with no_libembed: no embedded library to compare the pin with")
	}
	asset := toolfetch.LibKCL.Asset(runtime.GOOS, runtime.GOARCH)
	want, ok := toolfetch.LibKCL.BinaryChecksums[asset]
	if !ok {
		t.Fatalf("kcl-lang.io/lib embeds a library for %s/%s, but toolfetch.LibKCL pins no %s", runtime.GOOS, runtime.GOARCH, asset)
	}
	if got := sum(lib.CliLib); got != want {
		t.Errorf("the embedded %s/%s library is %s; toolfetch.LibKCL pins %s", runtime.GOOS, runtime.GOARCH, got, want)
	}
}

// Every platform's pin, not only this host's: each pinned library equals the
// file the module vendors for that platform. It reads the module from the
// module cache through `go list`, which Go's test cache cannot see, so it is
// a slow test.
func TestEveryPinIsTheModulesLibrary(t *testing.T) {
	testkit.Slow(t, "runs go list to find kcl-lang.io/lib in the module cache")
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "kcl-lang.io/lib").Output()
	if err != nil {
		t.Fatalf("go list kcl-lang.io/lib: %v", err)
	}
	dir := strings.TrimSpace(string(out))
	for _, p := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		goos, goarch := p[0], p[1]
		asset := toolfetch.LibKCL.Asset(goos, goarch)
		want, ok := toolfetch.LibKCL.BinaryChecksums[asset]
		if !ok {
			t.Errorf("%s/%s: no pin for %s", goos, goarch, asset)
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "go", "lib", goos+"-"+goarch, toolfetch.LibKCL.Binary(goos)))
		if err != nil {
			t.Errorf("%s/%s: %v", goos, goarch, err)
			continue
		}
		if got := sum(data); got != want {
			t.Errorf("%s/%s: the module's library is %s; toolfetch.LibKCL pins %s", goos, goarch, got, want)
		}
	}
}

const fakeLib = "\x7fELF a fake libkcl"

// fakeTool pins body as version's linux/amd64 library.
func fakeTool(version, body string) toolfetch.Tool {
	tool := toolfetch.Tool{Name: "libkcl", Version: version, Repo: "acme/kcl",
		AssetPattern: "kcl-lib-{version}-{goos}-{goarch}.{format}",
		Files:        map[string]string{"linux": "libkcl.so"},
		Checksums:    map[string]string{}, BinaryChecksums: map[string]string{}}
	asset := tool.Asset("linux", "amd64")
	tool.Checksums[asset] = sum([]byte("archive " + version))
	tool.BinaryChecksums[asset] = sum([]byte(body))
	return tool
}

// fakeProvider is a no_libembed provider for linux/amd64 whose pin is
// fakeLib at v9.9.9, with no environment, the root dir and a fetch that
// fails the test unless the case sets one.
func fakeProvider(t *testing.T, root string) *provider {
	t.Helper()
	return &provider{
		goos: "linux", goarch: "amd64", version: "v9.9.9", tool: fakeTool("v9.9.9", fakeLib),
		getenv: func(string) string { return "" },
		root:   func() (string, error) { return root, nil },
		fetch: func(context.Context, toolfetch.Tool) (string, error) {
			t.Error("fetched, but the library was available without a download")
			return "", errors.New("no fetch")
		},
		url:       func(toolfetch.Tool) string { return "https://example.test/kcl-lib-v9.9.9-linux-amd64.tar.gz" },
		readFile:  os.ReadFile,
		rename:    os.Rename,
		transient: atomicfile.Transient,
	}
}

// fetchesFrom makes p's fetch return a tool-cache file holding body.
func fetchesFrom(t *testing.T, p *provider, body string) *int {
	t.Helper()
	fetched := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), body)
	calls := 0
	p.fetch = func(context.Context, toolfetch.Tool) (string, error) { calls++; return fetched, nil }
	return &calls
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// assertEntry checks dir is the loader-ready entry for body at version: the
// verified library, and a kcl.version the loader will not reinstall over.
func assertEntry(t *testing.T, dir, version, body string) {
	t.Helper()
	if want := "libkcl@" + version + "-linux-amd64-" + sum([]byte(body))[:16]; filepath.Base(dir) != want {
		t.Errorf("entry %s, want %s", filepath.Base(dir), want)
	}
	if got := readFile(t, filepath.Join(dir, "libkcl.so")); got != body {
		t.Errorf("%s/libkcl.so = %q, want %q", dir, got, body)
	}
	if got := readFile(t, filepath.Join(dir, "kcl.version")); got != version+"-linux-amd64" {
		t.Errorf("%s/kcl.version = %q", dir, got)
	}
}

func TestProvide(t *testing.T) {
	t.Parallel()

	t.Run("downloads into the tool cache, then installs its own entry", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		p := fakeProvider(t, root)
		calls := fetchesFrom(t, p, fakeLib)
		data, src, dir, err := p.provide(context.Background())
		if err != nil || src != SourceCache || string(data) != fakeLib || *calls != 1 {
			t.Fatalf("provide = %q, %s, %v (fetches %d)", data, src, err, *calls)
		}
		if filepath.Dir(dir) != root {
			t.Errorf("entry %s is not under %s", dir, root)
		}
		assertEntry(t, dir, "v9.9.9", fakeLib)
	})

	t.Run("reuses this pin's entry without a download", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		p := fakeProvider(t, root)
		fetchesFrom(t, p, fakeLib)
		_, _, first, err := p.provide(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		again := fakeProvider(t, root)
		data, src, dir, err := again.provide(context.Background())
		if err != nil || src != SourceInstalled || string(data) != fakeLib || dir != first {
			t.Fatalf("provide = %q, %s, %s, %v; want the entry %s", data, src, dir, err, first)
		}
	})

	// The defect (forge bug 1412da5b): forges on two KCL releases took
	// turns overwriting one shared library, so either could load the
	// other's. Each pin now has its own entry, and neither ever touches the
	// other's, nor the loader's shared directory.
	t.Run("two pins side by side never clobber each other", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		sharedVersion := writeFile(t, filepath.Join(root, "kcl.version"), "v9.9.8-linux-amd64")
		sharedLib := writeFile(t, filepath.Join(root, "libkcl.so"), "an older forge's library")

		const oldLib = "\x7fELF the previous release's libkcl"
		newer := fakeProvider(t, root)
		fetchesFrom(t, newer, fakeLib)
		older := fakeProvider(t, root)
		older.version, older.tool = "v9.9.8", fakeTool("v9.9.8", oldLib)
		fetchesFrom(t, older, oldLib)

		var newDir, oldDir string
		for range 3 { // interleaved, the way two forges on one machine run
			_, _, d, err := newer.provide(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			newDir = d
			_, _, d, err = older.provide(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			oldDir = d
		}
		if newDir == oldDir {
			t.Fatalf("both pins share %s", newDir)
		}
		assertEntry(t, newDir, "v9.9.9", fakeLib)
		assertEntry(t, oldDir, "v9.9.8", oldLib)
		if readFile(t, sharedVersion) != "v9.9.8-linux-amd64" || readFile(t, sharedLib) != "an older forge's library" {
			t.Error("the loader's shared directory was touched: an older forge may be loading it")
		}
	})

	t.Run("reinstalls a corrupted entry from the tool cache", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		p := fakeProvider(t, root)
		fetchesFrom(t, p, fakeLib)
		_, _, dir, err := p.provide(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "libkcl.so"), "a corrupted library")
		writeFile(t, filepath.Join(dir, "kcl.version"), "v0.0.1-linux-amd64")

		p = fakeProvider(t, root)
		calls := fetchesFrom(t, p, fakeLib)
		data, src, again, err := p.provide(context.Background())
		if err != nil || src != SourceCache || string(data) != fakeLib || again != dir || *calls != 1 {
			t.Fatalf("provide = %q, %s, %s, %v (fetches %d)", data, src, again, err, *calls)
		}
		assertEntry(t, dir, "v9.9.9", fakeLib)
	})

	t.Run("refuses an entry it cannot repair", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		p := fakeProvider(t, root)
		fetchesFrom(t, p, fakeLib)
		dir := filepath.Join(root, p.entryName(sum([]byte(fakeLib))))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "libkcl.so"), "a foreign library")
		writeFile(t, filepath.Join(dir, "kcl.version"), "v9.9.9-linux-amd64")
		// Inject the failure rather than chmod: tests also run as root.
		p.rename = func(string, string) error { return os.ErrPermission }
		data, src, got, err := p.provide(context.Background())
		if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), dir) || data != nil || src != "" || got != "" {
			t.Fatalf("provide = %q, %s, %s, %v, want a refusal naming %s", data, src, got, err, dir)
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(leftovers) != 0 {
			t.Errorf("temp files left behind: %v", leftovers)
		}
	})

	t.Run("refuses a library that changes after it is placed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		p := fakeProvider(t, root)
		fetchesFrom(t, p, fakeLib)
		// A rename that lands other bytes: the final check must catch it.
		p.rename = func(oldpath, newpath string) error {
			if filepath.Base(newpath) == "libkcl.so" {
				writeFile(t, oldpath, "swapped")
			}
			return os.Rename(oldpath, newpath)
		}
		if _, _, _, err := p.provide(context.Background()); !errors.Is(err, errMismatch) || !strings.Contains(err.Error(), "refusing to load") {
			t.Fatalf("err = %v, want a refusal to load a mismatched library", err)
		}
	})

	t.Run("concurrent installs of one pin are safe", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		const n = 16
		var wg sync.WaitGroup
		dirs := make([]string, n)
		errs := make([]error, n)
		for i := range n {
			p := fakeProvider(t, root)
			fetchesFrom(t, p, fakeLib)
			wg.Add(1)
			go func() {
				defer wg.Done()
				var data []byte
				data, _, dirs[i], errs[i] = p.provide(context.Background())
				if errs[i] == nil && string(data) != fakeLib {
					errs[i] = errors.New("wrong bytes")
				}
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("install %d: %v", i, err)
			}
			if dirs[i] != dirs[0] {
				t.Fatalf("install %d used %s, want %s", i, dirs[i], dirs[0])
			}
		}
		assertEntry(t, dirs[0], "v9.9.9", fakeLib)
		if leftovers, _ := filepath.Glob(filepath.Join(dirs[0], ".*.tmp")); len(leftovers) != 0 {
			t.Errorf("temp files left behind: %v", leftovers)
		}
	})

	// What Windows does while another forge has the entry's files open, on
	// every platform: each rename, and each read of a file in place, is
	// refused once before it goes through.
	t.Run("waits out another process holding the entry's files", func(t *testing.T) {
		t.Parallel()
		busy := errors.New("the file is being used by another process")
		root := t.TempDir()
		p := fakeProvider(t, root)
		fetchesFrom(t, p, fakeLib)
		p.transient = func(err error) bool { return errors.Is(err, busy) }
		renames, reads := map[string]int{}, map[string]int{}
		p.rename = func(oldpath, newpath string) error {
			if renames[newpath]++; renames[newpath] == 1 {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: busy}
			}
			return os.Rename(oldpath, newpath)
		}
		p.readFile = func(path string) ([]byte, error) {
			data, err := os.ReadFile(path)
			if err != nil || !strings.HasPrefix(path, root) {
				return data, err
			}
			if reads[path]++; reads[path] == 1 {
				return nil, &os.PathError{Op: "open", Path: path, Err: busy}
			}
			return data, nil
		}
		_, src, dir, err := p.provide(context.Background())
		if err != nil || src != SourceCache {
			t.Fatalf("provide = %s, %v, want the install to outlast the refusals", src, err)
		}
		assertEntry(t, dir, "v9.9.9", fakeLib)
		if lib, version := renames[filepath.Join(dir, "libkcl.so")], renames[filepath.Join(dir, "kcl.version")]; lib != 2 || version != 2 {
			t.Errorf("renamed the library %d times and kcl.version %d times, want 2 each", lib, version)
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(leftovers) != 0 {
			t.Errorf("temp files left behind: %v", leftovers)
		}

		// The next forge finds the entry installed: a refused read of it is
		// no reason to fetch the library again.
		clear(reads)
		p.fetch = fakeProvider(t, root).fetch
		if _, src, _, err := p.provide(context.Background()); err != nil || src != SourceInstalled {
			t.Fatalf("second provide = %s, %v, want the installed entry", src, err)
		}
	})

	t.Run("FORGE_LIBKCL wins and is verified", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		good := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), fakeLib)
		p := fakeProvider(t, root)
		p.getenv = func(k string) string {
			if k == EnvPath {
				return good
			}
			return ""
		}
		data, src, dir, err := p.provide(context.Background())
		if err != nil || src != SourceEnv || string(data) != fakeLib {
			t.Fatalf("provide = %q, %s, %v", data, src, err)
		}
		assertEntry(t, dir, "v9.9.9", fakeLib)

		bad := writeFile(t, filepath.Join(t.TempDir(), "libkcl.so"), "another build")
		p.getenv = func(k string) string {
			if k == EnvPath {
				return bad
			}
			return ""
		}
		_, _, _, err = p.provide(context.Background())
		if !errors.Is(err, errMismatch) || !strings.Contains(err.Error(), EnvPath+"="+bad) || !strings.Contains(err.Error(), "https://example.test/") {
			t.Fatalf("err = %v, want a mismatch naming %s and where the right file is", err, EnvPath)
		}
	})

	t.Run("an embedded library gets an entry keyed by its own bytes", func(t *testing.T) {
		t.Parallel()
		const embedded = "\x7fELF an embedded libkcl"
		p := fakeProvider(t, t.TempDir())
		p.embedded = []byte(embedded)
		p.tool = toolfetch.Tool{} // no pin needed: the bytes are forge's own
		data, src, dir, err := p.provide(context.Background())
		if err != nil || src != SourceEmbedded || string(data) != embedded {
			t.Fatalf("provide = %q, %s, %v", data, src, err)
		}
		assertEntry(t, dir, "v9.9.9", embedded)
	})

	t.Run("an unresolvable root names KCL_LIB_HOME", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, "")
		p.root = func() (string, error) { return "", errors.New("$HOME is not defined") }
		if _, _, _, err := p.provide(context.Background()); err == nil || !strings.Contains(err.Error(), "KCL_LIB_HOME") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a failed download names every fix", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		p.fetch = func(context.Context, toolfetch.Tool) (string, error) {
			return "", errors.New("dial tcp: no route to host")
		}
		_, _, _, err := p.provide(context.Background())
		for _, want := range []string{"no route to host", "FORGE_TOOLS_MIRROR", "forge tools install libkcl", EnvPath, "https://example.test/"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want it to name %q", err, want)
			}
		}
	})

	t.Run("a platform with no pin says to build from source", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		p.goos = "plan9"
		if _, _, _, err := p.provide(context.Background()); err == nil || !strings.Contains(err.Error(), "go install github.com/reliant-labs/forge/cmd/forge") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a pin for another KCL version is refused", func(t *testing.T) {
		t.Parallel()
		p := fakeProvider(t, t.TempDir())
		p.version = "v9.9.8"
		if _, _, _, err := p.provide(context.Background()); err == nil || !strings.Contains(err.Error(), "v9.9.8") {
			t.Fatalf("err = %v", err)
		}
	})
}

// Provide points the loader at this forge's entry for the load, and Release
// puts KCL_LIB_HOME back so nothing forge runs later (a kcl CLI on another
// release) can write into that entry. A build that embeds the library keeps
// it.
func TestProvideEmbedded(t *testing.T) {
	if len(lib.CliLib) == 0 {
		t.Skip("built with no_libembed")
	}
	root := t.TempDir()
	t.Setenv("KCL_LIB_HOME", root)
	src, err := Provide(context.Background())
	if err != nil || src != SourceEmbedded {
		t.Fatalf("Provide = %s, %v, want the embedded copy", src, err)
	}
	dir := os.Getenv("KCL_LIB_HOME")
	if filepath.Dir(dir) != root || !strings.HasPrefix(filepath.Base(dir), "libkcl@"+install.KCL_VERSION+"-") {
		t.Fatalf("KCL_LIB_HOME = %s, want this build's entry under %s", dir, root)
	}
	if got := sum([]byte(readFile(t, filepath.Join(dir, toolfetch.LibKCL.Binary(runtime.GOOS))))); got != sum(lib.CliLib) {
		t.Errorf("the entry's library is %s, want the embedded %s", got, sum(lib.CliLib))
	}
	Release()
	if len(lib.CliLib) == 0 {
		t.Fatal("Release dropped the embedded library")
	}
	if got := os.Getenv("KCL_LIB_HOME"); got != root {
		t.Fatalf("KCL_LIB_HOME = %s after Release, want it restored to %s", got, root)
	}
}

// The entry's file is the name the loader dlopens, which the pinned
// archives agree with on every platform they publish.
func TestEntryFileIsTheLoadersName(t *testing.T) {
	t.Parallel()
	for _, goos := range []string{"linux", "darwin", "windows"} {
		p := &provider{goos: goos}
		if got, want := p.file(), toolfetch.LibKCL.Binary(goos); got != want {
			t.Errorf("%s: entry file %s, but the pinned archive holds %s", goos, got, want)
		}
	}
}
