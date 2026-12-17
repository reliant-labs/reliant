package envdoc

import (
	"strings"
	"testing"
)

// selfManaged is a document whose telemetry stays in-house: a control plane
// keeps its ledger, nothing is hosted.
const selfManaged = `apiVersion: forge.dev/env/v1
project: shop
env: prod
control_plane: {}
observability:
`

func TestObservabilityReadDocumentTakesTheSchemaDefaults(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "prod.yaml", selfManaged+"  read: {prometheus: {url: 'https://prom.example.com', token_env: PROM_TOKEN}}\n")
	r := loadOutput(t, dir, "prod")["observability"].(map[string]any)["read"].(map[string]any)
	p := r["prometheus"].(map[string]any)
	labels := p["labels"].(map[string]any)
	if labels["service"] != "service_name" || labels["version"] != "service_version" || p["judge_by"] != "version" {
		t.Errorf("prometheus = %v, want PrometheusRead's defaults", p)
	}
	if e, _ := r["fail_on_explicit"].([]any); len(e) != 0 {
		t.Errorf("fail_on_explicit = %v, want none without a release_health", e)
	}
}

func TestObservabilityReadDocumentNamesAnExplicitFailOn(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "prod.yaml", selfManaged+"  read: {prometheus: {url: 'https://prom.example.com'}}\n"+
		"release_health: {window_seconds: 900, min_requests: 50, max_error_rate_increase: 0.01, max_p95_ratio: 1.5, new_issue_min_events: 3, fail_on: [new_issue, error_rate]}\n")
	r := loadOutput(t, dir, "prod")["observability"].(map[string]any)["read"].(map[string]any)
	if got, _ := r["fail_on_explicit"].([]any); len(got) != 2 || got[0] != "error_rate" || got[1] != "new_issue" {
		t.Errorf("fail_on_explicit = %v, want [error_rate new_issue]", got)
	}
}

// A document that restates the default fail_on still declares it: every code
// it names is explicit, so one the source cannot answer holds the verdict.
func TestObservabilityReadDocumentNamesTheDefaultFailOnWhenDeclared(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "prod.yaml", selfManaged+"  read: {prometheus: {url: 'https://prom.example.com'}}\n"+
		"release_health: {window_seconds: 900, min_requests: 50, max_error_rate_increase: 0.01, max_p95_ratio: 1.5, new_issue_min_events: 3, "+
		"fail_on: [new_issue, regressed_issue, error_rate, alert_firing, probe_failed, browser_errors, browser_failed_requests, browser_page_load]}\n")
	r := loadOutput(t, dir, "prod")["observability"].(map[string]any)["read"].(map[string]any)
	got, _ := r["fail_on_explicit"].([]any)
	if len(got) != 8 || got[0] != "alert_firing" || got[7] != "regressed_issue" {
		t.Errorf("fail_on_explicit = %v, want the eight declared codes, sorted", got)
	}
}

func TestObservabilityReadDocumentRefusals(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"plain http", "  read: {prometheus: {url: 'http://prom.example.com'}}\n", "plain http"},
		{"loopback http is allowed", "  read: {prometheus: {url: 'http://127.0.0.1:9090'}}\n", ""},
		{"user info", "  read: {prometheus: {url: 'https://u:p@prom.example.com'}}\n", "no user info"},
		{"no source", "  read: {}\n", "declares no source"},
		{"selector names the version label", "  read: {prometheus: {url: 'https://p.example.com', selector: {service_version: v1}}}\n", "selector"},
		{"selector key is not a label name", "  read: {prometheus: {url: 'https://p.example.com', selector: {'a=~\".*\"': x}}}\n", "selector"},
		{"bad judge_by", "  read: {prometheus: {url: 'https://p.example.com', judge_by: maybe}}\n", "judge_by"},
		{"bad token_env", "  read: {prometheus: {url: 'https://p.example.com', token_env: 'not a var'}}\n", "token_env"},
		{"token_from_control_plane", "  destination: {token_from_control_plane: true}\n  read: {prometheus: {url: 'https://p.example.com'}}\n", "token_from_control_plane"},
		{"telemetry off", "  enabled: false\n  read: {prometheus: {url: 'https://p.example.com'}}\n", "requires enabled observability"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeDoc(t, dir, "prod.yaml", selfManaged+c.body)
			_, _, err := Load(dir, "prod", Options{})
			if c.want == "" {
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Load error = %v, want one naming %q", err, c.want)
			}
		})
	}
}
