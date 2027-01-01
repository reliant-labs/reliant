package gocacheprog

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/gocache"
)

// client drives a server over io.Pipe the way cmd/go does.
type client struct {
	t    *testing.T
	in   *io.PipeWriter
	dec  *json.Decoder
	next int64
	done chan error
}

func startServer(t *testing.T, cfg Config, set ...func(*server)) *client {
	t.Helper()
	cfg, err := Resolve(cfg, func(string) string { return "" })
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &client{t: t, in: inW, dec: json.NewDecoder(bufio.NewReader(outR)), done: make(chan error, 1)}
	s := newServer(cfg)
	for _, f := range set {
		f(s)
	}
	go func() {
		err := s.serve(inR, outW)
		_ = outW.Close()
		c.done <- err
	}()
	var hello response
	if err := c.dec.Decode(&hello); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if hello.ID != 0 || strings.Join(hello.KnownCommands, ",") != "get,put,close" {
		t.Fatalf("hello = %+v", hello)
	}
	t.Cleanup(func() { _ = inW.Close() })
	return c
}

// send writes one request (and its base64 body) and reads its response.
func (c *client) send(req request, body []byte) response {
	c.t.Helper()
	c.next++
	req.ID = c.next
	line, _ := json.Marshal(req)
	if _, err := c.in.Write(append(line, '\n')); err != nil {
		c.t.Fatalf("write request: %v", err)
	}
	if req.BodySize > 0 {
		if _, err := fmt.Fprintf(c.in, "%q\n", base64.StdEncoding.EncodeToString(body)); err != nil {
			c.t.Fatalf("write body: %v", err)
		}
	}
	var res response
	if err := c.dec.Decode(&res); err != nil {
		c.t.Fatalf("read response: %v", err)
	}
	if res.ID != req.ID {
		c.t.Fatalf("response id %d for request %d", res.ID, req.ID)
	}
	return res
}

func (c *client) get(aid []byte) response {
	return c.send(request{Command: "get", ActionID: aid}, nil)
}

func (c *client) put(aid, body []byte) response {
	oid := sha256.Sum256(body)
	return c.send(request{Command: "put", ActionID: aid, OutputID: oid[:], BodySize: int64(len(body))}, body)
}

func (c *client) close() {
	c.t.Helper()
	res := c.send(request{Command: "close"}, nil)
	if res.Err != "" {
		c.t.Fatalf("close: %s", res.Err)
	}
	if err := <-c.done; err != nil {
		c.t.Fatalf("Serve: %v", err)
	}
}

func actionID(s string) []byte {
	h := sha256.Sum256([]byte("action:" + s))
	return h[:]
}

// seed writes an entry into dir the way plain `go` would.
func seed(t *testing.T, dir string, aid, body []byte) string {
	t.Helper()
	oid := sha256.Sum256(body)
	d := fileName(dir, oid[:], "d")
	if err := writeAtomic(d, body); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(fileName(dir, aid, "a"), formatIndex(aid, oid[:], int64(len(body)), time.Now())); err != nil {
		t.Fatal(err)
	}
	return d
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// listing is every file under dir with its size and mtime.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %d %d", p, info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func TestGetMiss(t *testing.T) {
	c := startServer(t, Config{Overlay: t.TempDir(), Trusted: t.TempDir()})
	if res := c.get(actionID("x")); !res.Miss || res.Err != "" {
		t.Fatalf("get = %+v, want a miss", res)
	}
	c.close()
}

func TestPutThenGetFromOverlay(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	before := listing(t, trusted)
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	body := []byte("compiled package bytes")
	res := c.put(actionID("a"), body)
	if res.Err != "" || !strings.HasPrefix(res.DiskPath, overlay+string(filepath.Separator)) {
		t.Fatalf("put = %+v, want a path in the overlay", res)
	}
	if got := readFile(t, res.DiskPath); got != string(body) {
		t.Fatalf("put wrote %q", got)
	}
	got := c.get(actionID("a"))
	oid := sha256.Sum256(body)
	if got.Miss || got.DiskPath != res.DiskPath || got.Size != int64(len(body)) || string(got.OutputID) != string(oid[:]) || got.Time == nil {
		t.Fatalf("get = %+v", got)
	}
	c.close()
	if after := listing(t, trusted); after != before {
		t.Fatalf("trusted changed:\n%s\n---\n%s", before, after)
	}
}

