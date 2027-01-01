package storage

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/gocacheprog"
)

// writeOldOutput stores body as a cmd/go output file last used age ago, and
// returns its path and output ID.
func writeOldOutput(t *testing.T, root string, body []byte, age time.Duration) (string, [32]byte) {
	t.Helper()
	oid := sha256.Sum256(body)
	path := filepath.Join(root, fmt.Sprintf("%02x", oid[0]), fmt.Sprintf("%x-d", oid))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-age)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return path, oid
}

// askCacheProg sends one request to a cache prog over the two tiers and
// returns the file it answers with.
func askCacheProg(t *testing.T, trusted, overlay string, req map[string]any, body []byte) string {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := gocacheprog.Run(gocacheprog.Config{Trusted: trusted, Overlay: overlay}, inR, outW)
		_ = outW.Close()
		done <- err
	}()
	dec := json.NewDecoder(bufio.NewReader(outR))
	var res struct{ Err, DiskPath string }
	if err := dec.Decode(&res); err != nil { // the hello
		t.Fatal(err)
	}
	line, _ := json.Marshal(req)
	msg := string(line) + "\n"
	if len(body) > 0 {
		msg += fmt.Sprintf("%q\n", base64.StdEncoding.EncodeToString(body))
	}
	if _, err := io.WriteString(inW, msg); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&res); err != nil {
		t.Fatal(err)
	}
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if res.Err != "" {
		t.Fatal(res.Err)
	}
	return res.DiskPath
}

// A new index entry can point at an output file that is hours past its last
// use: the bytes were in the trusted tier already. The cache prog hands that
// file to cmd/go, which opens it later, so a trim in between must keep it
// ("can't import facts for package …: open …/go-build-trusted/…-d: no such
// file or directory").
func TestGoCacheTrimKeepsAnOldOutputTheCacheProgJustAnswered(t *testing.T) {
	body := []byte("vet facts")
	aid := sha256.Sum256([]byte("new action"))
	for name, ask := range map[string]func(t *testing.T, trusted, overlay string, oid [32]byte) string{
		"a put of bytes the trusted tier holds": func(t *testing.T, trusted, overlay string, oid [32]byte) string {
			return askCacheProg(t, trusted, overlay, map[string]any{"ID": 1, "Command": "put", "ActionID": aid[:], "OutputID": oid[:], "BodySize": len(body)}, body)
		},
		"a get whose overlay entry points at trusted bytes": func(t *testing.T, trusted, overlay string, oid [32]byte) string {
			index := filepath.Join(overlay, fmt.Sprintf("%02x", aid[0]), fmt.Sprintf("%x-a", aid))
			if err := os.MkdirAll(filepath.Dir(index), 0o755); err != nil {
				t.Fatal(err)
			}
			entry := fmt.Sprintf("v1 %x %x %20d %20d\n", aid, oid, len(body), time.Now().Add(-37*time.Minute).UnixNano())
			if err := os.WriteFile(index, []byte(entry), 0o644); err != nil {
				t.Fatal(err)
			}
			return askCacheProg(t, trusted, overlay, map[string]any{"ID": 1, "Command": "get", "ActionID": aid[:]}, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			trusted, overlay := t.TempDir(), t.TempDir()
			path, oid := writeOldOutput(t, trusted, body, 3*time.Hour)
			if got := ask(t, trusted, overlay, oid); got != path {
				t.Fatalf("answered %s, want the trusted file %s", got, path)
			}
			del := unpacedDeleter(nil)
			streamTrimGoCache(context.Background(), trusted, []string{filepath.Base(filepath.Dir(path))}, 0, time.Now().Add(-goCacheMinFloor), true, del)
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("the trim removed the file a build was just told to read: %v", err)
			}
		})
	}
}
