package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// writeDeclarationRenderNotices prints the render's notes about what the env
// declares for its control plane to act on: image signing, access
// protection, then hosted identity inputs.
func writeDeclarationRenderNotices(w io.Writer, env string, e *KCLEntities) {
	writeSigningRenderNotices(w, env, e)
	writeProtectionRenderNotice(w, env, e)
	writeIdentityInputWarnings(w, e)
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
	return fmt.Sprintf("note: env %s gates the hosted URLs of %s. The gate is recorded in the release shape and enforced by a control plane that advertises %q; one that does not serves them public. Load deploy/protection",
		env, strings.Join(gates, ", "), release.CapabilityEnforcesProtection)
}
