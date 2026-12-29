package release

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func honeycombExport() ShapeTelemetryExport {
	return ShapeTelemetryExport{
		Name: "honeycomb", Kind: TelemetryExportOTLP, Signals: []string{"traces", "logs"},
		Endpoint: "https://api.honeycomb.io", Credential: "HONEYCOMB_HEADERS",
	}
}

func exportShape(xs ...ShapeTelemetryExport) Shape {
	return Shape{Kind: EnvSelfManaged, TelemetryExports: xs}
}

// The gate: a shape with hosted exports goes only to a control plane that
// decodes AND forwards them. Decoding alone is what every forge pin bump
// advertises, so it must not admit the exports: refused, never stripped.
func TestCheckTelemetryExportsNeedsTheForwardingCapability(t *testing.T) {
	s := exportShape(honeycombExport())
	for name, reader := range map[string]*BundleReader{
		"no features":     {Features: []string{}},
		"decodes only":    {Features: BundleDocFeatures()},
		"capability only": {Features: []string{CapabilityForwardsTelemetryExports}},
	} {
		err := reader.CheckTelemetryExports(s)
		if err == nil {
			t.Fatalf("%s: a reader that does not forward exports was handed them", name)
		}
		for _, want := range []string{"honeycomb", CapabilityForwardsTelemetryExports, "forge.OnHosted"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: refusal %q does not name %q", name, err, want)
			}
		}
	}
	forwards := &BundleReader{Features: append(BundleDocFeatures(), CapabilityForwardsTelemetryExports)}
	if err := forwards.CheckTelemetryExports(s); err != nil {
		t.Fatalf("a forwarding reader was refused: %v", err)
	}
	if err := (*BundleReader)(nil).CheckTelemetryExports(s); err != nil {
		t.Fatalf("the nil reader (this forge's ledger) was refused: %v", err)
	}
	if err := (&BundleReader{Features: []string{}}).CheckTelemetryExports(exportShape()); err != nil {
		t.Fatalf("a shape without exports needs nothing of the reader: %v", err)
	}
}

// The capability is hand-advertised: it must never be in the list a control
// plane advertises verbatim on a pin bump.
func TestForwardsTelemetryExportsIsNotADecodeFeature(t *testing.T) {
	if slices.Contains(BundleDocFeatures(), CapabilityForwardsTelemetryExports) {
		t.Fatal("CapabilityForwardsTelemetryExports is in BundleDocFeatures: a pin bump alone would claim forwarding")
	}
	if !slices.Contains(BundleDocFeatures(), BundleFeatureTelemetryExports) {
		t.Fatal("BundleFeatureTelemetryExports is not advertised by this forge's decoder")
	}
}

func TestLimitShapeWithholdsExportsFromAReaderThatCannotDecodeThem(t *testing.T) {
	s := exportShape(honeycombExport())
	if got := (&BundleReader{Features: []string{}}).LimitShape(s); got.TelemetryExports != nil {
		t.Fatalf("an old reader would strict-decode telemetry_exports and refuse the shape: %+v", got.TelemetryExports)
	}
	if !s.HasOptionalParts() {
		t.Fatal("a shape with exports must make the declaration ask the control plane what it reads")
	}
	if len(s.TelemetryExports) != 1 {
		t.Fatal("LimitShape mutated its input")
	}
}

