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

// TestChangePublicIsAFeature: a reader that predates the field is sent a
// `public: true` change without it (absent means the same, and its strict
// decoder would refuse the field). `public: false` is never dropped: absent
// would publish the change, so such a reader refuses the shape instead.
func TestChangePublicIsAFeature(t *testing.T) {
	s := visibilityShape()
	old := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(s)
	if got := old.Changes["hero"].Public; got != nil {
		t.Errorf("a reader without the feature was sent public: %v", *got)
	}
	if old.Changes["ranker"].IsPublic() {
		t.Error("public: false was stripped, which publishes the change")
	}
	if len(old.Changes) != 3 || s.Changes["hero"].Public == nil {
		t.Fatalf("lost a change, or modified the shape given: %+v", old.Changes)
	}
	cur := (&BundleReader{Features: []string{BundleFeatureChanges, BundleFeatureChangePublic}}).LimitShape(s)
	if cur.Changes["ranker"].IsPublic() || cur.Changes["hero"].Public == nil {
		t.Error("a reader of the feature was not sent what each change says")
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
