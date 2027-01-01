// File: internal/cli/lint/kubernetes_inventory.go
//
// kubernetes-inventory-dead-declaration — a step of every `forge lint`: a
// forge.KubernetesInventory declaration that ships nothing because it steps
// into a list the declaration itself names (a field or list path inside a
// declared or every-row list, a field naming or holding a declared list, one
// list path declared twice). A list ships only element by element.
//
// Such a declaration validated before nested inventory lists (v1.34.0), and
// semver at major 1 keeps it rendering, with the output it always had:
// `forge env render` warns for it (pkg/deploy KubernetesInventory.Warnings).
// This lane is where it gates, through the warn-first rollout
// (lint_rollout_table.go): an error finding, a warning until GatesFrom. The
// same mistake in a declaration that nests lists is refused by validation,
// so never reaches here. v1.34.0 gated it on arrival (its tag carried a row
// keyed to v1.33.0); its row is v1.35.0 now, so it warns through v1.35.x.
//
// OPT-IN BY ADOPTION. A project whose KCL declares no KubernetesInventory is
// not rendered. An env that does not render is named in the lane's note and
// skipped: `forge env render` owns the render error.
package lint

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/lint/secrets"
	"github.com/reliant-labs/forge/internal/linter/finding"
	"github.com/reliant-labs/forge/internal/linter/suppress"
	"github.com/reliant-labs/forge/pkg/deploy"
)

// ruleInventoryDeadDeclaration is the rule the lane emits.
const ruleInventoryDeadDeclaration = "kubernetes-inventory-dead-declaration"

// inventoryDeclaration is how a KCL file declares a Kubernetes inventory.
var inventoryDeclaration = regexp.MustCompile(`\bKubernetesInventory\s*\{`)

// inventoryWarningPath is the first path a deploy.KubernetesInventory
// warning names after its object: `field "a.b"` or `list a.b`.
var inventoryWarningPath = regexp.MustCompile(`(?:field "([A-Za-z0-9_.]+)"|list ([A-Za-z0-9_.]+))`)

// inventoryLaneResult is what the lane found and what it judged.
type inventoryLaneResult struct {
	findings   []finding.Finding
	adopted    bool
	envs       int
	unrendered []string
}

// inventoryAdopted reports whether any KCL file declares a KubernetesInventory.
func inventoryAdopted(files []secrets.SourceFile) bool {
	for _, f := range files {
		for _, line := range strings.Split(f.Text, "\n") {
			if !isKCLCommentLine(line) && inventoryDeclaration.MatchString(line) {
				return true
			}
		}
	}
	return false
}

// decodeRenderedInventories reads `output.kubernetes_inventories` from a
// render.
func decodeRenderedInventories(raw []byte) ([]deploy.KubernetesInventory, error) {
	var wrapper struct {
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, fmt.Errorf("parse render: %w", err)
	}
	body := raw
	if len(wrapper.Output) > 0 {
		body = wrapper.Output
	}
	var out struct {
		Inventories []deploy.KubernetesInventory `json:"kubernetes_inventories"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse render output: %w", err)
	}
	return out.Inventories, nil
}

// inventoryFindings renders every env and reports each inventory warning,
// on the line of the KCL that names its path when one does (the env's
// main.k first), else on the env's main.k.
func inventoryFindings(ctx context.Context, projectDir string, cfg *config.ProjectConfig) inventoryLaneResult {
	kclDir := deployKCLDirFor(cfg)
	files := readKCLFiles(projectDir, kclDir)
	var res inventoryLaneResult
	if !inventoryAdopted(files) {
		return res
	}
	res.adopted = true
	entries, err := os.ReadDir(filepath.Join(projectDir, kclDir))
	if err != nil {
		return res
	}
	seen := map[string]bool{}
	var all []finding.Finding
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		mainK := filepath.Join(projectDir, kclDir, ent.Name(), "main.k")
		if _, err := os.Stat(mainK); err != nil {
			continue
		}
		raw, err := lintKCLRun(ctx, projectDir, mainK, []string{
			"image_tag=" + strconv.Quote("lint"), "namespace=" + strconv.Quote(""), "env=" + strconv.Quote(ent.Name()),
		})
		if err != nil {
			res.unrendered = append(res.unrendered, ent.Name())
			continue
		}
		invs, err := decodeRenderedInventories(raw)
		if err != nil {
			res.unrendered = append(res.unrendered, ent.Name())
			continue
		}
		res.envs++
		envFile := filepath.ToSlash(filepath.Join(kclDir, ent.Name(), "main.k"))
		for _, inv := range invs {
			for _, w := range inv.Warnings() {
				file, line := locateInventoryWarning(files, envFile, w)
				// One declaration in a shared file warns once, however
				// many envs and clusters render it.
				key := file + "\x00" + strconv.Itoa(line) + "\x00" + w
				if seen[key] {
					continue
				}
				seen[key] = true
				all = append(all, finding.Finding{
					Rule:     ruleInventoryDeadDeclaration,
					Severity: finding.SeverityError,
					File:     file,
					Line:     line,
					Message:  "env " + ent.Name() + ", cluster " + strconv.Quote(inv.Cluster) + ": " + w,
					Remediation: "declare the path as the message says (a list's leaves in its fields, a list inside a list in its lists), " +
						"or remove it: it ships nothing (`forge skill load observability/destination/inventory-objects`)",
				})
			}
		}
	}
	applied := suppress.ApplyFiles(projectDir, all, os.ReadFile)
	res.findings = append(append([]finding.Finding{}, applied.Kept...), applied.Violations...)
	return res
}

// locateInventoryWarning finds the KCL line naming the warning's path:
// the env's own main.k first, then any KCL file.
func locateInventoryWarning(files []secrets.SourceFile, envFile, warning string) (string, int) {
	m := inventoryWarningPath.FindStringSubmatch(warning)
	if m == nil {
		return envFile, 0
	}
	needle := strconv.Quote(m[1] + m[2])
	find := func(f secrets.SourceFile) int {
		for i, l := range strings.Split(f.Text, "\n") {
			if !isKCLCommentLine(l) && strings.Contains(l, needle) {
				return i + 1
			}
		}
		return 0
	}
	for _, f := range files {
		if f.Path == envFile {
			if line := find(f); line > 0 {
				return f.Path, line
			}
		}
	}
	for _, f := range files {
		if line := find(f); line > 0 {
			return f.Path, line
		}
	}
	return envFile, 0
}

// collectInventoryJSON is the JSON arm. An error finding gates, through
// the warn-first rollout.
func collectInventoryJSON(rc *lintRunCtx) ([]lintJSONFinding, bool, error) {
	res := inventoryFindings(rc.ctx, rc.cwd, rc.cfg)
	out := findingsToJSON(res.findings)
	switch {
	case !res.adopted:
		out = append(out, ranNote("no forge.KubernetesInventory declared — nothing to check"))
	default:
		note := fmt.Sprintf("judged the Kubernetes inventory of %d env(s)", res.envs)
		if len(res.unrendered) > 0 {
			note += fmt.Sprintf("; not judged, did not render: %s (`forge env render <env>` shows why)", strings.Join(res.unrendered, ", "))
		}
		out = append(out, ranNote(note))
	}
	return out, anyErrorFinding(out), nil
}
