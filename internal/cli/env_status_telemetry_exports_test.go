package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// exportStatusCaller answers GetCapabilities with features and
// GetTelemetryExportStatus with status (or statusErr).
type exportStatusCaller struct {
	features  []string
	status    string
	statusErr error
	calls     []string
}

func (c *exportStatusCaller) Call(_ context.Context, proc string, _, out any) error {
	c.calls = append(c.calls, proc[strings.LastIndex(proc, "/")+1:])
	switch {
	case proc == deploytarget.ProcDeployCapabilities:
		b, _ := json.Marshal(map[string]any{"bundleDocumentFeatures": c.features})
		return json.Unmarshal(b, out)
	case strings.HasSuffix(proc, "/GetTelemetryExportStatus"):
		if c.statusErr != nil {
			return c.statusErr
		}
		return json.Unmarshal([]byte(c.status), out)
	}
	return errors.New("unexpected procedure " + proc)
}

func declaredExports() []release.ShapeTelemetryExport {
	return []release.ShapeTelemetryExport{{Name: "honeycomb", Kind: "otlp", Signals: []string{"traces"}, Credential: "HONEYCOMB_HEADERS"}}
}

func reportsFeatures(extra ...string) []string {
	return append(append(release.BundleDocFeatures(), release.CapabilityReportsTelemetryExportStatus), extra...)
}

const exportStatusBody = `{"forwarding":true,"windowStart":"2026-12-14T13:00:00Z","exports":[
 {"name":"honeycomb","kind":"otlp","signals":["logs","traces"],"credential":"HONEYCOMB_HEADERS",
  "credentialState":"TELEMETRY_EXPORT_CREDENTIAL_STATE_MISSING","credentialDetail":"",
  "sentItems":"1234","sentBytes":"567890",
  "dropped":[{"reason":"queue_full","items":"5"},{"reason":"delta_baseline","items":"7"}],
  "lastSuccessAt":"2026-12-15T12:59:01Z","lastFailureAt":"2026-12-15T13:10:00Z","lastFailureClass":"auth",
  "lastReportedAt":"2026-12-15T13:10:30Z","state":"credential_missing"},
 {"name":"grafana","kind":"otlp","signals":["metrics"],"credential":"GRAFANA_HEADERS",
  "credentialState":"TELEMETRY_EXPORT_CREDENTIAL_STATE_READABLE","sentItems":"10","sentBytes":"900",
  "lastSuccessAt":"2026-12-15T13:00:00Z","state":"healthy"}]}`

func renderExports(t *testing.T, x *envStatusTelemetryExports) string {
	t.Helper()
	var out bytes.Buffer
	writeEnvStatusRecords(&out, envStatusRecords{Source: "control plane", Sessions: []envStatusSession{}, TelemetryExports: x})
	return out.String()
}

// Case 1: the control plane reports status: one line per export with its
// state, counts, drops (delta_baseline held back, not lost), last success and
// failure with class, and the credential's fix command when it is missing.
func TestEnvStatusTelemetryExports_ReportedByTheControlPlane(t *testing.T) {
	c := &exportStatusCaller{features: reportsFeatures(release.CapabilityForwardsTelemetryExports), status: exportStatusBody}
	x := telemetryExportsOf(context.Background(), c, "prod", "env_1", declaredExports())
	if x == nil || !x.Supported || x.Forwarding == nil || !*x.Forwarding || len(x.Exports) != 2 {
		t.Fatalf("exports = %+v", x)
	}
	if h := x.Exports[0]; h.SentItems != 1234 || h.SentBytes != 567890 || h.CredentialState != "missing" || h.LastFailureClass != "auth" {
		t.Fatalf("honeycomb = %+v", h)
	}
	text := renderExports(t, x)
	for _, want := range []string{
		"honeycomb [otlp: logs, traces] CREDENTIAL_MISSING", "sent 1234 items (554.6 KiB)",
		"dropped 5 (queue_full 5)", "held back 7 (delta_baseline 7: waiting for a baseline, not lost)",
		"last success 2026-12-15T12:59:01Z", "last failure 2026-12-15T13:10:00Z (auth)",
		"credential HONEYCOMB_HEADERS is MISSING", "env secret set --env prod HONEYCOMB_HEADERS",
		"grafana [otlp: metrics] HEALTHY", "counted since 2026-12-14T13:00:00Z",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	// A readable credential is not a finding: no credential line for grafana.
	if strings.Contains(text, "credential GRAFANA_HEADERS") {
		t.Errorf("a readable credential was reported:\n%s", text)
	}
	// delta_baseline is never summed into "dropped".
	if strings.Contains(text, "dropped 12") {
		t.Errorf("held-back items were counted as lost:\n%s", text)
	}

	doc, _ := json.Marshal(envStatusRecords{Source: "control plane", TelemetryExports: x})
	for _, want := range []string{`"telemetry_exports":{"supported":true,"forwarding":true,"window_start":"2026-12-14T13:00:00Z"`,
		`"credential_state":"missing"`, `"sent_items":1234`, `"sent_bytes":567890`,
		`"dropped":[{"reason":"queue_full","items":5},{"reason":"delta_baseline","items":7}]`, `"last_failure_class":"auth"`,
		`"state":"credential_missing"`} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("json lacks %s:\n%s", want, doc)
		}
	}
}

