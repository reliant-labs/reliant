package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

// fakeMLRemediationServer is a Connect control plane answering the two
// MlRemediationService reads with proto3-JSON, and recording the requests.
type fakeMLRemediationServer struct {
	mu       sync.Mutex
	requests map[string][]map[string]any
	// reason, when set, refuses every call with permission_denied and it.
	reason string
}

const fakeRemediationJSON = `{
  "id": "3f2a9c01d4e5b6a7c8d9e0f1a2b3c4d5",
  "clusterId": "gke_acme_h100",
  "env": "prod",
  "rule": "gpu_error",
  "action": "cordon_node",
  "subject": {"kind": "Node", "name": "gpu-node-7"},
  "run": {"uid": "u-1", "name": "llama-ft", "namespace": "research", "attempt": 2},
  "state": "ML_REMEDIATION_STATE_PROPOSED",
  "mode": "recommend",
  "policyDigest": "sha256:abc",
  "commands": ["kubectl --context gke_acme_h100 cordon gpu-node-7"],
  "evidence": ["node/gpu-node-7 condition GPUProblem=True"],
  "needs": ["patch nodes"],
  "reason": "GPU error on gpu-node-7",
  "createdAt": "2026-12-10T09:00:00Z",
  "expiresAt": "2026-12-10T09:30:00Z"
}`

const fakeDeclinedJSON = `{
  "id": "aaaabbbbccccddddeeeeffff00001111",
  "clusterId": "gke_acme_h100",
  "rule": "node_lost",
  "action": "replace",
  "subject": {"kind": "JobSet", "name": "llama-ft", "namespace": "research"},
  "state": "ML_REMEDIATION_STATE_DECLINED",
  "decidedBy": "usr_1",
  "decidedAt": "2026-12-10T10:00:00Z",
  "decisionReason": "known maintenance"
}`

