package deploytarget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// exportCP is a control plane for the telemetry-export rpcs. It records every
// procedure called, in order, so a test can assert that a refusal came BEFORE
// the first write (EnsureEnvironment).
type exportCP struct {
	features []string
	// envs is the ListEnvironments answer: "" none, else one env named prod.
	hasEnv bool
	// check maps credential name -> state enum name for CheckTelemetryExportCredentials.
	check    map[string]string
	checkErr error
	// failCheckCall, when > 0, fails only that (1-based) CheckTelemetryExportCredentials call.
	failCheckCall int
	checkCalls    int
	// secrets is the ListSecrets answer (name -> row), listErr its failure.
	secrets map[string]map[string]any
	listErr error
	calls   []string
	asked   [][]string
}

func (c *exportCP) Call(_ context.Context, proc string, req, out any) error {
	short := proc[strings.LastIndex(proc, "/")+1:]
	c.calls = append(c.calls, short)
	var reply any
	switch short {
	case "GetCapabilities":
		reply = map[string]any{"bundleDocumentFeatures": c.features}
	case "ListEnvironments":
		if c.hasEnv {
			reply = map[string]any{"environments": []any{map[string]any{"id": "env_1", "name": "prod"}}}
		} else {
			reply = map[string]any{}
		}
	case "CheckTelemetryExportCredentials":
		c.checkCalls++
		if c.checkErr != nil {
			return c.checkErr
		}
		if c.checkCalls == c.failCheckCall {
			return errors.New("batch boom")
		}
		raw, _ := json.Marshal(req)
		var body struct {
			Credentials []string `json:"credentials"`
		}
		_ = json.Unmarshal(raw, &body)
		c.asked = append(c.asked, body.Credentials)
		var rows []any
		for _, n := range body.Credentials {
			st := c.check[n]
			if st == "" {
				st = "TELEMETRY_EXPORT_CREDENTIAL_STATE_READABLE"
			}
			rows = append(rows, map[string]any{"name": n, "state": st})
		}
		reply = map[string]any{"credentials": rows}
	case "ListSecrets":
		if c.listErr != nil {
			return c.listErr
		}
		var rows []any
		for _, r := range c.secrets {
			rows = append(rows, r)
		}
		reply = map[string]any{"secrets": rows}
	case "EnsureEnvironment":
		reply = map[string]any{"environment": map[string]any{"id": "env_1", "name": "prod"}}
	default:
		return errors.New("unexpected procedure " + proc)
	}
	b, _ := json.Marshal(reply)
	return json.Unmarshal(b, out)
}

func (c *exportCP) ensured() bool { return slices.Contains(c.calls, "EnsureEnvironment") }

const (
	stateMissing  = "TELEMETRY_EXPORT_CREDENTIAL_STATE_MISSING"
	stateDeleted  = "TELEMETRY_EXPORT_CREDENTIAL_STATE_DELETED"
	stateUnknown  = "TELEMETRY_EXPORT_CREDENTIAL_STATE_UNKNOWN"
	stateReadable = "TELEMETRY_EXPORT_CREDENTIAL_STATE_READABLE"
)

func withReports() []string {
	return append(release.BundleDocFeatures(), release.CapabilityForwardsTelemetryExports, release.CapabilityReportsTelemetryExportStatus)
}

func forwardsOnly() []string {
	return append(release.BundleDocFeatures(), release.CapabilityForwardsTelemetryExports)
}

func exportsRef(warn *bytes.Buffer, exports ...release.ShapeTelemetryExport) HostedEnvRef {
	ref := HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: &release.Shape{Kind: release.EnvSelfManaged, TelemetryExports: exports}}
	if warn != nil {
		ref.Warn = warn
	}
	return ref
}

func honeycomb(credential string) release.ShapeTelemetryExport {
	return release.ShapeTelemetryExport{Name: "honeycomb", Kind: release.TelemetryExportOTLP, Signals: []string{"traces"},
		Endpoint: "https://api.honeycomb.io", Credential: credential}
}

