package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/vulnscan"
	"github.com/reliant-labs/forge/pkg/hostedbundle"
	"github.com/reliant-labs/forge/pkg/release"
)

// treeSyft is a fake syft that records the files of the directory it is given.
type treeSyft struct {
	dirs  []string
	files []string
}

func (f *treeSyft) Run(_ context.Context, _ string, args, _ []string) ([]byte, error) {
	dir, ok := strings.CutPrefix(args[1], "dir:")
	if !ok {
		return []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6"}`), nil
	}
	f.dirs = append(f.dirs, dir)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			f.files = append(f.files, filepath.ToSlash(rel))
		}
		return err
	})
	return []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6"}`), err
}

// siteCase is one hosted site cut into a release: its files, in the project's
// site/ directory, and how it is declared.
type siteCase struct {
	files   map[string]string // relative to the project
	declare func(*FrontendEntity)
	carried string // the earlier release that published the site
	after   func(t *testing.T, project string)
	// records is sbomCut.PublishedSites; nil says yes, unless the env has
	// noControlPlane to ask.
	records        func(context.Context) (bool, error)
	noControlPlane bool
}

// cutSite publishes the site as the hosted push does (without a registry) and
// runs the cut's SBOM step over it.
func cutSite(t *testing.T, tc siteCase) (*release.SBOMRef, *treeSyft, string) {
	t.Helper()
	project := newLedgerTestProject(t, "onepage")
	fake := &treeSyft{}
	useFakeSyft(t, nil, t.TempDir())
	sbomRunner = fake
	for rel, body := range tc.files {
		writeSiteFile(t, project, rel, body)
	}
	fe := FrontendEntity{Name: "web", Type: frontendTypeStatic, Path: "site", PublicDir: ".",
		Image: "registry.example.com/acme/web", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted}}
	if tc.declare != nil {
		tc.declare(&fe)
	}
	e := &KCLEntities{Project: "onepage", Frontends: []FrontendEntity{fe}}
	published := fe
	published.Project = e.Project
	version := "v1.0.0"
	if tc.carried != "" {
		version = tc.carried
	}
	digest := sha("w")
	if fe.BuildCmd == nil && !fileExists(filepath.Join(project, "site", "package.json")) {
		tree, _, err := deploytarget.BuildStaticSiteTree(context.Background(), project, hostedSiteRelease(published, "prod", version))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(tree) })
		layer, err := deploytarget.PackStaticSiteTree(tree)
		if err != nil {
			t.Fatal(err)
		}
		art, err := hostedbundle.SiteArtifact(layer)
		if err != nil {
			t.Fatal(err)
		}
		digest = art.Digest
	}
	if tc.after != nil {
		tc.after(t, project)
	}
	key := hostedStaticDestinationForDecl(e, fe.Image)
	site := sbomTestImage(digest)
	site.CarriedFrom = tc.carried
	artifacts := map[string]release.Artifact{key: site}
	records := tc.records
	if records == nil && !tc.noControlPlane {
		records = func(context.Context) (bool, error) { return true, nil }
	}
	var warn bytes.Buffer
	generateReleaseSBOMs(context.Background(), sbomCut{ProjectDir: project, Env: "prod", Version: "v1.0.0", Entities: e, PublishedSites: records}, artifacts, &warn)
	for _, dir := range fake.dirs {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("the assembled copy %s was left behind (%v)", dir, err)
		}
	}
	return artifacts[key].SBOM, fake, warn.String()
}

