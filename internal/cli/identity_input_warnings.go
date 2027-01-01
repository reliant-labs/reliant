package cli

import (
	"fmt"
	"io"

	"github.com/reliant-labs/forge/pkg/release"
)

// identityInputWarnings are the render's warnings for the env's hosted
// identity inputs (release.IdentityInputWarnings): an input named outside the
// reserved RELIANT_IDENTITY_INPUT_, each naming the reserved name to move it
// to. A warning only: such a name can be read today, so semver at major 1
// keeps it rendering. For an env on Reliant Cloud the names that cannot work
// are refused by the KCL render before this runs (_idn_input_errors); on
// another control plane they are warned about here.
func identityInputWarnings(e *KCLEntities) []string {
	if e == nil {
		return nil
	}
	ws := release.IdentityInputWarnings(e.AllIdentities())
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		out = append(out, "warning: "+w)
	}
	return out
}

// writeIdentityInputWarnings prints identityInputWarnings on w.
func writeIdentityInputWarnings(w io.Writer, e *KCLEntities) {
	for _, line := range identityInputWarnings(e) {
		fmt.Fprintln(w, line)
	}
}