func TestTrustedHitIsReturnedInPlace(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	body := []byte("main's bytes")
	d := seed(t, trusted, actionID("t"), body)
	a := fileName(trusted, actionID("t"), "a")
	before := readFile(t, a)
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	res := c.get(actionID("t"))
	if res.Miss || res.DiskPath != d {
		t.Fatalf("get = %+v, want the trusted path %s", res, d)
	}
	c.close()
	if readFile(t, a) != before || readFile(t, d) != string(body) {
		t.Fatal("a trusted hit changed the trusted entry's bytes")
	}
	if entries, _ := os.ReadDir(overlay); len(entries) != 0 {
		t.Fatalf("a trusted hit wrote to the overlay: %v", entries)
	}
}

func TestTrustedHitRestampsStaleEntry(t *testing.T) {
	trusted := t.TempDir()
	d := seed(t, trusted, actionID("t"), []byte("main's bytes"))
	a := fileName(trusted, actionID("t"), "a")
	old := time.Now().Add(-3 * time.Hour)
	for _, p := range []string{a, d} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	c := startServer(t, Config{Overlay: t.TempDir(), Trusted: trusted})
	if res := c.get(actionID("t")); res.Miss {
		t.Fatal("miss")
	}
	c.close()
	for _, p := range []string{a, d} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(info.ModTime()) > time.Minute {
			t.Errorf("%s was not restamped (mtime %s)", p, info.ModTime())
		}
	}
}

// TestHitRestampsWithinTheTrimFloor is the v1.65.2-rc.2 release-gate red: an
// entry used 59 minutes ago was not restamped on a hit (cmd/go's hour), so a
// trim at gocache.MinFloor removed it while golangci-lint, which had resolved
// it minutes before, was still to read it. Every way a hit is served (trusted
// in place, overlay, an overlay index over trusted bytes) restamps an entry
// that is restampInterval stale, and that interval leaves a reader at least an
// hour before the trim's floor.
func TestHitRestampsWithinTheTrimFloor(t *testing.T) {
	if gocache.MinFloor-restampInterval < time.Hour {
		t.Fatalf("restampInterval %s leaves a reader %s before gocache.MinFloor %s removes what it resolved; want at least 1h",
			restampInterval, gocache.MinFloor-restampInterval, gocache.MinFloor)
	}
	overlay, trusted := t.TempDir(), t.TempDir()
	td := seed(t, trusted, actionID("trusted"), []byte("main's bytes"))
	od := seed(t, overlay, actionID("overlay"), []byte("overlay bytes"))
	dedup := []byte("deduplicated bytes")
	dd := seed(t, trusted, actionID("main"), dedup)
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	if res := c.put(actionID("pr"), dedup); res.DiskPath != dd {
		t.Fatalf("put = %+v, want a deduplicated put onto %s", res, dd)
	}
	used := time.Now().Add(-59 * time.Minute)
	stamped := []string{
		td, fileName(trusted, actionID("trusted"), "a"),
		od, fileName(overlay, actionID("overlay"), "a"),
		dd, fileName(overlay, actionID("pr"), "a"),
	}
	for _, p := range stamped {
		if err := os.Chtimes(p, used, used); err != nil {
			t.Fatal(err)
		}
	}
	for _, aid := range [][]byte{actionID("trusted"), actionID("overlay"), actionID("pr")} {
		if res := c.get(aid); res.Miss || res.Err != "" {
			t.Fatalf("get %s = %+v, want a hit", aid, res)
		}
	}
	c.close()
	for _, p := range stamped {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(info.ModTime()) > time.Minute {
			t.Errorf("%s, used 59 minutes ago, was not restamped by a hit (mtime %s)", p, info.ModTime())
		}
	}
}

