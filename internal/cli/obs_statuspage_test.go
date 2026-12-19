package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// fakeStatusCP is a control plane serving StatusService over Connect JSON,
// as protojson spells it (camelCase, enum names, int64 as a string).
type fakeStatusCP struct {
	mu sync.Mutex
	// incidents, newest started first.
	incidents []map[string]any
	calls     []string
	requests  map[string][]map[string]any
	// conflicts is how many DraftStatusUpdate calls to refuse as a revision
	// conflict (each also bumps the incident, as another writer's would).
	conflicts int
	// refuse answers every call with this status, Connect code and reason.
	refuse struct {
		status       int
		code, reason string
	}
	seq int
}

func newFakeStatusCP() *fakeStatusCP {
	return &fakeStatusCP{requests: map[string][]map[string]any{}}
}

func (f *fakeStatusCP) incident(id, title, status string, rev int, updates ...map[string]any) map[string]any {
	inc := map[string]any{
		"id": id, "orgId": "org-1", "environmentId": "env-prod", "title": title,
		"impact": "STATUS_INCIDENT_IMPACT_MAJOR", "status": status,
		"components": []any{map[string]any{"componentId": "hosted-deploys"}},
		"startedAt":  "2026-12-17T09:00:00Z", "public": status != "STATUS_INCIDENT_STATUS_UNSPECIFIED",
		"updates": updates, "revision": strconv.Itoa(rev), "createdByKind": "agent",
	}
	if status != "STATUS_INCIDENT_STATUS_UNSPECIFIED" {
		inc["publishedAt"] = "2026-12-17T09:05:00Z"
	}
	return inc
}

func statusUpdateWire(id, status, state string) map[string]any {
	return map[string]any{"id": id, "status": status, "state": state, "body": "words", "authorKind": "agent", "createdAt": "2026-12-17T09:01:00Z"}
}

func (f *fakeStatusCP) find(id string) map[string]any {
	for _, i := range f.incidents {
		if i["id"] == id {
			return i
		}
	}
	return nil
}

func (f *fakeStatusCP) bump(inc map[string]any) {
	n, _ := strconv.Atoi(inc["revision"].(string))
	inc["revision"] = strconv.Itoa(n + 1)
}

func (f *fakeStatusCP) count(proc string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests[proc])
}

