package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// fakeMaintenanceCP is a control plane serving StatusService's maintenance
// windows over Connect JSON, as protojson spells them.
type fakeMaintenanceCP struct {
	mu sync.Mutex
	// windows, newest start first.
	windows  []map[string]any
	calls    []string
	requests map[string][]map[string]any
	// conflicts is how many writes to refuse as a revision conflict (each
	// also bumps the window, as another writer's would).
	conflicts int
	// refuse answers calls of refuseProc (every call when "") with this
	// status, Connect code and reason.
	refuseProc string
	refuse     struct {
		status       int
		code, reason string
	}
	seq int
}

func newFakeMaintenanceCP() *fakeMaintenanceCP {
	return &fakeMaintenanceCP{requests: map[string][]map[string]any{}}
}

func (f *fakeMaintenanceCP) window(id, title, status string, rev int, published bool, updates ...map[string]any) map[string]any {
	w := map[string]any{
		"id": id, "orgId": "org-1", "environmentId": "env-prod", "title": title,
		"componentIds": []any{"api"}, "startsAt": "2026-12-20T02:00:00Z", "endsAt": "2026-12-20T04:00:00Z",
		"status": status, "public": published, "updates": updates, "revision": strconv.Itoa(rev), "createdByKind": "agent",
	}
	if status == "STATUS_MAINTENANCE_STATUS_IN_PROGRESS" {
		w["startsAt"], w["endsAt"] = "2026-12-17T09:00:00Z", "2026-12-17T11:00:00Z"
	}
	if published {
		w["publishedAt"] = "2026-12-17T08:05:00Z"
	}
	return w
}

func maintUpdateWire(id, step, state string) map[string]any {
	return map[string]any{"id": id, "maintenanceId": "x", "maintenanceStatus": step, "state": state, "body": "words", "authorKind": "agent", "createdAt": "2026-12-17T09:01:00Z"}
}

func (f *fakeMaintenanceCP) find(id string) map[string]any {
	for _, w := range f.windows {
		if w["id"] == id {
			return w
		}
	}
	return nil
}

func (f *fakeMaintenanceCP) count(proc string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests[proc])
}