// Forwarding false is said plainly: nothing is being forwarded now.
func TestEnvStatusTelemetryExports_NotForwardingNow(t *testing.T) {
	body := `{"forwarding":false,"exports":[{"name":"honeycomb","kind":"otlp","signals":["traces"],"state":"not_forwarding","sentItems":"3","sentBytes":"30"}]}`
	c := &exportStatusCaller{features: reportsFeatures(), status: body}
	x := telemetryExportsOf(context.Background(), c, "prod", "env_1", declaredExports())
	if x == nil || x.Forwarding == nil || *x.Forwarding {
		t.Fatalf("exports = %+v, want forwarding=false", x)
	}
	text := renderExports(t, x)
	if !strings.Contains(text, "nothing is being forwarded now") || !strings.Contains(text, "NOT_FORWARDING") {
		t.Errorf("text:\n%s", text)
	}
}

// Case 2: not advertised, but the env declares exports. Two distinct lines.
func TestEnvStatusTelemetryExports_StatusNotReportedByThisControlPlane(t *testing.T) {
	forwards := &exportStatusCaller{features: append(release.BundleDocFeatures(), release.CapabilityForwardsTelemetryExports)}
	x := telemetryExportsOf(context.Background(), forwards, "prod", "env_1", declaredExports())
	text := renderExports(t, x)
	if !strings.Contains(text, "per-export health is not reported by this control plane (it does not advertise reports-telemetry-export-status)") {
		t.Errorf("text:\n%s", text)
	}
	if strings.Contains(text, "NOT being forwarded") {
		t.Errorf("a control plane that forwards was said not to:\n%s", text)
	}
	if x.Supported || x.Forwarding != nil || slicesContains(forwards.calls, "GetTelemetryExportStatus") {
		t.Errorf("exports = %+v calls %v: unsupported must not call the rpc and forwarding is unknown (null)", x, forwards.calls)
	}

	neither := &exportStatusCaller{features: release.BundleDocFeatures()}
	x = telemetryExportsOf(context.Background(), neither, "prod", "env_1", declaredExports())
	text = renderExports(t, x)
	if !strings.Contains(text, "per-export health is not reported") ||
		!strings.Contains(text, "the exports are NOT being forwarded (it does not advertise forwards-telemetry-exports now)") {
		t.Errorf("text:\n%s", text)
	}
	if x.Forwarding == nil || *x.Forwarding {
		t.Errorf("forwarding = %v, want false", x.Forwarding)
	}
	doc, _ := json.Marshal(x)
	if !strings.Contains(string(doc), `"supported":false,"forwarding":false`) {
		t.Errorf("json = %s", doc)
	}
}

// Case 3: nothing declared, nothing listed: nothing printed, no field.
func TestEnvStatusTelemetryExports_NothingDeclaredPrintsNothing(t *testing.T) {
	for name, c := range map[string]*exportStatusCaller{
		"not advertised":          {features: release.BundleDocFeatures()},
		"advertised, none listed": {features: reportsFeatures(), status: `{"forwarding":true}`},
	} {
		x := telemetryExportsOf(context.Background(), c, "prod", "env_1", nil)
		if x != nil {
			t.Errorf("%s: exports = %+v, want nil", name, x)
		}
		if got := renderExports(t, x); strings.Contains(got, "exports") {
			t.Errorf("%s: printed an exports line:\n%s", name, got)
		}
		if doc, _ := json.Marshal(envStatusRecords{Source: "control plane"}); strings.Contains(string(doc), "telemetry_exports") {
			t.Errorf("%s: json carries telemetry_exports: %s", name, doc)
		}
	}
}

