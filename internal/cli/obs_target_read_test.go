package cli

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
)

// The env's declared read source (forge.ObservabilityRead) is part of its
// target: lowered from the render with its defaults, kept by the cache, and
// never a credential value.
func TestObsTargetCarriesTheReadSource(t *testing.T) {
	e := &KCLEntities{Observability: &ObservabilityEntity{Enabled: true, Read: &ObservabilityReadEntity{
		Prometheus: &PrometheusReadEntity{URL: "https://prom.example.com", TokenEnv: "PROM_TOKEN", Tenant: "team-a",
			Selector: map[string]string{"cluster": "eu"}, Labels: PrometheusLabelsEntity{Service: "job", Version: "app_version"}},
		FailOnExplicit: []string{"error_rate"},
	}}}
	want := &obsbackend.ReadSource{
		Prometheus: &obsbackend.PrometheusSource{URL: "https://prom.example.com", TokenEnv: "PROM_TOKEN", Tenant: "team-a",
			Selector: map[string]string{"cluster": "eu"}, ServiceLabel: "job", VersionLabel: "app_version", JudgeBy: obsbackend.JudgeByVersion},
		FailOnExplicit: []string{"error_rate"},
	}
	got := obsTargetFromEntities("prod", e)
	if !reflect.DeepEqual(got.Facts.Read, want) {
		t.Fatalf("read from the render = %+v, want %+v", got.Facts.Read, want)
	}
	dir := obsTargetProject(t, "https://cp.example.com")
	fp := obsTargetFingerprint(dir, "prod")
	writeObsTarget(dir, "prod", fp, got)
	cached, ok := readObsTarget(dir, "prod", fp)
	if !ok || !reflect.DeepEqual(cached.Facts.Read, want) {
		t.Fatalf("cached read = %+v, hit %v; want %+v", cached.Facts.Read, ok, want)
	}
	if obsTargetFromEntities("prod", &KCLEntities{Observability: &ObservabilityEntity{Enabled: true}}).Facts.Read != nil {
		t.Error("an env that declares no read has none")
	}
}

// Until a forge reads the source, a verb that resolves to it says so rather
// than falling through to the control plane.
func TestObsOpenRefusesAReadSourceItCannotQuery(t *testing.T) {
	var stderr bytes.Buffer
	d := obsDeps{Stderr: &stderr, Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) {
		return obsbackend.Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true,
			Read: &obsbackend.ReadSource{Prometheus: &obsbackend.PrometheusSource{URL: "https://prom.example.com"}}}, nil
	}, Cloud: func(context.Context, string) (obsbackend.Cloud, error) {
		t.Fatal("a read source must never fall through to the control plane")
		return obsbackend.Cloud{}, nil
	}}
	var c obsCommon
	_, dec, err := c.open(context.Background(), d, "prod", "check")
	if dec.Backend != obsbackend.BackendPrometheus || err == nil || !strings.Contains(err.Error(), "prom.example.com") {
		t.Fatalf("open = %+v, %v", dec, err)
	}
}