func (f *fakeMaintenanceCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	if f.refuse.status != 0 && (f.refuseProc == "" || f.refuseProc == proc) {
		fail(f.refuse.status, f.refuse.code, f.refuse.reason, "refused")
		return
	}
	// write checks a mutation's window and revision, and bumps it.
	write := func() map[string]any {
		win := f.find(fmt.Sprint(req["maintenanceId"]))
		if win == nil {
			fail(http.StatusNotFound, "not_found", "", "no such window")
			return nil
		}
		if f.conflicts > 0 {
			f.conflicts--
			f.bump(win)
			fail(http.StatusBadRequest, "failed_precondition", obsbackend.ReasonStatusRevisionConflict, "stale revision")
			return nil
		}
		if fmt.Sprint(req["expectedRevision"]) != win["revision"] {
			fail(http.StatusBadRequest, "failed_precondition", obsbackend.ReasonStatusRevisionConflict, "stale revision")
			return nil
		}
		f.bump(win)
		return win
	}
	switch proc {
	case "ListStatusMaintenance":
		past, _ := req["includePast"].(bool)
		var rows []map[string]any
		for _, m := range f.windows {
			if past || (m["status"] != "STATUS_MAINTENANCE_STATUS_COMPLETED" && m["status"] != "STATUS_MAINTENANCE_STATUS_CANCELLED") {
				rows = append(rows, m)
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
		_ = json.NewEncoder(w).Encode(map[string]any{"maintenance": rows[start:end], "nextPageToken": next})
	case "ScheduleMaintenance":
		f.seq++
		id := fmt.Sprintf("sm_%d", f.seq)
		up := maintUpdateWire("su_"+id, "STATUS_MAINTENANCE_STATUS_SCHEDULED", "STATUS_UPDATE_STATE_DRAFT")
		up["body"] = req["body"]
		win := f.window(id, req["title"].(string), "STATUS_MAINTENANCE_STATUS_SCHEDULED", 1, false, up)
		win["componentIds"], win["startsAt"], win["endsAt"] = req["componentIds"], req["startsAt"], req["endsAt"]
		win["silenceAlerts"] = req["silenceAlerts"] == true
		f.windows = append([]map[string]any{win}, f.windows...)
		_ = json.NewEncoder(w).Encode(map[string]any{"maintenance": win, "updateId": "su_" + id})
	case "UpdateMaintenance":
		win := write()
		if win == nil {
			return
		}
		for _, k := range []string{"title", "startsAt", "endsAt", "componentIds", "silenceAlerts"} {
			if v, ok := req[k]; ok {
				win[k] = v
			}
		}
		if _, ok := req["endsAt"]; ok && req["endsAt"] == statusNow.Format("2006-01-02T15:04:05Z") {
			win["status"] = "STATUS_MAINTENANCE_STATUS_COMPLETED"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"maintenance": win})
	case "CancelMaintenance":
		win := write()
		if win == nil {
			return
		}
		win["status"], win["cancelledAt"] = "STATUS_MAINTENANCE_STATUS_CANCELLED", "2026-12-17T10:00:00Z"
		_ = json.NewEncoder(w).Encode(map[string]any{"maintenance": win})
	case "DraftStatusUpdate":
		win := write()
		if win == nil {
			return
		}
		f.seq++
		id := fmt.Sprintf("su_%d", f.seq)
		up := maintUpdateWire(id, req["maintenanceStatus"].(string), "STATUS_UPDATE_STATE_DRAFT")
		up["body"] = req["body"]
		win["updates"] = append(win["updates"].([]map[string]any), up)
		_ = json.NewEncoder(w).Encode(map[string]any{"maintenance": win, "updateId": id})
	default:
		fail(http.StatusNotFound, "unimplemented", "", "no such procedure")
	}
}

func (f *fakeMaintenanceCP) bump(win map[string]any) {
	n, _ := strconv.Atoi(win["revision"].(string))
	win["revision"] = strconv.Itoa(n + 1)
}

var maintScheduleArgs = []string{"maintenance", "schedule", "prod", "--title", "Database upgrade",
	"--component", "api", "--component", "web", "--start", "2026-12-20T02:00:00Z", "--duration", "2h",
	"--body", "The API is read-only during the upgrade.", "--silence-alerts"}

// Every maintenance verb's help says where a window is published: by a
// person, in the console's Uptime & Status page (reliant#4917).
func TestObsStatusPageMaintenanceHelpSaysAPersonPublishesInTheConsole(t *testing.T) {
	cmd := newObsStatusMaintenanceCmd()
	for _, c := range append(cmd.Commands(), cmd, newObsStatusPageCmd()) {
		if !strings.Contains(strings.Join(strings.Fields(c.Long), " "), statusPublishWhere) || strings.Contains(c.Long, "unavailable") {
			t.Errorf("%s help does not say a person publishes in %s:\n%s", c.Name(), statusPublishWhere, c.Long)
		}
	}
}

// schedule drafts the window with its end from --duration, and says it is a
// draft a person publishes in the console.
func TestObsStatusPageMaintenanceScheduleDraftsAndSaysWhereToPublish(t *testing.T) {
	f := newFakeMaintenanceCP()
	out, _, err := runStatusPage(t, f, maintScheduleArgs...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	req := f.requests["ScheduleMaintenance"][0]
	if req["environmentId"] != "env-prod" || req["title"] != "Database upgrade" || req["startsAt"] != "2026-12-20T02:00:00Z" ||
		req["endsAt"] != "2026-12-20T04:00:00Z" || req["silenceAlerts"] != true || fmt.Sprint(req["componentIds"]) != "[api web]" {
		t.Errorf("request = %v", req)
	}
	for _, want := range []string{
		`Drafted maintenance window sm_1 on prod: "Database upgrade" (2026-12-20 02:00Z to 2026-12-20 04:00Z; api, web)`,
		"uptime alerts are silenced for the window once it is published",
		"nothing is public until a person publishes it in " + statusPublishWhere,
		"next: forge obs statuspage maintenance update prod sm_1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// --json names the page, and links the project's console as the
	// incident verbs do.
	out, _, err = runStatusPage(t, newFakeMaintenanceCP(), append(slices.Clone(maintScheduleArgs), "--json", "--project", "demo")...)
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if url, _ := doc["publish"].(map[string]any)["url"].(string); url == "" || url != obsConsole().Home("prod") || !strings.Contains(url, "demo") {
		t.Errorf("publish.url = %q, want the project's console page %q", url, obsConsole().Home("prod"))
	}
	m := doc["maintenance"].(map[string]any)
	if doc["schema"] != schemaObsStatusMaintenance || doc["action"] != "schedule" || doc["update_id"] != "su_sm_1" ||
		m["status"] != "scheduled" || m["public"] != false || m["drafts_pending"] != 1.0 || m["silence_alerts"] != true ||
		doc["publish"].(map[string]any)["where"] != statusPublishWhere {
		t.Errorf("doc = %v", doc)
	}
	if u := m["updates"].([]any)[0].(map[string]any); u["status"] != "scheduled" || u["state"] != "draft" {
		t.Errorf("update = %v", u)
	}
}

// update with --end now and --body ends the window and drafts its update,
// at the revision the change left.
func TestObsStatusPageMaintenanceUpdateEndsAndDraftsAnUpdate(t *testing.T) {
	f := newFakeMaintenanceCP()
	f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_IN_PROGRESS", 3, false)}
	out, _, err := runStatusPage(t, f, "maintenance", "update", "prod", "sm_7", "--end", "now",
		"--body", "Done; writes are back.", "--status", "completed", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	upd := f.requests["UpdateMaintenance"][0]
	if upd["expectedRevision"] != "3" || upd["endsAt"] != "2026-12-17T10:00:00Z" || upd["startsAt"] != nil || upd["title"] != nil || upd["silenceAlerts"] != nil {
		t.Errorf("update request = %v", upd)
	}
	draft := f.requests["DraftStatusUpdate"][0]
	if draft["maintenanceId"] != "sm_7" || draft["expectedRevision"] != "4" || draft["maintenanceStatus"] != "STATUS_MAINTENANCE_STATUS_COMPLETED" ||
		draft["body"] != "Done; writes are back." || draft["incidentId"] != nil {
		t.Errorf("draft request = %v", draft)
	}
	doc := decode(t, out)
	if doc["action"] != "update" || fmt.Sprint(doc["changed"]) != "[ends_at]" || doc["update_id"] != "su_1" ||
		doc["maintenance"].(map[string]any)["status"] != "completed" {
		t.Errorf("doc = %v", doc)
	}

	// --body alone drafts at the window's own status, and changes nothing.
	f = newFakeMaintenanceCP()
	f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_IN_PROGRESS", 3, true)}
	out, _, err = runStatusPage(t, f, "maintenance", "update", "prod", "sm_7", "--body", "Halfway there.")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if f.count("UpdateMaintenance") != 0 || f.requests["DraftStatusUpdate"][0]["maintenanceStatus"] != "STATUS_MAINTENANCE_STATUS_IN_PROGRESS" {
		t.Errorf("calls %v, draft %v", f.calls, f.requests["DraftStatusUpdate"])
	}
	if !strings.Contains(out, "Drafted update su_1 (in_progress) of maintenance window sm_7 on prod") || strings.Contains(out, "Changed") {
		t.Errorf("output:\n%s", out)
	}

	// --duration is counted from the window's start.
	f = newFakeMaintenanceCP()
	f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 1, false)}
	out, _, err = runStatusPage(t, f, "maintenance", "update", "prod", "sm_7", "--duration", "3h", "--title", "Bigger upgrade", "--silence-alerts=false")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	upd = f.requests["UpdateMaintenance"][0]
	if upd["endsAt"] != "2026-12-20T05:00:00Z" || upd["title"] != "Bigger upgrade" || upd["silenceAlerts"] != false {
		t.Errorf("update request = %v", upd)
	}
	if !strings.Contains(out, "Changed title, ends_at, silence_alerts of maintenance window sm_7") || !strings.Contains(out, "The window is a DRAFT") {
		t.Errorf("output:\n%s", out)
	}
}

// A window changed between the read and the write is read again and the
// write retried once; a second conflict is refused.
func TestObsStatusPageMaintenanceRetriesOnceOnARevisionConflict(t *testing.T) {
	for _, tc := range []struct {
		proc string
		args []string
	}{
		{"UpdateMaintenance", []string{"update", "prod", "sm_7", "--title", "Renamed"}},
		{"CancelMaintenance", []string{"cancel", "prod", "sm_7"}},
		{"DraftStatusUpdate", []string{"update", "prod", "sm_7", "--body", "Soon."}},
	} {
		f := newFakeMaintenanceCP()
		f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 2, false)}
		f.conflicts = 1
		out, _, err := runStatusPage(t, f, append([]string{"maintenance"}, tc.args...)...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", tc.proc, err, out)
		}
		if f.count(tc.proc) != 2 || f.count("ListStatusMaintenance") != 2 || f.requests[tc.proc][1]["expectedRevision"] != "3" {
			t.Errorf("%s: calls %v, requests %v", tc.proc, f.calls, f.requests[tc.proc])
		}
		if f.requests["ListStatusMaintenance"][0]["includePast"] != true {
			t.Errorf("%s: the read skips past windows: %v", tc.proc, f.requests["ListStatusMaintenance"])
		}

		f = newFakeMaintenanceCP()
		f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 2, false)}
		f.conflicts = 2
		_, _, err = runStatusPage(t, f, append([]string{"maintenance"}, tc.args...)...)
		if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), "maintenance window sm_7 changed twice") || f.count(tc.proc) != 2 {
			t.Errorf("%s: two conflicts: err = %v (exit %d), calls %v", tc.proc, err, exitCodeForError(err), f.calls)
		}
	}
	_, _, err := runStatusPage(t, newFakeMaintenanceCP(), "maintenance", "cancel", "prod", "sm_nope")
	if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), "has no maintenance window sm_nope") {
		t.Errorf("unknown window: err = %v (exit %d)", err, exitCodeForError(err))
	}
}

