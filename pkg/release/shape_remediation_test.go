package release

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

func shapeWithRemediation(ps ...mlremediate.Policy) Shape {
	return Shape{Kind: EnvSelfManaged, Objects: []ShapeObject{obj("Deployment", "api", "a")}, Remediation: ps}
}

func shapeJSON(t *testing.T, s Shape) string {
	t.Helper()
	b, err := json.Marshal(s.Canonical())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A shape that declares no remediation encodes as it did before the field, an
// empty list included.
func TestRemediationUndeclaredLeavesTheShapeUnchanged(t *testing.T) {
	undeclared := shapeJSON(t, shapeWithRemediation())
	if strings.Contains(undeclared, "remediation") {
		t.Errorf("an undeclared policy is in the shape: %s", undeclared)
	}
	empty := shapeWithRemediation()
	empty.Remediation = []mlremediate.Policy{}
	if got := shapeJSON(t, empty); got != undeclared {
		t.Errorf("an empty list encodes differently from none:\n got %s\nwant %s", got, undeclared)
	}
	if (Shape{Remediation: empty.Remediation}).HasOptionalParts() {
		t.Error("an undeclared policy asks something of the reader")
	}
}

// The policies are sorted by cluster whatever order they are declared in, the
// lists inside one keep theirs, and the shape survives a round trip.
func TestRemediationCanonicalSortsByCluster(t *testing.T) {
	a, b := mlremediate.DefaultPolicy("a-ctx"), mlremediate.DefaultPolicy("b-ctx")
	b.Namespaces = []string{"train", "research"}
	declared := []mlremediate.Policy{b, a}
	s := shapeWithRemediation(declared...).Canonical()
	if got := []string{s.Remediation[0].Cluster, s.Remediation[1].Cluster}; !slices.Equal(got, []string{"a-ctx", "b-ctx"}) {
		t.Fatalf("clusters in order %v", got)
	}
	if got := s.Remediation[1].Namespaces; !slices.Equal(got, []string{"train", "research"}) {
		t.Errorf("the namespaces were reordered: %v", got)
	}
	if declared[0].Cluster != "b-ctx" {
		t.Error("Canonical sorted the caller's slice")
	}
	if x, y := shapeJSON(t, shapeWithRemediation(a, b)), shapeJSON(t, shapeWithRemediation(b, a)); x != y {
		t.Errorf("the declaration order changes the shape:\n%s\n%s", x, y)
	}
	var back Shape
	if err := json.Unmarshal([]byte(shapeJSON(t, s)), &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Remediation, s.Remediation) {
		t.Errorf("round trip changed the policies:\n got %+v\nwant %+v", back.Remediation, s.Remediation)
	}
}

func TestRemediationValidate(t *testing.T) {
	policy := func(mut func(*mlremediate.Policy)) mlremediate.Policy {
		p := mlremediate.DefaultPolicy("a-ctx")
		mut(&p)
		return p
	}
	for name, ps := range map[string][]mlremediate.Policy{
		"no schema":          {policy(func(p *mlremediate.Policy) { p.Schema = "" })},
		"another schema":     {policy(func(p *mlremediate.Policy) { p.Schema = "forge.dev/ml-remediation/v2" })},
		"no cluster":         {policy(func(p *mlremediate.Policy) { p.Cluster = " " })},
		"unknown mode":       {policy(func(p *mlremediate.Policy) { p.Mode = "auto" })},
		"one cluster, twice": {mlremediate.DefaultPolicy("a-ctx"), mlremediate.DefaultPolicy("a-ctx")},
	} {
		if err := shapeWithRemediation(ps...).Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	for name, p := range map[string]mlremediate.Policy{
		"defaults": mlremediate.DefaultPolicy("a-ctx"),
		"off":      policy(func(p *mlremediate.Policy) { p.Mode = mlremediate.ModeOff }),
		"act":      policy(func(p *mlremediate.Policy) { p.Mode, p.Namespaces = mlremediate.ModeAct, []string{"train"} }),
		// Renders today, and mlremediate.Policy.Validate refuses it.
		"every condition": policy(func(p *mlremediate.Policy) { p.GPUConditions = []string{"*"} }),
	} {
		if err := shapeWithRemediation(p).Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A reader that does not name the feature gets the shape without the key, and
// nothing else changes; one that names it, and this forge's own ledger, get
// the policies.
func TestRemediationIsSentOnlyToAReaderThatDecodesIt(t *testing.T) {
	s := shapeWithRemediation(mlremediate.DefaultPolicy("a-ctx"))
	if !s.HasOptionalParts() {
		t.Error("a declared policy asks nothing of the reader, so the reader's features would never be read")
	}
	older := &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(f string) bool { return f == BundleFeatureRemediation })}
	if got, want := shapeJSON(t, older.LimitShape(s)), shapeJSON(t, shapeWithRemediation()); got != want {
		t.Errorf("an older reader is sent\n%s\nwant\n%s", got, want)
	}
	for name, r := range map[string]*BundleReader{"names the feature": {Features: []string{BundleFeatureRemediation}}, "nil reader": nil} {
		if got := r.LimitShape(s); !reflect.DeepEqual(got.Remediation, s.Remediation) {
			t.Errorf("%s: remediation = %+v", name, got.Remediation)
		}
	}
}

// The shape is decoded strictly, the policy documents inside it included. A
// key added to one is therefore an addition to the bundle document, which a
// control plane that names only BundleFeatureRemediation would refuse whole.
// TestEveryBundleDocAdditionIsAFeature sees shape.remediation and nothing
// below it, so the keys the feature stands for are pinned here.
func TestRemediationFeatureCoversTheseKeys(t *testing.T) {
	keys := func(typ reflect.Type) []string {
		var out []string
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			out = append(out, name)
		}
		return out
	}
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[mlremediate.Policy](): {"schema", "cluster", "mode", "namespaces", "queues", "gpu_conditions", "rules", "max_actions_per_hour", "max_cordoned", "signal_max_age", "notify"},
		reflect.TypeFor[mlremediate.Rule]():   {"on", "do", "after", "approve", "skip_data"},
	} {
		if got := keys(typ); !slices.Equal(got, want) {
			t.Errorf("%s has the keys\n%v\nand %s covers\n%v\nGive the new key a bundle feature of its own and withhold it in LimitShape from a reader that does not name it, then list it here", typ, got, BundleFeatureRemediation, want)
		}
	}
}

// A partial composition finds the policies' ConfigMaps by name: under another
// name it would see none, and ignore a changed policy.
func TestRemediationConfigMapNameAgreesWithKCL(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "kcl", "ml.k"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `ML_REMEDIATION_CONFIG_MAP: str = "` + remediationConfigMap + `"`; !strings.Contains(string(src), want) {
		t.Errorf("kcl/ml.k has no line %s", want)
	}
}