func TestReadOnlyTrustedDirStillHits(t *testing.T) {
	trusted := t.TempDir()
	d := seed(t, trusted, actionID("ro"), []byte("main's bytes"))
	a := fileName(trusted, actionID("ro"), "a")
	old := time.Now().Add(-3 * time.Hour)
	for _, p := range []string{a, d} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	shard := filepath.Dir(d)
	for _, dir := range []string{shard, filepath.Dir(a), trusted} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, dir := range []string{trusted, shard, filepath.Dir(a)} {
			_ = os.Chmod(dir, 0o755)
		}
	})
	c := startServer(t, Config{Overlay: t.TempDir(), Trusted: trusted})
	res := c.get(actionID("ro"))
	if res.Miss || res.Err != "" || res.DiskPath != d {
		t.Fatalf("get from a read-only trusted dir = %+v, want a hit at %s", res, d)
	}
	c.close()
}

func TestTrustedWinsOverOverlay(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	td := seed(t, trusted, actionID("both"), []byte("trusted"))
	seed(t, overlay, actionID("both"), []byte("overlay"))
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	if res := c.get(actionID("both")); res.DiskPath != td {
		t.Fatalf("get = %+v, want the trusted entry", res)
	}
	c.close()
}

func TestPutDedupsAgainstTrusted(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	body := []byte("same bytes, another action")
	td := seed(t, trusted, actionID("main"), body)
	before := listing(t, trusted)
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	res := c.put(actionID("pr"), body)
	if res.Err != "" || res.DiskPath != td {
		t.Fatalf("put = %+v, want the trusted output %s", res, td)
	}
	oid := sha256.Sum256(body)
	if _, err := os.Stat(fileName(overlay, oid[:], "d")); !os.IsNotExist(err) {
		t.Fatalf("a deduplicated put copied the output into the overlay (%v)", err)
	}
	// The overlay's index points at the trusted bytes.
	if got := c.get(actionID("pr")); got.Miss || got.DiskPath != td {
		t.Fatalf("get = %+v, want the trusted output via the overlay index", got)
	}
	c.close()
	if after := listing(t, trusted); after != before {
		t.Fatalf("trusted changed:\n%s\n---\n%s", before, after)
	}
}

// TestPutRestampsTheOutputItReuses: a put whose bytes a tier already holds
// answers with that tier's file, which cmd/go opens later (the compiler's
// imports, the linker's inputs). Left at its old mtime, the file was one the
// storage trim removes at its 2h floor, under the build just told to read it.
func TestPutRestampsTheOutputItReuses(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	td := seed(t, trusted, actionID("main"), []byte("trusted bytes"))
	od := seed(t, overlay, actionID("earlier"), []byte("overlay bytes"))
	old := time.Now().Add(-3 * time.Hour)
	for _, p := range []string{td, od} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	for body, want := range map[string]string{"trusted bytes": td, "overlay bytes": od} {
		if res := c.put(actionID("new "+body), []byte(body)); res.Err != "" || res.DiskPath != want {
			t.Fatalf("put %q = %+v, want the file already at %s", body, res, want)
		}
	}
	c.close()
	for _, p := range []string{td, od} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if age := time.Since(info.ModTime()); age > gocache.MinFloor {
			t.Errorf("%s, just returned by a put, was last used %s ago: a trim at its floor removes it", p, age.Round(time.Minute))
		}
	}
}

// foreignTrusted makes the server a reader that may not change the times of
// the files in trusted: another user's, or behind a read-only mount.
func foreignTrusted(trusted string) func(*server) {
	return func(s *server) {
		s.chtimes = func(name string, atime, mtime time.Time) error {
			if strings.HasPrefix(name, trusted+string(filepath.Separator)) {
				return &os.PathError{Op: "chtimes", Path: name, Err: os.ErrPermission}
			}
			return os.Chtimes(name, atime, mtime)
		}
	}
}

