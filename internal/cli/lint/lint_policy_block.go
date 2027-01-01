// File: internal/cli/lint/lint_policy_block.go
//
// forge-delivery-policy-not-recorded — a delivery_policy block whose every
// value is a default. The release shape leaves such a block out
// (release.Shape.Canonical), and a control plane reads a shape without one as
// vuln_gate and provenance_sbom at audit. So a block that spells out
// `mode = "enforce"` for both refuses nothing, and nothing used to say so.
//
// Only an env with a control plane is judged: without one forge judges the
// block itself, defaults included.
//
// ADVISORY: a warning, never a gate by default. lint.rules can raise it.
// `forge env render` and `forge env deploy` print the same text
// (internal/cli/policy_block_notice.go).
package lint

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/release"
)

// rulePolicyBlockNotRecorded is the rule ID this lane emits.
const rulePolicyBlockNotRecorded = "forge-delivery-policy-not-recorded"

// PolicyBlockFix is what makes an unrecorded delivery_policy block count.
const PolicyBlockFix = "state one value that is not a default, such as `vuln_gate = forge.VulnPolicy {warn_severity = \"medium\"}`: " +
	"the whole block is then recorded, with both checks at enforce unless it says otherwise. " +
	"To audit on purpose, set both to mode = \"audit\" (`forge skill load deploy/delivery-policy/vuln-gate`)"

// PolicyBlockNotRecorded says that env's delivery_policy block is not
// recorded, and what follows; "" when there is nothing to say. policy is the
// rendered block, nil when the env declares none.
func PolicyBlockNotRecorded(env string, controlPlane bool, policy *release.ShapeDeliveryPolicy) string {
	if !controlPlane || policy == nil || !policy.IsDefault() {
		return ""
	}
	return "env " + env + "'s delivery_policy block has only default values, and forge does not record such a block: " +
		"Reliant Cloud then only audits vuln_gate and provenance_sbom and refuses no deploy over them, " +
		"even where the block says mode = \"enforce\""
}

// collectPolicyBlockJSON renders every env and reports the ones whose block is
// not recorded. A render that fails is the render's own error to report.
func collectPolicyBlockJSON(ctx context.Context, projectDir string, cfg *config.ProjectConfig) []lintJSONFinding {
	dir := deployKCLDirFor(cfg)
	entries, err := os.ReadDir(filepath.Join(projectDir, dir))
	if err != nil {
		return nil
	}
	var out []lintJSONFinding
	for _, e := range entries {
		envDir := filepath.Join(projectDir, dir, e.Name())
		if _, err := os.Stat(filepath.Join(envDir, "main.k")); err != nil {
			continue
		}
		raw, err := lintKCLRun(ctx, projectDir, envDir, []string{"env=" + strconv.Quote(e.Name())})
		if err != nil {
			continue
		}
		if msg := renderedPolicyBlockNotRecorded(e.Name(), raw); msg != "" {
			out = append(out, lintJSONFinding{
				File:     filepath.ToSlash(filepath.Join(dir, e.Name(), "main.k")),
				Severity: lintSevWarning,
				Rule:     rulePolicyBlockNotRecorded,
				Message:  msg,
				FixHint:  PolicyBlockFix,
			})
		}
	}
	return out
}

// renderedPolicyBlockNotRecorded is PolicyBlockNotRecorded over a render's JSON.
func renderedPolicyBlockNotRecorded(env string, raw []byte) string {
	var doc struct {
		Output struct {
			ControlPlane   *struct{}                    `json:"control_plane"`
			DeliveryPolicy *release.ShapeDeliveryPolicy `json:"delivery_policy"`
		} `json:"output"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return PolicyBlockNotRecorded(env, doc.Output.ControlPlane != nil, doc.Output.DeliveryPolicy)
}
