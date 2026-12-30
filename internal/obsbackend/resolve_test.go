package obsbackend

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestResolveTable(t *testing.T) {
	cp := "https://cp.example.com"
	cases := []struct {
		name     string
		f        Facts
		override string
		backend  string
		code     int
		errHas   string
	}{
		{"observability undeclared", Facts{Env: "dev"}, "", "", 2, "telemetry is off for dev: its observability is not declared"},
		{"observability disabled", Facts{Env: "dev", Declared: true}, "", "", 2, "its observability is disabled"},
		{"hosted env with no observability block: on by default", Facts{Env: "prod", ControlPlane: cp, HasHosted: true}, "", BackendCloud, 0, ""},
		{"hosted env that disables observability: off", Facts{Env: "prod", Declared: true, ControlPlane: cp, HasHosted: true}, "", "", 2, "its observability is disabled"},
		{"no destination: local", Facts{Env: "dev", Declared: true, Enabled: true, HasLocal: true}, "", BackendLocal, 0, ""},
		{"no destination, control_plane set, nothing hosted: still local", Facts{Env: "dev", Declared: true, Enabled: true, ControlPlane: cp, HasLocal: true}, "", BackendLocal, 0, ""},
		// A cluster-only env never fed the local ClickStack: falling back to
		// it reported "not running — start it with `forge env up prod`"
		// against a production env (control-plane prod, 2026-10-25).
		{"cluster-only env, control_plane set: automatic remote", Facts{Env: "canary-blue", Declared: true, Enabled: true, ControlPlane: cp, HasCluster: true}, "", BackendCloud, 0, ""},
		{"cluster-only env named dev is remote", Facts{Env: "dev", Declared: true, Enabled: true, ControlPlane: cp, HasCluster: true}, "", BackendCloud, 0, ""},
		{"local env named prod stays local", Facts{Env: "prod", Declared: true, Enabled: true, ControlPlane: cp, HasLocal: true}, "", BackendLocal, 0, ""},
		{"cluster-only env, no control_plane: not local", Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true}, "", "", 2, "declares no control_plane"},
		{"no runtime with control plane is not evidence of a location", Facts{Env: "blue", Declared: true, Enabled: true, ControlPlane: cp}, "", "", 2, "declares no runtime"},
		{"mixed local and cluster without destination is ambiguous", Facts{Env: "mixed", Declared: true, Enabled: true, HasLocal: true, HasCluster: true, ControlPlane: cp}, "", "", 2, "mixes local and cluster"},
		{"explicit local mixed host and k3d", Facts{Env: "prod", Declared: true, Enabled: true, HasLocal: true, HasCluster: true, LocalLifecycle: true, ControlPlane: cp}, "", BackendLocal, 0, ""},
		{"mixed with explicit destination is remote", Facts{Env: "mixed", Declared: true, Enabled: true, HasLocal: true, HasCluster: true, ControlPlane: cp, Destination: &Destination{TokenFromControlPlane: true}}, "", BackendCloud, 0, ""},
		{"hosted and local use declared hosted destination", Facts{Env: "blue", Declared: true, Enabled: true, HasLocal: true, HasHosted: true, ControlPlane: cp}, "", BackendCloud, 0, ""},
		{"token_from_control_plane: cloud", Facts{Env: "prod", Declared: true, Enabled: true, ControlPlane: cp, Destination: &Destination{TokenFromControlPlane: true}}, "", BackendCloud, 0, ""},
		{"hosted workload: cloud", Facts{Env: "prod", Declared: true, Enabled: true, ControlPlane: cp, HasHosted: true}, "", BackendCloud, 0, ""},
		{"hosted but no control_plane", Facts{Env: "prod", Declared: true, Enabled: true, HasHosted: true}, "", "", 2, "declares no control_plane"},
		{"third-party destination", Facts{Env: "prod", Declared: true, Enabled: true, ControlPlane: cp, Destination: &Destination{Endpoint: "https://otlp.datadoghq.com"}}, "", "", 2,
			"telemetry for prod goes to https://otlp.datadoghq.com; forge can query the local ClickStack or the Reliant control plane only"},
		{"override local skips the off check", Facts{Env: "prod"}, "local", BackendLocal, 0, ""},
		{"override cloud needs a control plane", Facts{Env: "dev", Declared: true, Enabled: true}, "cloud", "", 2, "declares no control_plane"},
		{"override cloud", Facts{Env: "dev", ControlPlane: cp}, "cloud", BackendCloud, 0, ""},
		{"bad override", Facts{Env: "dev"}, "remote", "", 1, `--backend "remote"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dec, err := Resolve(c.f, c.override)
			if c.errHas == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if dec.Backend != c.backend || dec.Reason == "" {
					t.Errorf("got %+v, want backend %s with a reason", dec, c.backend)
				}
				return
			}
			if err == nil {
				t.Fatalf("want an error containing %q, got %+v", c.errHas, dec)
			}
			if !strings.Contains(err.Error(), c.errHas) {
				t.Errorf("error %q lacks %q", err, c.errHas)
			}
			if code := err.(*Error).ExitCode(); code != c.code {
				t.Errorf("exit code %d, want %d", code, c.code)
			}
		})
	}
}

func TestResolveRemoteDoesNotRequireBackendFlag(t *testing.T) {
	got, err := Resolve(Facts{Env: "arbitrary", Declared: true, Enabled: true, HasCluster: true, ControlPlane: "https://cp.example.com"}, "")
	if err != nil || got.Backend != BackendCloud {
		t.Fatalf("the env declares its location: got %+v, %v", got, err)
	}
}

func TestLocalScopeIsLocalDefaultAndFiltersByEnvName(t *testing.T) {
	n := Narrow{
		Range:    Range{From: time.Unix(1000, 0), To: time.Unix(2000, 0)},
		Services: []string{"api"},
		Filters:  []Filter{{Key: "http.route", Value: "/x"}, {Key: "status", Value: "ok", Not: true}},
	}
	sc := LocalScope(n, "dev")
	if sc.Database != obsquery.LocalDatabase || !sc.Local {
		t.Fatalf("scope = %+v, want the local default database", sc)
	}
	if sc.EnvRestricted || len(sc.EnvIDs) != 0 {
		t.Errorf("local telemetry carries no reliant.env.id; the env is a name filter, got %+v", sc)
	}
	if f := sc.Filters[0]; len(sc.Filters) != 3 || f.Key != "deployment.environment.name" || f.Op != "eq" || f.Value != "dev" {
		t.Errorf("filters = %+v", sc.Filters)
	}
	if sc.Filters[2].Op != "neq" {
		t.Errorf("key!=value must be neq: %+v", sc.Filters[2])
	}
	st, err := obsquery.LogQuery{Scope: sc, Limit: 5}.Compile()
	if err != nil {
		t.Fatalf("the local scope does not compile: %v", err)
	}
	if !strings.Contains(st.SQL, "default.otel_logs") {
		t.Errorf("not the local database:\n%s", st.SQL)
	}
}

func TestParseFilter(t *testing.T) {
	for in, want := range map[string]Filter{
		"http.route=/v1/jobs": {Key: "http.route", Value: "/v1/jobs"},
		"status!=ok":          {Key: "status", Value: "ok", Not: true},
		"a=b=c":               {Key: "a", Value: "b=c"},
		"k=":                  {Key: "k"},
	} {
		got, err := ParseFilter(in)
		if err != nil || got != want {
			t.Errorf("%q: got %+v, %v want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "novalue", "=x", "!=x"} {
		if _, err := ParseFilter(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		} else if !strings.Contains(err.Error(), "key=value") {
			t.Errorf("%q: error should teach the syntax: %v", bad, err)
		}
	}
}

// An env that declares observability.read is read from that source: ahead of
// the rows that refuse a cluster with no control plane, and beside a control
// plane that keeps only the ledger (selfhosted-metrics decisions 2 and 6).
func TestResolveReadSource(t *testing.T) {
	prom := &ReadSource{Prometheus: &PrometheusSource{URL: "https://prom.example.com:9090/x", ServiceLabel: "service_name", VersionLabel: "service_version", JudgeBy: JudgeByVersion}}
	cp := "https://cp.example.com"
	for _, c := range []struct {
		name     string
		f        Facts
		override string
		backend  string
		code     int
		errHas   string
	}{
		{"cluster env with no control plane", Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true, Read: prom}, "", BackendPrometheus, 0, ""},
		{"self-managed env: read wins for telemetry", Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true, ControlPlane: cp, Read: prom}, "", BackendPrometheus, 0, ""},
		{"own destination: read wins", Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true, Destination: &Destination{Endpoint: "https://otlp.example.com"}, Read: prom}, "", BackendPrometheus, 0, ""},
		{"hosted env refuses read", Facts{Env: "prod", Declared: true, Enabled: true, HasHosted: true, ControlPlane: cp, Read: prom}, "", "", 1, "telemetry is stored by the control plane"},
		{"token_from_control_plane refuses read", Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true, ControlPlane: cp, Destination: &Destination{TokenFromControlPlane: true}, Read: prom}, "", "", 1, "drop read"},
		{"disabled telemetry is still off", Facts{Env: "prod", Declared: true, Read: prom}, "", "", 2, "its observability is disabled"},
		{"--backend prometheus", Facts{Env: "prod", ControlPlane: cp, Read: prom}, "prometheus", BackendPrometheus, 0, ""},
		{"--backend prometheus with no read", Facts{Env: "prod", ControlPlane: cp}, "prometheus", "", 2, "declares no observability.read.prometheus"},
		{"--backend cloud still wins over read", Facts{Env: "prod", ControlPlane: cp, Read: prom}, "cloud", BackendCloud, 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dec, err := Resolve(c.f, c.override)
			if c.errHas == "" {
				if err != nil || dec.Backend != c.backend {
					t.Fatalf("Resolve = %+v, %v; want backend %s", dec, err, c.backend)
				}
				if c.backend == BackendPrometheus && !strings.Contains(dec.Reason, "prometheus prom.example.com:9090") {
					t.Errorf("reason %q names neither the kind nor the host", dec.Reason)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.errHas) {
				t.Fatalf("Resolve = %+v, %v; want an error naming %q", dec, err, c.errHas)
			}
			if code := err.(*Error).ExitCode(); code != c.code {
				t.Errorf("exit code %d, want %d", code, c.code)
			}
		})
	}
}

func TestReadSourceHostNamesNoCredential(t *testing.T) {
	r := &ReadSource{Prometheus: &PrometheusSource{URL: "https://prom.example.com/api/prom"}}
	if h := r.Host(); h != "prom.example.com" {
		t.Errorf("Host = %q", h)
	}
	var none *ReadSource
	if none.Kind() != "" || none.Host() != "" {
		t.Error("a nil source has no kind or host")
	}
}