func (f *fakeStatusCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	proc := strings.TrimPrefix(r.URL.Path, "/controlplane.v1.StatusService/")
	f.calls = append(f.calls, proc)
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.requests[proc] = append(f.requests[proc], req)
	w.Header().Set("Content-Type", "application/json")
	fail := func(status int, code, reason, msg string) {
		if reason != "" {
			w.Header().Set(cloud.ReasonHeader, reason)
		}
		w.WriteHeader(status)
		if code == "" {
			_, _ = w.Write([]byte("404 page not found"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
	}
	if f.refuse.status != 0 {
		fail(f.refuse.status, f.refuse.code, f.refuse.reason, "refused")
		return
	}
	switch proc {
	case "ListStatusIncidents":
		all, _ := req["includeResolved"].(bool)
		var rows []map[string]any
		for _, i := range f.incidents {
			if all || i["status"] != "STATUS_INCIDENT_STATUS_RESOLVED" {
				rows = append(rows, i)
			}
		}
		size := 50
		if n, ok := req["pageSize"].(float64); ok && n > 0 {
			size = int(n)
		}
		start, _ := strconv.Atoi(fmt.Sprint(req["pageToken"]))
		end := min(start+size, len(rows))
		next := ""
		if end < len(rows) {
			next = strconv.Itoa(end)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"incidents": rows[start:end], "nextPageToken": next})
	case "CreateStatusIncident":
		f.seq++
		id := fmt.Sprintf("si_%d", f.seq)
		status, _ := req["status"].(string)
		if status == "" {
			status = "STATUS_INCIDENT_STATUS_INVESTIGATING"
		}
		up := statusUpdateWire("su_"+id, status, "STATUS_UPDATE_STATE_DRAFT")
		up["body"] = req["body"]
		inc := f.incident(id, req["title"].(string), "STATUS_INCIDENT_STATUS_UNSPECIFIED", 1, up)
		inc["impact"] = req["impact"]
		var comps []any
		for _, c := range req["componentIds"].([]any) {
			comps = append(comps, map[string]any{"componentId": c})
		}
		inc["components"] = comps
		f.incidents = append([]map[string]any{inc}, f.incidents...)
		_ = json.NewEncoder(w).Encode(map[string]any{"incident": inc, "updateId": "su_" + id})
	case "DraftStatusUpdate":
		inc := f.find(fmt.Sprint(req["incidentId"]))
		if inc == nil {
			fail(http.StatusNotFound, "not_found", "", "no such incident")
			return
		}
		if f.conflicts > 0 {
			f.conflicts--
			f.bump(inc)
			fail(http.StatusBadRequest, "failed_precondition", obsbackend.ReasonStatusRevisionConflict, "stale revision")
			return
		}
		if fmt.Sprint(req["expectedRevision"]) != inc["revision"] {
			fail(http.StatusBadRequest, "failed_precondition", obsbackend.ReasonStatusRevisionConflict, "stale revision")
			return
		}
		f.seq++
		id := fmt.Sprintf("su_%d", f.seq)
		up := statusUpdateWire(id, req["status"].(string), "STATUS_UPDATE_STATE_DRAFT")
		up["body"] = req["body"]
		inc["updates"] = append(inc["updates"].([]map[string]any), up)
		f.bump(inc)
		_ = json.NewEncoder(w).Encode(map[string]any{"incident": inc, "updateId": id})
	default:
		fail(http.StatusNotFound, "unimplemented", "", "no such procedure")
	}
}

var statusNow = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

// runStatusPage runs `forge obs statuspage <args>` against f.
func runStatusPage(t *testing.T, f *fakeStatusCP, args ...string) (string, string, error) {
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
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "statuspage"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

var statusOpenArgs = []string{"incident", "open", "prod", "--title", "Deploys are queued", "--impact", "major",
	"--component", "hosted-deploys", "--component", "api", "--body", "Deploys wait longer than usual.",
	"--status", "identified", "--started-at", "2026-12-17T09:30:00Z"}

// open drafts the incident, sends the proto's enum names, and says it is a
// draft a person publishes in the console.
func TestObsStatusPageIncidentOpenDraftsAndSaysWhereToPublish(t *testing.T) {
	f := newFakeStatusCP()
	out, _, err := runStatusPage(t, f, statusOpenArgs...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	req := f.requests["CreateStatusIncident"][0]
	if req["environmentId"] != "env-prod" || req["impact"] != "STATUS_INCIDENT_IMPACT_MAJOR" ||
		req["status"] != "STATUS_INCIDENT_STATUS_IDENTIFIED" || req["startedAt"] != "2026-12-17T09:30:00Z" ||
		!reflect.DeepEqual(req["componentIds"], []any{"hosted-deploys", "api"}) || req["body"] != "Deploys wait longer than usual." {
		t.Errorf("CreateStatusIncident request = %v", req)
	}
	for _, want := range []string{"Drafted status incident si_1 on prod", `"Deploys are queued"`, "major; hosted-deploys, api",
		"It is a DRAFT", "Observability › Uptime & Status page", "incident update prod si_1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestObsStatusPageIncidentOpenJSON(t *testing.T) {
	f := newFakeStatusCP()
	out, _, err := runStatusPage(t, f, append(statusOpenArgs, "--json")...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	doc := decode(t, out)
	if doc["schema"] != schemaObsStatusIncident || doc["ok"] != true || doc["action"] != "open" || doc["update_id"] != "su_si_1" {
		t.Errorf("head = %v", doc)
	}
	inc := doc["incident"].(map[string]any)
	if inc["id"] != "si_1" || inc["status"] != "draft" || inc["public"] != false || inc["drafts_pending"] != 1.0 || inc["revision"] != 1.0 {
		t.Errorf("incident = %v", inc)
	}
	if pub := doc["publish"].(map[string]any); !strings.Contains(fmt.Sprint(pub["where"]), "Uptime & Status page") {
		t.Errorf("publish = %v", pub)
	}
	if scope := doc["scope"].(map[string]any); scope["env"] != "prod" || scope["env_id"] != "env-prod" || scope["backend"] != "cloud" {
		t.Errorf("scope = %v", scope)
	}
}

// update reads the revision, and when another writer moved the incident in
// between, reads it again and retries exactly once.
func TestObsStatusPageIncidentUpdateRetriesOnceOnRevisionConflict(t *testing.T) {
	f := newFakeStatusCP()
	f.incidents = []map[string]any{f.incident("si_7", "Deploys are queued", "STATUS_INCIDENT_STATUS_INVESTIGATING", 3,
		statusUpdateWire("su_a", "STATUS_INCIDENT_STATUS_INVESTIGATING", "STATUS_UPDATE_STATE_PUBLISHED"))}
	f.conflicts = 1
	out, _, err := runStatusPage(t, f, "incident", "update", "prod", "si_7", "--status", "identified", "--body", "A stuck worker.")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	drafts := f.requests["DraftStatusUpdate"]
	if len(drafts) != 2 || f.count("ListStatusIncidents") != 2 {
		t.Fatalf("drafts %d, reads %d; want one retry after a re-read", len(drafts), f.count("ListStatusIncidents"))
	}
	if drafts[0]["expectedRevision"] != "3" || drafts[1]["expectedRevision"] != "4" || drafts[1]["status"] != "STATUS_INCIDENT_STATUS_IDENTIFIED" {
		t.Errorf("drafts = %v", drafts)
	}
	if !strings.Contains(out, "(identified) of status incident si_7 on prod") || !strings.Contains(out, "It is a DRAFT") {
		t.Errorf("output:\n%s", out)
	}

	f2 := newFakeStatusCP()
	f2.incidents = []map[string]any{f.incident("si_7", "Deploys are queued", "STATUS_INCIDENT_STATUS_INVESTIGATING", 3)}
	f2.conflicts = 2
	_, _, err = runStatusPage(t, f2, "incident", "update", "prod", "si_7", "--status", "identified", "--body", "x")
	if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), "changed twice") || f2.count("DraftStatusUpdate") != 2 {
		t.Errorf("two conflicts: err = %v (exit %d), drafts %d", err, exitCodeForError(err), f2.count("DraftStatusUpdate"))
	}
}

// update finds a resolved incident too (a closing note), across pages.
func TestObsStatusPageIncidentUpdateFindsTheIncidentAcrossPages(t *testing.T) {
	f := newFakeStatusCP()
	for n := range obsbackend.MaxStatusPageSize + 5 {
		f.incidents = append(f.incidents, f.incident(fmt.Sprintf("si_%d", n), "t", "STATUS_INCIDENT_STATUS_RESOLVED", 2))
	}
	last := fmt.Sprintf("si_%d", obsbackend.MaxStatusPageSize+4)
	if _, _, err := runStatusPage(t, f, "incident", "update", "prod", last, "--status", "resolved", "--body", "Postmortem posted."); err != nil {
		t.Fatal(err)
	}
	if f.count("ListStatusIncidents") != 2 || f.requests["ListStatusIncidents"][0]["includeResolved"] != true {
		t.Errorf("reads = %v", f.requests["ListStatusIncidents"])
	}
	_, _, err := runStatusPage(t, newFakeStatusCP(), "incident", "update", "prod", "si_nope", "--status", "identified", "--body", "x")
	if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), "has no status incident si_nope") {
		t.Errorf("unknown incident: err = %v (exit %d)", err, exitCodeForError(err))
	}
}

func TestObsStatusPageIncidentResolveDraftsTheResolvingUpdate(t *testing.T) {
	f := newFakeStatusCP()
	f.incidents = []map[string]any{f.incident("si_7", "Deploys are queued", "STATUS_INCIDENT_STATUS_MONITORING", 5)}
	out, _, err := runStatusPage(t, f, "incident", "resolve", "prod", "si_7", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	req := f.requests["DraftStatusUpdate"][0]
	if req["status"] != "STATUS_INCIDENT_STATUS_RESOLVED" || req["body"] != defaultResolveBody || req["expectedRevision"] != "5" {
		t.Errorf("request = %v", req)
	}
	doc := decode(t, out)
	if doc["action"] != "resolve" || doc["incident"].(map[string]any)["status"] != "monitoring" {
		t.Errorf("doc = %v", doc)
	}
}

func TestObsStatusPageIncidentListHumanAndJSON(t *testing.T) {
	f := newFakeStatusCP()
	f.incidents = []map[string]any{
		f.incident("si_2", "Emails are delayed", "STATUS_INCIDENT_STATUS_UNSPECIFIED", 1,
			statusUpdateWire("su_1", "STATUS_INCIDENT_STATUS_INVESTIGATING", "STATUS_UPDATE_STATE_DRAFT")),
		f.incident("si_1", "Deploys are queued", "STATUS_INCIDENT_STATUS_IDENTIFIED", 4,
			statusUpdateWire("su_2", "STATUS_INCIDENT_STATUS_INVESTIGATING", "STATUS_UPDATE_STATE_PUBLISHED"),
			statusUpdateWire("su_3", "STATUS_INCIDENT_STATUS_MONITORING", "STATUS_UPDATE_STATE_DRAFT")),
		f.incident("si_0", "Old", "STATUS_INCIDENT_STATUS_RESOLVED", 9),
	}
	out, _, err := runStatusPage(t, f, "incident", "list", "prod")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "DRAFTS") {
		t.Fatalf("want a header and the 2 open incidents:\n%s", out)
	}
	for i, want := range [][]string{{"si_2", "Emails are delayed", "major", "draft", "no", "2026-12-17 09:00Z", "1"}, {"si_1", "identified", "yes", "1"}} {
		for _, w := range want {
			if !strings.Contains(lines[i+1], w) {
				t.Errorf("row %d lacks %q: %s", i+1, w, lines[i+1])
			}
		}
	}

	out, _, err = runStatusPage(t, f, "incident", "list", "prod", "--all", "--json", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if doc["schema"] != schemaObsStatusIncidents || doc["include_resolved"] != true || doc["truncated"] != true {
		t.Errorf("head = %v", doc)
	}
	rows := doc["incidents"].([]any)
	if len(rows) != 2 || rows[1].(map[string]any)["drafts_pending"] != 1.0 || len(rows[1].(map[string]any)["updates"].([]any)) != 2 {
		t.Errorf("incidents = %v", rows)
	}
	if req := f.requests["ListStatusIncidents"][1]; req["includeResolved"] != true || req["pageSize"] != 2.0 {
		t.Errorf("request = %v", req)
	}

	out, _, err = runStatusPage(t, newFakeStatusCP(), "incident", "list", "prod")
	if err != nil || !strings.Contains(out, "env prod has no open status incidents") {
		t.Errorf("empty list: %v\n%s", err, out)
	}
}

// An env whose release declares no forge.StatusPage is refused by name, as
// the request's fault (exit 1), with where to read how to declare one.
func TestObsStatusPageRefusesAnEnvThatDeclaresNoPage(t *testing.T) {
	f := newFakeStatusCP()
	f.refuse.status, f.refuse.code, f.refuse.reason = http.StatusNotFound, "not_found", obsbackend.ReasonStatusPageNotDeclared
	out, _, err := runStatusPage(t, f, append(statusOpenArgs, "--json")...)
	if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), "declares no forge.StatusPage") {
		t.Fatalf("err = %v (exit %d)", err, exitCodeForError(err))
	}
	doc := decode(t, out)
	if doc["ok"] != false || doc["exit_code"] != 1.0 || !strings.Contains(fmt.Sprint(doc["suggested"]), "skill load observability/status-page") {
		t.Errorf("failure doc = %v", doc)
	}
}

// A control plane without StatusService is "could not look" (exit 2), said
// plainly: a Connect unimplemented, and a 404 that is no Connect answer.
func TestObsStatusPageOnAControlPlaneWithoutStatusService(t *testing.T) {
	for _, code := range []string{"unimplemented", ""} {
		f := newFakeStatusCP()
		f.refuse.status, f.refuse.code = http.StatusNotFound, code
		_, _, err := runStatusPage(t, f, "incident", "list", "prod")
		if exitCodeForError(err) != 2 || !strings.Contains(fmt.Sprint(err), "this control plane does not serve status incidents yet") {
			t.Errorf("code %q: err = %v (exit %d)", code, err, exitCodeForError(err))
		}
	}
}

func TestObsStatusPageIncidentFlagValidation(t *testing.T) {
	without := func(flag string) []string {
		var out []string
		for i := 0; i < len(statusOpenArgs); i++ {
			if statusOpenArgs[i] == flag {
				i++
				continue
			}
			out = append(out, statusOpenArgs[i])
		}
		return out
	}
	with := func(flag, v string) []string {
		return append(slices.Clone(statusOpenArgs), flag, v)
	}
	for name, args := range map[string][]string{
		"no title":          without("--title"),
		"no impact":         without("--impact"),
		"bad impact":        with("--impact", "severe"),
		"no component":      without("--component"),
		"twice a component": with("--component", "api"),
		"no body":           without("--body"),
		"long body":         with("--body", strings.Repeat("x", maxStatusBody+1)),
		"opened resolved":   with("--status", "resolved"),
		"bad started-at":    with("--started-at", "yesterday"),
		"future started-at": with("--started-at", "2027-01-01T00:00:00Z"),
		"update no status":  {"incident", "update", "prod", "si_1", "--body", "x"},
		"update bad status": {"incident", "update", "prod", "si_1", "--status", "fixed", "--body", "x"},
		"update no body":    {"incident", "update", "prod", "si_1", "--status", "identified"},
		"list bad limit":    {"incident", "list", "prod", "--limit", "0"},
		"unknown field":     {"incident", "list", "prod", "--json", "--fields", "nope"},
	} {
		f := newFakeStatusCP()
		_, _, err := runStatusPage(t, f, args...)
		if exitCodeForError(err) != 1 || len(f.calls) != 0 {
			t.Errorf("%s: err = %v (exit %d), calls %v", name, err, exitCodeForError(err), f.calls)
		}
	}
}

// The --json documents are a public surface: every field a document can
// carry is selectable with --fields, and nothing else is.
func TestObsStatusPageSchemasMatchTheirDocuments(t *testing.T) {
	for _, tc := range []struct {
		doc    any
		fields []string
	}{
		{obsStatusIncidentWriteDoc{}, obsStatusIncidentSchema.Fields},
		{obsStatusIncidentsDoc{}, obsStatusIncidentsSchema.Fields},
	} {
		got := jsonPaths(reflect.TypeOf(tc.doc), "")
		// The head is always kept, and obsout.Scope's dev-instance and
		// read-source fields are never set on a status page document.
		got = slices.DeleteFunc(got, func(p string) bool {
			return slices.Contains(alwaysKeptHead, p) || (strings.HasPrefix(p, "scope.") && !slices.Contains(obsStatusCommonFields, p))
		})
		want := slices.Clone(tc.fields)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%T: document paths %v\nschema fields %v", tc.doc, got, want)
		}
	}
}

var alwaysKeptHead = []string{"schema", "ok", "exit_code", "error", "truncated"}

// jsonPaths lists the dotted JSON paths of t's fields, parents included.
func jsonPaths(t reflect.Type, prefix string) []string {
	for t.Kind() == reflect.Slice || t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t == reflect.TypeOf(time.Time{}) {
		return nil
	}
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			out = append(out, jsonPaths(f.Type, prefix)...)
			continue
		}
		if name == "" || name == "-" {
			continue
		}
		out = append(out, prefix+name)
		out = append(out, jsonPaths(f.Type, prefix+name+".")...)
	}
	return out
}