// THE SAFETY PROPERTY: a credential the store does not hold is refused before
// the environment is written, naming the export, the secret and the command.
func TestEnsureHostedEnvironment_RefusesAnExportWhoseCredentialIsMissingBeforeAnyWrite(t *testing.T) {
	cp := &exportCP{features: withReports(), hasEnv: true, check: map[string]string{"HONEYCOMB_HEADERS": stateMissing}}
	_, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(nil, honeycomb("HONEYCOMB_HEADERS")))
	if err == nil {
		t.Fatal("a missing credential was not refused")
	}
	for _, want := range []string{`ensure environment "prod"`, `export "honeycomb"`, "HONEYCOMB_HEADERS",
		"env secret set --env prod HONEYCOMB_HEADERS", "Nothing of this deploy was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if cp.ensured() {
		t.Errorf("EnsureEnvironment was called before the refusal: %v", cp.calls)
	}
}

func TestEnsureHostedEnvironment_RefusesADeletedExportCredentialAndSaysSo(t *testing.T) {
	cp := &exportCP{features: withReports(), hasEnv: true, check: map[string]string{"HONEYCOMB_HEADERS": stateDeleted}}
	_, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(nil, honeycomb("HONEYCOMB_HEADERS")))
	if err == nil || !strings.Contains(err.Error(), "deleted") || !strings.Contains(err.Error(), "env secret set --env prod HONEYCOMB_HEADERS") {
		t.Fatalf("err = %v, want a refusal naming the deleted version and the command", err)
	}
	if cp.ensured() {
		t.Errorf("EnsureEnvironment was called before the refusal: %v", cp.calls)
	}
}

func TestEnsureHostedEnvironment_ProceedsWhenTheExportCredentialIsReadable(t *testing.T) {
	cp := &exportCP{features: withReports(), hasEnv: true, check: map[string]string{"HONEYCOMB_HEADERS": stateReadable}}
	var warn bytes.Buffer
	if _, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(&warn, honeycomb("HONEYCOMB_HEADERS"))); err != nil {
		t.Fatal(err)
	}
	if !cp.ensured() || warn.Len() != 0 {
		t.Errorf("calls %v, warning %q: want the ensure sent and no warning", cp.calls, warn.String())
	}
}

// An env the control plane has never seen holds no secrets: every credential
// is missing, and nothing is created to find that out.
func TestEnsureHostedEnvironment_AnUnknownEnvironmentHoldsNoCredentials(t *testing.T) {
	cp := &exportCP{features: withReports(), hasEnv: false}
	_, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(nil, honeycomb("HONEYCOMB_HEADERS")))
	if err == nil || !strings.Contains(err.Error(), "env secret set --env prod HONEYCOMB_HEADERS") {
		t.Fatalf("err = %v, want a missing-credential refusal", err)
	}
	if cp.ensured() || slices.Contains(cp.calls, "CheckTelemetryExportCredentials") {
		t.Errorf("calls %v: nothing may be written or asked of an env that does not exist", cp.calls)
	}
}

// A control plane that forwards exports but cannot judge a credential falls
// back to the env's secret list: present means a live current version.
func TestEnsureHostedEnvironment_ExportCredentialFallsBackToTheSecretList(t *testing.T) {
	ref := func() HostedEnvRef { return exportsRef(nil, honeycomb("HONEYCOMB_HEADERS")) }
	t.Run("absent from the list", func(t *testing.T) {
		cp := &exportCP{features: forwardsOnly(), hasEnv: true, secrets: map[string]map[string]any{}}
		_, _, err := EnsureHostedEnvironment(context.Background(), cp, ref())
		if err == nil || !strings.Contains(err.Error(), "env secret set --env prod HONEYCOMB_HEADERS") {
			t.Fatalf("err = %v", err)
		}
		if cp.ensured() || slices.Contains(cp.calls, "CheckTelemetryExportCredentials") {
			t.Errorf("calls %v", cp.calls)
		}
	})
	t.Run("current version deleted", func(t *testing.T) {
		cp := &exportCP{features: forwardsOnly(), hasEnv: true, secrets: map[string]map[string]any{
			"HONEYCOMB_HEADERS": {"name": "HONEYCOMB_HEADERS", "currentVersion": 3, "currentVersionDeleted": true}}}
		_, _, err := EnsureHostedEnvironment(context.Background(), cp, ref())
		if err == nil || !strings.Contains(err.Error(), "deleted") {
			t.Fatalf("err = %v, want a deleted-version refusal", err)
		}
	})
	t.Run("live current version", func(t *testing.T) {
		cp := &exportCP{features: forwardsOnly(), hasEnv: true, secrets: map[string]map[string]any{
			"HONEYCOMB_HEADERS": {"name": "HONEYCOMB_HEADERS", "currentVersion": 2}}}
		if _, _, err := EnsureHostedEnvironment(context.Background(), cp, ref()); err != nil {
			t.Fatal(err)
		}
		if !cp.ensured() {
			t.Errorf("calls %v: the ensure was not sent", cp.calls)
		}
	})
}

