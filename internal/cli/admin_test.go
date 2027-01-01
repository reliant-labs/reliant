package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/dbquery/kubedial"
)

const (
	adminTestEnvID   = "env-prod-1"
	adminTestRelease = "rel-7"
	adminTestIssuer  = "https://cp.test/admin-actions"
	adminTestProc    = "/shop.v1.OrderService/RefundOrder"
	adminTestNS      = "shop-prod"
)

// fakeAdminPlane is a control plane serving AdminActionsService over
// Connect JSON. It mints real operator tokens (pkg/adminaction) for the
// port-forward path, so the fake app's guard verifies exactly what forge
// sends.
type fakeAdminPlane struct {
	t      *testing.T
	key    *ecdsa.PrivateKey
	signer adminaction.Signer

	// hosted: InvokeAdminAction runs the action; else it answers
	// cli_delivered.
	hosted bool
	// approvals: runs need this many approvals.
	approvals int
	// approveOnRead: the next GetAdminActionRun finds the run approved.
	approveOnRead bool
	// unimplemented: every rpc answers Unimplemented.
	unimplemented bool
	action        map[string]any

	mu      sync.Mutex
	calls   []string
	bodies  map[string][]map[string]any
	runs    map[string]map[string]any
	tokens  []string
	reports []map[string]any
}

func newFakeAdminPlane(t *testing.T) *fakeAdminPlane {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := adminaction.NewKeySigner(adminTestEnvID+".1.1", key)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeAdminPlane{t: t, key: key, signer: signer, bodies: map[string][]map[string]any{}, runs: map[string]map[string]any{}}
	p.action = map[string]any{
		"procedure": adminTestProc, "service": "shop.v1.OrderService", "method": "RefundOrder", "label": "Refund order",
		"help": "Refunds an order.", "roles": []string{"support"}, "confirm": "ADMIN_ACTION_CONFIRM_CLICK",
		"reason": "ADMIN_ACTION_REASON_REQUIRED", "supportsDryRun": true, "mutating": true, "workload": "api",
		"requestSchemaJson": `{"type":"object"}`, "invocable": true,
	}
	return p
}

func (p *fakeAdminPlane) got(procedure string) []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bodies[adminService+procedure]
}

func (p *fakeAdminPlane) refuse(w http.ResponseWriter, status int, code, reason, msg string) {
	if reason != "" {
		w.Header().Set(cloud.ReasonHeader, reason)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg})
}

func (p *fakeAdminPlane) newRun(body map[string]any, status string) map[string]any {
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", len(p.runs)+1)
	run := map[string]any{
		"id": id, "environmentId": adminTestEnvID, "releaseId": adminTestRelease, "workload": "api",
		"procedure": body["procedure"], "label": "Refund order", "actor": map[string]any{"kind": "user", "id": "u-1", "name": "ada@shop.test"},
		"via": body["via"], "reason": body["reason"], "idempotencyKey": body["idempotencyKey"], "dryRun": body["dryRun"],
		"status": status, "createdAt": "2026-12-18T10:00:00Z",
	}
	if run["via"] == nil {
		run["via"] = "cli"
	}
	if status == "ADMIN_ACTION_RUN_STATUS_PENDING_APPROVAL" {
		run["approval"] = map[string]any{"id": "apr-1", "required": p.approvals, "status": "pending", "decisions": []any{}}
	}
	p.runs[id] = run
	return run
}

// pendingFor is the run an earlier call with the same idempotency key made.
func (p *fakeAdminPlane) pendingFor(key any) map[string]any {
	for _, r := range p.runs {
		if key != nil && r["idempotencyKey"] == key {
			return r
		}
	}
	return nil
}

