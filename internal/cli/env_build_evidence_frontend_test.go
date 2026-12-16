package cli

// An evidence seal binds a git-sourced frontend at the commit its release
// recorded (withReleaseFrontendSources): the bundle's render never resolves a
// GitSource, and without this every such env's seal was refused as
// "frontend <name> source is unresolved or overridden".

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/release"
)

func evidenceFrontendFixture() (*KCLEntities, release.Release, release.ConsumerKey) {
	entities := &KCLEntities{Frontends: []FrontendEntity{
		{Name: "web", Source: &config.GitSource{Repo: "github.com/acme/web", Ref: "v1.2.0", Subdir: "frontends/web"}},
		{Name: "docs", Path: "frontends/docs"},
	}}
	rel := release.Release{Version: "v1", Artifacts: map[string]release.Artifact{
		"web": {Kind: release.KindGit, Mode: release.ModeSource, Source: &release.Source{
			Repo: "github.com/acme/web", Ref: "v1.2.0", Subdir: "frontends/web", Commit: strings.Repeat("c", 40),
		}},
	}}
	return entities, rel, release.ConsumerKey{Cluster: snapshotFrontendCluster, Workload: "web"}
}

func TestEvidenceSealBindsAGitSourcedFrontendAtTheReleasePin(t *testing.T) {
	entities, rel, web := evidenceFrontendFixture()
	candidate := &release.Snapshot{
		Source:    release.Source{Repo: "github.com/acme/app", Commit: strings.Repeat("a", 40)},
		Consumers: []release.Consumer{{Key: web, Slots: []string{"frontend"}}},
		Artifacts: map[release.ArtifactID]release.SnapshotArtifact{},
	}

	// As rendered, the frontend has no commit: the seal is refused.
	if err := bindEvidenceSlots(context.Background(), candidate, entities, rel, nil); err == nil ||
		!strings.Contains(err.Error(), "frontend web source is unresolved or overridden") {
		t.Fatalf("unresolved render: err = %v, want the refusal", err)
	}

	resolved := withReleaseFrontendSources(entities, rel)
	if err := bindEvidenceSlots(context.Background(), candidate, resolved, rel, nil); err != nil {
		t.Fatalf("with the release's pin: %v", err)
	}
	if len(candidate.Bindings) != 1 {
		t.Fatalf("bindings = %+v", candidate.Bindings)
	}
	a := candidate.Artifacts[candidate.Bindings[0].Artifact]
	if a.Kind != release.KindGit || a.Location != "github.com/acme/web" || a.Content != strings.Repeat("c", 40) {
		t.Errorf("artifact = %+v, want web's source at the recorded commit", a)
	}
	if entities.Frontends[0].SourceCommit != "" {
		t.Error("the render's own entities were modified")
	}
	if resolved.Frontends[1].Name != "docs" || resolved.Frontends[1].SourceCommit != "" {
		t.Errorf("an in-repo frontend changed: %+v", resolved.Frontends[1])
	}
}

func TestWithReleaseFrontendSourcesBindsOnlyAMatchingPin(t *testing.T) {
	cases := map[string]func(*KCLEntities, *release.Release){
		"no pin recorded":      func(_ *KCLEntities, r *release.Release) { delete(r.Artifacts, "web") },
		"another ref":          func(e *KCLEntities, _ *release.Release) { e.Frontends[0].Source.Ref = "v1.3.0" },
		"another repository":   func(e *KCLEntities, _ *release.Release) { e.Frontends[0].Source.Repo = "github.com/acme/other" },
		"another subdirectory": func(e *KCLEntities, _ *release.Release) { e.Frontends[0].Source.Subdir = "web" },
		"an overridden source": func(e *KCLEntities, _ *release.Release) { e.Frontends[0].SourceOverridden = true },
		"a short recorded pin": func(_ *KCLEntities, r *release.Release) { r.Artifacts["web"].Source.Commit = "abc" },
		"not a git source pin": func(_ *KCLEntities, r *release.Release) {
			a := r.Artifacts["web"]
			a.Kind = release.KindOCI
			r.Artifacts["web"] = a
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			entities, rel, _ := evidenceFrontendFixture()
			mutate(entities, &rel)
			got := withReleaseFrontendSources(entities, rel)
			if got != entities {
				t.Errorf("entities were replaced: %+v", got.Frontends)
			}
			if got.Frontends[0].SourceCommit != "" {
				t.Errorf("SourceCommit = %q, want it left unresolved", got.Frontends[0].SourceCommit)
			}
		})
	}
	// A frontend the build already resolved keeps its own commit.
	entities, rel, _ := evidenceFrontendFixture()
	entities.Frontends[0].SourceCommit = strings.Repeat("d", 40)
	if got := withReleaseFrontendSources(entities, rel); got.Frontends[0].SourceCommit != strings.Repeat("d", 40) {
		t.Errorf("a resolved frontend's commit changed to %q", got.Frontends[0].SourceCommit)
	}
	if withReleaseFrontendSources(nil, rel) != nil {
		t.Error("nil entities must stay nil")
	}
}