// A verdict forge could not get is no reason to block a deploy: it warns that
// the credential went unverified and proceeds.
func TestEnsureHostedEnvironment_AnUnverifiableExportCredentialWarnsAndProceeds(t *testing.T) {
	for name, cp := range map[string]*exportCP{
		"state unknown":     {features: withReports(), hasEnv: true, check: map[string]string{"HONEYCOMB_HEADERS": stateUnknown}},
		"check call fails":  {features: withReports(), hasEnv: true, checkErr: errors.New("boom")},
		"secret list fails": {features: forwardsOnly(), hasEnv: true, listErr: errors.New("list boom")},
	} {
		t.Run(name, func(t *testing.T) {
			var warn bytes.Buffer
			if _, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(&warn, honeycomb("HONEYCOMB_HEADERS"))); err != nil {
				t.Fatalf("an unverifiable credential refused the deploy: %v", err)
			}
			if !cp.ensured() {
				t.Errorf("calls %v: the ensure was not sent", cp.calls)
			}
			if !strings.Contains(warn.String(), "HONEYCOMB_HEADERS") || !strings.Contains(warn.String(), "proceeds unverified") {
				t.Errorf("warning = %q, want the credential named and 'proceeds unverified'", warn.String())
			}
		})
	}
}

// More credentials than one check carries are asked in batches. A batch that
// fails leaves its own names unverified, but never discards what another
// batch confirmed: a MISSING credential in the first batch still refuses
// when the second call fails.
func TestEnsureHostedEnvironment_AFailedBatchKeepsAnotherBatchsRefusal(t *testing.T) {
	var exports []release.ShapeTelemetryExport
	for i := range maxTelemetryExportCredentialsPerCheck + 4 {
		x := honeycomb(fmt.Sprintf("CRED_%02d", i))
		x.Name = fmt.Sprintf("export-%02d", i)
		exports = append(exports, x)
	}
	cp := &exportCP{features: withReports(), hasEnv: true, check: map[string]string{"CRED_00": stateMissing}, failCheckCall: 2}
	var warn bytes.Buffer
	_, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(&warn, exports...))
	if err == nil {
		t.Fatalf("a missing credential in the first batch was not refused once the second batch failed (warning %q)", warn.String())
	}
	for _, want := range []string{`export "export-00"`, "env secret set --env prod CRED_00", "Nothing of this deploy was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if cp.ensured() {
		t.Errorf("EnsureEnvironment was called before the refusal: %v", cp.calls)
	}
	if cp.checkCalls != 2 {
		t.Errorf("CheckTelemetryExportCredentials called %d times, want 2 batches", cp.checkCalls)
	}
	for _, want := range []string{"CRED_16", "CRED_19", "batch boom"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks the unverified batch's %q:\n%v", want, err)
		}
	}
}

// An export that carries no credential (an otlp export with no headers)
// needs no call at all.
func TestEnsureHostedEnvironment_AnExportWithoutACredentialAsksNothing(t *testing.T) {
	cp := &exportCP{features: withReports(), hasEnv: true}
	if _, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(nil, honeycomb(""))); err != nil {
		t.Fatal(err)
	}
	for _, p := range cp.calls {
		if p == "ListEnvironments" || p == "CheckTelemetryExportCredentials" || p == "ListSecrets" {
			t.Errorf("calls %v: a credential-less export asked about secrets", cp.calls)
		}
	}
}

