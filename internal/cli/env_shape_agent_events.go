package cli

import (
	"fmt"
	"io"
	"sync"

	"github.com/reliant-labs/forge/pkg/release"
)

// agentEventsUnconvergedNoted dedupes the warning per env and process: a
// deploy that writes an env's bundle more than once says it once.
var agentEventsUnconvergedNoted sync.Map

// noteAgentEventsUnconverged warns, once per env, when the env declares
// forge.AgentEvents and reader's control plane does not converge them
// (release.BundleReader.AgentEventsWarning): the declaration is recorded, or
// left out for a reader that cannot decode it, and narrows nothing until the
// control plane is upgraded. A warning and not a refusal: the declaration only
// narrows, and unconverged it leaves the env as one that declares none.
func noteAgentEventsUnconverged(w io.Writer, env string, shape release.Shape, reader *release.BundleReader) {
	msg := reader.AgentEventsWarning(env, shape)
	if msg == "" {
		return
	}
	if _, seen := agentEventsUnconvergedNoted.LoadOrStore(env, true); !seen {
		fmt.Fprintf(w, "[bundle] Warning: %s\n", msg)
	}
}
