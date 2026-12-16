// Copyright (c) 2025 Reliant Labs

package launch

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
)

// A run of a published workflow version applies the presets its bundle
// holds, never its owner's own preset of the same name, and falls back only
// to the builtins: a published version is a closed bundle. Any other run keeps
// the owner's precedence.
func TestPublishedRunPresetsComeFromItsBundle(t *testing.T) {
	ctx := context.Background()
	desc := "the owner's own"
	presets := `[{"name":"triager","relative_path":".reliant/presets/triager.yaml","yaml_content":"name: triager\ndescription: published\n","content_hash":"h"}]`
	pin := db.PublishedCatalogPin("v1")
	repo := &MockPinnedWorkflowResolver{
		GetPinnedProjectCatalogFunc: func(_ context.Context, p string) (*db.PinnedCatalog, bool, error) {
			if p != pin {
				return nil, false, nil
			}
			return &db.PinnedCatalog{Presets: &presets, Published: &db.PublishedCatalogVersion{VersionID: "v1"}}, true, nil
		},
		GetPresetBySlugFunc: func(context.Context, string, string) (*db.Preset, error) {
			return &db.Preset{Name: "triager", Description: &desc}, nil
		},
		GetPresetBySlugAndProjectFunc: func(context.Context, string, string, string) (*db.Preset, error) {
			return &db.Preset{Name: "triager", Description: &desc}, nil
		},
	}

	p, err := loadPresetFromDB(ctx, repo, "owner", "project", "", pin, "triager")
	if err != nil || p.Description != "published" || p.Source != "published" {
		t.Fatalf("published run's preset = %+v, %v; want the bundle's", p, err)
	}
	if p, err := loadPresetFromDB(ctx, repo, "owner", "project", "", pin, "general"); err != nil || p.Source != "builtin" {
		t.Fatalf("a preset the bundle lacks = %+v, %v; want the builtin", p, err)
	}
	if p, err := loadPresetFromDB(ctx, repo, "owner", "project", "", "", "triager"); err != nil || p.Description != desc {
		t.Fatalf("an unpinned run's preset = %+v, %v; want the owner's", p, err)
	}
}
