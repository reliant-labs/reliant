package obsbackend

import (
	"context"
	"strings"
	"testing"
)

const (
	clientBuildsReply = `{"sqlColumns":[{"name":"build","type":"String"},{"name":"version","type":"String"},
{"name":"sessions","type":"UInt64","numeric":true},{"name":"crashed_sessions","type":"UInt64","numeric":true},{"name":"users","type":"UInt64","numeric":true},
{"name":"crashed_users","type":"UInt64","numeric":true},{"name":"crashes","type":"UInt64","numeric":true},{"name":"errors","type":"UInt64","numeric":true},
{"name":"first_seen","type":"DateTime64(9)"},{"name":"last_seen","type":"DateTime64(9)"}],
"rows":[{"group":{"build":"412","version":"1.4.0","first_seen":"2026-11-27 09:00:00.000000000","last_seen":"2026-11-27 11:00:00.000000000"},"values":[1000,4,800,4,5,12]},
{"group":{"build":"411","version":"1.3.9","first_seen":"2026-11-20 09:00:00.000000000","last_seen":"2026-11-27 10:00:00.000000000"},"values":[5000,10,3000,9,11,40]}]}`
	clientExitsReply = `{"sqlColumns":[{"name":"build","type":"String"},{"name":"version","type":"String"},{"name":"exits","type":"Float64","numeric":true},
{"name":"crash_exits","type":"Float64","numeric":true},{"name":"payloads","type":"UInt64","numeric":true},{"name":"first_seen","type":"DateTime64(9)"}],
"rows":[{"group":{"build":"412","version":"1.4.0","first_seen":"2026-11-28 02:00:00.000000000"},"values":[2000,6,140]}]}`
)

// On Reliant Cloud the client statements run as sql panels through
// QueryPanel, bound to the env and scoped to the app's service, and the two
// answers merge per build.
func TestCloudClientBuildsRunThroughQueryPanel(t *testing.T) {
	f := &sqlPanelCaller{answers: map[string]string{"crashed_sessions": clientBuildsReply, "AS crash_exits": clientExitsReply}}
	c := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: f}
	res, err := ClientBuilds(context.Background(), c, ClientBuildsRequest{Narrow: trafficNarrow(), App: "corewake-ios"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.reqs) != 2 {
		t.Fatalf("ran %d statements, want sessions and exits", len(f.reqs))
	}
	for _, r := range f.reqs {
		scope := r["scope"].(map[string]any)
		if ids, _ := scope["envIds"].([]any); len(ids) != 1 || ids[0] != "env-1" {
			t.Errorf("not bound to the env: %v", scope)
		}
		if svcs, _ := scope["services"].([]any); len(svcs) != 1 || svcs[0] != "corewake-ios" {
			t.Errorf("not scoped to the app: %v", scope)
		}
		if p := r["panel"].(map[string]any); p["kind"] != "sql" {
			t.Errorf("panel = %v", p)
		}
	}
	if len(res.Builds) != 2 {
		t.Fatalf("builds = %+v", res.Builds)
	}
	b := res.Builds[0]
	if b.Build != "412" || b.Sessions != 1000 || b.CrashedSessions != 4 || b.Users != 800 || b.Exits != 2000 || b.CrashExits != 6 || b.Payloads != 140 || b.FirstSeen.IsZero() {
		t.Errorf("412 = %+v", b)
	}
	if r, ok := b.CrashFreeSessions(); !ok || r != 0.996 {
		t.Errorf("crash-free sessions = %v %v", r, ok)
	}
	if b := res.Builds[1]; b.Build != "411" || b.Exits != 0 {
		t.Errorf("411 = %+v", b)
	}
}

// Session telemetry names version 1.4.0+412, MetricKit 1.4.0: a
// MetricKit-only build 413 of the same marketing version is the newer, and
// a read limited to one build keeps it.
func TestClientBuildsLimitKeepsTheNewerMetricKitBuild(t *testing.T) {
	sessions := `{"sqlColumns":[{"name":"build","type":"String"},{"name":"version","type":"String"},
{"name":"sessions","type":"UInt64","numeric":true},{"name":"crashed_sessions","type":"UInt64","numeric":true},{"name":"users","type":"UInt64","numeric":true},
{"name":"crashed_users","type":"UInt64","numeric":true},{"name":"crashes","type":"UInt64","numeric":true},{"name":"errors","type":"UInt64","numeric":true},
{"name":"first_seen","type":"DateTime64(9)"},{"name":"last_seen","type":"DateTime64(9)"}],
"rows":[{"group":{"build":"412","version":"1.4.0+412","first_seen":"2026-11-27 09:00:00.000000000","last_seen":"2026-11-27 11:00:00.000000000"},"values":[1000,4,800,4,5,12]}]}`
	exits := `{"sqlColumns":[{"name":"build","type":"String"},{"name":"version","type":"String"},{"name":"exits","type":"Float64","numeric":true},
{"name":"crash_exits","type":"Float64","numeric":true},{"name":"payloads","type":"UInt64","numeric":true},{"name":"first_seen","type":"DateTime64(9)"}],
"rows":[{"group":{"build":"413","version":"1.4.0","first_seen":"2026-11-20 02:00:00.000000000"},"values":[2000,6,140]}]}`
	f := &sqlPanelCaller{answers: map[string]string{"crashed_sessions": sessions, "AS crash_exits": exits}}
	c := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: f}
	res, err := ClientBuilds(context.Background(), c, ClientBuildsRequest{Narrow: trafficNarrow(), App: "corewake-ios", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Builds) != 1 || res.Builds[0].Build != "413" || !res.Truncated {
		t.Errorf("limit 1 = %+v (truncated %v), want 413", res.Builds, res.Truncated)
	}
}

func TestClientBuildsNeedsTheApp(t *testing.T) {
	_, err := ClientBuilds(context.Background(), Cloud{}, ClientBuildsRequest{Narrow: trafficNarrow()})
	if err == nil || !strings.Contains(err.Error(), "name the app") {
		t.Fatalf("err = %v", err)
	}
}
