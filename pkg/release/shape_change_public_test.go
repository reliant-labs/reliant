package release

import (
	"encoding/json"
	"strings"
	"testing"
)

func visibilityShape() Shape {
	no, yes := false, true
	private, public := checkoutChange(), checkoutChange()
	private.Public, public.Public = &no, &yes
	return Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"ranker": private, "hero": public, "legacy": checkoutChange()}}
}

// TestShapeChangePublic: absent means public, so every release recorded before
// the field keeps what it published.
func TestShapeChangePublic(t *testing.T) {
	s := visibilityShape()
	for key, want := range map[string]bool{"ranker": false, "hero": true, "legacy": true} {
		if got := s.Changes[key].IsPublic(); got != want {
			t.Errorf("%s: public = %v, want %v", key, got, want)
		}
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := s.Canonical().Changes["ranker"].Public; got == nil || *got {
		t.Errorf("Canonical lost public: false: %v", got)
	}
	raw, err := json.Marshal(s.Changes["ranker"])
	if err != nil || !strings.Contains(string(raw), `"public":false`) {
		t.Errorf("a private change encodes as %s (%v), want public: false stated", raw, err)
	}
}

// TestChangePublicIsAFeature: a reader that predates the field is sent the
// changes without it (its strict decoder would refuse the shape), and the
// shape given is unmodified.
func TestChangePublicIsAFeature(t *testing.T) {
	s := visibilityShape()
	old := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(s)
	for key, c := range old.Changes {
		if c.Public != nil {
			t.Errorf("a reader without the feature was sent %q's public", key)
		}
	}
	if len(old.Changes) != 3 || s.Changes["ranker"].Public == nil {
		t.Fatalf("lost a change, or modified the shape given: %+v", old.Changes)
	}
	cur := (&BundleReader{Features: []string{BundleFeatureChanges, BundleFeatureChangePublic}}).LimitShape(s)
	if cur.Changes["ranker"].IsPublic() {
		t.Error("a reader of the feature was not told the change is private")
	}
}

func TestCheckPrivateChanges(t *testing.T) {
	for name, reader := range map[string]*BundleReader{
		"old":         {},
		"decode only": {Features: BundleDocFeatures()},
		"filter only": {Features: []string{CapabilityFiltersPrivateChanges}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := reader.CheckPrivateChanges(visibilityShape()); err == nil || !strings.Contains(err.Error(), "ranker") {
				t.Fatalf("private declaration accepted: %v", err)
			}
			s := visibilityShape()
			delete(s.Changes, "ranker")
			if err := reader.CheckPrivateChanges(s); err != nil {
				t.Fatalf("public and legacy declarations refused: %v", err)
			}
		})
	}
	for _, reader := range []*BundleReader{nil, {Features: append(BundleDocFeatures(), CapabilityFiltersPrivateChanges)}} {
		if err := reader.CheckPrivateChanges(visibilityShape()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateChangesWarning(t *testing.T) {
	s := visibilityShape()
	for name, r := range map[string]*BundleReader{
		"an older control plane":          {Features: []string{BundleFeatureChanges}},
		"a pin bump that does not filter": {Features: BundleDocFeatures()},
		"filters but cannot be told":      {Features: []string{BundleFeatureChanges, CapabilityFiltersPrivateChanges}},
	} {
		got := r.PrivateChangesWarning("prod", s)
		if !strings.Contains(got, "(ranker)") || !strings.Contains(got, "values and audience") {
			t.Errorf("%s: warning = %q, want it to name ranker and what is served", name, got)
		}
	}
	filters := &BundleReader{Features: append(BundleDocFeatures(), CapabilityFiltersPrivateChanges)}
	if got := filters.PrivateChangesWarning("prod", s); got != "" {
		t.Errorf("warned a control plane that filters: %q", got)
	}
	if got := (*BundleReader)(nil).PrivateChangesWarning("prod", s); got != "" {
		t.Errorf("warned for forge's own ledger: %q", got)
	}
	delete(s.Changes, "ranker")
	if got := (&BundleReader{}).PrivateChangesWarning("prod", s); got != "" {
		t.Errorf("warned with no private change: %q", got)
	}
}
