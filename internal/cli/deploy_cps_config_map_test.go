package cli

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A delivery the control plane writes as a ConfigMap supplies no Secret: the
// preflight must not count one as coming.
func TestControlPlaneConfigMapIsNotASecretSupply(t *testing.T) {
	entities := &KCLEntities{ControlPlaneSecrets: []ControlPlaneSecretEntity{
		{Name: "forge-admin-jwks", Namespace: "app", Object: release.ControlPlaneSecretObjectConfigMap},
		{Name: "reliant-otel-auth", Namespace: "app"},
	}}
	supply := secretSupplyForPreflight(entities)
	if len(supply) != 1 || supply[0].Name != "reliant-otel-auth" {
		t.Fatalf("secret supply = %+v, want the Secret delivery alone", supply)
	}
	provisioned := provisionedByDeployForPreflight(entities)
	if len(provisioned) != 1 || provisioned[0].Name != "reliant-otel-auth" {
		t.Fatalf("provisioned = %+v, want the Secret delivery alone", provisioned)
	}
}
