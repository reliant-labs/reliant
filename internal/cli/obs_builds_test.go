package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
)

const (
	cliClientBuildsReply = `{"sqlColumns":[{"name":"build","type":"String"},{"name":"version","type":"String"},
{"name":"sessions","numeric":true},{"name":"crashed_sessions","numeric":true},{"name":"users","numeric":true},
{"name":"crashed_users","numeric":true},{"name":"crashes","numeric":true},{"name":"errors","numeric":true},
{"name":"first_seen","type":"DateTime64(9)"},{"name":"last_seen","type":"DateTime64(9)"}],
"rows":[{"group":{"build":"412","version":"1.4.0","first_seen":"2026-10-22 09:00:00.000000000","last_seen":"2026-10-22 11:00:00.000000000"},"values":[1000,4,0,0,5,12]},
{"group":{"build":"411","version":"1.3.9","first_seen":"2026-10-20 09:00:00.000000000","last_seen":"2026-10-22 10:00:00.000000000"},"values":[5000,10,3000,9,11,40]}]}`
	cliClientExitsReply = `{"sqlColumns":[{"name":"build","type":"String"},{"name":"version","type":"String"},{"name":"exits","numeric":true},
{"name":"crash_exits","numeric":true},{"name":"payloads","numeric":true},{"name":"first_seen","type":"DateTime64(9)"}],
"rows":[{"group":{"build":"412","version":"1.4.0","first_seen":"2026-10-23 02:00:00.000000000"},"values":[2000,6,140]}]}`
)

func runBuildsCloud(t *testing.T, args ...string) (string, *trafficCaller, error) {
	t.Helper()
	tc := &trafficCaller{answers: map[string]string{"crashed_sessions": cliClientBuildsReply, "AS crash_exits": cliClientExitsReply}}
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	facts := issuesCloudFacts()
	facts.ClientApps = declaredApps
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return facts, nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: tc}, nil
		},
		Now: func() time.Time { return obsNow },
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), tc, err
}

// The table: one row per build, crash-free rates as percentages, "-" where
// there is nothing to divide (412 named no users, 411 has no MetricKit exits).
func TestObsBuildsTable(t *testing.T) {
	out, tc, err := runBuildsCloud(t, "builds", "prod", "--client", "corewake-ios")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(tc.sqls) != 2 {
		t.Fatalf("ran %d statements, want sessions and MetricKit exits", len(tc.sqls))
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 3 {
		t.Fatalf("output:\n%s", out)
	}
	for _, want := range []string{"BUILD", "CRASH-FREE", "EXITS"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("header lacks %q: %s", want, lines[0])
		}
	}
	for _, want := range []string{"412", "1.4.0", "99.60%", "2000", "99.70%"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("412's row lacks %q: %s", want, lines[1])
		}
	}
	if f := strings.Fields(lines[1]); f[5] != "-" {
		t.Errorf("412 named no users: crash-free users must be '-', got %q (%s)", f[5], lines[1])
	}
	for _, want := range []string{"411", "99.80%", "99.70%"} {
		if !strings.Contains(lines[2], want) {
			t.Errorf("411's row lacks %q: %s", want, lines[2])
		}
	}
}

// The JSON document carries the app's declaration and the rates, a rate
// absent where it is unknown.
func TestObsBuildsJSON(t *testing.T) {
	out, _, err := runBuildsCloud(t, "builds", "prod", "--client", "corewake-ios", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if doc["schema"] != schemaObsBuilds || doc["ok"] != true {
		t.Errorf("head = %v %v", doc["schema"], doc["ok"])
	}
	if app := doc["app"].(map[string]any); app["platform"] != "ios" || app["app_id"] != "com.corewake.app" {
		t.Errorf("app = %v", app)
	}
	b := doc["builds"].([]any)[0].(map[string]any)
	if b["build"] != "412" || b["crash_free_sessions"] != 0.996 || b["crash_free_exits"] != 0.997 {
		t.Errorf("412 = %v", b)
	}
	if _, ok := b["crash_free_users"]; ok {
		t.Errorf("412 named no users, so crash_free_users is unknown, not a number: %v", b)
	}
}

func TestObsBuildsNeedsTheClient(t *testing.T) {
	for _, args := range [][]string{{"builds", "prod"}, {"builds", "prod", "--client", "Bad App"}, {"builds", "prod", "--client", "x", "--service", "api"}} {
		_, tc, err := runBuildsCloud(t, args...)
		if exitCodeForError(err) != 1 || len(tc.sqls) != 0 {
			t.Errorf("%v: err = %v (exit %d), statements %d", args, err, exitCodeForError(err), len(tc.sqls))
		}
	}
}
