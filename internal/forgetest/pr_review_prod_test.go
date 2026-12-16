package forgetest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Exercise the actual example, not the root project's pin or a copied bundle.
func TestPRReviewProductionRender(t *testing.T) {
	testkit.Slow(t, "renders the PR reviewer production KCL with the example's pinned forge")
	root := kclRoot(t)
	project := filepath.Join(root, "sdk/ts/engine/examples/pr-review")
	run := func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(root, "scripts/forge.sh"), args...)
		cmd.Dir = project
		// The example has its own pin; the release gate's root FORGE_BIN must not override it.
		cmd.Env = append(os.Environ(), "FORGE_BIN=", "FORGE_ALLOW_VERSION_SKEW=0")
		out, err := cmd.Output()
		if exit, ok := err.(*exec.ExitError); ok {
			t.Logf("forge stderr: %s", exit.Stderr)
		}
		require.NoError(t, err)
		return out
	}

	var workload struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Name string `yaml:"name"`
		} `yaml:"metadata"`
		Spec struct {
			Kind string `yaml:"kind"`
			Env  []struct {
				Name          string `yaml:"name"`
				Value         string `yaml:"value"`
				ManagedSecret *struct {
					Name     string `yaml:"name"`
					Optional bool   `yaml:"optional"`
				} `yaml:"managedSecret"`
			} `yaml:"env"`
			Ports     []map[string]any `yaml:"ports"`
			Probes    map[string]any   `yaml:"probes"`
			Resources map[string]int   `yaml:"resources"`
		} `yaml:"spec"`
	}
	rendered := run("env", "render", "prod", "--no-digest", "--tag", "regression")
	require.Contains(t, string(rendered), "# cluster: hosted\n")
	require.NoError(t, yaml.Unmarshal(rendered, &workload))
	require.Equal(t, "Workload", workload.Kind)
	require.Equal(t, "pr-review", workload.Metadata.Name)
	require.Equal(t, "service", workload.Spec.Kind)
	values := map[string]string{}
	secrets := map[string]bool{}
	for _, env := range workload.Spec.Env {
		if env.ManagedSecret != nil {
			require.Equal(t, env.Name, env.ManagedSecret.Name)
			secrets[env.Name] = env.ManagedSecret.Optional
		} else {
			values[env.Name] = env.Value
		}
	}
	require.Equal(t, "0", values["PR_REVIEW_SAMPLE_PERCENT"])
	require.Equal(t, "", values["PR_REVIEW_GITHUB_CONNECTION"], "installation remains owner-gated")
	require.Equal(t, "reliant-labs/reliant,reliant-labs/forge,reliant-labs/control-plane", values["PR_REVIEW_REPOS"])
	require.Equal(t, "https://api.reliantapi.com", values["RELIANT_ENGINE_URL"])
	require.Equal(t, "8080", values["PORT"])
	require.Equal(t, map[string]bool{"RELIANT_ENGINE_KEY": false, "GITHUB_WEBHOOK_SECRET": false, "RELIANT_WEBHOOK_SECRETS": true}, secrets)
	require.Equal(t, []map[string]any{{"name": "http", "port": 8080, "expose": true, "protocol": "tcp"}}, workload.Spec.Ports)
	require.Equal(t, "/healthz", workload.Spec.Probes["readinessPath"])
	require.Equal(t, "/healthz", workload.Spec.Probes["livenessPath"])
	require.Equal(t, map[string]int{"cpuRequestMillicores": 125, "cpuLimitMillicores": 125, "memoryRequestBytes": 512 * 1024 * 1024, "memoryLimitBytes": 512 * 1024 * 1024}, workload.Spec.Resources)

	// Build metadata is deliberately absent from deployment manifests. Evaluate
	// the shared workload through the same pinned forge to cover its Docker wiring.
	var build struct {
		Type       string            `json:"type"`
		Dockerfile string            `json:"dockerfile"`
		Contexts   map[string]string `json:"build_contexts"`
	}
	require.NoError(t, json.Unmarshal(run("env", "kcl", "eval", "deploy/kcl/workloads.k", "-S", "pr_review.build", "--format", "json"), &build))
	require.Equal(t, "docker", build.Type)
	require.Equal(t, "Dockerfile", build.Dockerfile)
	require.Equal(t, map[string]string{"engine": "../..", "sdkts": "../../..", "web": "../../../../../frontends/web"}, build.Contexts)
	for _, path := range build.Contexts {
		info, err := os.Stat(filepath.Join(project, path))
		require.NoError(t, err)
		require.True(t, info.IsDir())
	}
}