// TestForeignReaderReadsOldOutputsFromItsOverlay: a reader that cannot restamp
// a trusted output cannot tell the trim it is in use. One old enough for the
// trim to remove under the reader's build is answered with a copy in the
// overlay, whichever way it was found, and that copy still serves once the
// original is gone. A recent one is read in place.
func TestForeignReaderReadsOldOutputsFromItsOverlay(t *testing.T) {
	body := []byte("main's bytes")
	oid := sha256.Sum256(body)
	aid := actionID("reader")
	asks := map[string]func(t *testing.T, c *client, trusted, overlay string) response{
		"get of a trusted entry": func(t *testing.T, c *client, trusted, _ string) response {
			if err := writeAtomic(fileName(trusted, aid, "a"), formatIndex(aid, oid[:], int64(len(body)), time.Now())); err != nil {
				t.Fatal(err)
			}
			return c.get(aid)
		},
		"get of an overlay entry over trusted bytes": func(t *testing.T, c *client, _, overlay string) response {
			if err := writeAtomic(fileName(overlay, aid, "a"), formatIndex(aid, oid[:], int64(len(body)), time.Now())); err != nil {
				t.Fatal(err)
			}
			return c.get(aid)
		},
		"put of bytes trusted holds": func(_ *testing.T, c *client, _, _ string) response {
			return c.put(aid, body)
		},
	}
	for name, ask := range asks {
		for _, tc := range []struct {
			age    time.Duration
			copied bool
		}{{leasedAge - 5*time.Minute, false}, {leasedAge + time.Minute, true}} {
			t.Run(fmt.Sprintf("%s used %s ago", name, tc.age), func(t *testing.T) {
				trusted, overlay := t.TempDir(), t.TempDir()
				td := seed(t, trusted, actionID("main"), body)
				used := time.Now().Add(-tc.age)
				if err := os.Chtimes(td, used, used); err != nil {
					t.Fatal(err)
				}
				own := fileName(overlay, oid[:], "d")
				want := td
				if tc.copied {
					want = own
				}
				c := startServer(t, Config{Overlay: overlay, Trusted: trusted}, foreignTrusted(trusted))
				res := ask(t, c, trusted, overlay)
				if res.Miss || res.Err != "" || res.DiskPath != want {
					t.Fatalf("answer = %+v, want a hit at %s", res, want)
				}
				if got := readFile(t, res.DiskPath); got != string(body) {
					t.Fatalf("the answered file holds %q", got)
				}
				if !tc.copied {
					if _, err := os.Stat(own); !os.IsNotExist(err) {
						t.Fatalf("an output the trim keeps was copied (%v)", err)
					}
					c.close()
					return
				}
				if err := os.Remove(td); err != nil { // the trim
					t.Fatal(err)
				}
				if got := c.get(aid); got.Miss || got.DiskPath != own {
					t.Fatalf("get after the trim = %+v, want the copy %s", got, own)
				}
				c.close()
			})
		}
	}
}

// TestForeignReaderMissesWhatItCannotCopy: a trusted output that may go and
// cannot be copied intact is a miss, never a path that may vanish.
func TestForeignReaderMissesWhatItCannotCopy(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	td := seed(t, trusted, actionID("t"), []byte("main's bytes"))
	if err := os.WriteFile(td, []byte("else's bytes"), 0o644); err != nil { // the same size
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(td, old, old); err != nil {
		t.Fatal(err)
	}
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted}, foreignTrusted(trusted))
	if res := c.get(actionID("t")); !res.Miss || res.Err != "" {
		t.Fatalf("get = %+v, want a miss", res)
	}
	c.close()
	_ = filepath.WalkDir(overlay, func(p string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			t.Errorf("a failed copy left %s", p)
		}
		return nil
	})
}

func TestPutRejectsWrongOutputID(t *testing.T) {
	c := startServer(t, Config{Overlay: t.TempDir(), Trusted: t.TempDir()})
	bad := sha256.Sum256([]byte("something else"))
	res := c.send(request{Command: "put", ActionID: actionID("p"), OutputID: bad[:], BodySize: 4}, []byte("body"))
	if res.Err == "" {
		t.Fatalf("put with a wrong output id = %+v, want an error", res)
	}
	// The process keeps serving.
	if res := c.get(actionID("p")); !res.Miss {
		t.Fatalf("get after a rejected put = %+v, want a miss", res)
	}
	c.close()
}

