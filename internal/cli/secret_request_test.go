package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

// credentialPlane is the credential-request slice of a fake control plane:
// requests in the proto3-JSON shape of CredentialRequest, keyed by id.
type credentialPlane struct {
	requests []map[string]any
	// refuse, when set, fails every call with this Connect code, reason and
	// HTTP status.
	refuse       string
	refuseReason string
	refuseStatus int
}

func (c *credentialPlane) serve(w http.ResponseWriter, path string, body map[string]any) bool {
	if !strings.HasPrefix(path, "/controlplane.v1.SecretStoreService/") || !strings.Contains(path, "Credential") {
		return false
	}
	if c.refuse != "" {
		if c.refuseReason != "" {
			w.Header().Set(cloud.ReasonHeader, c.refuseReason)
		}
		w.WriteHeader(c.refuseStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": c.refuse, "message": "refused: " + c.refuse})
		return true
	}
	find := func(id any) map[string]any {
		for _, r := range c.requests {
			if r["id"] == id {
				return r
			}
		}
		return nil
	}
	switch path {
	case "/controlplane.v1.SecretStoreService/RequestCredential":
		for _, r := range c.requests {
			if r["secretName"] == body["secretName"] && r["status"] == "CREDENTIAL_REQUEST_STATUS_PENDING" {
				_ = json.NewEncoder(w).Encode(map[string]any{"request": r, "created": false})
				return true
			}
		}
		r := map[string]any{
			"id": "req-1", "environmentId": body["environmentId"], "secretName": body["secretName"], "kind": body["kind"],
			"principal": body["principal"], "reason": body["reason"], "status": "CREDENTIAL_REQUEST_STATUS_PENDING",
			"scopes": body["scopes"], "ttlDays": body["ttlDays"], "createdAt": "2026-12-11T10:00:00Z", "expiresAt": "2026-12-18T10:00:00Z",
		}
		c.requests = append(c.requests, r)
		_ = json.NewEncoder(w).Encode(map[string]any{"request": r, "created": true})
	case "/controlplane.v1.SecretStoreService/ListCredentialRequests":
		_ = json.NewEncoder(w).Encode(map[string]any{"requests": c.requests})
	case "/controlplane.v1.SecretStoreService/DecideCredentialRequest":
		r := find(body["requestId"])
		if body["decision"] == "CREDENTIAL_DECISION_APPROVE" {
			r["status"] = "CREDENTIAL_REQUEST_STATUS_APPROVED"
		} else {
			r["status"] = "CREDENTIAL_REQUEST_STATUS_DENIED"
		}
		r["decidedBy"], r["decidedAt"] = "owner@example.com", "2026-12-11T11:00:00Z"
		out := map[string]any{"request": r}
		if r["kind"] == "CREDENTIAL_REQUEST_KIND_MINT" && body["decision"] == "CREDENTIAL_DECISION_APPROVE" {
			out["minted"] = map[string]any{"id": r["id"], "secretName": r["secretName"], "status": "MINTED_CREDENTIAL_STATUS_ACTIVE",
				"scopes": r["scopes"], "ttlDays": 30, "storeVersion": 1, "nextRotationAt": "2026-12-31T11:00:00Z"}
		}
		_ = json.NewEncoder(w).Encode(out)
	case "/controlplane.v1.SecretStoreService/CancelCredentialRequest":
		r := find(body["requestId"])
		r["status"] = "CREDENTIAL_REQUEST_STATUS_CANCELLED"
		_ = json.NewEncoder(w).Encode(map[string]any{"request": r})
	default:
		return false
	}
	return true
}

func credentialFixture(t *testing.T) (*fakeControlPlane, *credentialPlane) {
	t.Helper()
	fake, _ := hostedFixture(t, []cloudEnvironment{{ID: "env-1", Name: "prod"}})
	plane := &credentialPlane{}
	fake.extra = plane.serve
	return fake, plane
}

var mintArgs = []string{"request", "--env", "prod", "--workflow", "growth-review", "--project", "proj-1",
	"--workflow-ref", ".reliant/workflows/growth-review.yaml", "--host", "api.reliantlabs.io",
	"--scopes", "obs:read,deploy:read", "--ttl-days", "30", "--reason", "weekly review", "CP_READ"}

func TestSecretRequestFilesAMint(t *testing.T) {
	fake, _ := credentialFixture(t)
	out, err := runSecretCLI(t, mintArgs...)
	if err != nil {
		t.Fatalf("request: %v\n%s", err, out)
	}
	calls := fake.callsTo(procRequestCredential)
	if len(calls) != 1 {
		t.Fatalf("RequestCredential calls = %d, want 1", len(calls))
	}
	b := calls[0].Body
	if b["environmentId"] != "env-1" || b["secretName"] != "CP_READ" || b["kind"] != "CREDENTIAL_REQUEST_KIND_MINT" ||
		b["ttlDays"] != float64(30) || b["reason"] != "weekly review" {
		t.Errorf("request body = %s", calls[0].Bytes)
	}
	if s, _ := b["scopes"].([]any); len(s) != 2 || s[0] != "obs:read" || s[1] != "deploy:read" {
		t.Errorf("scopes = %v", b["scopes"])
	}
	p := principalOf(t, calls[0])
	if p["kind"] != "workflow" || p["projectId"] != "proj-1" || p["workflowName"] != "growth-review" ||
		p["workflowSource"] != "project" || p["workflowRef"] != ".reliant/workflows/growth-review.yaml" {
		t.Errorf("principal = %v", p)
	}
	if h, _ := p["allowedHosts"].([]any); len(h) != 1 || h[0] != "api.reliantlabs.io" {
		t.Errorf("hosts = %v", p["allowedHosts"])
	}
	for _, want := range []string{"filed mint request req-1 for CP_READ", "hosts:    api.reliantlabs.io", "requests --env prod --approve req-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// Idempotent: the same ask returns the pending request.
	out, err = runSecretCLI(t, mintArgs...)
	if err != nil || !strings.Contains(out, "already pending: req-1") {
		t.Fatalf("second request: %v\n%s", err, out)
	}
}

func TestSecretRequestGrantJSON(t *testing.T) {
	fake, _ := credentialFixture(t)
	out, err := runSecretCLI(t, "request", "--env", "prod", "--workflow", "crm-sync", "--project", "proj-1",
		"--workflow-ref", ".reliant/workflows/crm-sync.yaml", "--host", "api.attio.com", "--json", "ATTIO_SECRET")
	if err != nil {
		t.Fatalf("request: %v\n%s", err, out)
	}
	b := fake.callsTo(procRequestCredential)[0].Body
	if b["kind"] != "CREDENTIAL_REQUEST_KIND_GRANT" || b["scopes"] != nil || b["ttlDays"] != nil {
		t.Errorf("a grant sends no mint fields: %v", b)
	}
	var doc struct {
		Env     string `json:"env"`
		Created bool   `json:"created"`
		Request struct {
			ID, SecretName, Kind, Status string
			Principal                    struct {
				AllowedHosts []string `json:"allowed_hosts"`
			}
			Scopes []string
		}
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json is one document: %v\n%s", err, out)
	}
	if doc.Env != "prod" || !doc.Created || doc.Request.ID != "req-1" || doc.Request.Kind != "grant" ||
		doc.Request.Status != "pending" || len(doc.Request.Principal.AllowedHosts) != 1 || doc.Request.Scopes == nil {
		t.Errorf("document = %+v\n%s", doc, out)
	}
	for _, key := range []string{`"secret_name"`, `"allowed_hosts"`, `"workflow_ref"`, `"expires_at"`} {
		if !strings.Contains(out, key) {
			t.Errorf("--json lacks %s:\n%s", key, out)
		}
	}
}

func TestSecretRequestRefusesBadFlagsBeforeCalling(t *testing.T) {
	fake, _ := credentialFixture(t)
	base := []string{"request", "--env", "prod", "--workflow", "w", "--project", "p"}
	for name, args := range map[string][]string{
		"no ref":         append(append([]string{}, base...), "--host", "h.example", "K"),
		"no host":        append(append([]string{}, base...), "--workflow-ref", "r", "K"),
		"bad source":     append(append([]string{}, base...), "--workflow-ref", "r", "--host", "h", "--workflow-source", "repo", "K"),
		"ttl on a grant": append(append([]string{}, base...), "--workflow-ref", "r", "--host", "h", "--ttl-days", "30", "K"),
		"ttl too long":   append(append([]string{}, base...), "--workflow-ref", "r", "--host", "h", "--scopes", "obs:read", "--ttl-days", "91", "K"),
	} {
		_, err := runSecretCLI(t, args...)
		if err == nil || exitCodeForError(err) != exitWrong {
			t.Errorf("%s: err = %v (exit %d), want exit 1", name, err, exitCodeForError(err))
		}
	}
	if n := len(fake.callsTo(procRequestCredential)); n != 0 {
		t.Errorf("invalid flags reached the control plane %d times", n)
	}
}

func TestSecretRequestsListAndDecide(t *testing.T) {
	fake, _ := credentialFixture(t)
	if _, err := runSecretCLI(t, mintArgs...); err != nil {
		t.Fatal(err)
	}
	out, err := runSecretCLI(t, "requests", "--env", "prod", "--status", "pending")
	if err != nil || !strings.Contains(out, "req-1  pending  mint  CP_READ") || !strings.Contains(out, "scopes:   obs:read, deploy:read") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if b := fake.callsTo(procListCredentialRequests)[0].Body; b["environmentId"] != "env-1" {
		t.Errorf("list body = %v", b)
	} else if st, _ := b["statuses"].([]any); len(st) != 1 || st[0] != "CREDENTIAL_REQUEST_STATUS_PENDING" {
		t.Errorf("statuses = %v", b["statuses"])
	}

	out, err = runSecretCLI(t, "requests", "--env", "prod", "--approve", "req-1", "--note", "ok", "--json")
	if err != nil {
		t.Fatalf("approve: %v\n%s", err, out)
	}
	d := fake.callsTo(procDecideCredentialRequest)[0].Body
	if d["requestId"] != "req-1" || d["decision"] != "CREDENTIAL_DECISION_APPROVE" || d["note"] != "ok" {
		t.Errorf("decide body = %v", d)
	}
	var doc secretRequestsReport
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	if doc.Action != "approve" || len(doc.Requests) != 1 || doc.Requests[0].Status != "approved" ||
		doc.Minted == nil || doc.Minted.Status != "active" || doc.Minted.StoreVersion != 1 {
		t.Errorf("approve document = %+v", doc)
	}
}

func TestSecretRequestsFlagConflicts(t *testing.T) {
	credentialFixture(t)
	for name, args := range map[string][]string{
		"two decisions":   {"requests", "--env", "prod", "--approve", "a", "--deny", "b"},
		"filter + decide": {"requests", "--env", "prod", "--approve", "a", "--status", "pending"},
		"note alone":      {"requests", "--env", "prod", "--note", "x"},
		"bad status":      {"requests", "--env", "prod", "--status", "open"},
		"cancel + note":   {"requests", "--env", "prod", "--cancel", "a", "--note", "x"},
	} {
		if _, err := runSecretCLI(t, args...); err == nil || exitCodeForError(err) != exitWrong {
			t.Errorf("%s: err = %v, want exit 1", name, err)
		}
	}
}

func TestSecretRequestResolutionExitCodes(t *testing.T) {
	for _, mode := range []string{"unauthenticated", "disconnected", "local", "missing credential", "unknown"} {
		for _, args := range [][]string{mintArgs, {"requests", "--env", "prod"}, {"requests", "--env", "prod", "--approve", "req-1"}} {
			t.Run(mode+"/"+args[0]+strings.Join(args[1:], " "), func(t *testing.T) {
				credentialFixture(t)
				want := exitUndetermined
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/controlplane.v1.DeployService/ListEnvironments" {
						t.Errorf("unexpected RPC: %s", r.URL.Path)
					}
					// Drop the connection, never close the server: another
					// process can take a closed server's port and answer.
					if mode == "disconnected" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Errorf("hijack: %v", err)
							return
						}
						_ = conn.Close()
						return
					}
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"sign in"}`)
				}))
				t.Cleanup(srv.Close)
				newHostedSecretWriter = func(ctx context.Context, env string, _ *KCLEntities, _ bool) (hostedSecretWriter, cloud.Endpoint, error) {
					ep := cloud.Endpoint{URL: srv.URL}
					switch mode {
					case "local":
						return nil, ep, errors.New("invalid local configuration")
					case "missing credential":
						return nil, ep, cloud.ErrNoCredential
					case "unknown":
						return nil, ep, errHostedEnvNotFound
					}
					client := cloud.NewClient(ep, cloud.Credential{Token: "test"})
					_, err := (cloudEnvResolver{client: client}).ResolveEnvironmentID(ctx, env)
					return nil, ep, err
				}
				if mode == "local" || mode == "unknown" {
					want = exitWrong
					if mode == "unknown" && len(args) == 3 {
						want = 0 // listing an unknown env is empty
					}
				}
				_, err := runSecretCLI(t, args...)
				if got := exitCodeForError(err); got != want {
					t.Fatalf("exit = %d, want %d: %v", got, want, err)
				}
			})
		}
	}
}

func TestSecretRequestsPersonHandoff(t *testing.T) {
	fake, plane := credentialFixture(t)
	plane.requests = []map[string]any{{"id": "req-1", "status": "CREDENTIAL_REQUEST_STATUS_PENDING"}}
	oldInteractive, oldIn := lifecycleInteractive, lifecycleStdin
	t.Cleanup(func() { lifecycleInteractive, lifecycleStdin = oldInteractive, oldIn })
	lifecycleInteractive = func() bool { return true }
	lifecycleStdin = strings.NewReader("123456\n")
	fake.extra = func(w http.ResponseWriter, path string, body map[string]any) bool {
		switch path {
		case "/controlplane.v1.SecretStoreService/BeginStepUp":
			if body["environmentId"] != "env-1" {
				t.Errorf("step-up env: %v", body)
			}
			_, _ = io.WriteString(w, `{"sentTo":"p***@example.com"}`)
		case "/controlplane.v1.SecretStoreService/CompleteStepUp":
			if body["environmentId"] != "env-1" || body["code"] != "123456" {
				t.Errorf("complete step-up: %v", body)
			}
			_, _ = io.WriteString(w, `{}`)
		default:
			return plane.serve(w, path, body)
		}
		return true
	}
	out, err := runSecretCLI(t, "requests", "--env", "prod", "--approve", "req-1", "--step-up", "--reviewed-digest", "wfc1:reviewed")
	if err != nil || strings.Contains(out, "123456") || !strings.Contains(out, "now approved") {
		t.Fatalf("person decision: %v\n%s", err, out)
	}
	calls := fake.callsTo(procDecideCredentialRequest)
	if len(calls) != 1 || calls[0].Body["reviewedDigest"] != "wfc1:reviewed" {
		t.Fatalf("decision: %v", calls)
	}
	lifecycleInteractive = func() bool { return false }
	_, err = runSecretCLI(t, "requests", "--env", "prod", "--deny", "req-1", "--step-up")
	if exitCodeForError(err) != exitNeedsHuman || !strings.Contains(err.Error(), "forge login") || !strings.Contains(err.Error(), "--step-up") {
		t.Fatalf("agent handoff: %v", err)
	}
	if len(fake.callsTo(procDecideCredentialRequest)) != 1 {
		t.Fatal("noninteractive step-up decided a request")
	}
	for _, args := range [][]string{{"requests", "--help"}, {"request", "--help"}} {
		out, err := runSecretCLI(t, args...)
		if err != nil || strings.Contains(out, "Reliant Inbox") {
			t.Fatalf("help: %v\n%s", err, out)
		}
	}
}

// A failed CompleteStepUp keeps the control plane's error and its exit code: a
// code the control plane did not accept is 9 (re-run --step-up), while an
// outage, an unreachable control plane or a refused credential is 2 — never
// "code not accepted". Nothing is decided either way.
func TestSecretRequestsStepUpCompletionFailures(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		body          string
		want          int
		wantInMessage string
	}{
		{"code not accepted", http.StatusForbidden, `{"code":"permission_denied","message":"that step-up code is not valid; request a new one"}`, exitNeedsHuman, "Re-run --step-up"},
		{"store down", http.StatusServiceUnavailable, `{"code":"unavailable","message":"step-up is not available here"}`, exitUndetermined, "step-up is not available here"},
		{"credential refused", http.StatusUnauthorized, `{"code":"unauthenticated","message":"sign in again"}`, exitUndetermined, "sign in again"},
		{"connection dropped", 0, "", exitUndetermined, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, plane := credentialFixture(t)
			plane.requests = []map[string]any{{"id": "req-1", "status": "CREDENTIAL_REQUEST_STATUS_PENDING"}}
			oldInteractive, oldIn := lifecycleInteractive, lifecycleStdin
			t.Cleanup(func() { lifecycleInteractive, lifecycleStdin = oldInteractive, oldIn })
			lifecycleInteractive = func() bool { return true }
			lifecycleStdin = strings.NewReader("123456\n")
			fake.extra = func(w http.ResponseWriter, path string, body map[string]any) bool {
				switch path {
				case "/controlplane.v1.SecretStoreService/BeginStepUp":
					_, _ = io.WriteString(w, `{"sentTo":"p***@example.com"}`)
				case "/controlplane.v1.SecretStoreService/CompleteStepUp":
					if tc.status == 0 {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Fatalf("hijack: %v", err)
						}
						_ = conn.Close()
						return true
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				default:
					return plane.serve(w, path, body)
				}
				return true
			}
			_, err := runSecretCLI(t, "requests", "--env", "prod", "--approve", "req-1", "--step-up", "--reviewed-digest", "wfc1:reviewed")
			if got := exitCodeForError(err); got != tc.want {
				t.Fatalf("exit = %d, want %d: %v", got, tc.want, err)
			}
			if tc.want != exitNeedsHuman && strings.Contains(err.Error(), "not accepted") {
				t.Errorf("an outage reads as a rejected code: %v", err)
			}
			if tc.wantInMessage != "" && !strings.Contains(err.Error(), tc.wantInMessage) {
				t.Errorf("message lacks %q: %v", tc.wantInMessage, err)
			}
			if n := len(fake.callsTo(procDecideCredentialRequest)); n != 0 {
				t.Fatalf("a failed step-up decided the request (%d calls)", n)
			}
		})
	}
}

// The exit codes the verbs document: a person-only refusal of a decision is 9,
// an unreachable or unauthenticated control plane 2, any other refusal 1.
func TestSecretRequestExitCodes(t *testing.T) {
	cases := []struct {
		name          string
		code, reason  string
		status        int
		args          []string
		want          int
		wantInMessage string
	}{
		{"token may not decide", "permission_denied", "", http.StatusForbidden, []string{"requests", "--env", "prod", "--approve", "req-1"}, exitNeedsHuman, "forge login"},
		{"step-up on a protected env", "failed_precondition", "step_up_required", http.StatusBadRequest, []string{"requests", "--env", "prod", "--deny", "req-1"}, exitNeedsHuman, "step-up"},
		{"stale digest", "failed_precondition", reasonCredentialRequestStale, http.StatusBadRequest, []string{"requests", "--env", "prod", "--approve", "req-1"}, exitWrong, ""},
		{"filing refused", "invalid_argument", "", http.StatusBadRequest, mintArgs, exitWrong, ""},
		{"listing refused", "permission_denied", "", http.StatusForbidden, []string{"requests", "--env", "prod"}, exitWrong, ""},
		{"credential refused", "unauthenticated", "", http.StatusUnauthorized, mintArgs, exitUndetermined, ""},
		{"store down", "unavailable", "", http.StatusServiceUnavailable, []string{"requests", "--env", "prod"}, exitUndetermined, ""},
		{"old control plane", "unimplemented", "", http.StatusNotFound, mintArgs, exitWrong, "forge secret allow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, plane := credentialFixture(t)
			plane.refuse, plane.refuseReason, plane.refuseStatus = tc.code, tc.reason, tc.status
			_, err := runSecretCLI(t, tc.args...)
			if got := exitCodeForError(err); got != tc.want {
				t.Fatalf("exit = %d, want %d (err %v)", got, tc.want, err)
			}
			if tc.wantInMessage != "" && !strings.Contains(err.Error(), tc.wantInMessage) {
				t.Errorf("message lacks %q: %v", tc.wantInMessage, err)
			}
		})
	}
}
