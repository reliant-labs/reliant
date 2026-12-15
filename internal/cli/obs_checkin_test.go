package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// checkinServer records the OTLP requests it gets and answers status.
type checkinServer struct {
	mu      sync.Mutex
	bodies  []map[string]any
	headers []http.Header
	paths   []string
}

func newCheckinServer(t *testing.T, status int) (*checkinServer, *httptest.Server) {
	t.Helper()
	cs := &checkinServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		cs.mu.Lock()
		cs.bodies, cs.headers, cs.paths = append(cs.bodies, m), append(cs.headers, r.Header.Clone()), append(cs.paths, r.URL.Path)
		cs.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return cs, srv
}

func withCheckinEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	old := obsCheckinGetenv
	t.Cleanup(func() { obsCheckinGetenv = old })
	obsCheckinGetenv = func(k string) string { return vars[k] }
}

func runCheckin(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "checkin"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// checkinAttrsOf flattens an OTLP attribute list to key=value.
func checkinAttrsOf(list any) map[string]string {
	m := map[string]string{}
	for _, a := range list.([]any) {
		kv := a.(map[string]any)
		v := kv["value"].(map[string]any)
		for _, x := range v {
			m[kv["key"].(string)] = x.(string)
		}
	}
	return m
}

func checkinRecordOf(t *testing.T, body map[string]any) (resource, attrs map[string]string, rec map[string]any) {
	t.Helper()
	rl := body["resourceLogs"].([]any)[0].(map[string]any)
	rec = rl["scopeLogs"].([]any)[0].(map[string]any)["logRecords"].([]any)[0].(map[string]any)
	return checkinAttrsOf(rl["resource"].(map[string]any)["attributes"]), checkinAttrsOf(rec["attributes"]), rec
}

func TestObsCheckinSendsOneRecordToTheAppsOTLPEndpoint(t *testing.T) {
	cs, srv := newCheckinServer(t, http.StatusOK)
	withCheckinEnv(t, map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL + "/k/abc/",
		"OTEL_EXPORTER_OTLP_HEADERS":  "authorization=Bearer%20tok,x-extra=1",
		"OTEL_SERVICE_NAME":           "sims",
		"OTEL_RESOURCE_ATTRIBUTES":    "service.version=v9,deployment.environment.name=wrong",
	})
	_, errOut, err := runCheckin(t, "prod", "balance-sims", "--status", "error", "--message", "3 of 40 sims diverged")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if len(cs.bodies) != 1 || cs.paths[0] != "/k/abc/v1/logs" {
		t.Fatalf("requests = %v", cs.paths)
	}
	if h := cs.headers[0]; h.Get("Authorization") != "Bearer tok" || h.Get("X-Extra") != "1" || h.Get("Content-Type") != "application/json" {
		t.Errorf("headers = %v", h)
	}
	res, attrs, rec := checkinRecordOf(t, cs.bodies[0])
	if res["service.name"] != "sims" || res["deployment.environment.name"] != "prod" || res["service.version"] != "v9" {
		t.Errorf("resource = %v: the env argument names the env, whatever OTEL_RESOURCE_ATTRIBUTES says", res)
	}
	if attrs["checkin.name"] != "balance-sims" || attrs["checkin.status"] != "error" || attrs["event.name"] != "forge.checkin" {
		t.Errorf("attributes = %v", attrs)
	}
	// A failed run is WARN: the heartbeat reports it, it is not an issue.
	if rec["severityNumber"] != float64(13) || rec["body"].(map[string]any)["stringValue"] != "3 of 40 sims diverged" {
		t.Errorf("record = %v", rec)
	}
}

