package cli

import (
	"fmt"
	"io"

	"github.com/reliant-labs/forge/pkg/release"
)

// MLRemediationNoExecutorOutput is one `output.ml_remediation_no_executor`
// entry: a forge.Remediation that leaves its executor on and names no image
// for it, so none renders.
type MLRemediationNoExecutorOutput struct {
	// Cluster is the kube context of the policy's stack.
	Cluster string `json:"cluster"`
	// Mode is the policy's mode: "recommend" or "act".
	Mode string `json:"mode"`
	// NeedsOrgID is set when the env declares a control plane and the
	// executor names no org_id, which its token exchange needs.
	NeedsOrgID bool `json:"needs_org_id,omitempty"`
	// Image is forge.ML_REMEDIATOR_IMAGE, the image this forge release pins.
	// Empty when it pins none.
	Image string `json:"image,omitempty"`
}

// componentImageWarnings are the render's warnings for the components forge
// publishes an image of: a remediation policy that runs no executor because
// it names no image, and a query component beside a control plane that does
// not call it. Warnings only: both rendered without one before, and a forge
// upgrade neither starts a component nor refuses an env that names its image.
func componentImageWarnings(e *KCLEntities) []string {
	if e == nil {
		return nil
	}
	var out []string
	for _, r := range e.MLRemediationNoExecutor {
		out = append(out, mlRemediationNoExecutorWarning(e, r))
	}
	// The render refuses the component beside a control plane when it names
	// no image, so this one names its own.
	if e.ControlPlane != nil && queryComponentOf(e) != nil {
		out = append(out, "warning: data_access.component runs beside control_plane: `forge db query` asks the control plane, which does not call the component yet, "+
			"so only the component's delegates query through it. Drop component if you have none")
	}
	return out
}

func mlRemediationNoExecutorWarning(e *KCLEntities, r MLRemediationNoExecutorOutput) string {
	lacks, instead := "nothing in the cluster proposes", "executor = False"
	if r.Mode == "act" {
		lacks, instead = "nothing carries its actions out", `mode = "recommend" with executor = False`
	}
	image, note := "forge.ML_REMEDIATOR_IMAGE", ""
	if r.Image == "" {
		image, note = `"<your image>"`, " This forge release pins no image: build or mirror one."
	}
	org := ""
	if r.NeedsOrgID {
		org = `, org_id = "<org id>"`
		note += " `forge cloud cluster list --json` shows the org id."
	}
	// The executor's objects are in the default delivery unit. A hub applies
	// them as the identity connect granted, which may not create a ClusterRole
	// the render did not declare then.
	if split, err := unitSplitOf(e); err == nil && split.IsHub(release.DefaultDeliveryUnit) {
		note += " Then re-run `forge cloud cluster connect` for this cluster before the deploy (read it first with --dry-run): the executor brings a new ClusterRole, and without that grant the cluster refuses the whole apply."
	}
	return fmt.Sprintf("warning: forge.Remediation on %q (mode %s) names no image for its executor, so none runs and %s. "+
		"Set executor = forge.RemediationExecutor {image = %s%s}, or %s if you want none.%s", r.Cluster, r.Mode, lacks, image, org, instead, note)
}

// writeComponentImageWarnings prints componentImageWarnings on w.
func writeComponentImageWarnings(w io.Writer, e *KCLEntities) {
	for _, line := range componentImageWarnings(e) {
		fmt.Fprintln(w, line)
	}
}