func TestCorruptIndexIsAMiss(t *testing.T) {
	trusted := t.TempDir()
	seed(t, trusted, actionID("c"), []byte("bytes"))
	a := fileName(trusted, actionID("c"), "a")
	good := readFile(t, a)
	for name, content := range map[string]string{
		"truncated":    good[:len(good)-5],
		"too long":     good + "x",
		"bad header":   "v2" + good[2:],
		"other action": string(formatIndex(actionID("other"), make([]byte, 32), 5, time.Now())),
		"empty":        "",
	} {
		t.Run(name, func(t *testing.T) {
			if err := writeAtomic(a, []byte(content)); err != nil {
				t.Fatal(err)
			}
			c := startServer(t, Config{Overlay: t.TempDir(), Trusted: trusted})
			if res := c.get(actionID("c")); !res.Miss {
				t.Fatalf("get over a %s index = %+v, want a miss", name, res)
			}
			c.close()
		})
	}
}

func TestSizeMismatchFallsThroughToOverlay(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	td := seed(t, trusted, actionID("s"), []byte("full output"))
	if err := writeAtomic(td, []byte("trunc")); err != nil {
		t.Fatal(err)
	}
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted})
	if res := c.get(actionID("s")); !res.Miss {
		t.Fatalf("get over a truncated trusted output = %+v, want a miss", res)
	}
	od := seed(t, overlay, actionID("s"), []byte("full output"))
	if res := c.get(actionID("s")); res.Miss || res.DiskPath != od {
		t.Fatalf("get = %+v, want the overlay entry %s", res, od)
	}
	c.close()
}

func TestOverlayHitRestampsStaleEntries(t *testing.T) {
	overlay := t.TempDir()
	d := seed(t, overlay, actionID("r"), []byte("bytes"))
	a := fileName(overlay, actionID("r"), "a")
	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{a, d} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	c := startServer(t, Config{Overlay: overlay, Trusted: t.TempDir()})
	if res := c.get(actionID("r")); res.Miss {
		t.Fatal("miss")
	}
	c.close()
	for _, p := range []string{a, d} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(info.ModTime()) > time.Minute {
			t.Errorf("%s was not restamped (mtime %s)", p, info.ModTime())
		}
	}
}

func TestMissingTrustedRunsOnOverlay(t *testing.T) {
	overlay := t.TempDir()
	cfg, err := Resolve(Config{Overlay: overlay, Trusted: filepath.Join(t.TempDir(), "absent")}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("Resolve with a missing trusted dir: %v", err)
	}
	if cfg.Trusted != "" || cfg.TrustedNote == "" {
		t.Fatalf("cfg = %+v, want overlay-only with a note", cfg)
	}
	c := startServer(t, Config{Overlay: overlay, Trusted: filepath.Join(t.TempDir(), "absent")})
	if res := c.put(actionID("m"), []byte("x")); res.Err != "" {
		t.Fatalf("put = %+v", res)
	}
	if res := c.get(actionID("m")); res.Miss {
		t.Fatal("miss after put")
	}
	c.close()
}

func TestOverlayEqualToTrustedIsRefused(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, overlay := range []string{dir, dir + string(filepath.Separator), link} {
		if _, err := Resolve(Config{Overlay: overlay, Trusted: dir}, func(string) string { return "" }); err == nil {
			t.Errorf("Resolve(overlay %s, trusted %s) succeeded, want a refusal", overlay, dir)
		}
	}
}