// Case 4: the rpc fails: a detail line, never an error, verdict untouched.
func TestEnvStatusTelemetryExports_ReadFailureIsADetailLine(t *testing.T) {
	c := &exportStatusCaller{features: reportsFeatures(), statusErr: errors.New("connection refused")}
	x := telemetryExportsOf(context.Background(), c, "prod", "env_1", declaredExports())
	if x == nil || x.Detail != "could not read telemetry export status: connection refused" {
		t.Fatalf("exports = %+v", x)
	}
	if text := renderExports(t, x); !strings.Contains(text, "could not read telemetry export status: connection refused") {
		t.Errorf("text:\n%s", text)
	}
}

// A deleted credential names the deleted version in the fix; unknown carries
// the store's detail.
func TestEnvStatusTelemetryExports_CredentialStates(t *testing.T) {
	x := &envStatusTelemetryExports{env: "prod", Supported: true, Exports: []envStatusTelemetryExport{
		{Name: "a", Kind: "otlp", Signals: []string{"logs"}, Credential: "A_KEY", CredentialState: "deleted", State: "credential_deleted"},
		{Name: "b", Kind: "otlp", Signals: []string{"logs"}, Credential: "B_KEY", CredentialState: "unknown", CredentialDetail: "store down", State: "idle"},
	}}
	text := renderExports(t, x)
	for _, want := range []string{"credential A_KEY is DELETED: set it with", "env secret set --env prod A_KEY", "credential B_KEY is UNKNOWN (store down)"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "set --env prod B_KEY") {
		t.Errorf("an unknown credential was given a fix command:\n%s", text)
	}
}

func slicesContains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// The records read wires it in: a hosted env's records carry its exports'
// health, and a failing status rpc is a detail line on that one field, not a
// failure of the records read (so never of the verdict).
func TestReadHostedEnvRecordsCarriesTelemetryExports(t *testing.T) {
	entities := &KCLEntities{
		Workloads: []WorkloadEntity{hostedWL("api")},
		Observability: &ObservabilityEntity{Enabled: true, Exports: []ObservabilityExportEntity{{
			Name: "honeycomb", Kind: "otlp", Signals: []string{"traces"}, Endpoint: "https://api.honeycomb.io",
			Credential: &struct {
				Name string `json:"name"`
				Key  string `json:"key"`
			}{Name: "hc", Key: "HONEYCOMB_HEADERS"},
		}}},
	}
	live := map[string]any{"environments": []any{map[string]any{"environment": map[string]any{
		"id": "env_prod", "name": "prod", "lifetime": "DEPLOY_ENVIRONMENT_LIFETIME_PERSISTENT",
		"secretPosture": "DEPLOY_SECRET_POSTURE_WRITE_ONLY", "hostedSlot": true}}}}
	for name, tc := range map[string]struct {
		fake       *fakeDSOTCaller
		wantDetail string
		wantItems  int64
	}{
		"status read": {
			fake: &fakeDSOTCaller{replies: map[string]any{
				procGetLiveView:                                          live,
				deploytarget.ProcDeployCapabilities:                      map[string]any{"bundleDocumentFeatures": reportsFeatures(release.CapabilityForwardsTelemetryExports)},
				"controlplane.v1.DeployService/GetTelemetryExportStatus": json.RawMessage(exportStatusBody),
			}},
			wantItems: 1234,
		},
		"status rpc fails": {
			fake: &fakeDSOTCaller{replies: map[string]any{
				procGetLiveView:                     live,
				deploytarget.ProcDeployCapabilities: map[string]any{"bundleDocumentFeatures": reportsFeatures()},
			}, errs: map[string]error{"controlplane.v1.DeployService/GetTelemetryExportStatus": errors.New("unavailable")}},
			wantDetail: "could not read telemetry export status: unavailable",
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := &hostedStore{client: tc.fake, project: "shop", endpoint: "https://cp.example"}
			rec, err := readHostedEnvRecordsFrom(context.Background(), store, "prod", entities, time.Now())
			if err != nil {
				t.Fatalf("a telemetry export read changed the records read's outcome: %v", err)
			}
			x := rec.TelemetryExports
			if x == nil {
				t.Fatalf("records carry no telemetry_exports: %+v", rec)
			}
			if tc.wantDetail != "" && x.Detail != tc.wantDetail {
				t.Errorf("detail = %q, want %q", x.Detail, tc.wantDetail)
			}
			if tc.wantItems != 0 && (len(x.Exports) == 0 || x.Exports[0].SentItems != tc.wantItems) {
				t.Errorf("exports = %+v", x.Exports)
			}
			if !rec.SessionsRead {
				t.Errorf("the rest of the records were not read: %+v", rec)
			}
		})
	}
}