// Two exports sharing a credential are asked about it once, and a refusal
// names both.
func TestEnsureHostedEnvironment_ExportsSharingACredentialAreCheckedOnce(t *testing.T) {
	a, b := honeycomb("SHARED"), honeycomb("SHARED")
	b.Name = "grafana"
	cp := &exportCP{features: withReports(), hasEnv: true, check: map[string]string{"SHARED": stateMissing}}
	_, _, err := EnsureHostedEnvironment(context.Background(), cp, exportsRef(nil, a, b))
	if err == nil || !strings.Contains(err.Error(), `"honeycomb"`) || !strings.Contains(err.Error(), `"grafana"`) {
		t.Fatalf("err = %v, want both exports named", err)
	}
	if len(cp.asked) != 1 || !slices.Equal(cp.asked[0], []string{"SHARED"}) {
		t.Errorf("asked %v, want one check for [SHARED]", cp.asked)
	}
}

// 64-bit counters arrive as JSON strings in proto3 JSON; numbers are accepted
// too; delta_baseline is carried through for the renderer to call held back.
func TestGetTelemetryExportStatusDecodesInt64AsStringAndNumber(t *testing.T) {
	body := `{"forwarding":true,"windowStart":"2026-12-14T13:00:00Z","exports":[
	  {"name":"honeycomb","kind":"otlp","signals":["logs","traces"],"credential":"HONEYCOMB_HEADERS",
	   "credentialState":"TELEMETRY_EXPORT_CREDENTIAL_STATE_DELETED","credentialDetail":"d",
	   "sentItems":"1234","sentBytes":"567890","dropped":[{"reason":"queue_full","items":"5"},{"reason":"delta_baseline","items":7}],
	   "lastSuccessAt":"2026-12-15T12:59:01Z","lastFailureAt":"2026-12-15T11:00:00Z","lastFailureClass":"auth",
	   "lastReportedAt":"2026-12-15T12:59:30Z","state":"failing"},
	  {"name":"dd","kind":"datadog","sentItems":42,"sentBytes":9}]}`
	got, err := GetTelemetryExportStatus(context.Background(), rawCaller(body), "env_1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Forwarding || got.WindowStart != "2026-12-14T13:00:00Z" || len(got.Exports) != 2 {
		t.Fatalf("status = %+v", got)
	}
	h := got.Exports[0]
	if h.SentItems != 1234 || h.SentBytes != 567890 || h.CredentialState != TelemetryCredentialDeleted ||
		len(h.Dropped) != 2 || h.Dropped[0] != (TelemetryExportDrop{"queue_full", 5}) || h.Dropped[1] != (TelemetryExportDrop{"delta_baseline", 7}) ||
		h.LastFailureClass != "auth" || h.State != "failing" || h.LastReportedAt == "" {
		t.Errorf("export = %+v", h)
	}
	if d := got.Exports[1]; d.SentItems != 42 || d.SentBytes != 9 || d.CredentialState != TelemetryCredentialNone {
		t.Errorf("number-form export = %+v", d)
	}
}

type rawCaller string

func (r rawCaller) Call(_ context.Context, _ string, _, out any) error {
	return json.Unmarshal([]byte(r), out)
}

func TestCredentialStateFromWire(t *testing.T) {
	for in, want := range map[string]TelemetryCredentialState{
		"": TelemetryCredentialNone, "TELEMETRY_EXPORT_CREDENTIAL_STATE_UNSPECIFIED": TelemetryCredentialNone,
		stateReadable: TelemetryCredentialReadable, stateMissing: TelemetryCredentialMissing,
		stateDeleted: TelemetryCredentialDeleted, stateUnknown: TelemetryCredentialUnknown,
		"TELEMETRY_EXPORT_CREDENTIAL_STATE_FROM_THE_FUTURE": TelemetryCredentialUnknown,
	} {
		if got := credentialStateFromWire(in); got != want {
			t.Errorf("credentialStateFromWire(%q) = %q, want %q", in, got, want)
		}
	}
}
