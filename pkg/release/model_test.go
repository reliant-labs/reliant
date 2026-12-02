package release

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func modelTestRelease() Release {
	pack, car := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	app := "sha256:" + strings.Repeat("c", 64)
	r := Release{Version: "v14", CreatedAt: time.Unix(0, 0).UTC(), Artifacts: map[string]Artifact{
		"registry.example/acme/api": {Kind: KindOCI, Mode: ModeShared, Digests: map[string]string{SharedVariant: app}},
	}}
	n, a := ModelArtifact("registry.example/acme/models/support-assistant", ModelVariant("support-assistant"), pack, nil)
	r.Artifacts[n] = a
	n, a = ModelArtifact("registry.example/acme/modelcars/support-assistant", ModelcarVariant("support-assistant"), car, []string{"linux/amd64"})
	r.Artifacts[n] = a
	return r
}

func TestModelArtifactsAreValidVariantsOutsideSharedPins(t *testing.T) {
	r := modelTestRelease()
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if pins := r.SharedDigests(); len(pins) != 1 || pins["registry.example/acme/api"] == "" {
		t.Fatalf("a model digest must never be a workload image pin: %v", pins)
	}
	if err := r.CheckPins("", r.SharedDigests()); err != nil {
		t.Fatalf("a persistent env must accept a release carrying models: %v", err)
	}
	got := r.Models()
	want := ModelRecord{Name: "support-assistant", Repository: "registry.example/acme/models/support-assistant", Digest: "sha256:" + strings.Repeat("a", 64),
		ModelcarRepository: "registry.example/acme/modelcars/support-assistant", ModelcarDigest: "sha256:" + strings.Repeat("b", 64)}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Models() = %+v", got)
	}
}

// TestModelReleaseDecodesStrictlyWithExistingFields pins the wire rule: a
// release that carries models encodes only fields every older strict
// decoder knows, so a control plane pinned to an older forge accepts it.
func TestModelReleaseDecodesStrictlyWithExistingFields(t *testing.T) {
	b, err := json.Marshal(modelTestRelease())
	if err != nil {
		t.Fatal(err)
	}
	// The pre-model Artifact wire shape, spelled out: a new field on it
	// would make this decode fail.
	type oldArtifact struct {
		Kind      Kind              `json:"kind"`
		Mode      Mode              `json:"mode"`
		Digests   map[string]string `json:"digests,omitempty"`
		Platforms []string          `json:"platforms,omitempty"`
	}
	var doc struct {
		Version   string                 `json:"release"`
		Git       json.RawMessage        `json:"git"`
		CreatedAt time.Time              `json:"created_at"`
		Artifacts map[string]oldArtifact `json:"artifacts"`
		Run       json.RawMessage        `json:"run"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&doc); err != nil {
		t.Fatalf("model release uses a field an older decoder predates: %v\n%s", err, b)
	}
	var back Release
	if err := json.Unmarshal(b, &back); err != nil || len(back.Models()) != 1 {
		t.Fatalf("round trip lost the model: %v", err)
	}
}

func TestModelsSkipsOrphanModelcarAndOtherVariants(t *testing.T) {
	r := modelTestRelease()
	delete(r.Artifacts, VariantArtifactName("registry.example/acme/models/support-assistant", ModelVariant("support-assistant")))
	r.Artifacts[VariantArtifactName("registry.example/acme/api", CoverVariant)] = Artifact{Kind: KindOCI, Mode: ModeVariant, Digests: map[string]string{CoverVariant: "sha256:" + strings.Repeat("d", 64)}}
	if got := r.Models(); len(got) != 0 {
		t.Fatalf("a modelcar or cover build alone is not a model: %+v", got)
	}
}
