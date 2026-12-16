package deploy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/internal/otelcoltest"
	"github.com/reliant-labs/forge/pkg/testkit"
)

func exportsSpec() ObservabilityAgentSpec {
	s := agentSpec()
	exports := []TelemetryExport{
		{Name: "honeycomb", Kind: ExportKindOTLP, Signals: []string{"traces", "metrics", "logs"}, Endpoint: "https://api.honeycomb.io",
			Credential: &ObservabilitySecretKey{Name: "honeycomb", Key: "headers"}},
		{Name: "errors", Kind: ExportKindSentry, Signals: []string{"traces", "logs"}, OrgSlug: "acme",
			Credential: &ObservabilitySecretKey{Name: "sentry-export", Key: "token"}},
		{Name: "dd", Kind: ExportKindDatadog, Signals: []string{"traces", "metrics", "logs"}, Site: "datadoghq.eu",
			Credential: &ObservabilitySecretKey{Name: "datadog-key", Key: "api-key"}},
	}
	s.Exports = &exports
	return s
}

func parseConfig(t *testing.T, raw string) map[string]any {
	t.Helper()
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func pipelineExporters(t *testing.T, cfg map[string]any, pipeline string) []string {
	t.Helper()
	p, ok := cfg["service"].(map[string]any)["pipelines"].(map[string]any)[pipeline].(map[string]any)
	if !ok {
		t.Fatalf("no pipeline %q", pipeline)
	}
	var out []string
	for _, e := range p["exporters"].([]any) {
		out = append(out, e.(string))
	}
	return out
}

// Each export is an exporter added to the pipelines that carry its signals,
// beside the destination, which every pipeline keeps.
func TestExportsAreAddedToTheAgentPipelines(t *testing.T) {
	cfg, err := exportsSpec().AgentConfigFor(agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	c := parseConfig(t, cfg)
	want := map[string][]string{
		"traces":       {"otlphttp/destination", "otlphttp/export_honeycomb", "sentry/export_errors", "datadog/export_dd"},
		"metrics":      {"otlphttp/destination", "otlphttp/export_honeycomb", "datadog/export_dd"},
		"metrics/node": {"otlphttp/destination", "otlphttp/export_honeycomb", "datadog/export_dd"},
		// sentry carries logs; the file-logs pipeline is the logs pipeline.
		"logs": {"otlphttp/destination", "otlphttp/export_honeycomb", "sentry/export_errors", "datadog/export_dd"},
	}
	for p, exp := range want {
		if got := pipelineExporters(t, c, p); strings.Join(got, ",") != strings.Join(exp, ",") {
			t.Errorf("pipeline %s exporters = %v, want %v", p, got, exp)
		}
	}
	exporters := c["exporters"].(map[string]any)
	for _, id := range []string{"otlphttp/export_honeycomb", "sentry/export_errors", "datadog/export_dd"} {
		if _, ok := exporters[id]; !ok {
			t.Errorf("exporter %s is not defined", id)
		}
	}
	if strings.Contains(cfg, "ph_") || strings.Contains(cfg, "Bearer") {
		t.Errorf("a credential value leaked into the config:\n%s", cfg)
	}
	for _, ref := range []string{"${env:FORGE_EXPORT_HONEYCOMB}", "${env:FORGE_EXPORT_ERRORS}", "${env:FORGE_EXPORT_DD}"} {
		if !strings.Contains(cfg, ref) {
			t.Errorf("config does not read the credential from %s", ref)
		}
	}
	// An export never takes the destination's place on the profiles pipeline.
	s := exportsSpec()
	s.Signals.Profiles = true
	cfg2, err := s.AgentConfigFor(agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	if got := pipelineExporters(t, parseConfig(t, cfg2), "profiles"); len(got) != 1 {
		t.Errorf("profiles exporters = %v, want only the destination", got)
	}
}

// A export of fewer signals is left off the pipelines it does not carry.
func TestExportSignalsSelectPipelines(t *testing.T) {
	s := agentSpec()
	s.Exports = &[]TelemetryExport{{Name: "posthog", Kind: ExportKindOTLP, Signals: []string{"logs"}, Endpoint: "https://us.i.posthog.com/i"}}
	cfg, err := s.AgentConfigFor(agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	c := parseConfig(t, cfg)
	if got := pipelineExporters(t, c, "traces"); len(got) != 1 {
		t.Errorf("traces exporters = %v, want only the destination", got)
	}
	if got := pipelineExporters(t, c, "logs"); len(got) != 2 || got[1] != "otlphttp/export_posthog" {
		t.Errorf("logs exporters = %v, want the destination and posthog", got)
	}
	if strings.Contains(cfg, "FORGE_EXPORT_POSTHOG") {
		t.Errorf("an export with no credential reads one:\n%s", cfg)
	}
}

// The node agent reads each credential through a secretKeyRef into the
// variable the config names: the value is never in the ConfigMap.
func TestExportCredentialsAreSecretKeyRefsOnTheDaemonSet(t *testing.T) {
	ds := renderedDaemonSet(t, exportsSpec())
	got := map[string]string{}
	for _, e := range ds.Spec.Template.Spec.Containers[0].Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			got[e.Name] = e.ValueFrom.SecretKeyRef.Name + "/" + e.ValueFrom.SecretKeyRef.Key
		}
	}
	for env, ref := range map[string]string{
		"FORGE_EXPORT_HONEYCOMB": "honeycomb/headers",
		"FORGE_EXPORT_ERRORS":    "sentry-export/token",
		"FORGE_EXPORT_DD":        "datadog-key/api-key",
		"FORGE_OTLP_HEADERS":     "otlp-auth/headers",
	} {
		if got[env] != ref {
			t.Errorf("env %s = %q, want secretKeyRef %q (all: %v)", env, got[env], ref, got)
		}
	}
}

// The local forwarder reads each credential from a file, since its container
// is handed no per-export variable.
func TestExportsOnTheForwarderReadCredentialFiles(t *testing.T) {
	s := exportsSpec().WithExportCredentialFiles("/var/log/forge/.telemetry/exports")
	cfg, err := s.ForwarderConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cfg, "${file:/var/log/forge/.telemetry/exports/honeycomb}") || strings.Contains(cfg, "${env:FORGE_EXPORT_") {
		t.Errorf("forwarder does not read the credentials from files:\n%s", cfg)
	}
	c := parseConfig(t, cfg)
	if got := pipelineExporters(t, c, "logs"); len(got) != 4 {
		t.Errorf("forwarder logs exporters = %v, want the destination and three exports", got)
	}
}

func TestExportsRefusedWhenInvalid(t *testing.T) {
	for name, mut := range map[string]func(*TelemetryExport){
		"bad kind": func(e *TelemetryExport) { e.Kind = "splunk" },
		"sentry metrics": func(e *TelemetryExport) {
			*e = TelemetryExport{Name: "s", Kind: ExportKindSentry, Signals: []string{"metrics"}, OrgSlug: "a", Credential: &ObservabilitySecretKey{Name: "x", Key: "y"}}
		},
		"sentry no org": func(e *TelemetryExport) {
			*e = TelemetryExport{Name: "s", Kind: ExportKindSentry, Signals: []string{"traces"}, Credential: &ObservabilitySecretKey{Name: "x", Key: "y"}}
		},
		"datadog no key": func(e *TelemetryExport) {
			*e = TelemetryExport{Name: "d", Kind: ExportKindDatadog, Signals: []string{"traces"}}
		},
		"no signal":           func(e *TelemetryExport) { e.Signals = nil },
		"otlp bad endpoint":   func(e *TelemetryExport) { e.Endpoint = "api.honeycomb.io" },
		"signal env disabled": func(e *TelemetryExport) { e.Signals = []string{"profiles"} },
		"bad name":            func(e *TelemetryExport) { e.Name = "Honey_Comb" },
	} {
		t.Run(name, func(t *testing.T) {
			s := agentSpec()
			e := TelemetryExport{Name: "honeycomb", Kind: ExportKindOTLP, Signals: []string{"traces"}, Endpoint: "https://api.honeycomb.io"}
			mut(&e)
			s.Exports = &[]TelemetryExport{e}
			if _, err := s.AgentConfigFor(agentCtx); err == nil {
				t.Fatal("rendered an invalid export")
			}
		})
	}
	t.Run("duplicate", func(t *testing.T) {
		s := agentSpec()
		e := TelemetryExport{Name: "a", Kind: ExportKindOTLP, Signals: []string{"traces"}, Endpoint: "https://x.example.com"}
		s.Exports = &[]TelemetryExport{e, e}
		if _, err := s.AgentConfigFor(agentCtx); err == nil {
			t.Fatal("rendered two exports of one name")
		}
	})
}

// No exports renders exactly what it rendered before: the goldens pin it, and
// this pins that the destination alone yields one exporter on every pipeline.
func TestNoExportsKeepsTheDestinationAlone(t *testing.T) {
	cfg, err := agentSpec().AgentConfigFor(agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cfg, "export_") || strings.Contains(cfg, "FORGE_EXPORT") {
		t.Errorf("an env with no exports renders export wiring:\n%s", cfg)
	}
}

// Both renderers' configs, with every kind of export, load in the pinned
// collector (contrib 0.162.0): every component exists, every key is one it
// reads, and each credential resolves.
func TestExportConfigsValidateInThePinnedCollector(t *testing.T) {
	testkit.Slow(t, "runs the pinned otelcol-contrib validate (docker or a local binary)")
	col := otelcoltest.Find(t)
	for name, render := range map[string]func(dir string) (string, error){
		"agent": func(string) (string, error) { return exportsSpec().AgentConfigFor(agentCtx) },
		"forwarder": func(dir string) (string, error) {
			creds := filepath.Join(dir, "exports")
			if err := os.MkdirAll(creds, 0o755); err != nil {
				return "", err
			}
			for n, v := range map[string]string{"honeycomb": `{"x-honeycomb-team":"k"}`, "errors": "sentry-token", "dd": "0123456789abcdef0123456789abcdef"} {
				if err := os.WriteFile(filepath.Join(creds, n), []byte(v), 0o644); err != nil {
					return "", err
				}
			}
			return exportsSpec().WithExportCredentialFiles(creds).ForwarderConfig()
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			raw, err := render(dir)
			if err != nil {
				t.Fatal(err)
			}
			cfg := parseConfig(t, raw)
			if name == "agent" {
				// No pod here to authenticate kubeletstats with.
				cfg["receivers"].(map[string]any)["kubeletstats"].(map[string]any)["auth_type"] = "none"
			}
			b, err := yaml.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, b, 0o644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			env := []string{"K8S_NODE_NAME=node-a", "K8S_NODE_IP=10.0.0.1", agentHeadersEnv + `={"authorization":"x"}`,
				"FORGE_EXPORT_HONEYCOMB={\"x-honeycomb-team\":\"k\"}", "FORGE_EXPORT_ERRORS=sentry-token", "FORGE_EXPORT_DD=0123456789abcdef0123456789abcdef"}
			args := append([]string{"validate"}, exportsSpec().CollectorArgs(path)...)
			out, err := otelcoltest.Command(ctx, col, dir, fmt.Sprintf("forge-export-validate-%d", time.Now().UnixNano()), env, args...).CombinedOutput()
			if err != nil {
				t.Fatalf("otelcol validate: %v\n%s\nconfig:\n%s", err, out, b)
			}
		})
	}
}
