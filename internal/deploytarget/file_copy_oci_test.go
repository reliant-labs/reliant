package deploytarget

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content/memory"

	"github.com/reliant-labs/forge/internal/sbomoci/ocitest"
	"github.com/reliant-labs/forge/pkg/release"
)

func fileCopyFixture(t *testing.T, body string) FileCopySource {
	t.Helper()
	path := filepath.Join(t.TempDir(), "functions.tgz")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return FileCopySource{Path: path, Integrity: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(body)), Tag: "v1.4.0"}
}

// The copy is the file itself as the one layer, so it is fetched by the hash
// the release already records; the manifest is a pure function of the file,
// so a re-cut pushes the same artifact.
func TestFileCopy_PushThenFetchByTheReleasesHash(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	f := fileCopyFixture(t, "a functions bundle")
	manifest, err := pushFileCopy(ctx, store, f)
	if err != nil {
		t.Fatal(err)
	}
	again, err := pushFileCopy(ctx, store, f)
	if err != nil || again != manifest {
		t.Fatalf("a second push of the same file = %q, %v; want %q", again, err, manifest)
	}
	desc, err := store.Resolve(ctx, "v1.4.0")
	if err != nil || desc.Digest.String() != manifest {
		t.Fatalf("tag v1.4.0 = %v, %v", desc, err)
	}
	var m ocispec.Manifest
	if raw, err := fetchAll(ctx, store, desc); err != nil || json.Unmarshal(raw, &m) != nil {
		t.Fatalf("manifest: %v", err)
	}
	if m.ArtifactType != release.FileCopyArtifactType || len(m.Layers) != 1 || m.Layers[0].Digest.String() != f.Integrity ||
		m.Layers[0].MediaType != release.FileCopyLayerMediaType || m.Layers[0].Annotations[ocispec.AnnotationTitle] != "functions.tgz" {
		t.Fatalf("manifest = %+v", m)
	}

	var out bytes.Buffer
	if err := fetchFileCopy(ctx, store, f.Integrity, f.Size, &out); err != nil || out.String() != "a functions bundle" {
		t.Fatalf("fetch by hash = %q, %v", out.String(), err)
	}
	out.Reset()
	if err := fetchFileCopy(ctx, store, "sha256:"+strings.Repeat("0", 64), 3, &out); err == nil {
		t.Fatal("fetched bytes the registry does not hold")
	}
}

// Over a registry: the reference names the repository the copy is in, and a
// release that did not keep the file's size (a hosted ledger that does not
// store it) still fetches, the registry answering the size; bytes the
// registry serves wrong are refused.
func TestFileCopy_OverARegistry(t *testing.T) {
	ctx := context.Background()
	reg := ocitest.New(t, nil)
	f := fileCopyFixture(t, "a functions bundle")
	repo := reg.Host() + "/org-1/acme/edge-files"
	ref, err := PushFileCopy(ctx, repo, f)
	if err != nil || !strings.HasPrefix(ref, repo+"@sha256:") {
		t.Fatalf("PushFileCopy = %q, %v", ref, err)
	}
	var out bytes.Buffer
	if err := FetchFileCopy(ctx, repo, f.Integrity, 0, &out); err != nil || out.String() != "a functions bundle" {
		t.Fatalf("FetchFileCopy without a size = %q, %v", out.String(), err)
	}
	reg.CorruptBlob = digest.Digest(f.Integrity)
	out.Reset()
	if err := FetchFileCopy(ctx, repo, f.Integrity, f.Size, &out); err == nil {
		t.Fatal("bytes that do not hash to the release's integrity were accepted")
	}
}

// A file rebuilt between the cut's hash and the push is refused, never filed
// under the release's digest.
func TestFileCopy_RefusesBytesThatAreNotTheReleases(t *testing.T) {
	f := fileCopyFixture(t, "the released bytes")
	if err := os.WriteFile(f.Path, []byte("rebuilt since!!!!!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pushFileCopy(context.Background(), memory.New(), f); err == nil {
		t.Fatal("pushed bytes that do not hash to the release's integrity")
	}
}

func fetchAll(ctx context.Context, store *memory.Store, desc ocispec.Descriptor) ([]byte, error) {
	rc, err := store.Fetch(ctx, desc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	var b bytes.Buffer
	_, err = b.ReadFrom(rc)
	return b.Bytes(), err
}