// A published window is a person's to change: the control plane refuses a
// CLI credential, and forge says where a person does it (exit 1).
func TestObsStatusPageMaintenanceRefusesToChangeAPublishedWindow(t *testing.T) {
	for _, tc := range []struct {
		proc, verb string
		args       []string
	}{
		{"UpdateMaintenance", "change", []string{"update", "prod", "sm_7", "--title", "Renamed"}},
		{"CancelMaintenance", "cancel", []string{"cancel", "prod", "sm_7"}},
	} {
		f := newFakeMaintenanceCP()
		f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 2, true)}
		f.refuseProc = tc.proc
		f.refuse.status, f.refuse.code, f.refuse.reason = http.StatusForbidden, "permission_denied", obsbackend.ReasonConsoleSessionRequired
		out, _, err := runStatusPage(t, f, append([]string{"maintenance"}, append(tc.args, "--json")...)...)
		want := "maintenance window sm_7 is published, so only a person may " + tc.verb + " it: in a browser session of " + statusPublishWhere
		if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), want) {
			t.Errorf("%s: err = %v (exit %d)", tc.proc, err, exitCodeForError(err))
		}
		if doc := decode(t, out); doc["ok"] != false || doc["exit_code"] != 1.0 || doc["schema"] != schemaObsStatusMaintenance {
			t.Errorf("%s: failure doc = %v", tc.proc, doc)
		}
	}
}