// Exports survive canonical encoding, a strict decode and Validate, and a
// shape without them encodes no key at all (so its hash is unchanged).
func TestTelemetryExportsRoundTripAndAreOmittedWhenNone(t *testing.T) {
	s := exportShape(ShapeTelemetryExport{Name: "zz", Kind: TelemetryExportDatadog, Signals: []string{"traces", "metrics"}, Credential: "DD_API_KEY", Site: "datadoghq.eu"}, honeycombExport()).Canonical()
	if s.TelemetryExports[0].Name != "honeycomb" || !slices.Equal(s.TelemetryExports[1].Signals, []string{"metrics", "traces"}) {
		t.Fatalf("not canonical: %+v", s.TelemetryExports)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("valid exports refused: %v", err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Shape
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Canonical().TelemetryExports, s.TelemetryExports) {
		t.Fatalf("round trip changed the exports:\n got %+v\nwant %+v", back.TelemetryExports, s.TelemetryExports)
	}
	none, _ := json.Marshal(exportShape().Canonical())
	if strings.Contains(string(none), "telemetry_exports") {
		t.Fatalf("a shape without exports encodes the key: %s", none)
	}
}

// The shape is what the platform's gateway acts on, so it refuses what the
// gateway must never do with a customer's credential: send it in clear, or
// to an address inside a network. And it records names, never values.
func TestValidateTelemetryExportsRefuses(t *testing.T) {
	with := func(mut func(*ShapeTelemetryExport)) ShapeTelemetryExport {
		x := honeycombExport()
		mut(&x)
		return x
	}
	for name, tc := range map[string]struct {
		exports []ShapeTelemetryExport
		want    string
	}{
		"http endpoint":      {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "http://api.honeycomb.io" })}, "must be https"},
		"ip literal":         {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "https://10.0.0.7:4318" })}, "IP address"},
		"metadata ip":        {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "https://169.254.169.254" })}, "IP address"},
		"ipv6 literal":       {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "https://[::1]:4318" })}, "IP address"},
		"cluster service":    {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "https://clickhouse.obs.svc.cluster.local" })}, "inside a network"},
		"single label":       {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "https://clickhouse" })}, "inside a network"},
		"userinfo":           {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "https://u:p@api.honeycomb.io" })}, "credentials in the URL"},
		"no endpoint":        {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Endpoint = "" })}, "required"},
		"credential value":   {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Credential = `{"x-honeycomb-team":"abc"}` })}, "must name a value in the env's secret store"},
		"k8s secret name":    {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Credential = "honeycomb-headers" })}, "must name a value in the env's secret store"},
		"bad kind":           {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Kind = "splunk" })}, "not one of otlp"},
		"unsupported signal": {[]ShapeTelemetryExport{{Name: "s", Kind: TelemetryExportSentry, Signals: []string{"metrics"}, OrgSlug: "acme", Credential: "SENTRY"}}, "carries only logs, traces"},
		"no signal":          {[]ShapeTelemetryExport{with(func(x *ShapeTelemetryExport) { x.Signals = nil })}, "no signal"},
		"duplicate":          {[]ShapeTelemetryExport{honeycombExport(), honeycombExport()}, "declared twice"},
		"sentry no org":      {[]ShapeTelemetryExport{{Name: "s", Kind: TelemetryExportSentry, Signals: []string{"traces"}, Credential: "SENTRY"}}, "org_slug"},
		"sentry http url":    {[]ShapeTelemetryExport{{Name: "s", Kind: TelemetryExportSentry, Signals: []string{"traces"}, OrgSlug: "acme", URL: "http://sentry.acme.io", Credential: "SENTRY"}}, "must be https"},
		"datadog no key":     {[]ShapeTelemetryExport{{Name: "d", Kind: TelemetryExportDatadog, Signals: []string{"traces"}}}, "needs credential"},
		"otlp field on dd":   {[]ShapeTelemetryExport{{Name: "d", Kind: TelemetryExportDatadog, Signals: []string{"traces"}, Credential: "DD", Endpoint: "https://x.example.com"}}, "kind otlp's"},
	} {
		err := exportShape(tc.exports...).Validate()
		if err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an ErrInvalid naming %q", name, err, tc.want)
		}
	}
}

// Status reporting is hand-advertised too: a pin bump alone must not claim a
// control plane serves the two rpcs behind it, and (unlike forwarding) a
// reader that lacks it still forwards.
func TestReportsTelemetryExportStatusIsNotADecodeFeature(t *testing.T) {
	if slices.Contains(BundleDocFeatures(), CapabilityReportsTelemetryExportStatus) {
		t.Fatal("CapabilityReportsTelemetryExportStatus is in BundleDocFeatures: a pin bump alone would claim status rpcs")
	}
	forwardsOnly := &BundleReader{Features: append(BundleDocFeatures(), CapabilityForwardsTelemetryExports)}
	if err := forwardsOnly.CheckTelemetryExports(exportShape()); err != nil {
		t.Fatalf("status reporting is not required to forward exports: %v", err)
	}
}
