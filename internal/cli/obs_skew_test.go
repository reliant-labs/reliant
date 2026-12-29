package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

const procGetReleaseSkewTest = "controlplane.v1.ObservabilityService/GetReleaseSkew"

// skewCaller is a control plane that answers GetReleaseSkew the way
// control-plane's ObservabilityService does (protojson: camelCase, an int64
// as a string), and records every request.
type skewCaller struct {
	mu     sync.Mutex
	procs  []string
	bodies []map[string]any
	reply  string
	err    error
}

func (c *skewCaller) Call(_ context.Context, procedure string, req, out any) error {
	b, _ := json.Marshal(req)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	c.mu.Lock()
	c.procs = append(c.procs, procedure)
	c.bodies = append(c.bodies, body)
	c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	if procedure != procGetReleaseSkewTest {
		return &cloud.Error{Code: cloud.CodeUnimplemented, Message: "unexpected " + procedure}
	}
	return json.Unmarshal([]byte(c.reply), out)
}

// skewReply: v8 is live with 900 of the 1000 attributed requests; v7, one
// release behind, has 80, 20 of them refused by the floor; "local-build"
// was never promoted to the env and has 20. 50 more requests named no
// release. The api service answered on v8 most recently, and on v7 before.
const skewReply = `{
 "envId": "env-prod", "envName": "prod",
 "range": {"start": "2026-10-22T11:00:00Z", "end": "2026-10-22T12:00:00Z"},
 "liveRelease": "v8", "liveSince": "2026-10-22T10:30:00Z",
 "clients": [
  {"release": "v8", "sessions": "120", "requests": 900, "share": 0.9, "skewedRequests": 1, "mismatchRate": 0.0011,
   "firstSeen": "2026-10-22T11:00:01Z", "lastSeen": "2026-10-22T11:59:58Z", "live": true, "releasesBehind": 0},
  {"release": "v7", "sessions": "14", "requests": 80, "share": 0.08, "skewedRequests": 60, "outdatedRequests": 20, "mismatchRate": 1,
   "firstSeen": "2026-10-22T11:00:03Z", "lastSeen": "2026-10-22T11:40:00Z", "releasesBehind": 1},
  {"release": "local-build", "sessions": "1", "requests": 20, "share": 0.02, "skewedRequests": 20, "mismatchRate": 1,
   "firstSeen": "2026-10-22T11:10:00Z", "lastSeen": "2026-10-22T11:20:00Z"}
 ],
 "backends": [
  {"service": "api", "release": "v8", "requests": 1000, "lastSeen": "2026-10-22T11:59:58Z"},
  {"service": "api", "release": "v7", "requests": 50, "lastSeen": "2026-10-22T10:35:00Z"}
 ],
 "requests": 1050, "unattributedRequests": 50, "mismatchRate": 0.101
}`

