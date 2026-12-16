package modelpack

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
)

func writeModel(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPushIsOneLayerPerFileAndDeterministic(t *testing.T) {
	dir := writeModel(t, map[string]string{
		"model.safetensors": "weights", "config.json": "{}", "tokenizer.json": "tok", "README.md": "hi",
		".git/HEAD": "ignored", "sub/extra.py": "print()",
	})
	p, err := Read(dir, "support-assistant")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := memory.New()
	desc, err := Push(ctx, store, p)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Push(ctx, memory.New(), p)
	if err != nil || again.Digest != desc.Digest {
		t.Fatalf("re-push of the same files changed the digest: %s vs %s (%v)", again.Digest, desc.Digest, err)
	}
	raw, err := content.FetchAll(ctx, store, desc)
	if err != nil {
		t.Fatal(err)
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ArtifactType != ArtifactType || m.Config.MediaType != ConfigMediaType || m.Annotations[AnnotationModelName] != "support-assistant" {
		t.Fatalf("manifest header: %+v", m)
	}
	got := map[string]string{}
	for _, l := range m.Layers {
		got[l.Annotations[AnnotationFilepath]] = l.MediaType
		rc, err := store.Fetch(ctx, l)
		if err != nil {
			t.Fatalf("layer %s not pushed: %v", l.Annotations[AnnotationFilepath], err)
		}
		_, _ = io.Copy(io.Discard, rc)
		_ = rc.Close()
	}
	want := map[string]string{"README.md": MediaTypeDoc, "config.json": MediaTypeWeightConfig, "model.safetensors": MediaTypeWeight, "sub/extra.py": MediaTypeCode, "tokenizer.json": MediaTypeWeightConfig}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("layers = %v, want %v", got, want)
	}
	if p.Format != "safetensors" || len(p.Pickles) != 0 {
		t.Fatalf("format %q pickles %v", p.Format, p.Pickles)
	}
}

func TestReadFlagsPickleAndRefusesEmptyAndSymlink(t *testing.T) {
	p, err := Read(writeModel(t, map[string]string{"pytorch_model.bin": "x", "config.json": "{}"}), "m")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Pickles; len(got) != 1 || got[0] != "pytorch_model.bin" || p.Format != "pickle" {
		t.Fatalf("pickles %v format %q", got, p.Format)
	}
	if _, err := Read(t.TempDir(), "m"); err == nil {
		t.Fatal("an empty directory was packed")
	}
	dir := writeModel(t, map[string]string{"config.json": "{}"})
	if err := os.Symlink("/etc/hostname", filepath.Join(dir, "link")); err != nil {
		t.Skip("symlinks unavailable: ", err)
	}
	if _, err := Read(dir, "m"); err == nil {
		t.Fatal("a symlink was followed")
	}
}

func TestNewRepositoryRefusesTagAndDigest(t *testing.T) {
	for _, ref := range []string{"registry.example/m:v1", "registry.example/m@sha256:abc"} {
		if _, err := NewRepository(ref); err == nil {
			t.Errorf("%s accepted as a push repository", ref)
		}
	}
	if _, err := ResolveDigest(context.Background(), "registry.example/m:v1"); err == nil {
		t.Error("a tag was resolved")
	}
}