func writeSiteFile(t *testing.T, project, rel, body string) {
	t.Helper()
	p := filepath.Join(project, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A folder published as it is, with no lockfile, gets an SBOM of exactly the
// files it publishes. Nothing that stays home is read.
func TestSiteSBOM_UnbuiltFolderIsScannedAsPublished(t *testing.T) {
	files := map[string]string{
		"site/index.html": "<h1>hi</h1>", "site/app/package-lock.json": "{}", "site/app/package.json": "{}",
		"site/.well-known/security.txt": "Contact: x", "site/secrets/package-lock.json": "{}",
		"site/deploy/package-lock.json": "{}", "site/.git/package-lock.json": "{}", "site/.env": "KEY=1",
		"site/AGENTS.md": "notes", "site/node_modules/x/package.json": "{}",
	}
	want := []string{".well-known/forge-release.json", ".well-known/security.txt", "app/package-lock.json", "app/package.json", "index.html"}
	for _, carried := range []string{"", "v0.9.0"} {
		ref, fake, warn := cutSite(t, siteCase{files: files, carried: carried})
		if ref == nil || ref.Status != release.SBOMStatusOK || !ref.HasSBOM() || ref.Source != release.SBOMSourcePublishedSite {
			t.Fatalf("carried %q: SBOM %+v\n%s", carried, ref, warn)
		}
		slices.Sort(fake.files)
		if !slices.Equal(fake.files, want) {
			t.Errorf("carried %q: syft read %q, want exactly the published files %q", carried, fake.files, want)
		}
		if ref.Coverage != "" || strings.Contains(warn, "warning") {
			t.Errorf("carried %q: a page with no script is noted incomplete: %q\n%s", carried, ref.Coverage, warn)
		}
	}
}

// A library copied into the page is in no SBOM, and the record says so.
func TestSiteSBOM_CopiedScriptIsNotCalledScanned(t *testing.T) {
	ref, _, warn := cutSite(t, siteCase{files: map[string]string{"site/index.html": "<h1>hi</h1>", "site/jquery.min.js": "/*! jQuery v1.8.0 */"}})
	if !ref.HasSBOM() {
		t.Fatalf("SBOM %+v\n%s", ref, warn)
	}
	if !strings.Contains(ref.Coverage, "jquery.min.js") || !strings.Contains(warn, "jquery.min.js") || !strings.Contains(warn, "NOT scanned") {
		t.Errorf("coverage %q and output do not say jquery.min.js was not scanned:\n%s", ref.Coverage, warn)
	}
	notes := vulnscan.CoverageNotes(&release.Release{Artifacts: map[string]release.Artifact{"web": {SBOM: ref}}})
	if len(notes) != 1 || !strings.Contains(notes[0], "jquery.min.js") {
		t.Errorf("the release's scan notes %q do not carry it", notes)
	}
}

// Every other site with no lockfile still has no SBOM, so provenance_sbom
// refuses it as before.
func TestSiteSBOM_StillUnavailable(t *testing.T) {
	page := "<h1>hi</h1>"
	for name, tc := range map[string]struct {
		siteCase
		says string
	}{
		"a package.json":          {siteCase{files: map[string]string{"site/index.html": page, "site/package.json": "{}"}}, "has no lockfile"},
		"a package.json above it": {siteCase{files: map[string]string{"site/index.html": page, "package.json": "{}"}}, "has no lockfile"},
		"a build": {siteCase{files: map[string]string{"site/index.html": page},
			declare: func(fe *FrontendEntity) { fe.BuildCmd = []string{"hugo"} }}, "has no lockfile"},
		"a built output directory": {siteCase{files: map[string]string{"site/dist/index.html": page},
			declare: func(fe *FrontendEntity) { fe.PublicDir = "dist" }}, "has no lockfile"},
		"a bundle of built files": {siteCase{files: map[string]string{"site/index.html": page, "built/a.html": page},
			declare: func(fe *FrontendEntity) { fe.Bundle = []BundleDir{{Src: "built", Dest: "docs"}} }}, "has no lockfile"},
		"another frontend type": {siteCase{files: map[string]string{"site/index.html": page, "site/package.json": "{}"},
			declare: func(fe *FrontendEntity) { fe.Type = "vite" }}, "has no lockfile"},
		"a published package.json with no lockfile": {siteCase{files: map[string]string{"site/index.html": page, "site/vendor/lib/package.json": "{}"}}, "vendor/lib/package.json"},
		"files changed since it was published": {siteCase{files: map[string]string{"site/index.html": page},
			after: func(t *testing.T, project string) { writeSiteFile(t, project, "site/index.html", "<h1>other</h1>") }}, "not the ones this release published"},
	} {
		t.Run(name, func(t *testing.T) {
			ref, fake, warn := cutSite(t, tc.siteCase)
			if ref == nil || ref.HasSBOM() || ref.Status != release.SBOMStatusUnavailable || !strings.Contains(ref.Reason, tc.says) {
				t.Errorf("SBOM %+v, want unavailable saying %q\n%s", ref, tc.says, warn)
			}
			if len(fake.dirs) != 0 {
				t.Errorf("syft scanned %q", fake.dirs)
			}
		})
	}
}

// Its published files are read only where the control plane says it records
// such an SBOM. Everywhere else the site has none, as before.
func TestSiteSBOM_OnlyWhereTheControlPlaneRecordsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		siteCase
		says string
	}{
		"not for this org":   {siteCase{records: func(context.Context) (bool, error) { return false, nil }}, "does not record an SBOM of such a site for this organization"},
		"could not be asked": {siteCase{records: func(context.Context) (bool, error) { return false, errors.New("control plane is down") }}, "control plane is down"},
		"no control plane":   {siteCase{noControlPlane: true}, "has no lockfile"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.files = map[string]string{"site/index.html": "<h1>hi</h1>"}
			ref, fake, warn := cutSite(t, tc.siteCase)
			if ref == nil || ref.HasSBOM() || ref.Status != release.SBOMStatusUnavailable || ref.Source != release.SBOMSourceLockfile || !strings.Contains(ref.Reason, tc.says) {
				t.Errorf("SBOM %+v, want unavailable saying %q\n%s", ref, tc.says, warn)
			}
			if len(fake.dirs) != 0 {
				t.Errorf("syft scanned %q", fake.dirs)
			}
		})
	}
}

// A lockfile still wins: the site is described by it, as before.
func TestSiteSBOM_LockfileIsStillTheSource(t *testing.T) {
	ref, fake, warn := cutSite(t, siteCase{files: map[string]string{"site/index.html": "<h1>hi</h1>", "site/package-lock.json": "{}"}})
	if !ref.HasSBOM() || ref.Source != release.SBOMSourceLockfile || len(fake.dirs) != 0 {
		t.Errorf("SBOM %+v (dir scans %q), want one from the lockfile\n%s", ref, fake.dirs, warn)
	}
}