func runSkew(t *testing.T, c *skewCaller, args ...string) (string, error) {
	t.Helper()
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return issuesCloudFacts(), nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: c}, nil
		},
		Now: func() time.Time { return obsNow },
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestObsSkewSplitsTheTrafficByRelease(t *testing.T) {
	c := &skewCaller{reply: skewReply}
	out, err := runSkew(t, c, "skew", "prod", "--json", "--service", "api", "--since", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.procs) != 1 || c.procs[0] != procGetReleaseSkewTest {
		t.Fatalf("calls = %v, want one GetReleaseSkew", c.procs)
	}
	scope := c.bodies[0]["scope"].(map[string]any)
	if scope["orgId"] != "org-1" || doraJSON(scope["envIds"]) != `["env-prod"]` || doraJSON(scope["services"]) != `["api"]` {
		t.Errorf("scope = %v", scope)
	}
	tr := scope["timeRange"].(map[string]any)
	if tr["start"] != "2026-10-22T11:00:00Z" || tr["end"] != "2026-10-22T12:00:00Z" {
		t.Errorf("timeRange = %v, want the hour before now", tr)
	}
	for _, k := range []string{"instanceIds", "instanceUsers", "filters"} {
		if _, ok := scope[k]; ok {
			t.Errorf("scope carries %s, which GetReleaseSkew refuses or ignores: %v", k, scope)
		}
	}

	var doc struct {
		OK          bool   `json:"ok"`
		Schema      string `json:"schema"`
		State       string `json:"state"`
		LiveRelease string `json:"live_release"`
		Requests    float64
		Unattr      float64 `json:"unattributed_requests"`
		Outdated    float64 `json:"outdated_requests"`
		Shares      struct {
			Live     *float64 `json:"live"`
			Older    float64  `json:"older"`
			Unplaced float64  `json:"unplaced"`
			Outdated float64  `json:"outdated"`
		} `json:"shares"`
		Clients []struct {
			Release        string `json:"release"`
			Live           bool   `json:"live"`
			ReleasesBehind *int   `json:"releases_behind"`
			Sessions       int64  `json:"sessions"`
		} `json:"clients"`
		Backends []struct {
			Release string `json:"release"`
			Current bool   `json:"current"`
		} `json:"backends"`
		Suggested []string `json:"suggested"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !doc.OK || doc.Schema != schemaObsSkew || doc.State != skewMeasured || doc.LiveRelease != "v8" {
		t.Errorf("head = %+v", doc)
	}
	if doc.Shares.Live == nil || *doc.Shares.Live != 0.9 || doc.Shares.Older != 0.08 || doc.Shares.Unplaced != 0.02 {
		t.Errorf("shares = %+v, want live 0.9, older 0.08, unplaced 0.02", doc.Shares)
	}
	if doc.Outdated != 20 || doc.Shares.Outdated != 0.02 || doc.Unattr != 50 {
		t.Errorf("outdated %v (share %v), unattributed %v; want 20 (0.02), 50", doc.Outdated, doc.Shares.Outdated, doc.Unattr)
	}
	if len(doc.Clients) != 3 || doc.Clients[0].Sessions != 120 || !doc.Clients[0].Live ||
		doc.Clients[1].ReleasesBehind == nil || *doc.Clients[1].ReleasesBehind != 1 || doc.Clients[2].ReleasesBehind != nil {
		t.Errorf("clients = %+v", doc.Clients)
	}
	if len(doc.Backends) != 2 || !doc.Backends[0].Current || doc.Backends[1].Current {
		t.Errorf("backends = %+v, want v8 in force and v7 not", doc.Backends)
	}
	joined := strings.Join(doc.Suggested, "\n")
	if !strings.Contains(joined, "span.attr.forge.release.skew=outdated") || !strings.Contains(joined, "span.attr.forge.release.skew=skewed") {
		t.Errorf("suggested = %v, want the outdated and skewed traces", doc.Suggested)
	}
	for _, s := range doc.Suggested {
		if strings.Contains(s, "--filter") {
			f := s[strings.Index(s, "--filter")+len("--filter "):]
			if _, err := obsbackend.ParseFilter(f); err != nil {
				t.Errorf("suggested filter %q does not parse: %v", f, err)
			}
		}
	}
}

func TestObsSkewText(t *testing.T) {
	out, err := runSkew(t, &skewCaller{reply: skewReply}, "skew", "prod")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"live release: v8 (promoted 2026-10-22T10:30:00Z)",
		"RELEASE", "local-build",
		"on the live release 90.0%, on older releases 8.0%, on releases the ledger does not place 2.0%",
		"client_outdated): 20 requests (2.0%)",
		"50 requests named no release",
		"v8 (in force)",
		"estimates",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// The window measured nothing about the callers' releases: say why, never a
// table of zeros.
func TestObsSkewSaysWhyNothingWasMeasured(t *testing.T) {
	for _, tc := range []struct {
		name, reply, state, text string
	}{
		{"no handshake recorded", `{"requests": 0}`, skewNoRequests, "no service of this env records the release"},
		{"no caller named a release", `{"requests": 40, "unattributedRequests": 40, "liveRelease": "v8"}`, skewUnattributed, "no caller named its release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runSkew(t, &skewCaller{reply: tc.reply}, "skew", "prod", "--json")
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				State     string   `json:"state"`
				Clients   []any    `json:"clients"`
				Suggested []string `json:"suggested"`
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.State != tc.state || doc.Clients == nil || !strings.Contains(strings.Join(doc.Suggested, " "), "frontend-runtime/skew") {
				t.Errorf("doc = %+v", doc)
			}
			text, err := runSkew(t, &skewCaller{reply: tc.reply}, "skew", "prod")
			if err != nil || !strings.Contains(text, tc.text) || strings.Contains(text, "SHARE") {
				t.Errorf("text (%v):\n%s", err, text)
			}
		})
	}
}

// No live release in the ledger: there is no live share, and every release
// is unplaced.
func TestObsSkewWithoutALedger(t *testing.T) {
	reply := `{"clients": [{"release": "abc", "sessions": "3", "requests": 10, "share": 1, "lastSeen": "2026-10-22T11:59:00Z"}],
	 "requests": 10}`
	out, err := runSkew(t, &skewCaller{reply: reply}, "skew", "prod", "--json", "--fields", "shares,live_release")
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, out)
	shares := m["shares"].(map[string]any)
	if _, ok := shares["live"]; ok || shares["unplaced"] != 1.0 || m["live_release"] != nil {
		t.Errorf("doc = %v", m)
	}
}

func TestObsSkewLimitKeepsTheMostRecentlySeen(t *testing.T) {
	out, err := runSkew(t, &skewCaller{reply: skewReply}, "skew", "prod", "--json", "--limit", "1")
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, out)
	if cl := m["clients"].([]any); len(cl) != 1 || cl[0].(map[string]any)["release"] != "v8" || m["omitted"] != 2.0 {
		t.Errorf("clients %v omitted %v", m["clients"], m["omitted"])
	}
	// The shares are the whole window's, not the page's.
	if m["shares"].(map[string]any)["older"] != 0.08 {
		t.Errorf("shares = %v", m["shares"])
	}
}

// A control plane that predates GetReleaseSkew: could not look, and say so.
func TestObsSkewOlderControlPlaneIsUndetermined(t *testing.T) {
	out, err := runSkew(t, &skewCaller{err: &cloud.Error{Code: cloud.CodeUnimplemented}}, "skew", "prod", "--json")
	if exitCodeForError(err) != 2 || !strings.Contains(err.Error(), "does not serve release skew") {
		t.Fatalf("err = %v (exit %d), want exit 2 saying the control plane does not serve it", err, exitCodeForError(err))
	}
	if m := decode(t, out); m["ok"] != false || m["exit_code"] != 2.0 {
		t.Errorf("doc = %v", m)
	}
}

func TestObsSkewRefusesBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--limit", "0"},
		{"--limit", "101"},
		{"--since", "8d"},
		{"--fields", "nope"},
	} {
		c := &skewCaller{reply: skewReply}
		_, err := runSkew(t, c, append([]string{"skew", "prod"}, args...)...)
		if exitCodeForError(err) != 1 {
			t.Errorf("%v: exit %d (%v), want 1", args, exitCodeForError(err), err)
		}
		if len(c.procs) != 0 {
			t.Errorf("%v: called the control plane", args)
		}
	}
}

// A local env's spans are on this machine: no figures here, exit 2.
func TestObsSkewLocalEnvHasNoFigures(t *testing.T) {
	out, _, err := obsRun(t, devFacts(), &scriptedRunner{}, "skew", "dev", "--json")
	if exitCodeForError(err) != 2 {
		t.Fatalf("err = %v (exit %d), want 2", err, exitCodeForError(err))
	}
	if m := decode(t, out); m["ok"] != false || !strings.Contains(m["error"].(string), "computed by the control plane") {
		t.Errorf("doc = %v", m)
	}
}

// Every key the document can carry is a --fields path.
func TestObsSkewSchemaDeclaresEveryField(t *testing.T) {
	out, err := runSkew(t, &skewCaller{reply: skewReply}, "skew", "prod", "--json", "--limit", "1", "--service", "api")
	if err != nil {
		t.Fatal(err)
	}
	head := map[string]bool{"schema": true, "ok": true, "exit_code": true, "error": true}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if prefix == "" && head[k] {
					continue
				}
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				if _, err := obsSkewSchema.ParseFields(p); err != nil {
					t.Errorf("%s: %v", p, err)
				}
				walk(p, c)
			}
		case []any:
			for _, c := range x {
				walk(prefix, c)
			}
		}
	}
	walk("", decode(t, out))
}
