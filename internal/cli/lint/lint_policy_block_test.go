package lint

import (
	"context"
	"strings"
	"testing"
)

// TestCollectPolicyBlock renders each env for real: a block that states only
// defaults is reported, spelled out or empty; one that is recorded, no block,
// and an env with no control plane are not.
func TestCollectPolicyBlock(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; skipped in -short")
	}
	env := func(binding, block string) string {
		return "import forge\n\noutput = forge.render(forge.Bundle {\n    project = \"acme\"\n" + binding + block + "})\n"
	}
	const (
		cp = "    control_plane = forge.ControlPlane {endpoint = \"https://cp.example\"}\n" +
			"    frontends = [forge.Frontend {name = \"web\", path = \"frontends/web\", public_dir = \"out\", image = \"ghcr.io/acme/web\", runtime = forge.OnHosted {}}]\n"
		noPlane  = "    frontends = [forge.Frontend {name = \"web\", path = \"frontends/web\", runtime = forge.OnHost {}}]\n"
		enforced = "    delivery_policy = forge.DeliveryPolicy {\n" +
			"        vuln_gate = forge.VulnPolicy {mode = \"enforce\"}\n" +
			"        provenance_sbom = forge.Control {mode = \"enforce\"}\n    }\n"
		// What `forge project new` scaffolds.
		scaffold = "    delivery_policy = forge.DeliveryPolicy {\n" +
			"        dora = forge.DoraPolicy {count_as_failure = [\"rollback\", \"obs_check_regressed\"]}\n    }\n"
	)
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"forge.yaml":                     staticExportForgeYAML,
		"deploy/kcl/kcl.mod":             "[package]\nname = \"acme_deploy\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"deploy/kcl/enforced/main.k":     env(cp, enforced),
		"deploy/kcl/empty/main.k":        env(cp, "    delivery_policy = forge.DeliveryPolicy {}\n"),
		"deploy/kcl/none/main.k":         env(cp, ""),
		"deploy/kcl/scaffold/main.k":     env(cp, scaffold),
		"deploy/kcl/fixed/main.k":        env(cp, "    delivery_policy = forge.DeliveryPolicy {\n        vuln_gate = forge.VulnPolicy {warn_severity = \"medium\"}\n    }\n"),
		"deploy/kcl/selfhosted/main.k":   env(noPlane, enforced),
		"deploy/kcl/unrenderable/main.k": "import forge\noutput = nonsense\n",
	})
	got := collectPolicyBlockJSON(context.Background(), root, loadStaticExportConfig(t))
	var files []string
	for _, f := range got {
		files = append(files, f.File)
		if f.Rule != rulePolicyBlockNotRecorded || f.Severity != lintSevWarning {
			t.Errorf("%s: %s at %s, want an advisory %s", f.File, f.Rule, f.Severity, rulePolicyBlockNotRecorded)
		}
		for _, want := range []string{"does not record", "Reliant Cloud then only audits"} {
			if !strings.Contains(f.Message, want) {
				t.Errorf("%s: message lacks %q: %s", f.File, want, f.Message)
			}
		}
		if !strings.Contains(f.FixHint, `warn_severity = "medium"`) {
			t.Errorf("%s: the fix names no value that makes the block count: %s", f.File, f.FixHint)
		}
	}
	if s := strings.Join(files, " "); s != "deploy/kcl/empty/main.k deploy/kcl/enforced/main.k" {
		t.Errorf("reported %q, want the empty and the enforced env only", s)
	}
}