func (p *fakeAdminPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, r.URL.Path)
	p.bodies[strings.TrimPrefix(r.URL.Path, "/")] = append(p.bodies[strings.TrimPrefix(r.URL.Path, "/")], body)
	if p.unimplemented {
		p.refuse(w, http.StatusNotFound, "unimplemented", "", r.URL.Path+" is not implemented")
		return
	}
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch strings.TrimPrefix(r.URL.Path, "/"+adminService) {
	case "ListAdminActions":
		other := map[string]any{"procedure": "/shop.v1.OrderService/DeleteOrder", "service": "shop.v1.OrderService", "method": "DeleteOrder",
			"label": "Delete order", "roles": []string{"admin"}, "confirm": "ADMIN_ACTION_CONFIRM_TYPED", "dangerous": true, "mutating": true,
			"workload": "api", "invocable": false, "whyNot": "ADMIN_ACTION_UNAVAILABLE_REASON_NO_ROLE"}
		action := p.action
		if p.approvals > 0 {
			action["requiresApproval"], action["approvalsRequired"] = true, p.approvals
		}
		reply(map[string]any{"enabled": true, "releaseId": adminTestRelease, "callerRoles": []string{"support"}, "actions": []any{action, other}})
	case "InvokeAdminAction":
		if !p.hosted {
			p.refuse(w, http.StatusBadRequest, "failed_precondition", reasonAdminCLIDelivered, "the control plane does not reach this environment's app; run the action with `forge admin call`")
			return
		}
		if p.approvals > 0 {
			reply(map[string]any{"run": p.newRun(body, "ADMIN_ACTION_RUN_STATUS_PENDING_APPROVAL")})
			return
		}
		run := p.newRun(body, "ADMIN_ACTION_RUN_STATUS_SUCCEEDED")
		reply(map[string]any{"run": run, "responseJson": `{"refundId":"r-1"}`})
	case "MintOperatorToken":
		prior := p.pendingFor(body["idempotencyKey"])
		if p.approvals > 0 && prior == nil {
			if body["idempotencyKey"] == nil {
				p.refuse(w, http.StatusBadRequest, "invalid_argument", "idempotency_key_required", "mint it with an idempotency key")
				return
			}
			reply(map[string]any{"run": p.newRun(body, "ADMIN_ACTION_RUN_STATUS_PENDING_APPROVAL")})
			return
		}
		run := prior
		if run == nil {
			run = p.newRun(body, "ADMIN_ACTION_RUN_STATUS_RUNNING")
		} else if run["approval"].(map[string]any)["status"] != "approved" {
			reply(map[string]any{"run": run})
			return
		}
		run["status"] = "ADMIN_ACTION_RUN_STATUS_RUNNING"
		pod, _ := body["pod"].(string)
		dry, _ := body["dryRun"].(bool)
		key, _ := body["idempotencyKey"].(string)
		tok, err := adminaction.Mint(context.Background(), p.signer, adminaction.Claims{
			Issuer: adminTestIssuer, Audience: adminaction.AudienceFor(adminTestEnvID), Subject: "reliant:user:u-1",
			Operator:  adminaction.OperatorInfo{Email: "ada@shop.test", Roles: []string{"support"}, Via: "cli", RunID: run["id"].(string)},
			Procedure: body["procedure"].(string), RequestSHA256: adminaction.BodyHash([]byte(body["requestJson"].(string))),
			Release: adminTestRelease, Instance: pod, DryRun: dry, IdempotencyKey: key,
		})
		if err != nil {
			p.t.Errorf("mint: %v", err)
		}
		p.tokens = append(p.tokens, tok)
		reply(map[string]any{"run": run, "token": tok, "expiresAt": "2026-12-18T10:01:00Z", "namespace": adminTestNS, "port": 9444, "workload": "api"})
	case "ReportAdminActionResult":
		p.reports = append(p.reports, body)
		run := p.runs[body["runId"].(string)]
		run["status"], run["pod"], run["reportedByCli"] = "ADMIN_ACTION_RUN_STATUS_SUCCEEDED", body["pod"], true
		if body["connectCode"] != nil {
			run["status"], run["connectCode"], run["errorMessage"] = "ADMIN_ACTION_RUN_STATUS_FAILED", body["connectCode"], body["errorMessage"]
		}
		reply(map[string]any{"run": run})
	case "GetAdminActionRun":
		run, ok := p.runs[body["runId"].(string)]
		if !ok {
			p.refuse(w, http.StatusNotFound, "not_found", "", "no such run")
			return
		}
		if p.approveOnRead && run["approval"] != nil {
			run["approval"].(map[string]any)["status"] = "approved"
			run["approval"].(map[string]any)["decisions"] = []any{map[string]any{"email": "bob@shop.test", "decision": "ADMIN_ACTION_DECISION_KIND_APPROVE", "reason": "ok"}}
			if p.hosted {
				run["status"] = "ADMIN_ACTION_RUN_STATUS_SUCCEEDED"
			}
		}
		reply(map[string]any{"run": run})
	case "ListAdminActionRuns":
		var runs []any
		for _, r := range p.runs {
			runs = append(runs, r)
		}
		reply(map[string]any{"runs": runs, "nextCursor": "c-2"})
	case "DecideAdminActionRun":
		run := p.runs[body["runId"].(string)]
		if body["decision"] == "ADMIN_ACTION_DECISION_KIND_DECLINE" {
			run["status"] = "ADMIN_ACTION_RUN_STATUS_DECLINED"
			reply(map[string]any{"run": run})
			return
		}
		run["status"] = "ADMIN_ACTION_RUN_STATUS_SUCCEEDED"
		reply(map[string]any{"run": run, "responseJson": `{"refundId":"r-9"}`})
	default:
		p.refuse(w, http.StatusNotFound, "unimplemented", "", r.URL.Path)
	}
}