func (f *fakeMLRemediationServer) serve(t *testing.T) *httptest.Server {
	t.Helper()
	f.requests = map[string][]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proc := strings.TrimPrefix(r.URL.Path, "/")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.requests[proc] = append(f.requests[proc], req)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if f.reason != "" {
			w.Header().Set(cloud.ReasonHeader, f.reason)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"permission_denied","message":"refused"}`))
			return
		}
		switch proc {
		case procListMlRemediations:
			body := `{"remediations":[` + fakeRemediationJSON
			if req["includeClosed"] == true {
				body += `,` + fakeDeclinedJSON
			}
			_, _ = w.Write([]byte(body + `]}`))
		case procGetMlRemediation:
			if req["remediationId"] != "3f2a9c01d4e5b6a7c8d9e0f1a2b3c4d5" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":"not_found","message":"no such remediation in this organization"}`))
				return
			}
			_, _ = w.Write([]byte(`{"remediation":` + fakeRemediationJSON + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"unimplemented","message":"no such procedure"}`))
		}
	}))
	t.Cleanup(srv.Close)
	prev := mlRemediationsClient
	mlRemediationsClient = func(_ context.Context, env, _ string) (cloudCaller, string, error) {
		return cloud.NewClient(cloud.Endpoint{Env: env, URL: srv.URL}, cloud.Credential{Kind: "human", Token: "rlci_test"}), "org_acme", nil
	}
	t.Cleanup(func() { mlRemediationsClient = prev })
	return srv
}

func TestMLRemediations_ListTable(t *testing.T) {
	f := &fakeMLRemediationServer{}
	f.serve(t)
	var out bytes.Buffer
	if err := runMLRemediationsList(t.Context(), mlRemediationsOptions{env: "prod", stdout: &out}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"ID", "STATE", "EXPIRES/DECIDED",
		"3f2a9c01d4e5 ", "proposed", "gpu_error", "cordon_node", "node/gpu-node-7",
		"research/llama-ft#2", "gke_acme_h100", "expires 2026-12-10 09:30Z",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	req := f.requests[procListMlRemediations][0]
	if req["orgId"] != "org_acme" || req["includeClosed"] != nil || req["clusterId"] != nil {
		t.Errorf("request %v, want only orgId", req)
	}
}

func TestMLRemediations_ListJSONFiltersAndAsksForClosed(t *testing.T) {
	f := &fakeMLRemediationServer{}
	f.serve(t)
	var out bytes.Buffer
	err := runMLRemediationsList(t.Context(), mlRemediationsOptions{env: "prod", cluster: "gke_acme_h100", state: "declined", jsonOut: true, stdout: &out})
	if err != nil {
		t.Fatal(err)
	}
	req := f.requests[procListMlRemediations][0]
	if req["clusterId"] != "gke_acme_h100" || req["includeClosed"] != true {
		t.Errorf("request %v, want clusterId and includeClosed", req)
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if doc["schema"] != MLRemediationsSchema || doc["org_id"] != "org_acme" || doc["state"] != "declined" {
		t.Errorf("document header %v", doc)
	}
	list := doc["remediations"].([]any)
	if len(list) != 1 {
		t.Fatalf("%d remediations, want the declined one only:\n%s", len(list), out.String())
	}
	r := list[0].(map[string]any)
	if r["state"] != "declined" || r["decision_reason"] != "known maintenance" {
		t.Errorf("remediation %v", r)
	}
	// Every key is present, empty lists as [] not null.
	for _, k := range []string{"id", "cluster_id", "env", "rule", "action", "subject", "run", "state", "mode",
		"policy_digest", "finding_id", "commands", "evidence", "needs", "reason", "created_at", "updated_at",
		"expires_at", "decided_by", "decided_at", "decision_reason"} {
		if _, ok := r[k]; !ok {
			t.Errorf("key %q missing", k)
		}
	}
	if c, ok := r["commands"].([]any); !ok || len(c) != 0 {
		t.Errorf("commands = %v, want []", r["commands"])
	}
}

func TestMLRemediations_BadStateIsExit1(t *testing.T) {
	err := runMLRemediationsList(t.Context(), mlRemediationsOptions{env: "prod", state: "bogus", stdout: &bytes.Buffer{}})
	var ec exitCodeError
	if !errors.As(err, &ec) || ec.code != exitWrong {
		t.Fatalf("err = %v, want exit 1", err)
	}
}

func TestMLRemediations_GetPrintsCommandsAndEvidence(t *testing.T) {
	f := &fakeMLRemediationServer{}
	f.serve(t)
	var out bytes.Buffer
	if err := runMLRemediationsGet(t.Context(), "3f2a9c01d4e5b6a7c8d9e0f1a2b3c4d5", mlRemediationsOptions{env: "prod", stdout: &out}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"remediation 3f2a9c01d4e5b6a7c8d9e0f1a2b3c4d5", "commands:",
		"kubectl --context gke_acme_h100 cordon gpu-node-7", "evidence:", "GPUProblem=True", "patch nodes"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail lacks %q:\n%s", want, got)
		}
	}
	if req := f.requests[procGetMlRemediation][0]; req["orgId"] != "org_acme" {
		t.Errorf("request %v", req)
	}

	out.Reset()
	if err := runMLRemediationsGet(t.Context(), "3f2a9c01d4e5b6a7c8d9e0f1a2b3c4d5", mlRemediationsOptions{env: "prod", jsonOut: true, stdout: &out}); err != nil {
		t.Fatal(err)
	}
	var doc MLRemediationDocument
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Schema != MLRemediationsSchema || doc.Remediation.Run.Attempt != 2 {
		t.Errorf("get --json = %+v (%v)", doc, err)
	}
}

func TestMLRemediations_GetUnknownIsExit1(t *testing.T) {
	(&fakeMLRemediationServer{}).serve(t)
	err := runMLRemediationsGet(t.Context(), "nope", mlRemediationsOptions{env: "prod", stdout: &bytes.Buffer{}})
	var ec exitCodeError
	if !errors.As(err, &ec) || ec.code != exitWrong {
		t.Fatalf("err = %v, want exit 1", err)
	}
}

func TestMLRemediations_RefusalsAreExit2AndNamed(t *testing.T) {
	for reason, want := range map[string]string{
		"human_only":            "person only",
		"cli_login_not_allowed": "does not admit a forge CLI login",
		"FEATURE_NOT_ENTITLED":  "no ML entitlement",
	} {
		t.Run(reason, func(t *testing.T) {
			(&fakeMLRemediationServer{reason: reason}).serve(t)
			err := runMLRemediationsList(t.Context(), mlRemediationsOptions{env: "prod", stdout: &bytes.Buffer{}})
			var ec exitCodeError
			if !errors.As(err, &ec) || ec.code != exitUndetermined || !strings.Contains(ec.msg, want) {
				t.Fatalf("err = %v, want exit 2 saying %q", err, want)
			}
		})
	}
}

func TestMLRemediations_EnvRequired(t *testing.T) {
	err := runMLRemediationsList(t.Context(), mlRemediationsOptions{stdout: &bytes.Buffer{}})
	var ec exitCodeError
	if !errors.As(err, &ec) || ec.code != exitWrong {
		t.Fatalf("err = %v, want exit 1", err)
	}
}
