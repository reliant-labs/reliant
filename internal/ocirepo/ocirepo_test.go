package ocirepo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"

	"github.com/reliant-labs/forge/internal/sbomoci/ocitest"
)

var body = []byte("the bytes being pushed")

// TestMain makes the pauses short and gives the package's client a transport
// of its own. Every ocitest.Registry is an httptest.Server, whose Close closes
// the idle connections of http.DefaultTransport: with the tests running in
// parallel, the end of one broke another's request ("http: CloseIdleConnections
// called"), which no push retries.
func TestMain(m *testing.M) {
	backoff = func(int, *http.Response) time.Duration { return time.Millisecond }
	httpClient.Transport.(*retry.Transport).Base = http.DefaultTransport.(*http.Transport).Clone()
	os.Exit(m.Run())
}

// open is a repository of a registry whose uploads fail as fail says.
func open(t *testing.T, fail func(method string) (int, string)) (*Repository, *ocitest.Registry) {
	t.Helper()
	reg := ocitest.New(t, func(r *ocitest.Registry) { r.FailUpload = fail })
	repo, err := remote.NewRepository(reg.Host() + "/org-1/acme/web")
	if err != nil {
		t.Fatal(err)
	}
	repo.PlainHTTP = true
	return New(repo, func(context.Context, string) (auth.Credential, error) { return auth.EmptyCredential, nil }), reg
}

func count(reg *ocitest.Registry, method string) (n int) {
	for _, r := range reg.Requests() {
		if strings.HasPrefix(r, method+" ") {
			n++
		}
	}
	return n
}

func push(ctx context.Context, repo *Repository, r io.Reader) error {
	return repo.Push(ctx, content.NewDescriptorFromBytes(ocispec.MediaTypeImageLayer, body), r)
}

func TestPush_WhichFailuresOpenANewSession(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		method string
		status int
		code   string
		posts  int
		puts   int
	}{
		"503 from storage":                {http.MethodPut, 503, "UNKNOWN", MaxAttempts, MaxAttempts},
		"500 from the registry":           {http.MethodPut, 500, "UNKNOWN", MaxAttempts, MaxAttempts},
		"session gone":                    {http.MethodPut, 404, "BLOB_UPLOAD_UNKNOWN", MaxAttempts, MaxAttempts},
		"507 from a proxy":                {http.MethodPut, 507, "", MaxAttempts, MaxAttempts},
		"507 from the registry":           {http.MethodPut, 507, "UNKNOWN", 1, 1},
		"quota refused with a 503":        {http.MethodPut, 503, "DENIED", 1, 1},
		"401":                             {http.MethodPut, 401, "UNAUTHORIZED", 1, 1},
		"403":                             {http.MethodPut, 403, "DENIED", 1, 1},
		"digest refused":                  {http.MethodPut, 400, "DIGEST_INVALID", 1, 1},
		"403 opening the session":         {http.MethodPost, 403, "DENIED", 1, 0},
		"404 opening the session":         {http.MethodPost, 404, "NAME_UNKNOWN", 1, 0},
		"out of space, opening a session": {http.MethodPost, 507, "", 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, reg := open(t, func(method string) (int, string) {
				if method == tc.method {
					return tc.status, tc.code
				}
				return 0, ""
			})
			err := push(context.Background(), repo, bytes.NewReader(body))
			if err == nil {
				t.Fatal("the push succeeded")
			}
			if posts, puts := count(reg, http.MethodPost), count(reg, http.MethodPut); posts != tc.posts || puts != tc.puts {
				t.Errorf("%d sessions opened and %d uploads sent, want %d and %d; the push failed with: %v", posts, puts, tc.posts, tc.puts, err)
			}
		})
	}
}

// failOnce fails the first upload.
func failOnce() func(string) (int, string) {
	var failed atomic.Bool
	return func(method string) (int, string) {
		if method == http.MethodPut && failed.CompareAndSwap(false, true) {
			return http.StatusServiceUnavailable, "UNKNOWN"
		}
		return 0, ""
	}
}

// The second upload sends the content from where the first began, for each
// kind of reader; the registry refuses any other bytes by digest.
func TestPush_SendsTheContentAgain(t *testing.T) {
	t.Parallel()
	const skipped = "a header the caller already read"
	path := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(path, append([]byte(skipped), body...), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	memory := bytes.NewReader(append([]byte(skipped), body...))
	for name, r := range map[string]io.ReadSeeker{"file": file, "memory": memory} {
		if _, err := r.Seek(int64(len(skipped)), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		repo, _ := open(t, failOnce())
		if err := push(context.Background(), repo, r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A stream that cannot be read twice is pushed once: a second upload would
// send what is left of it.
func TestPush_AStreamIsPushedOnce(t *testing.T) {
	t.Parallel()
	repo, reg := open(t, failOnce())
	if err := push(context.Background(), repo, io.LimitReader(bytes.NewReader(body), int64(len(body)))); err == nil {
		t.Fatal("the push succeeded")
	}
	if n := count(reg, http.MethodPost); n != 1 {
		t.Errorf("%d sessions opened, want 1", n)
	}
}

func TestPush_StopsWhenCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	repo, reg := open(t, func(method string) (int, string) {
		if method != http.MethodPut {
			return 0, ""
		}
		cancel()
		return http.StatusServiceUnavailable, "UNKNOWN"
	})
	if err := push(ctx, repo, bytes.NewReader(body)); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if n := count(reg, http.MethodPost); n != 1 {
		t.Errorf("%d sessions opened, want 1", n)
	}
}