// fakeAdminApp is one pod's admin listener: the real pkg/adminaction guard
// in front of a handler that records what reached it.
type fakeAdminApp struct {
	url   string
	mu    sync.Mutex
	calls []fakeAdminAppCall
}

type fakeAdminAppCall struct {
	body   string
	idem   string
	dryRun bool
}

func newFakeAdminApp(t *testing.T, plane *fakeAdminPlane, pod string) *fakeAdminApp {
	t.Helper()
	jwk, err := adminaction.NewJWK(plane.signer.KeyID(), &plane.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := adminaction.KeySet{Issuer: adminTestIssuer, DeliveredAt: time.Now(), Keys: []adminaction.JWK{jwk}}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	v, err := adminaction.NewVerifier(adminaction.VerifierConfig{
		Keys: auth.JWKSSnapshot{Inline: string(raw)}, Issuer: adminTestIssuer, Audience: adminaction.AudienceFor(adminTestEnvID),
		Release: adminTestRelease, Instance: pod,
	})
	if err != nil {
		t.Fatal(err)
	}
	app := &fakeAdminApp{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		op, _ := authn.OperatorFromContext(r.Context())
		app.mu.Lock()
		app.calls = append(app.calls, fakeAdminAppCall{body: string(b), idem: r.Header.Get("Idempotency-Key"), dryRun: op != nil && op.DryRun})
		app.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), "never-paid") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"failed_precondition","message":"order o-1 was never paid"}`))
			return
		}
		_, _ = w.Write([]byte(`{"refundId":"r-1"}`))
	})
	g, err := adminaction.NewGuard(adminaction.GuardConfig{Verifier: v, Actions: adminaction.Procedures{adminTestProc: {DryRun: true}}}, handler)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	app.url = srv.URL
	return app
}

func (a *fakeAdminApp) got() []fakeAdminAppCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]fakeAdminAppCall(nil), a.calls...)
}

// fakeAdminKube is a cluster whose workload "api" has ready pods, each a
// tunnel to app.
type fakeAdminKube struct {
	pods    []kubedial.PodPort
	podsErr error
	app     *fakeAdminApp
	targets []string
	dials   []string
}

func (k *fakeAdminKube) ReadyPods(_ context.Context, t kubedial.Target, port string) ([]kubedial.PodPort, error) {
	k.targets = append(k.targets, t.Namespace+"/"+t.Service+":"+port)
	return k.pods, k.podsErr
}

func (k *fakeAdminKube) DialPod(ctx context.Context, ns, pod string, port int) (net.Conn, error) {
	k.dials = append(k.dials, fmt.Sprintf("%s/%s:%d", ns, pod, port))
	var d net.Dialer
	return d.DialContext(ctx, "tcp", strings.TrimPrefix(k.app.url, "http://"))
}

// withAdminPlane points `forge admin` at plane (and, for the port-forward
// path, at kube), as a person outside CI.
func withAdminPlane(t *testing.T, plane *fakeAdminPlane, kube *fakeAdminKube) {
	t.Helper()
	srv := httptest.NewServer(plane)
	t.Cleanup(srv.Close)
	buildinfo.SetCI(false)
	t.Cleanup(buildinfo.ClearCI)
	prevOpen, prevKube, prevPlace, prevPick, prevPoll, prevAfter := adminOpen, adminKubeOpen, adminClusterPlacement, adminPickPod, adminWaitPoll, adminWaitAfter
	t.Cleanup(func() {
		adminOpen, adminKubeOpen, adminClusterPlacement, adminPickPod, adminWaitPoll, adminWaitAfter = prevOpen, prevKube, prevPlace, prevPick, prevPoll, prevAfter
	})
	adminOpen = func(_ context.Context, env string) (adminTarget, error) {
		return adminTarget{caller: cloud.NewClient(cloud.Endpoint{Env: env, URL: srv.URL}, cloud.Credential{Token: "rlat_test"}), envID: adminTestEnvID}, nil
	}
	adminKubeOpen = func(kubeContext string) (adminKube, error) {
		if kubeContext != "k3d-prod" {
			t.Errorf("kube context = %q", kubeContext)
		}
		return kube, nil
	}
	adminClusterPlacement = func(_ context.Context, env, workload string) (adminPlacement, error) {
		return adminPlacement{kubeContext: "k3d-prod", namespace: adminTestNS}, nil
	}
	adminPickPod = func(int) int { return 0 }
	adminWaitPoll = time.Millisecond
	adminWaitAfter = func(time.Duration) <-chan time.Time {
		c := make(chan time.Time, 1)
		c <- time.Now()
		return c
	}
}

// adminCompact is raw without insignificant whitespace.
func adminCompact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

func runAdminCmd(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := newAdminCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		code = 1
		var coded interface{ ExitCode() int }
		if errors.As(err, &coded) {
			code = coded.ExitCode()
		}
		errOut.WriteString(err.Error())
	}
	return out.String(), errOut.String(), code
}

func TestAdminListShowsActionsAndWhyNot(t *testing.T) {
	plane := newFakeAdminPlane(t)
	withAdminPlane(t, plane, nil)

	out, errOut, code := runAdminCmd(t, "list", "prod", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var doc adminListDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !doc.OK || !doc.Enabled || doc.ReleaseID != adminTestRelease || doc.EnvironmentID != adminTestEnvID || len(doc.Actions) != 2 {
		t.Fatalf("doc = %+v", doc)
	}
	refund, del := doc.Actions[0], doc.Actions[1]
	if refund.Confirm != "click" || refund.Reason != "required" || !refund.Invocable || !refund.SupportsDryRun || adminCompact(refund.RequestSchema) != `{"type":"object"}` {
		t.Errorf("refund = %+v", refund)
	}
	if del.Invocable || del.WhyNot != "no_role" || del.Confirm != "typed" || !del.Dangerous {
		t.Errorf("delete = %+v", del)
	}

	text, _, code := runAdminCmd(t, "list", "prod")
	if code != 0 || !strings.Contains(text, "shop.v1.OrderService/RefundOrder") || !strings.Contains(text, "no: no_role") || !strings.Contains(text, "your roles there: support") {
		t.Errorf("text (exit %d):\n%s", code, text)
	}
}

func TestAdminCallHostedRunsThroughTheControlPlane(t *testing.T) {
	plane := newFakeAdminPlane(t)
	plane.hosted = true
	withAdminPlane(t, plane, nil)

	body := `{"orderId":"o-1",  "amountCents":"500"}`
	out, errOut, code := runAdminCmd(t, "call", "prod", "OrderService.RefundOrder", "--json", body, "--reason", " ISS-7 ", "--json-out")
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	sent := plane.got("InvokeAdminAction")
	if len(sent) != 1 {
		t.Fatalf("invokes = %d", len(sent))
	}
	for k, want := range map[string]any{"environmentId": adminTestEnvID, "procedure": adminTestProc, "requestJson": body,
		"reason": "ISS-7", "releaseId": adminTestRelease, "via": "cli"} {
		if sent[0][k] != want {
			t.Errorf("request %s = %v, want %v", k, sent[0][k], want)
		}
	}
	if len(plane.got("MintOperatorToken")) != 0 {
		t.Error("a hosted env must never mint a token for the CLI")
	}
	var doc adminCallDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !doc.OK || doc.Transport != "control-plane" || doc.Run.Status != adminStatusSucceeded || adminCompact(doc.Response) != `{"refundId":"r-1"}` {
		t.Errorf("doc = %+v", doc)
	}

	// Text: the response on stdout, the run on stderr.
	out, errOut, code = runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x")
	if code != 0 || !strings.Contains(out, `"refundId": "r-1"`) || !strings.Contains(errOut, "succeeded in prod, called by the control plane") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}

func TestAdminCallPortForwardMintsForThePodAndReports(t *testing.T) {
	plane := newFakeAdminPlane(t)
	app := newFakeAdminApp(t, plane, "api-7f9c-b")
	kube := &fakeAdminKube{pods: []kubedial.PodPort{{Pod: "api-7f9c-b", Port: 9444}}, app: app}
	withAdminPlane(t, plane, kube)

	body := `{"orderId":"o-1"}`
	out, errOut, code := runAdminCmd(t, "call", "prod", adminTestProc, "--json", body, "--reason", "ISS-7", "--dry-run", "--json-out")
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	if got := strings.Join(kube.targets, ","); got != adminTestNS+"/api:forge-admin" {
		t.Errorf("ready pods of %s, want the workload's Service port forge-admin", got)
	}
	mint := plane.got("MintOperatorToken")
	if len(mint) != 1 || mint[0]["pod"] != "api-7f9c-b" || mint[0]["requestJson"] != body || mint[0]["dryRun"] != true {
		t.Fatalf("mint requests = %v (the token must be minted for the chosen pod)", mint)
	}
	calls := app.got()
	if len(calls) != 1 || calls[0].body != body || !calls[0].dryRun {
		t.Fatalf("the app's guard admitted %+v, want one dry-run call with the exact body", calls)
	}
	if len(plane.reports) != 1 || plane.reports[0]["pod"] != "api-7f9c-b" || plane.reports[0]["connectCode"] != nil {
		t.Errorf("reports = %v", plane.reports)
	}
	var doc adminCallDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !doc.OK || doc.Transport != "port-forward" || doc.Pod != "api-7f9c-b" || doc.Reported == nil || !*doc.Reported ||
		doc.Run.Status != adminStatusSucceeded || adminCompact(doc.Response) != `{"refundId":"r-1"}` {
		t.Errorf("doc = %s", out)
	}
	for _, tok := range plane.tokens {
		if strings.Contains(out, tok) || strings.Contains(errOut, tok) {
			t.Fatal("the operator token was printed")
		}
	}
}

func TestAdminCallPortForwardReportsTheAppsError(t *testing.T) {
	plane := newFakeAdminPlane(t)
	app := newFakeAdminApp(t, plane, "api-0")
	withAdminPlane(t, plane, &fakeAdminKube{pods: []kubedial.PodPort{{Pod: "api-0", Port: 9444}}, app: app})

	out, errOut, code := runAdminCmd(t, "call", "prod", "RefundOrder", "--json", `{"orderId":"never-paid"}`, "--reason", "x", "--json-out")
	if code != exitWrong {
		t.Fatalf("exit %d, want 1: %s", code, errOut)
	}
	if len(plane.reports) != 1 || plane.reports[0]["connectCode"] != "failed_precondition" || plane.reports[0]["errorMessage"] != "order o-1 was never paid" {
		t.Errorf("reports = %v", plane.reports)
	}
	var doc adminCallDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.OK || doc.Error == nil || doc.Error.Code != "failed_precondition" || doc.Run.Status != adminStatusFailed || doc.Response != nil {
		t.Errorf("doc = %s", out)
	}
}

func TestAdminCallPortForwardWithNoReadyPodMintsNothing(t *testing.T) {
	plane := newFakeAdminPlane(t)
	withAdminPlane(t, plane, &fakeAdminKube{podsErr: fmt.Errorf("kubedial: service %s/api port forge-admin: %w", adminTestNS, kubedial.ErrNoReadyEndpoint)})

	_, errOut, code := runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x")
	if code != exitUndetermined || !strings.Contains(errOut, "no pod to call") {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if len(plane.got("MintOperatorToken")) != 0 {
		t.Error("a token was minted (and a run audited) for a call forge could not deliver")
	}
}

func TestAdminCallPendingApproval(t *testing.T) {
	t.Run("hosted exits 4 with the run", func(t *testing.T) {
		plane := newFakeAdminPlane(t)
		plane.hosted, plane.approvals = true, 2
		withAdminPlane(t, plane, nil)
		_, errOut, code := runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x")
		if code != exitRefused || !strings.Contains(errOut, "waits for approval (0 of 2)") || !strings.Contains(errOut, "admin approve prod") {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		if key := plane.got("InvokeAdminAction")[0]["idempotencyKey"]; key == nil || !strings.HasPrefix(key.(string), "cli-") {
			t.Errorf("a run that needs approval carries a key, got %v", key)
		}
	})
	t.Run("hosted --wait follows it to its end", func(t *testing.T) {
		plane := newFakeAdminPlane(t)
		plane.hosted, plane.approvals, plane.approveOnRead = true, 1, true
		withAdminPlane(t, plane, nil)
		_, errOut, code := runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x", "--wait")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
	})
	t.Run("port-forward needs the key back, and --wait runs it once approved", func(t *testing.T) {
		plane := newFakeAdminPlane(t)
		plane.approvals = 1
		app := newFakeAdminApp(t, plane, "api-0")
		withAdminPlane(t, plane, &fakeAdminKube{pods: []kubedial.PodPort{{Pod: "api-0", Port: 9444}}, app: app})

		_, errOut, code := runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x", "--idempotency-key", "k-1")
		if code != exitRefused || !strings.Contains(errOut, "--idempotency-key k-1") {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		if len(app.got()) != 0 {
			t.Fatal("the app was called before approval")
		}
		plane.approveOnRead = true
		out, errOut, code := runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x", "--idempotency-key", "k-2", "--wait", "--json-out")
		if code != 0 {
			t.Fatalf("exit %d: %s\n%s", code, errOut, out)
		}
		mints := plane.got("MintOperatorToken")
		if len(mints) != 3 || mints[2]["idempotencyKey"] != "k-2" || mints[2]["requestJson"] != mints[1]["requestJson"] {
			t.Errorf("mints = %v: the approved run is minted again with the same key and body", mints)
		}
		if calls := app.got(); len(calls) != 1 || calls[0].idem != "k-2" {
			t.Errorf("app calls = %+v", calls)
		}
	})
}

func TestAdminCallRefusesLocally(t *testing.T) {
	for _, tc := range []struct {
		name string
		ci   bool
		args []string
		code int
		want string
	}{
		{name: "under CI", ci: true, args: []string{"RefundOrder", "--reason", "x"}, code: exitNeedsHuman, want: "a person's act"},
		{name: "no reason", args: []string{"RefundOrder"}, code: exitWrong, want: "needs a reason"},
		{name: "unknown action", args: []string{"Nope", "--reason", "x"}, code: exitWrong, want: "offers no admin action \"Nope\""},
		{name: "not invocable", args: []string{"DeleteOrder", "--reason", "x", "--confirm-env", "prod"}, code: exitWrong, want: "you hold none of its roles"},
		{name: "two bodies", args: []string{"RefundOrder", "--json", "{}", "--file", "x.json"}, code: exitWrong, want: "--json or --file"},
		{name: "not an object", args: []string{"RefundOrder", "--json", "[1]", "--reason", "x"}, code: exitWrong, want: "one JSON object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plane := newFakeAdminPlane(t)
			plane.hosted = true
			withAdminPlane(t, plane, nil)
			buildinfo.SetCI(tc.ci)
			_, errOut, code := runAdminCmd(t, append([]string{"call", "prod"}, tc.args...)...)
			if code != tc.code || !strings.Contains(errOut, tc.want) {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, errOut)
			}
			if len(plane.got("InvokeAdminAction")) != 0 {
				t.Error("a refused call reached InvokeAdminAction")
			}
		})
	}
}

func TestAdminOnAControlPlaneWithoutAdminActions(t *testing.T) {
	plane := newFakeAdminPlane(t)
	plane.unimplemented = true
	withAdminPlane(t, plane, nil)
	for _, args := range [][]string{{"list", "prod"}, {"runs", "prod"}, {"call", "prod", "RefundOrder", "--reason", "x"}} {
		_, errOut, code := runAdminCmd(t, args...)
		if code != exitUndetermined || !strings.Contains(errOut, "this control plane does not serve admin actions yet") {
			t.Errorf("%v: exit %d: %s", args, code, errOut)
		}
	}
	out, _, code := runAdminCmd(t, "list", "prod", "--json")
	var doc struct {
		OK    bool          `json:"ok"`
		Error adminErrorDoc `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != exitUndetermined || doc.OK || doc.Error.Code != "unimplemented" || doc.Error.ExitCode != exitUndetermined {
		t.Errorf("exit %d, doc %s (%v)", code, out, err)
	}
}