// A started window is ended, not cancelled: forge says how (exit 1).
func TestObsStatusPageMaintenanceCancelAfterStartSaysEndIt(t *testing.T) {
	f := newFakeMaintenanceCP()
	f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_IN_PROGRESS", 2, false)}
	f.refuseProc = "CancelMaintenance"
	f.refuse.status, f.refuse.code, f.refuse.reason = http.StatusBadRequest, "failed_precondition", obsbackend.ReasonMaintenanceStarted
	out, _, err := runStatusPage(t, f, "maintenance", "cancel", "prod", "sm_7", "--json")
	if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), "maintenance window sm_7 has started, so it cannot be cancelled") {
		t.Fatalf("err = %v (exit %d)", err, exitCodeForError(err))
	}
	if doc := decode(t, out); !strings.Contains(fmt.Sprint(doc["suggested"]), "forge obs statuspage maintenance update prod sm_7 --end now") {
		t.Errorf("failure doc = %v", doc)
	}
}

// The window's other lifecycle refusals are the request's fault (exit 1),
// each worded for what can still be done.
func TestObsStatusPageMaintenanceWordsLifecycleRefusals(t *testing.T) {
	for _, tc := range []struct {
		proc, reason, want string
		args               []string
	}{
		{"UpdateMaintenance", obsbackend.ReasonMaintenanceStarted, "maintenance window sm_7 has started, so its start does not move",
			[]string{"update", "prod", "sm_7", "--start", "2026-12-17T10:30:00Z"}},
		{"UpdateMaintenance", obsbackend.ReasonMaintenanceCompleted, "maintenance window sm_7 has ended, so its title, times and components no longer change",
			[]string{"update", "prod", "sm_7", "--title", "Renamed"}},
		{"DraftStatusUpdate", obsbackend.ReasonMaintenanceCancelled, "maintenance window sm_7 is cancelled: it takes no change and no new update",
			[]string{"update", "prod", "sm_7", "--body", "x", "--status", "scheduled"}},
	} {
		f := newFakeMaintenanceCP()
		f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_IN_PROGRESS", 2, false)}
		f.refuseProc = tc.proc
		f.refuse.status, f.refuse.code, f.refuse.reason = http.StatusBadRequest, "failed_precondition", tc.reason
		_, _, err := runStatusPage(t, f, append([]string{"maintenance"}, tc.args...)...)
		if exitCodeForError(err) != 1 || !strings.Contains(fmt.Sprint(err), tc.want) {
			t.Errorf("%s: err = %v (exit %d)", tc.reason, err, exitCodeForError(err))
		}
	}
}

