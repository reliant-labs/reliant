package hostedbundle_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/hostedbundle"
	"github.com/reliant-labs/forge/pkg/release"
)

func site() fstest.MapFS {
	return fstest.MapFS{
		"index.html":             {Data: []byte("<h1>Blog</h1>")},
		"hello/index.html":       {Data: []byte("<h1>Hello</h1>")},
		"feed.xml":               {Data: []byte("<rss/>")},
		"assets/og/hello.png":    {Data: []byte{0x89, 'P', 'N', 'G'}},
		"assets/logo/logo.png":   {Data: []byte{0x89, 'P', 'N', 'G', 1}},
		"sitemap.xml":            {Data: []byte("<urlset/>")},
		"robots.txt":             {Data: []byte("User-agent: *\n")},
		"hello/second/index.htm": {Data: []byte("x")},
	}
}

// The site release is byte-for-byte what `forge env deploy` pushes for the
// same tree: the same layer and the same manifest digest, so the operator
// reads it exactly as it reads the CLI's.
func TestSiteReleaseIsTheCLIs(t *testing.T) {
	fsys := site()
	dir := t.TempDir()
	for name, f := range fsys {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cliLayer, err := deploytarget.PackStaticSiteTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	layer, err := hostedbundle.PackSite(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(layer, cliLayer) {
		t.Fatal("PackSite and the CLI's packer disagree on the same tree")
	}
	art, err := hostedbundle.SiteArtifact(layer)
	if err != nil {
		t.Fatal(err)
	}
	if got := digest.FromBytes(art.Manifest).String(); got != art.Digest {
		t.Fatalf("Digest %s is not the manifest's %s", art.Digest, got)
	}
	// Every blob the manifest names is in Blobs.
	var m ocispec.Manifest
	if err := json.Unmarshal(art.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	if m.ArtifactType != hostedbundle.SiteArtifactType || len(m.Layers) != 1 || m.Layers[0].MediaType != hostedbundle.SiteLayerMediaType {
		t.Fatalf("manifest %s", art.Manifest)
	}
	want := map[digest.Digest]bool{m.Config.Digest: true, m.Layers[0].Digest: true}
	for _, b := range art.Blobs {
		if digest.FromBytes(b.Data) != b.Descriptor.Digest || int64(len(b.Data)) != b.Descriptor.Size {
			t.Fatalf("blob %s does not match its bytes", b.Descriptor.MediaType)
		}
		delete(want, b.Descriptor.Digest)
	}
	if len(want) != 0 {
		t.Fatalf("blobs missing: %v", want)
	}
}

func TestPackSiteIsDeterministicAndFilesOnly(t *testing.T) {
	a, err := hostedbundle.PackSite(site())
	if err != nil {
		t.Fatal(err)
	}
	b, err := hostedbundle.PackSite(site())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("the same tree packed twice differs")
	}
	gz, err := gzip.NewReader(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg || h.Mode != 0o644 || strings.HasPrefix(h.Name, "./") || !h.ModTime.IsZero() && h.ModTime.Unix() != 0 {
			t.Fatalf("entry %+v", h)
		}
		names = append(names, h.Name)
	}
	if strings.Join(names, ",") != "assets/logo/logo.png,assets/og/hello.png,feed.xml,hello/index.html,hello/second/index.htm,index.html,robots.txt,sitemap.xml" {
		t.Fatalf("entries %v", names)
	}
	if _, err := hostedbundle.PackSite(fstest.MapFS{}); err == nil {
		t.Fatal("an empty site packs")
	}
	if _, err := hostedbundle.PackSite(fstest.MapFS{"x": {Data: []byte("y"), Mode: os.ModeSymlink}}); err == nil {
		t.Fatal("PackSite accepted a symlink")
	}
}

const siteDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

func input() hostedbundle.StaticInput {
	return hostedbundle.StaticInput{
		Project: "reliant-gtm", Env: "blog", Kind: release.EnvPersistent, Release: "r1",
		CreatedAt: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		Sites: []hostedbundle.Site{{
			Name: "blog", ReleaseRepository: "registry.example.com/org-1/reliant-gtm/blog/static.v1",
			LiveDigest: siteDigest, Entrypoints: []string{"/index.html"},
		}},
	}
}

// The bundle is what a control plane records: its document validates and
// pins the site, its manifests layer passes the ingest gate and carries
// exactly one StaticSite in the hosted tree, and its blobs are what its
// manifest names.
func TestBuildStatic(t *testing.T) {
	b, err := hostedbundle.BuildStatic(context.Background(), input())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := release.DecodeBundleDoc(b.Config)
	if err != nil {
		t.Fatalf("decode the config a backend reads: %v", err)
	}
	if doc.Project != "reliant-gtm" || doc.Env != "blog" || doc.Release != "r1" {
		t.Fatalf("doc %+v", doc)
	}
	if doc.Pins.Images["registry.example.com/org-1/reliant-gtm/blog/static.v1"] != siteDigest {
		t.Fatalf("pins %+v", doc.Pins)
	}
	if _, err := release.ValidateManifestsLayer(bytes.NewReader(b.ManifestsLayer)); err != nil {
		t.Fatalf("the ingest gate refuses the layer: %v", err)
	}
	var staticSites int
	for _, o := range doc.Shape.Objects {
		if o.Kind == "StaticSite" {
			staticSites++
			if o.Name != "blog" {
				t.Fatalf("object %+v", o)
			}
		}
	}
	if staticSites != 1 || len(doc.Shape.Objects) != 1 {
		t.Fatalf("objects %+v", doc.Shape.Objects)
	}
	layerText := layerFiles(t, b.ManifestsLayer)
	var found bool
	for name, body := range layerText {
		if strings.HasPrefix(name, "manifests/hosted/") && strings.Contains(body, "kind: StaticSite") {
			found = true
			for _, want := range []string{"liveDigest: " + siteDigest, "releaseRepository: registry.example.com/org-1/reliant-gtm/blog/static.v1", "app.kubernetes.io/name: blog", "- /index.html"} {
				if !strings.Contains(body, want) {
					t.Fatalf("%s lacks %q:\n%s", name, want, body)
				}
			}
			if strings.Contains(body, "status:") {
				t.Fatalf("a declaration carries no status:\n%s", body)
			}
		}
	}
	if !found {
		t.Fatalf("no StaticSite in the hosted tree: %v", layerText)
	}
	if got := digest.FromBytes(b.Manifest).String(); got != b.Digest {
		t.Fatalf("Digest %s, manifest %s", b.Digest, got)
	}
	again, err := hostedbundle.BuildStatic(context.Background(), input())
	if err != nil || again.Digest != b.Digest {
		t.Fatalf("the same input built twice: %v %s %s", err, again.Digest, b.Digest)
	}
	if got := hostedbundle.Repository("registry.example.com/org-1/reliant-gtm", "blog"); got != "registry.example.com/org-1/reliant-gtm/bundle.v1/blog" {
		t.Fatal(got)
	}
}

func TestBuildStaticRefuses(t *testing.T) {
	for name, mutate := range map[string]func(*hostedbundle.StaticInput){
		"no release":       func(in *hostedbundle.StaticInput) { in.Release = "" },
		"no site":          func(in *hostedbundle.StaticInput) { in.Sites = nil },
		"no registry host": func(in *hostedbundle.StaticInput) { in.Sites[0].ReleaseRepository = "org-1/blog/static.v1" },
		"no digest":        func(in *hostedbundle.StaticInput) { in.Sites[0].LiveDigest = "latest" },
		"twice":            func(in *hostedbundle.StaticInput) { in.Sites = append(in.Sites, in.Sites[0]) },
		"no kind":          func(in *hostedbundle.StaticInput) { in.Kind = "" },
	} {
		t.Run(name, func(t *testing.T) {
			in := input()
			mutate(&in)
			if _, err := hostedbundle.BuildStatic(context.Background(), in); err == nil {
				t.Fatal("built")
			}
		})
	}
}

func layerFiles(t *testing.T, layer []byte) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(layer))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		out[h.Name] = string(body)
	}
}