func TestObsCheckinRunsTheCommandAndReportsItsExit(t *testing.T) {
	cs, srv := newCheckinServer(t, http.StatusOK)
	withCheckinEnv(t, map[string]string{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": srv.URL + "/v1/logs"})

	out, _, err := runCheckin(t, "prod", "nightly", "--", "sh", "-c", "echo ran")
	if err != nil || strings.TrimSpace(out) != "ran" {
		t.Fatalf("ok command: out=%q err=%v", out, err)
	}
	_, attrs, rec := checkinRecordOf(t, cs.bodies[0])
	if attrs["checkin.status"] != "ok" || attrs["checkin.exit_code"] != "0" || attrs["checkin.duration_ms"] == "" || rec["severityNumber"] != float64(9) {
		t.Errorf("ok run: attrs=%v record=%v", attrs, rec)
	}

	_, _, err = runCheckin(t, "prod", "nightly", "--", "sh", "-c", "exit 3")
	if got := exitCodeForError(err); got != 3 {
		t.Fatalf("the command's status is the exit status: got %d (%v)", got, err)
	}
	if _, attrs, _ := checkinRecordOf(t, cs.bodies[1]); attrs["checkin.status"] != "error" || attrs["checkin.exit_code"] != "3" {
		t.Errorf("failed run: attrs=%v", attrs)
	}

	_, errOut, err := runCheckin(t, "prod", "nightly", "--", "/no/such/binary")
	if got := exitCodeForError(err); got != 127 || !strings.Contains(errOut, "/no/such/binary") {
		t.Errorf("a command that cannot start exits 127: %d %v\n%s", got, err, errOut)
	}
}

// A check-in that cannot be sent never changes a wrapped job's outcome.
func TestObsCheckinUnsentIsAWarningForACommand(t *testing.T) {
	_, srv := newCheckinServer(t, http.StatusUnauthorized)
	withCheckinEnv(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL})
	_, errOut, err := runCheckin(t, "prod", "nightly", "--", "true")
	if err != nil || !strings.Contains(errOut, "warning: the check-in of nightly was not sent") || !strings.Contains(errOut, "HTTP 401") {
		t.Errorf("err=%v stderr=%s", err, errOut)
	}
	// Without a command, not sent is exit 2.
	_, _, err = runCheckin(t, "prod", "nightly")
	if got := exitCodeForError(err); got != 2 {
		t.Errorf("exit = %d (%v)", got, err)
	}
}

func TestObsCheckinOTLPResponse(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		unsent     bool
	}{
		{"empty", "", false},
		{"accepted", `{}`, false},
		{"zero", `{"partialSuccess":{"rejectedLogRecords":"0"}}`, false},
		{"warning", `{"partialSuccess":{"errorMessage":"warning"}}`, false},
		{"rejected string", `{"partialSuccess":{"rejectedLogRecords":"1"}}`, true},
		{"rejected number", `{"partialSuccess":{"rejectedLogRecords":1}}`, true},
		{"malformed", `{`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			withCheckinEnv(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL})
			_, errOut, err := runCheckin(t, "prod", "nightly")
			wantExit := 0
			if tc.unsent {
				wantExit = 2
			}
			if got := exitCodeForError(err); got != wantExit {
				t.Fatalf("exit = %d (%v), want %d", got, err, wantExit)
			}
			if tc.unsent && strings.Contains(errOut, "checked in") {
				t.Errorf("unsent check-in reported success: %s", errOut)
			}
		})
	}
}

func TestObsCheckinRefusals(t *testing.T) {
	cs, srv := newCheckinServer(t, http.StatusOK)
	withCheckinEnv(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL})
	for _, tc := range []struct {
		args []string
		exit int
		want string
	}{
		{[]string{"prod", "Nightly Job"}, 1, "lowercase"},
		{[]string{"prod", "nightly", "--status", "late"}, 1, "not a check-in status"},
		{[]string{"prod", "nightly", "extra"}, 1, "after --"},
		{[]string{"prod", "nightly", "--status", "error", "--", "true"}, 1, "exit status says"},
	} {
		_, _, err := runCheckin(t, tc.args...)
		if got := exitCodeForError(err); got != tc.exit || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: exit %d (%v), want %d naming %q", tc.args, got, err, tc.exit, tc.want)
		}
	}
	if len(cs.bodies) != 0 {
		t.Errorf("a refused check-in was sent: %v", cs.bodies)
	}
	withCheckinEnv(t, map[string]string{})
	_, _, err := runCheckin(t, "prod", "nightly")
	if got := exitCodeForError(err); got != 2 || !strings.Contains(err.Error(), "OTEL_EXPORTER_OTLP_ENDPOINT") {
		t.Errorf("no endpoint: exit %d (%v)", got, err)
	}
}