func TestObsStatusPageMaintenanceCancelCancels(t *testing.T) {
	f := newFakeMaintenanceCP()
	f.windows = []map[string]any{f.window("sm_7", "Database upgrade", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 2, false)}
	out, _, err := runStatusPage(t, f, "maintenance", "cancel", "prod", "sm_7")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if req := f.requests["CancelMaintenance"][0]; req["maintenanceId"] != "sm_7" || req["expectedRevision"] != "2" {
		t.Errorf("request = %v", req)
	}
	if !strings.Contains(out, `Cancelled maintenance window sm_7 on prod: "Database upgrade"`) {
		t.Errorf("output:\n%s", out)
	}
}

func TestObsStatusPageMaintenanceListHumanAndJSON(t *testing.T) {
	f := newFakeMaintenanceCP()
	f.windows = []map[string]any{
		f.window("sm_3", "Cache move", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 1, false,
			maintUpdateWire("su_1", "STATUS_MAINTENANCE_STATUS_SCHEDULED", "STATUS_UPDATE_STATE_DRAFT")),
		f.window("sm_2", "Database upgrade", "STATUS_MAINTENANCE_STATUS_IN_PROGRESS", 4, true,
			maintUpdateWire("su_2", "STATUS_MAINTENANCE_STATUS_SCHEDULED", "STATUS_UPDATE_STATE_PUBLISHED"),
			maintUpdateWire("su_3", "STATUS_MAINTENANCE_STATUS_IN_PROGRESS", "STATUS_UPDATE_STATE_DRAFT")),
		f.window("sm_1", "Old", "STATUS_MAINTENANCE_STATUS_COMPLETED", 9, true),
	}
	out, _, err := runStatusPage(t, f, "maintenance", "list", "prod")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "COMPONENTS") || !strings.Contains(lines[0], "DRAFTS") {
		t.Fatalf("want a header and the 2 current windows:\n%s", out)
	}
	for i, want := range [][]string{
		{"sm_3", "Cache move", "scheduled", "no", "2026-12-20 02:00Z", "2026-12-20 04:00Z", "api", "1"},
		{"sm_2", "in_progress", "yes", "1"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[i+1], w) {
				t.Errorf("row %d lacks %q: %s", i+1, w, lines[i+1])
			}
		}
	}

	out, _, err = runStatusPage(t, f, "maintenance", "list", "prod", "--all", "--json", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if doc["schema"] != schemaObsStatusMaintenances || doc["include_past"] != true || doc["truncated"] != true {
		t.Errorf("head = %v", doc)
	}
	rows := doc["maintenance"].([]any)
	if len(rows) != 2 || rows[1].(map[string]any)["drafts_pending"] != 1.0 || len(rows[1].(map[string]any)["updates"].([]any)) != 2 ||
		rows[1].(map[string]any)["updates"].([]any)[1].(map[string]any)["status"] != "in_progress" {
		t.Errorf("maintenance = %v", rows)
	}
	if req := f.requests["ListStatusMaintenance"][1]; req["includePast"] != true || req["pageSize"] != 2.0 {
		t.Errorf("request = %v", req)
	}

	out, _, err = runStatusPage(t, newFakeMaintenanceCP(), "maintenance", "list", "prod")
	if err != nil || !strings.Contains(out, "env prod has no upcoming or active maintenance windows") {
		t.Errorf("empty list: %v\n%s", err, out)
	}
}

// A control plane without maintenance windows is "could not look" (exit 2):
// a Connect unimplemented, and a 404 that is no Connect answer.
func TestObsStatusPageMaintenanceOnAControlPlaneWithoutIt(t *testing.T) {
	for _, code := range []string{"unimplemented", ""} {
		f := newFakeMaintenanceCP()
		f.refuse.status, f.refuse.code = http.StatusNotFound, code
		_, _, err := runStatusPage(t, f, "maintenance", "list", "prod")
		if exitCodeForError(err) != 2 || !strings.Contains(fmt.Sprint(err), "this control plane does not serve status maintenance windows yet") {
			t.Errorf("code %q: err = %v (exit %d)", code, err, exitCodeForError(err))
		}
	}
}

