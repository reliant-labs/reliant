package app

import (
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/engineadmission"
)

// engineAdmitter is who Engine's run admission asks. A deployment with no
// control plane (self-hosted) has none: nothing is metered, so every run is
// admitted. A hosted deployment asks as the internal service; one that
// cannot sign (no INTERNAL_SERVICE_SECRET) gets an unsigned client, which
// answers controlplane.ErrEngineUsageUnsupported, so its Engine runs are
// refused (fail closed) rather than admitted unmetered.
func (g *Graph) engineAdmitter() engineadmission.Admitter {
	if c := g.InternalControlPlane().Client(); c != nil {
		return c
	}
	cfg := g.ServerProcessConfig.GetControlPlane()
	if !ControlPlaneEndpoint(cfg).Hosted() {
		return nil
	}
	return controlplane.NewInstrumented(controlplane.Deps{ControlPlane: cfg})
}
