package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// writeDeclarationRenderNotices prints the render's notes about what the env
// declares for its control plane to act on: image signing, access
// protection, a delivery policy that is not recorded, then hosted identity
// inputs.
func writeDeclarationRenderNotices(w io.Writer, env string, e *KCLEntities) {
	writeBuildContextWarnings(w, e)
	writeSigningRenderNotices(w, env, e)
	writeProtectionRenderNotice(w, env, e)
	writePolicyBlockNotice(w, env, e, shapeDeliveryPolicyOf(e))
	writeIdentityInputWarnings(w, e)
	writeComponentImageWarnings(w, e)
}

// writeBuildContextWarnings says at render time which DockerBuild.context
// `forge env build` will refuse. The render is a pure evaluation of the KCL and
// succeeds either way, so without this the refusal first appears at build time.
func writeBuildContextWarnings(w io.Writer, e *KCLEntities) {
	if e == nil {
		return
	}
	for _, workload := range e.Workloads {
		d := workload.Build.Docker
		if d == nil || d.ContextSource != nil {
			continue
		}
		if err := buildtarget.DockerContextPathError(projectDirForKCL(), workload.Name, d.Context); err != nil {
			fmt.Fprintf(w, "warning: %v\n", err)
		}
	}
}

// writeProtectionRenderNotice prints, with the render's other notes, the
// access gate each protected hosted workload and frontend resolved to
// (forge.Protection, or a preview instance's default), so an author sees the
// gate a preview gets without declaring one. Nothing when every binding is
// public.
func writeProtectionRenderNotice(w io.Writer, env string, e *KCLEntities) {
	if line := protectionRenderNotice(env, e); line != "" {
		fmt.Fprintln(w, line)
	}
}

// protectionRenderNotice is the one-line note writeProtectionRenderNotice
// prints, "" when the env gates nothing. The render cannot know what the
// env's control plane enforces, so it says what the gate needs rather than
// claiming it is live.
func protectionRenderNotice(env string, e *KCLEntities) string {
	if e == nil || len(e.Protection) == 0 {
		return ""
	}
	gates := make([]string, 0, len(e.Protection))
	for _, p := range e.Protection {
		source := "declared"
		if p.Source == release.ProtectionSourcePreviewDefault {
			source = "preview default"
		}
		gates = append(gates, fmt.Sprintf("%s (%s; %s)", p.Target, strings.Join(p.Modes, ", "), source))
	}
	return fmt.Sprintf("note: env %s records an access gate for %s. Rely on it only with a control plane that advertises %q: any other may serve these URLs to anyone, or ask visitors to sign in. modes = [] keeps a URL public. Load deploy/protection",
		env, strings.Join(gates, ", "), release.CapabilityEnforcesProtection)
}
