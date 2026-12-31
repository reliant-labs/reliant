package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// fakeIssuesMaintenanceCP is a control plane serving IssuesService's
// maintenance windows over Connect JSON, as protojson spells them.
type fakeIssuesMaintenanceCP struct {
	windows []map[string]any
	// unserved answers every call as a control plane without the rpcs does.
	unserved bool
	requests map[string][]map[string]any
}

func (f *fakeIssuesMaintenanceCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	proc := strings.TrimPrefix(r.URL.Path, "/controlplane.v1.IssuesService/")
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	if f.requests == nil {
		f.requests = map[string][]map[string]any{}
	}
	f.requests[proc] = append(f.requests[proc], req)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case f.unserved:
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = fmt.Fprint(w, `{"code":"unimplemented","message":"unknown method"}`)
	case proc == "DeclareMaintenanceWindow":
		win := map[string]any{"id": "mw-1", "createdBy": "user-1", "createdAt": "2026-12-17T10:00:00Z"}
		for k, v := range req {
			win[k] = v
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"window": win})
	case proc == "ListMaintenanceWindows":
		_ = json.NewEncoder(w).Encode(map[string]any{"windows": f.windows})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func maintenanceWire(id, envID, from, to string) map[string]any {
	w := map[string]any{"id": id, "orgId": "org-1", "startsAt": from, "endsAt": to, "reason": "why " + id}
	if envID != "" {
		w["envId"] = envID
	}
	return w
}