func TestObsStatusPageMaintenanceFlagValidation(t *testing.T) {
	without := func(flag string) []string {
		var out []string
		for i := 0; i < len(maintScheduleArgs); i++ {
			if maintScheduleArgs[i] == flag {
				if flag != "--silence-alerts" {
					i++
				}
				continue
			}
			out = append(out, maintScheduleArgs[i])
		}
		return out
	}
	with := func(flag, v string) []string {
		return append(slices.Clone(maintScheduleArgs), flag, v)
	}
	update := func(args ...string) []string {
		return append([]string{"maintenance", "update", "prod", "sm_1"}, args...)
	}
	for name, args := range map[string][]string{
		"no title":                  without("--title"),
		"no component":              without("--component"),
		"twice a component":         with("--component", "api"),
		"no body":                   without("--body"),
		"long body":                 with("--body", strings.Repeat("x", maxStatusBody+1)),
		"no start":                  without("--start"),
		"bad start":                 with("--start", "tomorrow"),
		"no end or duration":        without("--duration"),
		"end and duration":          with("--end", "2026-12-20T03:00:00Z"),
		"negative duration":         append(without("--duration"), "--duration", "-1h"),
		"end before start":          append(without("--duration"), "--end", "2026-12-20T01:00:00Z"),
		"longer than 7 days":        append(without("--duration"), "--duration", "169h"),
		"more than a year ahead":    append(without("--start"), "--start", "2028-01-01T00:00:00Z"),
		"ended already":             append(without("--start"), "--start", "2026-12-16T00:00:00Z"),
		"update nothing":            update(),
		"update empty title":        update("--title", ""),
		"update status, no body":    update("--status", "completed"),
		"update bad status":         update("--status", "cancelled", "--body", "x"),
		"update end in the past":    update("--end", "2026-12-17T09:00:00Z"),
		"update end and duration":   update("--end", "now", "--duration", "1h"),
		"update start after end":    update("--start", "2026-12-20T02:00:00Z", "--end", "2026-12-20T01:00:00Z"),
		"update twice a component":  update("--component", "api", "--component", "api"),
		"update empty body":         update("--body", " "),
		"list bad limit":            {"maintenance", "list", "prod", "--limit", "0"},
		"unknown field":             {"maintenance", "list", "prod", "--json", "--fields", "nope"},
		"schedule unknown field":    append(slices.Clone(maintScheduleArgs), "--json", "--fields", "maintenance.impact"),
		"cancel empty id":           {"maintenance", "cancel", "prod", " "},
		"update empty id":           {"maintenance", "update", "prod", "", "--body", "x"},
		"update start a year ahead": update("--start", "2028-01-01T00:00:00Z"),
	} {
		f := newFakeMaintenanceCP()
		_, _, err := runStatusPage(t, f, args...)
		if exitCodeForError(err) != 1 || len(f.calls) != 0 {
			t.Errorf("%s: err = %v (exit %d), calls %v", name, err, exitCodeForError(err), f.calls)
		}
	}

	// A change checked against the window it reads: --duration from its
	// start past 7 days, --start after its end.
	for name, args := range map[string][]string{
		"duration past 7 days": update("--duration", "169h"),
		"start after its end":  update("--start", "2026-12-21T00:00:00Z"),
	} {
		f := newFakeMaintenanceCP()
		f.windows = []map[string]any{f.window("sm_1", "Database upgrade", "STATUS_MAINTENANCE_STATUS_SCHEDULED", 1, false)}
		_, _, err := runStatusPage(t, f, args...)
		if exitCodeForError(err) != 1 || f.count("UpdateMaintenance") != 0 {
			t.Errorf("%s: err = %v (exit %d), calls %v", name, err, exitCodeForError(err), f.calls)
		}
	}
}

// The --json documents are a public surface: every field a document can
// carry is selectable with --fields, and nothing else is.
func TestObsStatusPageMaintenanceSchemasMatchTheirDocuments(t *testing.T) {
	for _, tc := range []struct {
		doc    any
		fields []string
	}{
		{obsStatusMaintenanceWriteDoc{}, obsStatusMaintenanceSchema.Fields},
		{obsStatusMaintenancesDoc{}, obsStatusMaintenancesSchema.Fields},
	} {
		got := jsonPaths(reflect.TypeOf(tc.doc), "")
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
