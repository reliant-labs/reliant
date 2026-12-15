package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func exportEntities(runtimes ...string) *KCLEntities {
	e := &KCLEntities{Observability: &ObservabilityEntity{Enabled: true, Exports: []ObservabilityExportEntity{
		{Name: "honeycomb", Kind: "otlp", Signals: []string{"traces", "logs"}, Endpoint: "https://api.honeycomb.io", Protocol: "http/protobuf"},
		{Name: "errors", Kind: "sentry", Signals: []string{"traces"}, OrgSlug: "acme"},
	}}}
	e.Observability.Exports[0].Credential = &struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	}{Name: "honeycomb", Key: "HONEYCOMB_HEADERS"}
	e.Observability.Exports[1].Credential = &struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	}{Name: "sentry", Key: "SENTRY_AUTH_TOKEN"}
	for i, rt := range runtimes {
		e.Workloads = append(e.Workloads, WorkloadEntity{Name: string(rune('a' + i)), Runtime: RuntimeEntity{Type: rt}})
	}
	return e
}

// TestShapeTelemetryExportsOf: an env with a hosted workload records its
// exports, credential by its secret-store key (never the Kubernetes Secret
// name, never a value); an env forge runs every collector for records none,
// so its shape encodes as it did before the field.
func TestShapeTelemetryExportsOf(t *testing.T) {
	got := shapeTelemetryExportsOf(exportEntities(RuntimeHosted, RuntimeHost))
	want := []release.ShapeTelemetryExport{
		{Name: "honeycomb", Kind: "otlp", Signals: []string{"traces", "logs"}, Endpoint: "https://api.honeycomb.io", Protocol: "http/protobuf", Credential: "HONEYCOMB_HEADERS"},
		{Name: "errors", Kind: "sentry", Signals: []string{"traces"}, OrgSlug: "acme", Credential: "SENTRY_AUTH_TOKEN"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shapeTelemetryExportsOf = %+v\nwant %+v", got, want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, TelemetryExports: got}).Validate(); err != nil {
		t.Fatalf("the projected exports do not validate: %v", err)
	}

	hostedFrontend := exportEntities()
	hostedFrontend.Frontends = []FrontendEntity{{Name: "web", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted}}}
	if shapeTelemetryExportsOf(hostedFrontend) == nil {
		t.Error("a hosted frontend's telemetry goes to the gateway too: its env must record the exports")
	}
	hostedDB := exportEntities()
	hostedDB.Databases = []DatabaseEntity{{Name: "orders", Runtime: RuntimeHosted}}
	if shapeTelemetryExportsOf(hostedDB) == nil {
		t.Error("a hosted database's telemetry is collected by the platform: its env must record the exports")
	}

	hostedStore := exportEntities(RuntimeCluster, RuntimeHost)
	hostedStore.KeyValueStores = []KeyValueStoreEntity{{Name: "cache", Runtime: RuntimeHosted}}
	storeExports := shapeTelemetryExportsOf(hostedStore)
	if !reflect.DeepEqual(storeExports, want) {
		t.Fatalf("hosted store exports = %+v, want %+v", storeExports, want)
	}
	storeShape := release.Shape{Kind: release.EnvSelfManaged, TelemetryExports: storeExports}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := reader.CheckTelemetryExports(storeShape); err == nil || !strings.Contains(err.Error(), release.CapabilityForwardsTelemetryExports) {
		t.Fatalf("hosted store must require forwarding capability, got %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityForwardsTelemetryExports)
	if err := reader.CheckTelemetryExports(storeShape); err != nil {
		t.Fatalf("forwarding-capable reader refused hosted store exports: %v", err)
	}

	for name, e := range map[string]*KCLEntities{
		"cluster and host only": exportEntities(RuntimeCluster, RuntimeHost),
		"no observability":      {Workloads: []WorkloadEntity{{Name: "a", Runtime: RuntimeEntity{Type: RuntimeHosted}}}},
		"disabled": func() *KCLEntities {
			e := exportEntities(RuntimeHosted)
			e.Observability.Enabled = false
			return e
		}(),
		"no exports": func() *KCLEntities {
			e := exportEntities(RuntimeHosted)
			e.Observability.Exports = nil
			return e
		}(),
	} {
		if got := shapeTelemetryExportsOf(e); got != nil {
			t.Errorf("%s: recorded %+v, want nil", name, got)
		}
	}
}
