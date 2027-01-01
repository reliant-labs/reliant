package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// A hosted site publishes its mobile app's association files as spec, and only
// then: a site with none must publish the exact document it always did.
func TestHostedStaticSpec_CarriesWellKnownOnlyWhenSet(t *testing.T) {
	plain, err := json.Marshal(hostedStaticSpec(FrontendEntity{Name: "web"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "wellKnown") {
		t.Errorf("a site with no app published wellKnown: %s", plain)
	}
	f := FrontendEntity{Name: "web", WellKnown: map[string]string{"apple-app-site-association": "{}\n"}}
	spec := hostedStaticSpec(f)
	if spec.WellKnown["apple-app-site-association"] != "{}\n" {
		t.Fatalf("spec = %+v", spec)
	}
	if err := spec.Validate(); err != nil {
		t.Errorf("a spec with association files is refused: %v", err)
	}
	f.WellKnown["apple-app-site-association"] = "changed"
	if spec.WellKnown["apple-app-site-association"] == "changed" {
		t.Error("the spec aliases the entity's map")
	}
}

// The release artifact is promoted to every env, so it must carry none of an
// env's files: they travel as the env's spec.
func TestFrontendToStaticSite_AndFirebase_CarryTheOverlay(t *testing.T) {
	f := FrontendEntity{Name: "web", Runtime: FrontendRuntime{Type: FrontendRuntimeFirebase, Firebase: &FirebaseRuntime{Project: "p", Site: "s"}, Bucket: &BucketRuntime{Bucket: "gs://b"}}, WellKnown: map[string]string{"assetlinks.json": "[]\n"}}
	if got := frontendToStaticSite(f).WellKnown["assetlinks.json"]; got != "[]\n" {
		t.Errorf("bucket projection lost the overlay: %q", got)
	}
	if got := frontendToFirebase(f).WellKnown["assetlinks.json"]; got != "[]\n" {
		t.Errorf("firebase projection lost the overlay: %q", got)
	}
}