func TestAdminRunsAndDecisions(t *testing.T) {
	plane := newFakeAdminPlane(t)
	plane.hosted, plane.approvals = true, 1
	withAdminPlane(t, plane, nil)
	_, _, _ = runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "x")
	_, _, _ = runAdminCmd(t, "call", "prod", "RefundOrder", "--reason", "y")
	ids := []string{"00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"}

	out, errOut, code := runAdminCmd(t, "runs", "prod", "--status", "pending_approval,failed", "--action", "RefundOrder", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	req := plane.got("ListAdminActionRuns")[0]
	if req["procedure"] != adminTestProc || fmt.Sprint(req["statuses"]) != "[ADMIN_ACTION_RUN_STATUS_PENDING_APPROVAL ADMIN_ACTION_RUN_STATUS_FAILED]" {
		t.Errorf("runs request = %v", req)
	}
	var runs adminRunsDoc
	if err := json.Unmarshal([]byte(out), &runs); err != nil || len(runs.Runs) != 2 || runs.NextCursor != "c-2" || runs.Runs[0].Approval == nil {
		t.Fatalf("runs = %s (%v)", out, err)
	}
	if _, errOut, code := runAdminCmd(t, "runs", "prod", "--status", "done"); code != exitWrong || !strings.Contains(errOut, "pending_approval") {
		t.Errorf("a bad --status: exit %d: %s", code, errOut)
	}

	if _, errOut, code := runAdminCmd(t, "approve", "prod", ids[0]); code != exitWrong || !strings.Contains(errOut, "--reason") {
		t.Errorf("approve without a reason: exit %d: %s", code, errOut)
	}
	out, errOut, code = runAdminCmd(t, "approve", "prod", ids[0], "--reason", "checked the ticket")
	if code != 0 || !strings.Contains(out, "approved run "+ids[0]) || !strings.Contains(out, `"refundId": "r-9"`) {
		t.Fatalf("approve: exit %d\n%s\n%s", code, out, errOut)
	}
	d := plane.got("DecideAdminActionRun")[0]
	if d["decision"] != "ADMIN_ACTION_DECISION_KIND_APPROVE" || d["reason"] != "checked the ticket" {
		t.Errorf("decide = %v", d)
	}
	if _, errOut, code := runAdminCmd(t, "decline", "prod", ids[0], "--reason", "again"); code != exitWrong || !strings.Contains(errOut, "not waiting for approval") {
		t.Errorf("deciding a finished run: exit %d: %s", code, errOut)
	}
	out, _, code = runAdminCmd(t, "decline", "prod", ids[1], "--reason", "no ticket", "--json")
	var dec adminDecideDoc
	if err := json.Unmarshal([]byte(out), &dec); err != nil || code != 0 || dec.Decision != "decline" || dec.Run.Status != adminStatusDeclined {
		t.Errorf("decline: exit %d %s (%v)", code, out, err)
	}

	buildinfo.SetCI(true)
	if _, errOut, code := runAdminCmd(t, "approve", "prod", ids[0], "--reason", "ci"); code != exitNeedsHuman || !strings.Contains(errOut, "approving an admin action run is a person's act") {
		t.Errorf("approve under CI: exit %d: %s", code, errOut)
	}
}

