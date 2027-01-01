package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// A promotion the control plane lets through with a vulnerability warning
// succeeds, so its own sentences are all that says what is refused later: they
// are printed, and kept for the --json document. An answer without them, which
// is also what an older control plane sends, prints nothing.
func TestHostedPromotePrintsTheVulnerabilityWarning(t *testing.T) {
	const warning = "Release v2 has a known vulnerability to fix: CVE-1 in npm, fixed in 11.0.1."
	for name, tc := range map[string]struct{ field, printed, kept string }{
		"a warning":        {`,"vulnerabilityWarning":"` + warning + `"`, "warning: " + warning + "\n", warning},
		"nothing to say":   {`,"vulnerabilityWarning":""`, "", ""},
		"an older service": {``, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var warn bytes.Buffer
			store := &hostedStore{client: policyAnswerCaller{tc.field}, project: "acme", kind: deploytarget.HostedEnvPersistent, warn: &warn}
			written, err := store.Append(context.Background(), release.Promotion{Env: "prod", Release: "v2", Kind: release.KindPromote}, appendGuard{})
			if err != nil {
				t.Fatalf("the promotion failed: %v", err)
			}
			if got := warn.String(); got != tc.printed {
				t.Errorf("printed %q, want %q", got, tc.printed)
			}
			ledger := envLedger{Bindings: store}
			if got := recordedVulnWarning(ledger, promotePlan{Recorded: &written}); got != tc.kept {
				t.Errorf("the plan's warning is %q, want %q", got, tc.kept)
			}
			if got := recordedVulnWarning(ledger, promotePlan{Recorded: &release.Promotion{ID: "prm-other"}}); got != "" {
				t.Errorf("another promotion's warning is %q, want none", got)
			}
			doc, err := json.Marshal(promotePlan{VulnerabilityWarning: tc.kept})
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Contains(doc, []byte(`"vulnerability_warning"`)); got != (tc.kept != "") {
				t.Errorf("the document has vulnerability_warning = %v, want %v", got, tc.kept != "")
			}
		})
	}
}
