package release

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// services declares the one skip the field exists for: control-plane prod's
// Temporal worker, whose p95 measures long workflow activities, not requests.
func services() map[string]ShapeReleaseHealthService {
	return map[string]ShapeReleaseHealthService{"temporal-worker": {Skip: []string{HealthLatency}}}
}

// Absent, the field is the default and encodes as the policy did before it;
// a service that declares no skip is the default too.
func TestReleaseHealthServicesDefaults(t *testing.T) {
	h := DefaultReleaseHealth()
	if raw, _ := json.Marshal(h); strings.Contains(string(raw), `"services"`) {
		t.Errorf("the default is encoded: %s", raw)
	}
	h.Services = map[string]ShapeReleaseHealthService{"api": {}}
	if !h.IsDefault() {
		t.Error("a service that skips nothing declares nothing: the default")
	}
	h.Services = services()
	if h.IsDefault() {
		t.Error("a declared skip is not the default")
	}
	if !h.Skips("temporal-worker", HealthLatency) || h.Skips("temporal-worker", HealthErrorRate) || h.Skips("api", HealthLatency) {
		t.Errorf("Skips: only latency of temporal-worker, got %+v", h.Services)
	}
	if err := h.validate(); err != nil {
		t.Errorf("validate = %v", err)
	}
}

// The skip list is sorted and deduplicated, so two spellings of one policy
// hash alike.
func TestReleaseHealthServicesCanonical(t *testing.T) {
	h := DefaultReleaseHealth()
	h.Services = map[string]ShapeReleaseHealthService{
		"a": {Skip: []string{HealthLatency, HealthErrorRate, HealthLatency}},
		"b": {Skip: nil},
	}
	got := h.canonical().Services
	if want := map[string]ShapeReleaseHealthService{"a": {Skip: []string{HealthErrorRate, HealthLatency}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("canonical services = %+v, want %+v", got, want)
	}
	if len(h.Services["a"].Skip) != 3 {
		t.Error("canonical modified its receiver's map")
	}
}

// Only a comparison judged from the service's own figures can be skipped: the
// absolute findings (issues, alerts, restarts, probes) are judged for every
// service, and an unknown code or an empty service name is refused.
func TestReleaseHealthServicesValidate(t *testing.T) {
	for _, c := range []struct {
		name string
		svc  map[string]ShapeReleaseHealthService
	}{
		{"absolute finding", map[string]ShapeReleaseHealthService{"api": {Skip: []string{HealthNewIssue}}}},
		{"alert", map[string]ShapeReleaseHealthService{"api": {Skip: []string{HealthAlertFiring}}}},
		{"restarts", map[string]ShapeReleaseHealthService{"api": {Skip: []string{HealthWorkloadRestarts}}}},
		{"unknown code", map[string]ShapeReleaseHealthService{"api": {Skip: []string{"cpu"}}}},
		{"empty service", map[string]ShapeReleaseHealthService{" ": {Skip: []string{HealthLatency}}}},
	} {
		h := DefaultReleaseHealth()
		h.Services = c.svc
		if err := h.validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: validate = %v, want ErrInvalid", c.name, err)
		}
	}
	for _, c := range ServiceSkippableFindings {
		if slices.Contains([]string{HealthNewIssue, HealthRegressedIssue, HealthAlertFiring, HealthWorkloadRestarts, HealthProbeFailed, HealthProbeLatency}, c) {
			t.Errorf("%s is an absolute finding; it must not be skippable", c)
		}
		if !slices.Contains(HealthFindings, c) {
			t.Errorf("%s is not a finding code", c)
		}
	}
}

// A control plane that predates the field strict-decodes the policy, so it is
// sent the policy without it; when it was all that differed from the
// default, no policy at all. A current reader gets it whole.
func TestLimitShapeWithholdsReleaseHealthServices(t *testing.T) {
	old := &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(f string) bool { return f == BundleFeatureReleaseHealthServices })}
	cur := &BundleReader{Features: BundleDocFeatures()}

	only := DefaultReleaseHealth()
	only.Services = services()
	if got := old.LimitShape(Shape{ReleaseHealth: &only}).ReleaseHealth; got != nil {
		t.Errorf("services-only policy to an old reader = %+v, want none", got)
	}
	if only.Services == nil {
		t.Error("LimitShape modified its argument")
	}
	if got := cur.LimitShape(Shape{ReleaseHealth: &only}).ReleaseHealth; got == nil || !got.Skips("temporal-worker", HealthLatency) {
		t.Errorf("current reader got %+v", got)
	}
	both := only
	both.MinRequests = 10
	got := old.LimitShape(Shape{ReleaseHealth: &both}).ReleaseHealth
	if got == nil || got.Services != nil || got.MinRequests != 10 {
		t.Errorf("old reader with another field set got %+v", got)
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), `"services"`) {
		t.Errorf("what an old reader is sent names services: %s", raw)
	}
}

// The skippable codes are declared twice: here and in kcl/schema.k
// (_RELEASE_HEALTH_SERVICE_FINDINGS, what forge.ReleaseHealthService.skip
// accepts). This holds them equal without a render.
func TestServiceSkippableFindingsMatchKCL(t *testing.T) {
	src, err := os.ReadFile("../../kcl/schema.k")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^_RELEASE_HEALTH_SERVICE_FINDINGS = \[(.*)\]$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("kcl/schema.k declares no _RELEASE_HEALTH_SERVICE_FINDINGS")
	}
	var got []string
	if err := json.Unmarshal(append(append([]byte("["), m[1]...), ']'), &got); err != nil {
		t.Fatal(err)
	}
	if want := ServiceSkippableFindings; !reflect.DeepEqual(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("KCL _RELEASE_HEALTH_SERVICE_FINDINGS = %v, Go ServiceSkippableFindings = %v", got, want)
	}
}
