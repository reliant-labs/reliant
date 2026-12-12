package release

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/secretgen"
)

// tokenShape is storeShape with an access token the hosted control plane
// mints into DAEMON_TOKEN, a floating name.
func tokenShape() Shape {
	s := storeShape()
	s.GeneratedSecrets = append(s.GeneratedSecrets, ShapeGeneratedSecret{
		Store: StoreHosted, Kind: string(secretgen.KindAccessToken), Names: []string{"DAEMON_TOKEN"},
		Scopes: []string{"obs:read", "deploy:read"},
	})
	return s
}

func TestShape_AccessTokenRoundTrip(t *testing.T) {
	in := tokenShape()
	if err := in.Validate(); err != nil {
		t.Fatalf("valid token shape refused: %v", err)
	}
	b, err := in.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"kind":"access_token"`, `"scopes":["deploy:read","obs:read"]`, `"ttl_days":30`} {
		if !strings.Contains(string(b), field) {
			t.Errorf("encoded shape lacks %s: %s", field, b)
		}
	}
	var out Shape
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if err := out.Validate(); err != nil {
		t.Fatalf("a round-tripped token shape is invalid: %v", err)
	}
	if want := in.Canonical(); !reflect.DeepEqual(out.GeneratedSecrets, want.GeneratedSecrets) {
		t.Errorf("round trip changed the generated secrets:\n got %+v\nwant %+v", out.GeneratedSecrets, want.GeneratedSecrets)
	}
	spec := out.Canonical().GeneratedSecrets[0].Spec()
	if spec.Kind != secretgen.KindAccessToken || spec.TTLDays != 30 || !reflect.DeepEqual(spec.Scopes, []string{"deploy:read", "obs:read"}) {
		t.Errorf("Spec() = %+v", spec)
	}
	// The other kinds encode as they did before the fields.
	raw, _ := json.Marshal(storeShape().GeneratedSecrets[0].canonical())
	if strings.Contains(string(raw), "scopes") || strings.Contains(string(raw), "ttl_days") {
		t.Errorf("a password entry encodes token fields: %s", raw)
	}
}

func TestShape_AccessTokenValidate(t *testing.T) {
	mut := func(f func(*Shape)) Shape {
		s := tokenShape()
		f(&s)
		return s
	}
	last := func(s *Shape) *ShapeGeneratedSecret { return &s.GeneratedSecrets[len(s.GeneratedSecrets)-1] }
	for name, s := range map[string]Shape{
		"no scopes":         mut(func(s *Shape) { last(s).Scopes = nil }),
		"ttl above 90 days": mut(func(s *Shape) { last(s).TTLDays = 91 }),
		"into openbao": mut(func(s *Shape) {
			s.OpenBao = &ShapeOpenBao{Name: "openbao", Namespace: "openbao", Cluster: "gke_hub", Image: "img"}
			last(s).Store = StoreOpenBao
		}),
		"pinned": mut(func(s *Shape) {
			s.StoreSecrets[1].Pins = []ShapeStorePin{{Name: "DAEMON_TOKEN", Version: 1}}
		}),
		"immutable": mut(func(s *Shape) { s.StoreSecrets[1].Immutable = []string{"DAEMON_TOKEN"} }),
		"scopes on a password": mut(func(s *Shape) {
			s.GeneratedSecrets[0].Scopes = []string{"obs:read"}
		}),
	} {
		if err := s.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
}

// A reader that predates the kind is sent the shape without the token
// entries (its strict decoder and its minter know neither), and keeps every
// other generated secret and the name the token would fill.
func TestBundleReader_LimitShapeWithholdsAccessTokens(t *testing.T) {
	s := tokenShape()
	old := (&BundleReader{Features: []string{BundleFeatureStoreSecrets}}).LimitShape(s)
	if len(old.GeneratedSecrets) != 1 || old.GeneratedSecrets[0].Kind != "password" {
		t.Fatalf("an old reader got %+v", old.GeneratedSecrets)
	}
	if !reflect.DeepEqual(old.StoreSecrets, s.StoreSecrets) {
		t.Errorf("the bindings changed: %+v", old.StoreSecrets)
	}
	if len(s.GeneratedSecrets) != 2 {
		t.Fatal("LimitShape modified the shape it was given")
	}
	b, _ := old.Encode()
	if strings.Contains(string(b), "scopes") || strings.Contains(string(b), "access_token") {
		t.Errorf("an old reader's shape carries the token: %s", b)
	}
	if full := (&BundleReader{Features: []string{BundleFeatureStoreSecrets, BundleFeatureAccessTokenSecrets}}).LimitShape(s); !reflect.DeepEqual(full.GeneratedSecrets, s.GeneratedSecrets) {
		t.Errorf("a reader of the feature lost the token: %+v", full.GeneratedSecrets)
	}
	only := Shape{Kind: EnvSelfManaged, StoreSecrets: s.StoreSecrets[1:], GeneratedSecrets: s.GeneratedSecrets[1:]}
	if got := (&BundleReader{Features: []string{BundleFeatureStoreSecrets}}).LimitShape(only); got.GeneratedSecrets != nil {
		t.Errorf("a shape whose only generated secret is a token keeps %+v", got.GeneratedSecrets)
	}
	if !s.HasOptionalParts() {
		t.Error("a token shape has optional parts")
	}
}

func TestProjectStoreSecrets_AccessToken(t *testing.T) {
	src := func(store string) StoreRender {
		return StoreRender{Secrets: []RenderedStoreSecret{{
			Name: "cp", Namespace: "app", Clusters: []StoreCluster{{Cluster: "c"}},
			Source: &RenderedStoreSource{
				Store:    RenderedStore{Type: store},
				Data:     map[string]string{"token": "CP_READ"},
				Generate: map[string]RenderedGeneratedSecret{"CP_READ": {Kind: "access_token", Scopes: []string{"obs:read"}, TTLDays: 14}},
			},
		}}}
	}
	p, err := ProjectStoreSecrets(src(StoreHosted))
	if err != nil {
		t.Fatal(err)
	}
	want := []ShapeGeneratedSecret{{Store: StoreHosted, Kind: "access_token", Names: []string{"CP_READ"}, Scopes: []string{"obs:read"}, TTLDays: 14}}
	if !reflect.DeepEqual(p.GeneratedSecrets, want) {
		t.Errorf("projection = %+v, want %+v", p.GeneratedSecrets, want)
	}
	if _, err := ProjectStoreSecrets(src(StoreOpenBao)); err == nil || !strings.Contains(err.Error(), "HostedStore only") {
		t.Errorf("a token generated into OpenBao: %v", err)
	}
}
