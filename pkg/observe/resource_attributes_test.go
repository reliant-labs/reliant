package observe

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
)

// A code-set attribute wins over the same key in OTEL_RESOURCE_ATTRIBUTES,
// and the rest of the environment still applies.
func TestResourceAttributesWinOverTheEnvironment(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=prod,service.version=v1.60.0-rc.7,reliant.release.version=from-env")
	res, err := resourceFromConfig(context.Background(), Config{
		ServiceName:        "api",
		ResourceAttributes: []attribute.KeyValue{attribute.String("reliant.release.version", "v1.7.58")},
	})
	if err != nil {
		t.Fatalf("resourceFromConfig returned error: %v", err)
	}
	for key, want := range map[attribute.Key]string{
		"reliant.release.version":     "v1.7.58",
		"service.version":             "v1.60.0-rc.7",
		"deployment.environment.name": "prod",
		"service.name":                "api",
	} {
		if got, ok := res.Set().Value(key); !ok || got.AsString() != want {
			t.Errorf("resource attribute %q = %q, %t; want %q, true", key, got.AsString(), ok, want)
		}
	}
}

// The workload identity forge and the platform set cannot be overridden from
// code: Setup refuses it, naming the key, rather than dropping it silently.
func TestSetupRefusesReservedResourceAttributes(t *testing.T) {
	for _, key := range ReservedResourceKeys {
		t.Run(string(key), func(t *testing.T) {
			clearOTelEnv(t)
			snapshotGlobals(t)
			shutdown, _, err := Setup(context.Background(), Config{
				ServiceName:        "api",
				ResourceAttributes: []attribute.KeyValue{key.String("from-code")},
			})
			if shutdown != nil {
				t.Cleanup(func() { _ = shutdown(context.Background()) })
			}
			if err == nil || !strings.Contains(err.Error(), `"`+string(key)+`" is reserved`) {
				t.Fatalf("Setup error = %v, want one naming %q as reserved", err, key)
			}
		})
	}
}

func TestSetupRefusesAnInvalidResourceAttribute(t *testing.T) {
	clearOTelEnv(t)
	snapshotGlobals(t)
	_, _, err := Setup(context.Background(), Config{
		ServiceName:        "api",
		ResourceAttributes: []attribute.KeyValue{{Key: "", Value: attribute.StringValue("x")}},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid attribute") {
		t.Fatalf("Setup error = %v, want an invalid-attribute error", err)
	}
}

// With no ResourceAttributes the resource is exactly what Config and the
// environment describe.
func TestEmptyResourceAttributesLeaveTheResourceUnchanged(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=staging")
	cfg := Config{ServiceName: "api", ServiceVersion: "1.2.3", InstanceID: "i-1"}
	want, err := resource.New(context.Background(),
		resource.WithAttributes(
			attribute.String("service.name", "api"),
			attribute.String("service.version", "1.2.3"),
			attribute.String("service.instance.id", "i-1"),
		),
		resource.WithFromEnv())
	if err != nil {
		t.Fatal(err)
	}
	for name, attrs := range map[string][]attribute.KeyValue{"nil": nil, "empty": {}} {
		cfg.ResourceAttributes = attrs
		got, err := resourceFromConfig(context.Background(), cfg)
		if err != nil {
			t.Fatalf("%s: resourceFromConfig returned error: %v", name, err)
		}
		if !got.Equal(want) {
			t.Errorf("%s: resource = %v, want %v", name, got.Attributes(), want.Attributes())
		}
	}
}

// Every signal Setup exports carries the code-set attribute, with the
// environment trying to override it: traces, metrics and OTLP logs, read off
// the wire. Profiles are built from the same resource (startProfiler).
func TestResourceAttributesReachEverySignal(t *testing.T) {
	clearOTelEnv(t)
	snapshotGlobals(t)
	t.Setenv("OTEL_SERVICE_NAME", "reliant-api-server")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=prod,service.version=v1.60.0-rc.7,reliant.release.version=from-env")
	rcv := newOTLPReceiver(t)

	cfg := Config{
		ResourceAttributes: []attribute.KeyValue{attribute.String("reliant.release.version", "v1.7.58")},
		OTLPEndpoint:       rcv.URL,
		OTLPLogs:           true,
		ProfilesDisabled:   true,
	}
	shutdown, _, err := Setup(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	logger := slog.New(NewLogHandler(slog.NewJSONHandler(&buf, nil), cfg))
	emitSpan(context.Background())
	counter, err := otel.Meter("observe-test").Int64Counter("observe.test.count")
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(context.Background(), 1)
	logger.Info("served")
	flush(t, shutdown)

	// The stdout line's resource object stays the LogResourceKeys contract
	// the collectors lift; a process-owned attribute is not on it.
	if lines := lineResources(t, &buf); len(lines) != 1 || lines[0]["reliant.release.version"] != "" || lines[0]["service.version"] != "v1.60.0-rc.7" {
		t.Errorf("stdout line resource = %v, want the LogResourceKeys only", lines)
	}

	for path, decode := range signalResources {
		reqs := rcv.requests(path)
		if len(reqs) == 0 {
			t.Errorf("%s: nothing exported", path)
			continue
		}
		for _, q := range reqs {
			resources, err := decode(q.Body)
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			for _, r := range resources {
				got := map[string]string{}
				for _, kv := range r.GetAttributes() {
					got[kv.GetKey()] = kv.GetValue().GetStringValue()
				}
				if got["reliant.release.version"] != "v1.7.58" || got["service.version"] != "v1.60.0-rc.7" {
					t.Errorf("%s resource = %v, want reliant.release.version=v1.7.58 beside service.version=v1.60.0-rc.7", path, got)
				}
			}
		}
	}
}