func TestAdminCloudErrorExitCodes(t *testing.T) {
	for _, tc := range []struct {
		code, reason string
		status, want int
	}{
		{"permission_denied", "no_grant", 403, exitWrong},
		{"failed_precondition", "release_changed", 400, exitWrong},
		{"failed_precondition", "admin_actions_disabled", 400, exitWrong},
		{"failed_precondition", reasonAdminKeysUnavailable, 400, exitUndetermined},
		{"unavailable", reasonAdminNoReadyPod, 503, exitUndetermined},
		{"resource_exhausted", "rate_limited", 429, exitUndetermined},
		{"already_exists", "idempotency_key_reused", 409, exitWrong},
		{"unauthenticated", "", 401, exitUndetermined},
		{"invalid_argument", "request_invalid", 400, exitWrong},
	} {
		err := adminCloudError("prod", &cloud.Error{HTTPStatus: tc.status, Code: tc.code, Reason: tc.reason, Message: "refused"})
		var f adminFailure
		if !errors.As(err, &f) || f.ExitCode() != tc.want {
			t.Errorf("%s/%s: exit %v, want %d", tc.code, tc.reason, err, tc.want)
		}
		if doc := adminErrorOf(err); doc.Code != tc.code || doc.Reason != tc.reason || doc.ExitCode != tc.want {
			t.Errorf("%s/%s: error doc %+v", tc.code, tc.reason, doc)
		}
	}
	if err := adminCloudError("prod", errors.New("dial tcp: refused")); err.(adminFailure).ExitCode() != exitUndetermined {
		t.Errorf("an unreachable control plane: %v", err)
	}
}

