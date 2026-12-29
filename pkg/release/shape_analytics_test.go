package release

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func analyticsShape(a *ShapeAnalytics) Shape {
	return Shape{Kind: EnvSelfManaged, ObservabilityPolicy: &ShapeObservabilityPolicy{Enabled: true, Analytics: a}}
}

// The wire JSON is the contract the control plane decodes itself
// (control-plane internal/obspolicy).
func TestShapeAnalyticsWire(t *testing.T) {
	raw, err := json.Marshal(analyticsShape(&ShapeAnalytics{Mode: AnalyticsModeAggregate, Properties: []string{"error_code"}}).ObservabilityPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"enabled":true,"analytics":{"mode":"aggregate","properties":["error_code"]}}`; string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	raw, err = json.Marshal(analyticsShape(&ShapeAnalytics{Mode: AnalyticsModeOff}).ObservabilityPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"enabled":true,"analytics":{"mode":"off"}}`; string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
}

func TestShapeAnalyticsValidate(t *testing.T) {
	many := make([]string, MaxAnalyticsProperties+1)
	for i := range many {
		many[i] = fmt.Sprintf("p%d", i)
	}
	for name, a := range map[string]*ShapeAnalytics{
		"identified is not recorded": {Mode: "identified"},
		"full is not recorded":       {Mode: "full"},
		"empty mode":                 {},
		"off keeps nothing":          {Mode: AnalyticsModeOff, Properties: []string{"error_code"}},
		"bad key":                    {Mode: AnalyticsModeAggregate, Properties: []string{"has space"}},
		"twice":                      {Mode: AnalyticsModeAggregate, Properties: []string{"a", "a"}},
		"too many":                   {Mode: AnalyticsModeAggregate, Properties: many},
		// What the control plane refuses (obspolicy.Analytics.validate) and
		// would hold the env to off for: more than 200 properties, a key
		// that does not start with a letter or digit, a key over 128
		// characters, and the `product.` prefix the list is stored without.
		"201 properties":    {Mode: AnalyticsModeAggregate, Properties: many[:201]},
		"'_' key":           {Mode: AnalyticsModeAggregate, Properties: []string{"_variant"}},
		"'.' key":           {Mode: AnalyticsModeAggregate, Properties: []string{".source"}},
		"129-character key": {Mode: AnalyticsModeAggregate, Properties: []string{"k" + strings.Repeat("x", 128)}},
		"`product.` prefix": {Mode: AnalyticsModeAggregate, Properties: []string{"product.plan"}},
	} {
		if err := analyticsShape(a).Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
	}
	for name, a := range map[string]*ShapeAnalytics{
		"aggregate":            {Mode: AnalyticsModeAggregate},
		"aggregate with props": {Mode: AnalyticsModeAggregate, Properties: []string{"error_code", "screen", "plan:tier"}},
		"off":                  {Mode: AnalyticsModeOff},
		"dotted keys":          {Mode: AnalyticsModeAggregate, Properties: []string{"utm.campaign", "plan-tier", "a_.:-"}},
		"128-character key":    {Mode: AnalyticsModeAggregate, Properties: []string{"k" + strings.Repeat("x", 127)}},
		"200 properties":       {Mode: AnalyticsModeAggregate, Properties: many[:200]},
	} {
		if err := analyticsShape(a).Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The kept properties are a set: their order never changes the shape's hash.
func TestShapeAnalyticsCanonicalSortsProperties(t *testing.T) {
	a := analyticsShape(&ShapeAnalytics{Mode: AnalyticsModeAggregate, Properties: []string{"screen", "error_code"}})
	b := analyticsShape(&ShapeAnalytics{Mode: AnalyticsModeAggregate, Properties: []string{"error_code", "screen"}})
	ja, _ := json.Marshal(a.Canonical())
	jb, _ := json.Marshal(b.Canonical())
	if string(ja) != string(jb) {
		t.Errorf("order changed the canonical shape:\n%s\n%s", ja, jb)
	}
	if got := a.ObservabilityPolicy.Analytics.Properties; got[0] != "screen" {
		t.Errorf("Canonical mutated its receiver: %v", got)
	}
}

// Decoding the key is not enforcing it: a declaration goes only to a reader
// that names both the feature and the capability, and is refused, never
// stripped, to any other.
func TestCheckAnalyticsPrivacy(t *testing.T) {
	declared := analyticsShape(&ShapeAnalytics{Mode: AnalyticsModeAggregate, Properties: []string{"error_code"}})
	for name, tc := range map[string]struct {
		reader *BundleReader
		shape  Shape
		refuse bool
	}{
		"nil reader (own ledger)":    {nil, declared, false},
		"neither":                    {&BundleReader{Features: []string{}}, declared, true},
		"decodes, does not enforce":  {&BundleReader{Features: []string{BundleFeatureAnalyticsPrivacy}}, declared, true},
		"enforces, cannot decode":    {&BundleReader{Features: []string{CapabilityEnforcesAnalyticsPrivacy}}, declared, true},
		"both":                       {&BundleReader{Features: []string{BundleFeatureAnalyticsPrivacy, CapabilityEnforcesAnalyticsPrivacy}}, declared, false},
		"no declaration, old reader": {&BundleReader{Features: []string{}}, analyticsShape(nil), false},
		"no policy, old reader":      {&BundleReader{Features: []string{}}, Shape{Kind: EnvSelfManaged}, false},
	} {
		err := tc.reader.CheckAnalyticsPrivacy(tc.shape)
		if (err != nil) != tc.refuse {
			t.Errorf("%s: CheckAnalyticsPrivacy = %v, refuse want %v", name, err, tc.refuse)
		}
		if err != nil && (!strings.Contains(err.Error(), CapabilityEnforcesAnalyticsPrivacy) || !strings.Contains(err.Error(), `"aggregate"`)) {
			t.Errorf("%s: the refusal does not name the mode and the capability: %v", name, err)
		}
	}
}

func TestLimitShapeStripsAnalyticsForAReaderThatCannotDecodeIt(t *testing.T) {
	s := analyticsShape(&ShapeAnalytics{Mode: AnalyticsModeOff})
	if got := (&BundleReader{Features: []string{}}).LimitShape(s); got.ObservabilityPolicy == nil || got.ObservabilityPolicy.Analytics != nil {
		t.Errorf("an old reader got %+v", got.ObservabilityPolicy)
	}
	if s.ObservabilityPolicy.Analytics == nil {
		t.Error("LimitShape mutated its argument")
	}
	if got := (&BundleReader{Features: []string{BundleFeatureAnalyticsPrivacy}}).LimitShape(s); got.ObservabilityPolicy.Analytics == nil {
		t.Error("a reader that decodes it lost the declaration")
	}
	if !s.HasOptionalParts() {
		t.Error("a declared analytics mode is an optional part: the declaration path must ask the control plane first")
	}
}

// TestAnalyticsLimitsMatchKCL holds the exported analytics limits to
// kcl/schema.k's, where an "aggregate" env is refused at declaration: a
// schema that accepted more than the shape validator (or the control plane,
// whose tests assert these same constants) would render an env the platform
// holds to off.
func TestAnalyticsLimitsMatchKCL(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "kcl", "schema.k"))
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`(?m)^_ANALYTICS_EVENT_RE = r"(.*)"$`).FindSubmatch(src)
	if pattern == nil {
		t.Fatal("kcl/schema.k declares no _ANALYTICS_EVENT_RE")
	}
	if got := string(pattern[1]); got != AnalyticsPropertyPattern {
		t.Errorf("kcl/schema.k _ANALYTICS_EVENT_RE = %s, AnalyticsPropertyPattern = %s", got, AnalyticsPropertyPattern)
	}
	maxKept := regexp.MustCompile(`(?m)^_ANALYTICS_MAX_KEPT = (\d+)$`).FindSubmatch(src)
	if maxKept == nil {
		t.Fatal("kcl/schema.k declares no _ANALYTICS_MAX_KEPT")
	}
	if got, _ := strconv.Atoi(string(maxKept[1])); got != MaxAnalyticsProperties {
		t.Errorf("kcl/schema.k _ANALYTICS_MAX_KEPT = %d, MaxAnalyticsProperties = %d", got, MaxAnalyticsProperties)
	}
	unkeepable := regexp.MustCompile(`(?m)^_analytics_unkeepable = .*\n(.*\n)*?\}`).Find(src)
	if want := `.startswith("` + AnalyticsPropertyPrefix + `")`; !strings.Contains(string(unkeepable), want) {
		t.Errorf("kcl/schema.k _analytics_unkeepable does not refuse the %q prefix (no %s in %q)", AnalyticsPropertyPrefix, want, unkeepable)
	}
}

// IsKeepableAnalyticsProperty is the pattern and the prefix together.
func TestIsKeepableAnalyticsProperty(t *testing.T) {
	for key, want := range map[string]bool{
		"plan": true, "error_code": true, "a.b:c-d": true, strings.Repeat("a", 128): true,
		"": false, "_private": false, ".dot": false, "has space": false, strings.Repeat("a", 129): false,
		"product.plan": false, "product": true, "productivity": true,
	} {
		if got := IsKeepableAnalyticsProperty(key); got != want {
			t.Errorf("IsKeepableAnalyticsProperty(%q) = %v, want %v", key, got, want)
		}
	}
}
