package modelpack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/errdef"
)

// tarEntry is one entry of a test layer: a file (body), a directory (dir), a
// symlink or hard link (link), or a whiteout marker (a .wh. name, no body).
type tarEntry struct {
	name, body, link string
	typ              byte
}

func file(name, body string) tarEntry { return tarEntry{name: name, body: body, typ: tar.TypeReg} }

func tarLayer(t *testing.T, gz bool, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	var w io.Writer = &buf
	var zw *gzip.Writer
	if gz {
		zw = gzip.NewWriter(&buf)
		w = zw
	}
	tw := tar.NewWriter(w)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func push(t *testing.T, store content.Pusher, mediaType string, b []byte) ocispec.Descriptor {
	t.Helper()
	desc := content.NewDescriptorFromBytes(mediaType, b)
	if err := store.Push(context.Background(), desc, bytes.NewReader(b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		t.Fatal(err)
	}
	return desc
}

// pushImage pushes layers (gzip unless the layer is an uncompressed tar) as
// an OCI image and returns its manifest descriptor.
func pushImage(t *testing.T, store content.Pusher, layers ...[]byte) ocispec.Descriptor {
	t.Helper()
	m := ocispec.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageManifest}
	m.Config = push(t, store, ocispec.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`))
	for _, l := range layers {
		mt := ocispec.MediaTypeImageLayer
		if bytes.HasPrefix(l, []byte{0x1f, 0x8b}) {
			mt = ocispec.MediaTypeImageLayerGzip
		}
		m.Layers = append(m.Layers, push(t, store, mt, l))
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return push(t, store, ocispec.MediaTypeImageManifest, raw)
}

var testModelFiles = map[string]string{
	"model.safetensors": "weights-v1", "config.json": `{"layers":2}`, "tokenizer.json": "tok", "sub/merges.txt": "a b",
}

// pushTestPack pushes testModelFiles as a ModelPack and returns its files as
// ManifestFiles reads them back.
func pushTestPack(t *testing.T, store content.Storage) (ocispec.Descriptor, []File) {
	t.Helper()
	p, err := Read(writeModel(t, testModelFiles), "opt")
	if err != nil {
		t.Fatal(err)
	}
	desc, err := Push(context.Background(), store, p)
	if err != nil {
		t.Fatal(err)
	}
	files, err := ManifestFiles(context.Background(), store, desc)
	if err != nil {
		t.Fatal(err)
	}
	return desc, files
}

// baseLayer is a busybox-like base: files outside /models, a hard link among
// them, which the verification never reads as model files.
func baseLayer(t *testing.T) []byte {
	return tarLayer(t, true,
		tarEntry{name: "bin/", typ: tar.TypeDir}, file("bin/busybox", "elf"),
		tarEntry{name: "bin/sh", link: "bin/busybox", typ: tar.TypeLink},
		file("etc/passwd", "root:x:0:0"))
}

// modelLayer is the files of testModelFiles under /models, with overrides
// applied (an empty body drops the file) plus a .gitattributes the ModelPack
// never packs.
func modelLayer(t *testing.T, overrides map[string]string) []byte {
	entries := []tarEntry{{name: "models/", typ: tar.TypeDir}, {name: "models/sub/", typ: tar.TypeDir}, file("models/.gitattributes", "*.bin lfs")}
	merged := map[string]string{}
	for p, b := range testModelFiles {
		merged[p] = b
	}
	for p, b := range overrides {
		merged[p] = b
	}
	paths := make([]string, 0, len(merged))
	for p := range merged {
		paths = append(paths, p)
	}
	sort.Strings(paths) // the same files are the same layer digest
	for _, p := range paths {
		if b := merged[p]; b != "" {
			entries = append(entries, file("models/"+p, b))
		}
	}
	return tarLayer(t, true, entries...)
}

func TestManifestFilesReadsAForgeModelPack(t *testing.T) {
	_, files := pushTestPack(t, memory.New())
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
		sum := sha256.Sum256([]byte(testModelFiles[f.Path]))
		if f.Digest != "sha256:"+hex.EncodeToString(sum[:]) || f.Size != int64(len(testModelFiles[f.Path])) {
			t.Errorf("%s: digest %s size %d, want the file's", f.Path, f.Digest, f.Size)
		}
	}
	if got := strings.Join(paths, ","); got != "config.json,model.safetensors,sub/merges.txt,tokenizer.json" {
		t.Fatalf("ModelPack files = %s", got)
	}
}

// TestManifestFilesReadsATarModelPack: another packer's tar layers are
// streamed and listed, so a ModelPack forge did not push still verifies.
func TestManifestFilesReadsATarModelPack(t *testing.T) {
	store := memory.New()
	layer := push(t, store, "application/vnd.cncf.model.weight.v1.tar", tarLayer(t, false, file("model.safetensors", "w"), file("config.json", "{}")))
	raw, _ := json.Marshal(ocispec.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageManifest,
		Config: push(t, store, ConfigMediaType, []byte("{}")), Layers: []ocispec.Descriptor{layer}})
	files, err := ManifestFiles(context.Background(), store, push(t, store, ocispec.MediaTypeImageManifest, raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path != "config.json" || files[1].Path != "model.safetensors" || files[1].Size != 1 {
		t.Fatalf("files = %+v", files)
	}
}

func TestVerifyModelcarAcceptsTheSameFiles(t *testing.T) {
	store := memory.New()
	_, want := pushTestPack(t, store)
	car := pushImage(t, store, baseLayer(t), modelLayer(t, nil))
	if err := VerifyModelcar(context.Background(), store, car, want, nil); err != nil {
		t.Fatalf("a modelcar of the ModelPack's files was refused: %v", err)
	}
}

func TestVerifyModelcarAcceptsHardlinksAcrossLayers(t *testing.T) {
	for _, sameLayer := range []bool{false, true} {
		t.Run(map[bool]string{false: "lower layer", true: "same layer"}[sameLayer], func(t *testing.T) {
			store := memory.New()
			pack, err := Read(writeModel(t, map[string]string{"a": "weights", "b": "weights", "c": "weights"}), "opt")
			if err != nil {
				t.Fatal(err)
			}
			desc, err := Push(context.Background(), store, pack)
			if err != nil {
				t.Fatal(err)
			}
			want, err := ManifestFiles(context.Background(), store, desc)
			if err != nil {
				t.Fatal(err)
			}
			entries := []tarEntry{
				file("models/a", "weights"),
				{name: "models/b", link: "models/a", typ: tar.TypeLink},
				{name: "models/c", link: "models/b", typ: tar.TypeLink},
			}
			layers := [][]byte{tarLayer(t, true, entries...)}
			if !sameLayer {
				layers = [][]byte{tarLayer(t, true, entries[0]), tarLayer(t, true, entries[1:]...)}
			}
			car := pushImage(t, store, layers...)
			cache := NewLayerCache(t.TempDir())
			for range 2 {
				if err := VerifyModelcar(context.Background(), store, car, want, cache); err != nil {
					t.Fatalf("matching hard-linked files were refused: %v", err)
				}
			}
		})
	}
}

// TestVerifyModelcarRefusesOtherFiles: every way a modelcar can hold other
// weights is refused, naming the first differing file.
//
// Mutation that fails it: compare paths only (drop the digest check), or skip
// the extra-file check, in compareModelFiles.
func TestVerifyModelcarRefusesOtherFiles(t *testing.T) {
	cases := map[string]struct {
		layers func(t *testing.T) [][]byte
		want   string
	}{
		"different weights": {func(t *testing.T) [][]byte {
			return [][]byte{baseLayer(t), modelLayer(t, map[string]string{"model.safetensors": "weights-v2"})}
		}, "/models/model.safetensors differs"},
		"extra file": {func(t *testing.T) [][]byte {
			return [][]byte{baseLayer(t), modelLayer(t, map[string]string{"adapter.safetensors": "lora"})}
		}, "the modelcar holds /models/adapter.safetensors, which the ModelPack does not"},
		"missing file": {func(t *testing.T) [][]byte {
			return [][]byte{baseLayer(t), modelLayer(t, map[string]string{"tokenizer.json": ""})}
		}, "/models/tokenizer.json is missing from the modelcar"},
		"first of several, by path": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, map[string]string{"config.json": "{}", "tokenizer.json": "other"})}
		}, "/models/config.json differs: the modelcar holds sha256:"},
		"whited out by an upper layer": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, nil), tarLayer(t, false, tarEntry{name: "models/sub/.wh.merges.txt", typ: tar.TypeReg})}
		}, "/models/sub/merges.txt is missing"},
		"opaque directory in an upper layer": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, nil), tarLayer(t, true, tarEntry{name: "models/sub/.wh..wh..opq", typ: tar.TypeReg}, file("models/sub/other.txt", "x"))}
		}, "/models/sub/merges.txt is missing"},
		"overwritten by an upper layer": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, nil), tarLayer(t, true, file("models/model.safetensors", "poisoned"))}
		}, "/models/model.safetensors differs"},
		"a symlink in place of a file": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, map[string]string{"config.json": ""}), tarLayer(t, true, tarEntry{name: "models/config.json", link: "/etc/passwd", typ: tar.TypeSymlink})}
		}, "/models/config.json is a symlink to /etc/passwd"},
		"a hard link out of /models": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, map[string]string{"config.json": ""}), tarLayer(t, true, file("etc/config.json", `{"layers":2}`), tarEntry{name: "models/config.json", link: "etc/other", typ: tar.TypeLink})}
		}, "/models/config.json is a hard link to /etc/other"},
		"a hard link out of /models to a lower layer": {func(t *testing.T) [][]byte {
			return [][]byte{tarLayer(t, true, file("etc/config.json", `{"layers":2}`)), modelLayer(t, map[string]string{"config.json": ""}), tarLayer(t, true, tarEntry{name: "models/config.json", link: "etc/config.json", typ: tar.TypeLink})}
		}, "/models/config.json is a hard link to /etc/config.json, outside /models"},
		"a hard link to a missing in-tree file": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, map[string]string{"config.json": ""}), tarLayer(t, true, tarEntry{name: "models/config.json", link: "models/missing", typ: tar.TypeLink})}
		}, "/models/config.json is a hard link to /models/missing, which is not an available regular file"},
		"models is a symlink": {func(t *testing.T) [][]byte {
			return [][]byte{tarLayer(t, true, tarEntry{name: "models", link: "/data", typ: tar.TypeSymlink})}
		}, "/models is a symlink, not a directory"},
		"no /models": {func(t *testing.T) [][]byte { return [][]byte{baseLayer(t)} }, "holds no files under /models"},
		"models removed by an upper layer": {func(t *testing.T) [][]byte {
			return [][]byte{modelLayer(t, nil), tarLayer(t, false, tarEntry{name: ".wh.models", typ: tar.TypeReg})}
		}, "holds no files under /models"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store := memory.New()
			_, want := pushTestPack(t, store)
			car := pushImage(t, store, tc.layers(t)...)
			err := VerifyModelcar(context.Background(), store, car, want, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestVerifyModelcarAppliesLayersInOrder: an upper layer that restores the
// right bytes, or a same-layer file beside its own opaque marker, is what the
// container sees, so it verifies.
func TestVerifyModelcarAppliesLayersInOrder(t *testing.T) {
	store := memory.New()
	_, want := pushTestPack(t, store)
	car := pushImage(t, store,
		modelLayer(t, map[string]string{"model.safetensors": "stale", "tokenizer.json": "stale"}),
		tarLayer(t, true, file("models/model.safetensors", "weights-v1")),
		tarLayer(t, true, tarEntry{name: "models/.wh.tokenizer.json", typ: tar.TypeReg}, file("models/tokenizer.json", "tok")),
		tarLayer(t, true, tarEntry{name: "models/sub/.wh..wh..opq", typ: tar.TypeReg}, file("models/sub/merges.txt", "a b")),
	)
	if err := VerifyModelcar(context.Background(), store, car, want, nil); err != nil {
		t.Fatal(err)
	}
}

// TestVerifyModelcarChecksEveryPlatform: an index verifies each image it
// lists (attestations skipped), naming the platform that differs.
func TestVerifyModelcarChecksEveryPlatform(t *testing.T) {
	store := memory.New()
	_, want := pushTestPack(t, store)
	amd := pushImage(t, store, modelLayer(t, nil))
	amd.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64"}
	arm := pushImage(t, store, modelLayer(t, map[string]string{"model.safetensors": "arm"}))
	arm.Platform = &ocispec.Platform{OS: "linux", Architecture: "arm64"}
	att := push(t, store, ocispec.MediaTypeImageManifest, []byte(`{"schemaVersion":2,"layers":[{"mediaType":"application/vnd.in-toto+json","digest":"sha256:`+strings.Repeat("0", 64)+`","size":1}]}`))
	att.Platform = &ocispec.Platform{OS: "unknown", Architecture: "unknown"}
	index := func(ms ...ocispec.Descriptor) ocispec.Descriptor {
		raw, _ := json.Marshal(ocispec.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageIndex, Manifests: ms})
		return push(t, store, ocispec.MediaTypeImageIndex, raw)
	}
	if err := VerifyModelcar(context.Background(), store, index(amd, att), want, nil); err != nil {
		t.Fatalf("a matching index was refused: %v", err)
	}
	err := VerifyModelcar(context.Background(), store, index(amd, arm, att), want, nil)
	if err == nil || !strings.Contains(err.Error(), "platform linux/arm64: /models/model.safetensors differs") {
		t.Fatalf("err = %v, want arm64 refused", err)
	}
}

// countingFetcher counts the layer blobs fetched through it.
type countingFetcher struct {
	content.Fetcher
	layers atomic.Int32
}

func (c *countingFetcher) Fetch(ctx context.Context, d ocispec.Descriptor) (io.ReadCloser, error) {
	if isTarMediaType(d.MediaType) {
		c.layers.Add(1)
	}
	return c.Fetcher.Fetch(ctx, d)
}

// TestVerifyModelcarCachesLayersByDigest: a layer read once is not streamed
// again, and a cached listing still judges the files.
func TestVerifyModelcarCachesLayersByDigest(t *testing.T) {
	store := memory.New()
	_, want := pushTestPack(t, store)
	cache := NewLayerCache(t.TempDir())
	f := &countingFetcher{Fetcher: store}
	good := pushImage(t, store, baseLayer(t), modelLayer(t, nil))
	if err := VerifyModelcar(context.Background(), f, good, want, cache); err != nil {
		t.Fatal(err)
	}
	if n := f.layers.Load(); n != 2 {
		t.Fatalf("first verification streamed %d layers, want 2", n)
	}
	// A rebuild on the same model layer, with a new top layer: only that streams.
	rebuilt := pushImage(t, store, baseLayer(t), modelLayer(t, nil), tarLayer(t, true, file("models/model.safetensors", "poisoned")))
	err := VerifyModelcar(context.Background(), f, rebuilt, want, cache)
	if err == nil || !strings.Contains(err.Error(), "/models/model.safetensors differs") {
		t.Fatalf("err = %v, want the poisoned layer refused", err)
	}
	if n := f.layers.Load(); n != 3 {
		t.Fatalf("after the rebuild %d layers were streamed, want 3 (two from the cache)", n)
	}
}

// corruptFetcher serves every layer with its last content byte changed: a
// valid tar of other bytes than the layer digest names.
type corruptFetcher struct{ content.Fetcher }

func (c corruptFetcher) Fetch(ctx context.Context, d ocispec.Descriptor) (io.ReadCloser, error) {
	rc, err := c.Fetcher.Fetch(ctx, d)
	if err != nil || !isTarMediaType(d.MediaType) {
		return rc, err
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return nil, err
	}
	i := bytes.LastIndexByte(b, 'a')
	b[i] = 'b'
	return io.NopCloser(bytes.NewReader(b)), nil
}

// TestVerifyModelcarRefusesBytesThatAreNotTheLayer: a registry serving other
// bytes than the layer digest names is refused, and nothing is cached.
func TestVerifyModelcarRefusesBytesThatAreNotTheLayer(t *testing.T) {
	store := memory.New()
	_, want := pushTestPack(t, store)
	cache := NewLayerCache(t.TempDir())
	car := pushImage(t, store, tarLayer(t, false, file("models/a", strings.Repeat("a", 4096))))
	if err := VerifyModelcar(context.Background(), corruptFetcher{store}, car, want, cache); !errors.Is(err, content.ErrMismatchedDigest) {
		t.Fatalf("err = %v: a layer whose bytes do not match its digest was trusted", err)
	}
	var m ocispec.Manifest
	raw, _ := content.FetchAll(context.Background(), store, car)
	_ = json.Unmarshal(raw, &m)
	if _, ok := cache.get(m.Layers[0].Digest.String()); ok {
		t.Fatal("an unverified layer listing was cached")
	}
}

// patternReader yields n bytes of a fixed pattern without holding them.
type patternReader struct{ n, off int64 }

func (p *patternReader) Read(b []byte) (int, error) {
	if p.off >= p.n {
		return 0, io.EOF
	}
	if rem := p.n - p.off; int64(len(b)) > rem {
		b = b[:rem]
	}
	for i := range b {
		b[i] = byte((p.off + int64(i)) % 251)
	}
	p.off += int64(len(b))
	return len(b), nil
}

// streamFetcher serves one generated tar layer, built as it is read.
type streamFetcher struct {
	content.Fetcher
	layer ocispec.Descriptor
	gen   func(io.Writer) error
}

func (s streamFetcher) Fetch(ctx context.Context, d ocispec.Descriptor) (io.ReadCloser, error) {
	if d.Digest != s.layer.Digest {
		return s.Fetcher.Fetch(ctx, d)
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(s.gen(pw)) }()
	return pr, nil
}

// TestVerifyModelcarStreamsALargeFile: a weight file far larger than what the
// verification allocates is hashed as its tar entry streams past.
//
// Mutation that fails it: io.ReadAll a layer (or a tar entry) in streamLayer
// or walkLayer.
func TestVerifyModelcarStreamsALargeFile(t *testing.T) {
	const size = 64 << 20
	gen := func(w io.Writer) error {
		tw := tar.NewWriter(w)
		if err := tw.WriteHeader(&tar.Header{Name: "models/model.safetensors", Typeflag: tar.TypeReg, Mode: 0o644, Size: size}); err != nil {
			return err
		}
		if _, err := io.Copy(tw, &patternReader{n: size}); err != nil {
			return err
		}
		return tw.Close()
	}
	layerHash, counter := sha256.New(), &byteCounter{}
	if err := gen(io.MultiWriter(layerHash, counter)); err != nil {
		t.Fatal(err)
	}
	fileHash := sha256.New()
	if _, err := io.Copy(fileHash, &patternReader{n: size}); err != nil {
		t.Fatal(err)
	}
	store := memory.New()
	layer := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageLayer, Digest: digest.NewDigestFromBytes(digest.SHA256, layerHash.Sum(nil)), Size: counter.n}
	m := ocispec.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageManifest,
		Config: push(t, store, ocispec.MediaTypeImageConfig, []byte("{}")), Layers: []ocispec.Descriptor{layer}}
	raw, _ := json.Marshal(m)
	car := push(t, store, ocispec.MediaTypeImageManifest, raw)
	want := []File{{Path: "model.safetensors", Digest: "sha256:" + hex.EncodeToString(fileHash.Sum(nil)), Size: size}}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := VerifyModelcar(context.Background(), streamFetcher{Fetcher: store, layer: layer, gen: gen}, car, want, nil); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > size/8 {
		t.Fatalf("verifying a %d MiB file allocated %d MiB: the layer was buffered, not streamed", size>>20, alloc>>20)
	}
}

type byteCounter struct{ n int64 }

func (c *byteCounter) Write(b []byte) (int, error) { c.n += int64(len(b)); return len(b), nil }

// TestVerifyModelcarRefOverARegistry runs the cut's entry point against a
// registry over HTTP: the ModelPack `forge ml model push` writes and a
// modelcar of the same files verify, and a modelcar of other weights does not.
func TestVerifyModelcarRefOverARegistry(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("HOME", cacheHome)
	t.Setenv("LocalAppData", cacheHome)
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	packRepo, err := NewRepository(u.Host + "/acme/models/opt")
	if err != nil {
		t.Fatal(err)
	}
	carRepo, err := NewRepository(u.Host + "/acme/modelcars/opt")
	if err != nil {
		t.Fatal(err)
	}
	pack, _ := pushTestPack(t, packRepo)
	good := pushImage(t, carRepo, baseLayer(t), modelLayer(t, nil))
	bad := pushImage(t, carRepo, baseLayer(t), modelLayer(t, map[string]string{"model.safetensors": "weights-v2"}))
	packRef := u.Host + "/acme/models/opt@" + pack.Digest.String()
	ctx := context.Background()
	if err := VerifyModelcarRef(ctx, packRef, u.Host+"/acme/modelcars/opt@"+good.Digest.String()); err != nil {
		t.Fatalf("a matching pair was refused: %v", err)
	}
	err = VerifyModelcarRef(ctx, packRef, u.Host+"/acme/modelcars/opt@"+bad.Digest.String())
	if err == nil || !strings.Contains(err.Error(), "/models/model.safetensors differs") {
		t.Fatalf("err = %v, want the differing weights named", err)
	}
	missing := u.Host + "/acme/modelcars/opt@sha256:" + strings.Repeat("0", 64)
	if err := VerifyModelcarRef(ctx, packRef, missing); err == nil || !strings.Contains(err.Error(), "resolve modelcar") {
		t.Fatalf("err = %v, want an unresolvable modelcar refused", err)
	}
	if err := VerifyModelcarRef(ctx, "no-digest/x", missing); err == nil {
		t.Fatal("an unpinned ModelPack was accepted")
	}
}
