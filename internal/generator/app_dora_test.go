package generator

import (
	"strings"
	"testing"
)

// An adopted app's NEW prod env counts a rollback or a FAIL verdict as a
// failed change, as the cloud env template does; other envs declare nothing
// and count by the default.
func TestAppHostedProdDeclaresDoraPolicy(t *testing.T) {
	spec := AppSpec{ProjectName: "demo"}
	if prod := appHostedMainK(spec, "prod", false); !strings.Contains(prod, prodDoraPolicyKCL) {
		t.Errorf("prod/main.k declares no DORA policy:\n%s", prod)
	}
	if staging := appHostedMainK(spec, "staging", false); strings.Contains(staging, "delivery_policy") {
		t.Errorf("staging/main.k declares a delivery policy:\n%s", staging)
	}
}
