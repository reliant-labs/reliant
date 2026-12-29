package release

import (
	"errors"
	"strings"
	"testing"
)

// The capabilities a control plane offers only while it can enforce them say
// when trying again may work, and a rollback passes them.
func TestRefusalsOfRuntimeCapabilities(t *testing.T) {
	reader := &BundleReader{}
	policy := DefaultDeliveryPolicy()
	policy.LicenseGate = &ShapeLicenseGate{Mode: DeliveryEnforce}
	for _, tc := range []struct {
		name, says string
		err        error
	}{
		{"license_gate", "a retry may work", reader.CheckLicenseGate(Shape{DeliveryPolicy: &policy})},
		{"analytics", "a retry may work", reader.CheckAnalyticsPrivacy(Shape{ObservabilityPolicy: &ShapeObservabilityPolicy{Analytics: &ShapeAnalytics{Mode: AnalyticsModeOff}}})},
		{"exports", "If exports worked for this env before, try again in a few minutes", reader.CheckTelemetryExports(Shape{TelemetryExports: []ShapeTelemetryExport{{Name: "honeycomb"}}})},
	} {
		if !errors.Is(tc.err, ErrRefusedUnlessRollback) || !strings.Contains(tc.err.Error(), tc.says) {
			t.Errorf("%s = %v, want a refusal a rollback passes that says %q", tc.name, tc.err, tc.says)
		}
	}
}

// A rollback goes on past a refusal of a setting the control plane would not
// enforce, never past the one that keeps a private change unpublished.
func TestWhichRefusalsARollbackPasses(t *testing.T) {
	reader := &BundleReader{}
	policy := DefaultDeliveryPolicy()
	policy.ErrorBudget = &ShapeErrorBudget{Mode: DeliveryEnforce}
	for name, unjudged := range map[string]error{
		"error budget":        reader.CheckErrorBudget(Shape{DeliveryPolicy: &policy}),
		"health gate traffic": reader.CheckHealthGateTraffic(trafficShape(DeliveryAudit)),
	} {
		if !errors.Is(unjudged, ErrRefused) || !errors.Is(unjudged, ErrRefusedUnlessRollback) {
			t.Errorf("%s = %v, want a refusal a rollback passes", name, unjudged)
		}
	}
	private := false
	published := reader.CheckPrivateChanges(Shape{Changes: map[string]ShapeChange{"ranker": {Public: &private}}})
	if !errors.Is(published, ErrRefused) || errors.Is(published, ErrRefusedUnlessRollback) {
		t.Errorf("private change = %v, want a refusal that stops a rollback too", published)
	}
}