func TestReadAdminBody(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "req.json")
	if err := os.WriteFile(path, []byte("{\"orderId\":\"o-1\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, jsonArg, file, stdin, want, err string
	}{
		{name: "default", want: "{}"},
		{name: "literal", jsonArg: ` {"a":1} `, want: `{"a":1}`},
		{name: "at-file", jsonArg: "@" + path, want: `{"orderId":"o-1"}`},
		{name: "file", file: path, want: `{"orderId":"o-1"}`},
		{name: "stdin", jsonArg: "-", stdin: `{"b":2}`, want: `{"b":2}`},
		{name: "invalid", jsonArg: `{"a":`, err: "one JSON object"},
		{name: "too big", jsonArg: `{"a":"` + strings.Repeat("x", adminMaxBodyBytes) + `"}`, err: "over"},
	} {
		got, err := readAdminBody(tc.jsonArg, tc.file, strings.NewReader(tc.stdin))
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
	}
}

func TestAdminPlacementOf(t *testing.T) {
	cluster := func(ctx, ns string) WorkloadEntity {
		return WorkloadEntity{Name: "api", Runtime: RuntimeEntity{Type: RuntimeCluster, Cluster: &ClusterRuntime{Cluster: ctx, Namespace: ns}}}
	}
	for _, tc := range []struct {
		name string
		e    *KCLEntities
		want adminPlacement
		err  string
	}{
		{name: "declared", e: &KCLEntities{Workloads: []WorkloadEntity{cluster("k3d-prod", "shop-prod")}}, want: adminPlacement{"k3d-prod", "shop-prod"}},
		{name: "convention namespace", e: &KCLEntities{Project: "shop", Workloads: []WorkloadEntity{cluster("k3d-prod", "")}}, want: adminPlacement{"k3d-prod", "shop-prod"}},
		{name: "missing", e: &KCLEntities{}, err: "does not declare"},
		{name: "hosted here", e: &KCLEntities{Workloads: []WorkloadEntity{{Name: "api", Runtime: RuntimeEntity{Type: RuntimeHosted}}}}, err: "runs hosted"},
		{name: "no context", e: &KCLEntities{Workloads: []WorkloadEntity{cluster("", "ns")}}, err: "no cluster"},
	} {
		got, err := adminPlacementOf(tc.e, "prod", "api")
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
	}
}
