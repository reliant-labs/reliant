package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestMLRemediationNoExecutorWarning: a policy that names no image says what
// does not happen and the line that changes it, with the org id and the new
// grant only where the env needs them.
func TestMLRemediationNoExecutorWarning(t *testing.T) {
	const pin = "ghcr.io/reliant-labs/forge-ml-remediator:v9@sha256:0"
	byForge := &KCLEntities{ControlPlane: &ControlPlaneEntity{}, Applier: applierForge}
	for _, tc := range []struct {
		name       string
		e          *KCLEntities
		r          MLRemediationNoExecutorOutput
		want, lack []string
	}{
		{
			"recommend", &KCLEntities{}, MLRemediationNoExecutorOutput{Cluster: "gpu", Mode: "recommend", Image: pin},
			[]string{`forge.Remediation on "gpu" (mode recommend)`, "nothing in the cluster proposes", "{image = forge.ML_REMEDIATOR_IMAGE}, or executor = False if"},
			[]string{"org_id", "cluster connect", "pins no image"},
		},
		{
			"act", &KCLEntities{}, MLRemediationNoExecutorOutput{Cluster: "gpu", Mode: "act", Image: pin},
			[]string{"nothing carries its actions out", `or mode = "recommend" with executor = False if`}, nil,
		},
		{
			"no pin", &KCLEntities{}, MLRemediationNoExecutorOutput{Cluster: "gpu", Mode: "recommend"},
			[]string{`{image = "<your image>"}`, "pins no image"}, []string{"ML_REMEDIATOR_IMAGE"},
		},
		{
			"control plane, applied by forge", byForge, MLRemediationNoExecutorOutput{Cluster: "gpu", Mode: "recommend", Image: pin, NeedsOrgID: true},
			[]string{`{image = forge.ML_REMEDIATOR_IMAGE, org_id = "<org id>"}`, "cluster list --json"}, []string{"cluster connect"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mlRemediationNoExecutorWarning(tc.e, tc.r)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("lacks %q:\n%s", w, got)
				}
			}
			for _, w := range tc.lack {
				if strings.Contains(got, w) {
					t.Errorf("says %q:\n%s", w, got)
				}
			}
		})
	}
	if w := componentImageWarnings(nil); w != nil {
		t.Errorf("nil entities warned: %q", w)
	}
}

// mlNoExecutorEnv declares a remediation policy and no executor image, in an
// env its control plane's hub converges.
const mlNoExecutorEnv = `import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "acme", connected_cluster = "h100"}
output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _gpu}}]
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {EXECUTOR}}]
})
`

// The warning is printed where a person looks before a deploy (forge env
// render) and names the grant a hub-converged env needs first. An env that
// declined the executor hears nothing. kcl/tests
// positive_ml_remediation_executor_offline.k pins the KCL half.
func TestMLRemediationNoExecutorWarnsAtRender(t *testing.T) {
	testkit.Slow(t, "renders KCL")
	kclplugin.Register()
	for _, tc := range []struct {
		name, executor string
		warns          bool
	}{
		{"default", "", true},
		{"declined", "executor = False", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for f, c := range map[string]string{
				"kcl.mod": "[package]\nname = \"noexecutor\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
				"main.k":  strings.Replace(mlNoExecutorEnv, "EXECUTOR", tc.executor, 1),
			} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out, err := kclrender.Run(dir, dir, nil)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			e, err := parseKCLEntities(out)
			if err != nil {
				t.Fatal(err)
			}
			var notes bytes.Buffer
			writeDeclarationRenderNotices(&notes, "prod", e)
			got := notes.String()
			if strings.Contains(got, "names no image for its executor") != tc.warns {
				t.Errorf("warned = %v, want %v:\n%s", !tc.warns, tc.warns, got)
			}
			if tc.warns && (!strings.Contains(got, "org_id = ") || !strings.Contains(got, "re-run `forge cloud cluster connect` for this cluster before the deploy")) {
				t.Errorf("the warning lacks the org id or the grant:\n%s", got)
			}
		})
	}
}

// The deploy says it too, once, in an env with no control plane: nothing else
// tells whoever deploys that the policy runs no executor.
func TestDeployWarnsOfARemediationPolicyWithoutAnExecutor(t *testing.T) {
	testkit.Slow(t, "evaluates KCL and runs the deploy")
	requirePOSIXFake(t, "kubectl")
	kclplugin.Register()
	dir := workloadURLProject(t, "prod", `    project = "acme"
    env = "prod"
    cluster_target = forge.ClusterTarget {cluster = "gke_gpu", namespace = "acme-prod"}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api:v1"
        ports = [fw.Port {name = "http", port = 8080}]
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "gke_gpu", namespace = "acme-prod"}}
    }]
    ml_stacks = [forge.MLStack {
        cluster = forge.ClusterTarget {cluster = "gke_gpu", namespace = "acme-prod"}
        remediation = forge.Remediation {}
    }]`)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte("#!/bin/sh\ncat >/dev/null 2>&1\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(dir)
	useLedgerHome(t, t.TempDir())
	writeProjectName(t, dir, "acme")

	for _, tc := range []struct {
		name      string
		preflight bool
		want      int
	}{{"deploy", false, 1}, {"the preflight before it", true, 0}} {
		var notes string
		captureStdout(t, func() {
			notes, _ = captureStderrE(t, func() error {
				return runDeploy(context.Background(), "prod", deployOptions{dryRun: true, preflightOnly: tc.preflight, skipClusterApply: true, imageTag: "v1"})
			})
		})
		if got := strings.Count(notes, "names no image for its executor"); got != tc.want {
			t.Errorf("%s warned %d times, want %d:\n%s", tc.name, got, tc.want, notes)
		}
	}
}