func TestResolveFromEnvironment(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	env := map[string]string{"GOCACHE": overlay, TrustedEnv: trusted, StatsEnv: "/x/stats"}
	cfg, err := Resolve(Config{}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Overlay != overlay || cfg.Trusted != trusted || cfg.StatsPath != "/x/stats" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if _, err := Resolve(Config{}, func(k string) string { return map[string]string{"GOCACHE": "off"}[k] }); err == nil {
		t.Fatal("Resolve with GOCACHE=off succeeded")
	}
}

// TestResolveWithoutGOCACHE: cmd/go can start the helper before it exports
// GOCACHE, so the overlay is then the directory cmd/go itself would use.
func TestResolveWithoutGOCACHE(t *testing.T) {
	fromFile, trusted := t.TempDir(), t.TempDir()
	goenv := filepath.Join(t.TempDir(), "env")
	write := func(lines string) {
		t.Helper()
		if err := os.WriteFile(goenv, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func(goenv string) (Config, error) {
		return Resolve(Config{Trusted: trusted}, func(k string) string { return map[string]string{"GOENV": goenv}[k] })
	}

	write("GOFLAGS=-trimpath\nGOCACHE=/overridden\nGOCACHE=" + fromFile + "\n")
	if cfg, err := resolve(goenv); err != nil || cfg.Overlay != fromFile {
		t.Fatalf("overlay = %q, %v; want the go env file's %q", cfg.Overlay, err, fromFile)
	}

	// The trusted tier stays read-only whichever way the overlay was found.
	write("GOCACHE=" + trusted + "\n")
	if _, err := resolve(goenv); err == nil {
		t.Fatal("Resolve took the trusted tier from the go env file as its overlay")
	}

	home := t.TempDir()
	for _, k := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(k, home)
	}
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	write("GOFLAGS=-trimpath\n")
	for _, file := range []string{goenv, "off"} {
		if cfg, err := resolve(file); err != nil || cfg.Overlay != filepath.Join(base, "go-build") {
			t.Fatalf("GOENV=%s: overlay = %q, %v; want %q", file, cfg.Overlay, err, filepath.Join(base, "go-build"))
		}
	}
}

func TestBase64BodyAndEmptyBody(t *testing.T) {
	overlay := t.TempDir()
	c := startServer(t, Config{Overlay: overlay, Trusted: t.TempDir()})
	body := make([]byte, 70000) // spans base64 line-free encoding of a large object
	for i := range body {
		body[i] = byte(i * 7)
	}
	res := c.put(actionID("big"), body)
	if res.Err != "" || readFile(t, res.DiskPath) != string(body) {
		t.Fatalf("put of a large body = %+v", res)
	}
	empty := c.put(actionID("empty"), nil)
	if empty.Err != "" {
		t.Fatalf("put of an empty body = %+v", empty)
	}
	if got := c.get(actionID("empty")); got.Miss || got.Size != 0 {
		t.Fatalf("get of an empty output = %+v", got)
	}
	c.close()
}

func TestStatsLine(t *testing.T) {
	overlay, trusted := t.TempDir(), t.TempDir()
	stats := filepath.Join(t.TempDir(), "stats.jsonl")
	seed(t, trusted, actionID("t"), []byte("main"))
	c := startServer(t, Config{Overlay: overlay, Trusted: trusted, StatsPath: stats})
	c.get(actionID("t"))
	c.get(actionID("none"))
	c.put(actionID("p"), []byte("main")) // deduplicated
	c.get(actionID("p"))
	c.close()
	var line statsLine
	if err := json.Unmarshal([]byte(readFile(t, stats)), &line); err != nil {
		t.Fatal(err)
	}
	if line.Gets != 3 || line.TrustedHits != 1 || line.OverlayHits != 1 || line.Misses != 1 || line.Puts != 1 || line.DedupedPuts != 1 || line.PutBytes != 4 {
		t.Fatalf("stats = %+v", line)
	}
}

func TestUnknownCommandIsAnErrorNotAnExit(t *testing.T) {
	c := startServer(t, Config{Overlay: t.TempDir(), Trusted: t.TempDir()})
	if res := c.send(request{Command: "frob"}, nil); res.Err == "" {
		t.Fatalf("frob = %+v, want an error", res)
	}
	if res := c.get(make([]byte, 3)); res.Err == "" {
		t.Fatalf("get with a short id = %+v, want an error", res)
	}
	c.close()
}
