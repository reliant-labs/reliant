package deploytarget

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oras.land/oras-go/v2/content/memory"
)

// The digest AssembleUnbuiltSite answers is the one the push records for the
// same frontend, and a frontend that is built is refused before anything runs.
func TestAssembleUnbuiltSite(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "index.html"), []byte("<h1>hi</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	fe := StaticSiteFrontend{Name: "web", Path: ".", Static: true, Project: "p", Env: "prod", Release: "v1.0.0",
		StripRuntimeConfig: true, Spec: StaticSiteSpec{PublicDir: "."}}

	pushed, _, err := BuildStaticSiteTree(context.Background(), project, fe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(pushed) })
	layer, err := PackStaticSiteTree(pushed)
	if err != nil {
		t.Fatal(err)
	}
	want, err := pushStaticSite(context.Background(), memory.New(), layer)
	if err != nil {
		t.Fatal(err)
	}
	got, err := AssembleUnbuiltSite(context.Background(), project, fe, filepath.Join(t.TempDir(), "site"))
	if err != nil || got != want {
		t.Errorf("digest %q (%v), want the pushed %q", got, err, want)
	}

	fe.BuildCmd = []string{"hugo"}
	if _, err := AssembleUnbuiltSite(context.Background(), project, fe, filepath.Join(t.TempDir(), "site")); err == nil || !strings.Contains(err.Error(), "it is built") {
		t.Errorf("a built site: %v, want a refusal", err)
	}
}
