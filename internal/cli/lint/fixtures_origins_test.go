package lint

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cli/factory"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestLiveOrigins(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       []string
	}{
		{"API_URL", "https://api.example.com/v1", []string{"api.example.com"}},
		{"APP_NAME", "https://api.example.com", []string{"api.example.com"}},
		{"EVENTS", "wss://events.example.com:8443/s", []string{"events.example.com:8443"}},
		{"API_URL", "//api.example.com", []string{"api.example.com"}},
		{"OTEL_ENDPOINT", "otel.example.com:4318", []string{"otel.example.com:4318"}},
		{"apiOrigin", "api.example.com", []string{"api.example.com"}},
		{"API_URLS", "https://a.invalid, https://b.example.com", []string{"b.example.com"}},
		// Only the host leaves: not the credentials, path or query.
		{"SENTRY_DSN", "https://public:hunter2@o1.ingest.example.com/4?token=abc", []string{"o1.ingest.example.com"}},
		{"API_URL", "https://api.example.com/?k=1,secret.value", []string{"api.example.com"}},
		{"API_URL", "https://user:12,34@api.example.com", []string{"api.example.com"}},
		// A query, fragment or credentials in one URL of a list do not hide
		// the next.
		{"API_URLS", "https://a.invalid/?mode=demo,https://b.example.com", []string{"b.example.com"}},
		{"API_URLS", "https://a.invalid/#x, //b.example.com", []string{"b.example.com"}},
		{"API_URLS", "https://u:hunter2@a.invalid,wss://v:hunter2@b.example.com", []string{"b.example.com"}},

		{"API_URL", "", nil},
		{"API_URL", "https://api.invalid", nil},
		{"API_URL", "https://invalid./x", nil},
		{"OTEL_ENDPOINT", "off", nil},
		{"API_URL", "/_api", nil},
		{"API_URL", "http://localhost:8080", nil},
		{"API_URL", "http://web.localhost", nil},
		{"API_URL", "http://127.0.0.1:8090", nil},
		{"API_URL", "http://[::1]:8090", nil},
		{"API_URL", "http://0.0.0.0:8090", nil},
		// A bare word with a dot is a host only under an origin key.
		{"APP_VERSION", "1.4.2", nil},
		{"SUPPORT_EMAIL", "help@example.com", nil},
		{"GHOST", "boo.example.com", nil},
		{"DATABASE_URL", "postgres://db.example.com/x", nil},
		{"SUPPORT_URL", "mailto:help@example.com", nil},
	} {
		if got := liveOrigins(tc.key, tc.value); !slices.Equal(got, tc.want) {
			t.Errorf("liveOrigins(%q, %q) = %q, want %q", tc.key, tc.value, got, tc.want)
		}
	}
}

const fixturesMainK = `import forge
import forge.workloads as fw

_web = forge.Frontend {name = "web", path = "web", type = "vite", runtime = forge.OnBucket {bucket = "acme-site"}}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://cp.example"}
    workloads = [fw.Workload {name = "api", image = "api", runtime = forge.OnHosted {}}]
    frontends = [
        _web | {
            name = "copied"
            fixtures = forge.Fixtures {scenario = "shop", allow_live = [
                forge.LiveOriginExemption {key = "DOCS_URL", reason = "a link, never fetched"}
                forge.LiveOriginExemption {key = "GONE_URL", reason = "stale"}
            ]}
            runtime_config = {
                API_URL = "https://user:hunter2@api.example.com/x?token=abc"
                BLANK_URL = ""
                DEAD_URL = "https://api.invalid"
                DOCS_URL = "https://docs.example.com"
            }
        }
        _web | {name = "by-key", runtime_config = {FIXTURES_SCENARIO = "shop", API_URL = "https://prod.example.com"}}
        _web | {name = "live", runtime_config = {API_URL = "https://prod.example.com"}}
        forge.Frontend {
            name = "hosted"
            type = "vite"
            image = "hosted"
            path = "hosted"
            runtime = forge.OnHosted {}
            fixtures = forge.Fixtures {scenario = "shop"}
            runtime_config = {
                API_URL = forge.WorkloadURL {workload = "api"}
                EVENTS_URL = forge.WorkloadURL {workload = "api"}
            }
        }
    ]
})
`