// runObsMaintenance runs `forge obs maintenance args…` on f at statusNow
// (2026-12-17 10:00Z), as env-prod of org-1.
func runObsMaintenance(t *testing.T, f http.Handler, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			c := cloud.NewClient(cloud.Endpoint{Env: env, URL: srv.URL}, cloud.Credential{Token: "rlat_test"})
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: c}, nil
		},
		Now: func() time.Time { return statusNow },
	}
	var out bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(append([]string{"obs", "maintenance"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

var maintenanceDeclareArgs = []string{"declare", "prod", "--from", "2026-12-20T02:00:00Z", "--to", "2026-12-20T03:00:00Z", "--reason", " Postgres upgrade "}

func TestObsMaintenanceDeclareCoversTheEnvAlone(t *testing.T) {
	f := &fakeIssuesMaintenanceCP{}
	out, err := runObsMaintenance(t, f, maintenanceDeclareArgs...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := map[string]any{"orgId": "org-1", "envId": "env-prod", "startsAt": "2026-12-20T02:00:00Z", "endsAt": "2026-12-20T03:00:00Z", "reason": "Postgres upgrade"}
	if got := f.requests["DeclareMaintenanceWindow"][0]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("request = %v, want %v", got, want)
	}
	for _, s := range []string{
		`Declared maintenance mw-1 on prod: 2026-12-20 02:00Z to 2026-12-20 03:00Z, "Postgres upgrade"`,
		"Alerts still fire", "next: forge obs maintenance list prod",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

func TestObsMaintenanceDeclareAllEnvsNamesNoEnv(t *testing.T) {
	f := &fakeIssuesMaintenanceCP{}
	out, err := runObsMaintenance(t, f, append(maintenanceDeclareArgs, "--all-envs", "--json")...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if env, sent := f.requests["DeclareMaintenanceWindow"][0]["envId"]; sent {
		t.Errorf("envId = %v was sent; every environment is an absent one", env)
	}
	doc := decode(t, out)
	win := doc["windows"].([]any)[0].(map[string]any)
	if doc["schema"] != "forge.obs.maintenance/v1" || doc["action"] != "declare" || win["all_envs"] != true ||
		win["status"] != "upcoming" || win["created_by"] != "user-1" {
		t.Errorf("doc = %v", doc)
	}
	if _, has := win["env_id"]; has {
		t.Errorf("a window over every environment names one: %v", win)
	}
}

// A request the control plane would refuse is refused before any call.
func TestObsMaintenanceDeclareRefusesBadWindows(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, reason, want string }{
		"no start":        {"", "2026-12-20T03:00:00Z", "x", "--from is required"},
		"no end":          {"now", "", "x", "--to is required"},
		"not a time":      {"tomorrow", "2026-12-20T03:00:00Z", "x", `--from "tomorrow" is not an RFC 3339 time`},
		"end first":       {"2026-12-20T03:00:00Z", "2026-12-20T02:00:00Z", "x", "is not after --from"},
		"over a day":      {"2026-12-20T02:00:00Z", "2026-12-21T02:00:01Z", "x", "at most 24 hours"},
		"already over":    {"2026-12-17T08:00:00Z", "2026-12-17T09:00:00Z", "x", "changes nothing"},
		"no reason":       {"now", "2026-12-17T11:00:00Z", " ", "--reason is required"},
		"a long reason":   {"now", "2026-12-17T11:00:00Z", strings.Repeat("x", 501), "at most 500"},
		"ends as it runs": {"2026-12-17T08:00:00Z", "now", "x", "changes nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeIssuesMaintenanceCP{}
			_, err := runObsMaintenance(t, f, "declare", "prod", "--from", tc.from, "--to", tc.to, "--reason", tc.reason)
			if err == nil || !strings.Contains(err.Error(), tc.want) || exitcode.Of(err) != 1 {
				t.Errorf("err = %v (exit %d), want exit 1 with %q", err, exitcode.Of(err), tc.want)
			}
			if len(f.requests) != 0 {
				t.Errorf("it was sent: %v", f.requests)
			}
		})
	}
	// A full day, and work that already runs, are fine.
	for _, w := range [][2]string{{"2026-12-20T02:00:00Z", "2026-12-21T02:00:00Z"}, {"2026-12-17T09:00:00Z", "2026-12-17T11:00:00Z"}} {
		if _, err := runObsMaintenance(t, &fakeIssuesMaintenanceCP{}, "declare", "prod", "--from", w[0], "--to", w[1], "--reason", "x"); err != nil {
			t.Errorf("%v: %v", w, err)
		}
	}
}

// The control plane lists the whole org: another env's window is left out.
func TestObsMaintenanceListShowsWhatCoversTheEnv(t *testing.T) {
	f := &fakeIssuesMaintenanceCP{windows: []map[string]any{
		maintenanceWire("mw-past", "env-prod", "2026-12-16T02:00:00Z", "2026-12-16T03:00:00Z"),
		maintenanceWire("mw-now", "", "2026-12-17T09:00:00Z", "2026-12-17T11:00:00Z"),
		maintenanceWire("mw-other", "env-staging", "2026-12-17T09:00:00Z", "2026-12-17T11:00:00Z"),
		maintenanceWire("mw-next", "env-prod", "2026-12-20T02:00:00Z", "2026-12-20T03:00:00Z"),
	}}
	out, err := runObsMaintenance(t, f, "list", "prod", "--since", "7d", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if req := f.requests["ListMaintenanceWindows"][0]; req["orgId"] != "org-1" || req["since"] != "2026-12-10T10:00:00Z" {
		t.Errorf("request = %v", req)
	}
	var got []string
	for _, w := range decode(t, out)["windows"].([]any) {
		m := w.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v", m["id"], m["status"], m["all_envs"]))
	}
	if want := "mw-past ended false|mw-now active true|mw-next upcoming false"; strings.Join(got, "|") != want {
		t.Errorf("windows = %v, want %s", got, want)
	}

	out, err = runObsMaintenance(t, f, "list", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if req := f.requests["ListMaintenanceWindows"][1]; req["since"] != nil {
		t.Errorf("without --since the control plane's own default (now) applies: %v", req)
	}
	if !strings.Contains(out, "every env") || !strings.Contains(out, "why mw-next") || strings.Contains(out, "mw-other") {
		t.Errorf("table:\n%s", out)
	}
	out, err = runObsMaintenance(t, &fakeIssuesMaintenanceCP{}, "list", "prod")
	if err != nil || !strings.Contains(out, "env prod has no upcoming or active maintenance") {
		t.Errorf("err = %v\n%s", err, out)
	}
	if _, err := runObsMaintenance(t, f, "list", "prod", "--since", "-1d"); err == nil || exitcode.Of(err) != 1 {
		t.Errorf("a negative --since: err = %v", err)
	}
}

// A control plane without the rpcs is "could not look", never an empty list.
func TestObsMaintenanceOnAnOlderControlPlane(t *testing.T) {
	for _, args := range [][]string{maintenanceDeclareArgs, {"list", "prod"}} {
		_, err := runObsMaintenance(t, &fakeIssuesMaintenanceCP{unserved: true}, args...)
		if err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), "does not serve") {
			t.Errorf("%s: err = %v (exit %d), want exit 2 naming what is not served", args[0], err, exitcode.Of(err))
		}
	}
}

func TestHostedObsMaintenanceDeclareCoversOneEnv(t *testing.T) {
	cs, cp := covAHosted(t, map[string]string{
		"DeployService/ListEnvironments": covAEnvsReply,
		"IssuesService/DeclareMaintenanceWindow": `{"window":{"id":"mw-1","orgId":"org-1","envId":"env-1",` +
			`"startsAt":"2026-12-20T02:00:00Z","endsAt":"2026-12-20T03:00:00Z","reason":"--drill"}}`,
	}, nil)
	args := map[string]any{"project": "shop", "env": "prod", "from": "now", "to": time.Now().Add(time.Hour).Format(time.RFC3339), "reason": "--drill"}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "obs_maintenance_declare", Arguments: args})
	if err != nil || res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	sent := cp.bodies["IssuesService/DeclareMaintenanceWindow"]
	// A reason that looks like a flag is only ever the reason.
	if len(sent) != 1 || sent[0]["envId"] != "env-1" || sent[0]["orgId"] != "org-1" || sent[0]["reason"] != "--drill" {
		t.Errorf("sent = %v", sent)
	}
	if doc, _ := res.StructuredContent.(map[string]any); doc["schema"] != schemaObsMaintenance || doc["action"] != "declare" {
		t.Errorf("doc = %v", res.StructuredContent)
	}

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name != "obs_maintenance_declare" {
			continue
		}
		if tool.Annotations.IdempotentHint {
			t.Error("a second declaration is a second window: not idempotent")
		}
		if _, has := schemaProps(t, tool.InputSchema)["all_envs"]; has {
			t.Error("a connector limited to some projects must not declare a window over the whole organization")
		}
	}
}