// The lane renders each env and reports, per fixture frontend, the runtime
// config keys that still reach a live service: not the blank, .invalid,
// same-origin or allowed ones, and nothing of a frontend without fixtures.
func TestFixturesLaneJudgesARenderedEnv(t *testing.T) {
	testkit.Slow(t, "evaluates KCL")
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"deploy/kcl/kcl.mod":     secretsKCLMod,
		"deploy/kcl/demo/main.k": fixturesMainK,
	})
	// The env's config.k layer, which config.js carries too.
	factory.SetTypedFrontendRuntimeValues(func(string, string) (map[string]map[string]any, error) {
		return map[string]map[string]any{
			"by-key": {"OTEL_ENDPOINT": "https://otel.example.com", "API_URL": "https://typed.example.com", "DEBUG": true,
				"PEERS":      []any{"https://u:hunter2@a.invalid/?mode=demo", "peer.example.com:8443", "https://u:hunter2@other.example.com"},
				"PEER_HOSTS": []any{"https://a.invalid/#x", "bare.example.com"}},
			// The control plane writes a hosted document: no config.k layer.
			"hosted": {"OTEL_ENDPOINT": "https://otel.example.com"},
		}, nil
	})
	t.Cleanup(func() { factory.SetTypedFrontendRuntimeValues(nil) })
	res := fixturesFindings(context.Background(), root, &config.ProjectConfig{})
	if res.frontends != 3 || len(res.unrendered) != 0 {
		t.Fatalf("judged %d frontends, unrendered %v", res.frontends, res.unrendered)
	}
	var got []string
	for _, f := range res.findings {
		if f.Rule != ruleFixturesLiveOrigin || f.File != "deploy/kcl/demo/main.k" || f.Line == 0 {
			t.Errorf("finding %+v", f)
		}
		got = append(got, string(f.Severity)+" "+f.Message)
	}
	want := []string{
		`warning env demo: frontend "copied": fixtures.allow_live names "GONE_URL"`,
		`error env demo: frontend "copied" serves fixtures (scenario "shop"), but its runtime config API_URL reaches live host api.example.com,`,
		`error env demo: frontend "by-key" serves fixtures (scenario "shop"), but its runtime config API_URL reaches live host prod.example.com,`,
		`error env demo: frontend "by-key" serves fixtures (scenario "shop"), but its runtime config OTEL_ENDPOINT reaches live host otel.example.com,`,
		`error env demo: frontend "by-key" serves fixtures (scenario "shop"), but its runtime config PEERS reaches live host other.example.com,`,
		`error env demo: frontend "by-key" serves fixtures (scenario "shop"), but its runtime config PEER_HOSTS reaches live host bare.example.com,`,
		// A hosted API_URL reference is the site's own /_api; any other is
		// the workload's public URL.
		`error env demo: frontend "hosted" serves fixtures (scenario "shop"), but its runtime config EVENTS_URL reaches the live URL of workload "api",`,
	}
	if len(got) != len(want) {
		t.Fatalf("findings:\n%s", strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("finding %d:\n got %s\nwant %s…", i, got[i], want[i])
		}
	}
	for _, secret := range []string{"hunter2", "token"} {
		if strings.Contains(strings.Join(got, "\n"), secret) {
			t.Errorf("a finding prints %q from a URL", secret)
		}
	}
	fix := res.findings[1].Remediation
	for _, way := range []string{".invalid", `forge.LiveOriginExemption {key = "API_URL", reason =`} {
		if !strings.Contains(fix, way) {
			t.Errorf("remediation %q does not name %q", fix, way)
		}
	}

	// Warn first: at the release that introduces the rule the lane's errors
	// are warnings and do not gate; from the next minor they do.
	ro := lintRollouts[ruleFixturesLiveOrigin]
	for _, tc := range []struct {
		pin  string
		gate bool
	}{{ro.IntroducedIn, false}, {ro.GatesFrom, true}} {
		cfg := &config.ProjectConfig{ForgeVersion: tc.pin}
		graded, gated := gradeProjectLane(cfg, findingsToJSON(res.findings), true)
		if gated != tc.gate || anyErrorFinding(graded) != tc.gate || len(graded) != len(want) {
			t.Errorf("pinned %s: gated=%v findings=%+v, want gated=%v", tc.pin, gated, graded, tc.gate)
		}
	}
}
