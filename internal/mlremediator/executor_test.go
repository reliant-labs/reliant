package mlremediator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/reliant-labs/forge/pkg/mlremediate"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// stubCP is a control plane that records what the executor sent.
type stubCP struct {
	mu        sync.Mutex
	exchanges []exchangeRequest
	pulls     []pullRequest
	reports   []Report
	// reportReqs are the report requests, envelope and all.
	reportReqs []reportRequest
	auth       []string
	work       Work
	failNext   int
}

func (s *stubCP) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.failNext > 0 && !strings.HasSuffix(r.URL.Path, "ExchangeFederatedToken") {
			s.failNext--
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"unavailable","message":"down"}`))
			return
		}
		switch "/" + strings.TrimPrefix(r.URL.Path, "/") {
		case "/" + procExchange:
			var req exchangeRequest
			_ = json.Unmarshal(body, &req)
			s.exchanges = append(s.exchanges, req)
			// control-plane#4871 binds the exchange to an org: it refuses
			// one that names none.
			if req.OrgID == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"invalid_argument","message":"org_id is required"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "rlat_x", "expiresAt": time.Now().Add(15 * time.Minute), "orgId": "org-1"})
		case "/" + procPull:
			s.auth = append(s.auth, r.Header.Get("Authorization"))
			var req pullRequest
			_ = json.Unmarshal(body, &req)
			s.pulls = append(s.pulls, req)
			_ = json.NewEncoder(w).Encode(s.work)
		case "/" + procReport:
			s.auth = append(s.auth, r.Header.Get("Authorization"))
			var req reportRequest
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("report body: %v", err)
			}
			s.reports = append(s.reports, req.Reports...)
			s.reportReqs = append(s.reportReqs, req)
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(req.Reports)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func gpuNode(name string, bad bool) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"cloud.google.com/gke-nodepool": "gpu"}}}
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	if bad {
		n.Status.Conditions = append(n.Status.Conditions, corev1.NodeCondition{Type: "GPUProblem", Status: corev1.ConditionTrue, Reason: "Xid79"})
	}
	return n
}

func runPod(name, node string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "research", UID: typesUID("pod-" + name), Labels: map[string]string{
			mlremediate.LabelJobSetUID: "js-uid", mlremediate.LabelJobSetName: "train", mlremediate.LabelRestartAttempt: "0"}},
		Spec:   corev1.PodSpec{NodeName: node},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func newTestExecutor(t *testing.T, cp *stubCP, objs ...runtime.Object) (*Executor, *kubefake.Clientset) {
	t.Helper()
	dir := t.TempDir()
	tok := filepath.Join(dir, "token")
	if err := os.WriteFile(tok, []byte("sa-jwt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(cp.handler(t))
	t.Cleanup(srv.Close)
	reader := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithRuntimeObjects(objs...).Build()
	kube := kubefake.NewSimpleClientset()
	p := mlremediate.DefaultPolicy("k3d-x")
	e := &Executor{Policy: p, Version: "v1.2.3", Identity: "pod-a", Namespace: "forge-ml-remediation",
		Reader: reader, Kube: kube, Log: logr.Discard(),
		CP:  &Client{BaseURL: srv.URL, OrgID: "org-1", ClusterID: "gpu", TokenPath: tok, KeyPath: filepath.Join(dir, "absent")},
		Now: func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) }}
	if err := e.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e, kube
}

// In recommend a GPU fault becomes proposed reports with the planner's ids,
// one Event each, and nothing on the cluster changes.
func TestPlanOnce_RecommendProposesAndRecordsOnlyEvents(t *testing.T) {
	cp := &stubCP{}
	nodes := []runtime.Object{gpuNode("a", true), gpuNode("b", false), runPod("w-0", "a"), runPod("w-1", "a")}
	e, kube := newTestExecutor(t, cp, nodes...)
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	e.Flush(ctx)

	in, _ := e.Input(ctx)
	want := mlremediate.Plan(in)
	if len(cp.reports) != len(want.Actions) || len(want.Actions) != 3 {
		t.Fatalf("reports %d, plan %d (want 3: cordon, replace, resume)", len(cp.reports), len(want.Actions))
	}
	for i, r := range cp.reports {
		if r.Action.ID != want.Actions[i].ID || r.Transition != TransitionProposed || r.OccurrenceID != OccurrenceOnce {
			t.Errorf("report %d = %s %s %s, want %s proposed once", i, r.Action.ID, r.Transition, r.OccurrenceID, want.Actions[i].ID)
		}
	}
	if ProviderClusterServiceAccount != "FEDERATION_PROVIDER_KUBERNETES_SERVICE_ACCOUNT" {
		t.Errorf("provider = %s, want control-plane#4871's name", ProviderClusterServiceAccount)
	}
	if len(cp.exchanges) != 1 || cp.exchanges[0].Provider != ProviderClusterServiceAccount || cp.exchanges[0].IDToken != "sa-jwt" ||
		cp.exchanges[0].OrgID != "org-1" || cp.exchanges[0].ClusterID != "gpu" || len(cp.exchanges[0].Scopes) != 1 || cp.exchanges[0].Scopes[0] != "ml:remediate" {
		t.Errorf("exchange = %+v", cp.exchanges)
	}
	for _, a := range cp.auth {
		if a != "Bearer rlat_x" {
			t.Errorf("authorization %q", a)
		}
	}

	// Only Events were written: every action recorded used Create on events.
	for _, act := range kube.Actions() {
		if act.GetVerb() != "create" || act.GetResource().Resource != "events" {
			t.Errorf("recommend wrote %s %s", act.GetVerb(), act.GetResource().Resource)
		}
	}
	evs, _ := kube.CoreV1().Events("").List(ctx, metav1.ListOptions{})
	// cordon on the node; replace and resume on the node and the JobSet;
	// and each one's replayable copy on the Lease, in the executor's
	// namespace only.
	if len(evs.Items) != 8 {
		t.Errorf("events = %d, want 8", len(evs.Items))
	}
	for _, ev := range evs.Items {
		replayable := ev.Annotations[AnnotationReport] != ""
		if replayable != (ev.Namespace == "forge-ml-remediation") || replayable != (ev.InvolvedObject.Kind == "Lease") {
			t.Errorf("event %s/%s on %s: replayable=%v, want the replayable copy only on the Lease in the executor's namespace",
				ev.Namespace, ev.Name, ev.InvolvedObject.Kind, replayable)
		}
	}

	// A second plan of the same situation reports nothing new.
	cp.reports = nil
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	e.Flush(ctx)
	if len(cp.reports) != 0 {
		t.Errorf("replanning re-reported %d", len(cp.reports))
	}
}

// A restarted executor replays its Events with the original occurrence ids
// and reports them again (the server dedupes), without emitting new ones.
func TestReplay_ReusesOccurrenceIDs(t *testing.T) {
	cp := &stubCP{}
	e, kube := newTestExecutor(t, cp, gpuNode("a", true), gpuNode("b", false), runPod("w-0", "a"))
	ctx := context.Background()
	failed := Report{Action: mlremediate.Action{ID: "act-1", Do: "replace", Subject: mlremediate.Subject{Kind: "Node", Name: "a"}},
		Transition: TransitionFailed, OccurrenceID: "8c1e0f3e-occ", Reason: "stale", At: e.now()}
	e.Emit(ctx, failed)

	e2 := &Executor{Policy: e.Policy, Namespace: e.Namespace, Reader: e.Reader, Kube: kube, CP: e.CP, Log: logr.Discard(), Now: e.Now}
	if err := e2.Init(ctx); err != nil {
		t.Fatal(err)
	}
	rs, err := e2.recorder.Replay(ctx)
	if err != nil || len(rs) != 1 || rs[0].Key() != failed.Key() {
		t.Fatalf("replay = %+v, %v", rs, err)
	}
	// Start's replay path: queued once, then flushed.
	runCtx, cancel := context.WithCancel(ctx)
	e2.Debounce = time.Millisecond
	e2.CP = &Client{} // offline: Start must not block on the network
	done := make(chan struct{})
	go func() { _ = e2.Start(runCtx); close(done) }()
	testkit.Eventually(t, "the replayed report queued", func() bool { return e2.Queued() > 0 })
	cancel()
	<-done
	found := false
	for _, r := range e2.History() {
		if r.Key() == failed.Key() {
			found = true
		}
	}
	if !found {
		t.Fatal("the replayed report is not in the history")
	}
	e2.CP = e.CP
	e2.Flush(ctx)
	got := 0
	for _, r := range cp.reports {
		if r.Key() == failed.Key() {
			got++
		}
	}
	if got != 1 {
		t.Errorf("replayed report sent %d times, want 1", got)
	}
}

// Events outside the executor's namespace are writable by tenants (an
// identity that may create Events in its workload namespace, or in
// "default" where Node Events land), so replay ignores them however
// faithfully they copy the executor's source and annotations: a forged
// applied report would otherwise be forwarded under the executor's
// credential and counted in its budget history.
func TestReplay_IgnoresForgedEventsOutsideItsNamespace(t *testing.T) {
	ctx := context.Background()
	kube := kubefake.NewSimpleClientset()
	rec := Recorder{Kube: kube, Namespace: "forge-ml-remediation"}
	genuine := Report{Action: mlremediate.Action{ID: "act-genuine", Do: "cordon_node", Subject: mlremediate.Subject{Kind: "Node", Name: "a"}},
		Transition: TransitionProposed, OccurrenceID: OccurrenceOnce, At: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	if err := rec.Record(ctx, genuine); err != nil {
		t.Fatal(err)
	}
	forge := func(ns, name string, involved corev1.ObjectReference) {
		t.Helper()
		forged := genuine
		forged.Action.ID, forged.Transition = "act-forged-"+name, TransitionApplied
		body, _ := json.Marshal(forged)
		ev := &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Annotations: map[string]string{
				AnnotationReport: string(body), AnnotationTransition: TransitionApplied, AnnotationOccurrence: "occ"}},
			InvolvedObject: involved, Reason: EventReason, Source: corev1.EventSource{Component: EventSource},
			ReportingController: "forge.dev/" + EventSource, ReportingInstance: EventSource,
		}
		if _, err := kube.CoreV1().Events(ns).Create(ctx, ev, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	lease := corev1.ObjectReference{Kind: "Lease", Name: LeaseName, Namespace: "forge-ml-remediation", APIVersion: "coordination.k8s.io/v1"}
	forge("research", "workload-ns", corev1.ObjectReference{Kind: "JobSet", Name: "train", Namespace: "research"})
	forge("research", "workload-ns-claims-lease", lease)
	forge("default", "default-ns", corev1.ObjectReference{Kind: "Node", Name: "a"})
	forge("default", "default-ns-claims-lease", lease)
	// Even in the executor's namespace, only an Event on its Lease is a
	// replayable copy.
	forge("forge-ml-remediation", "own-ns-not-lease", corev1.ObjectReference{Kind: "Pod", Name: "x", Namespace: "forge-ml-remediation"})

	rs, err := rec.Replay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].Key() != genuine.Key() {
		t.Fatalf("replay = %+v, want only the genuine report", rs)
	}
	for _, act := range kube.Actions() {
		if act.GetVerb() == "list" && act.GetNamespace() != "forge-ml-remediation" {
			t.Errorf("replay listed events in namespace %q, want only the executor's", act.GetNamespace())
		}
	}
}

// Without its namespace the recorder neither writes a replayable copy nor
// replays: an empty namespace would list every namespace's Events.
func TestRecorder_RefusesAnEmptyNamespace(t *testing.T) {
	ctx := context.Background()
	kube := kubefake.NewSimpleClientset()
	rec := Recorder{Kube: kube}
	r := Report{Action: mlremediate.Action{ID: "act-1", Do: "cordon_node", Subject: mlremediate.Subject{Kind: "Node", Name: "a"}},
		Transition: TransitionProposed, OccurrenceID: OccurrenceOnce}
	if err := rec.Record(ctx, r); !errors.Is(err, errNoNamespace) {
		t.Errorf("Record without a namespace = %v, want errNoNamespace", err)
	}
	if _, err := rec.Replay(ctx); !errors.Is(err, errNoNamespace) {
		t.Errorf("Replay without a namespace = %v, want errNoNamespace", err)
	}
	if n := len(kube.Actions()); n != 0 {
		t.Errorf("the recorder called the API %d times without a namespace", n)
	}
}

// A control plane configured without the org fails before the exchange
// with an error naming the fix; it sends nothing the server would refuse.
func TestClient_RefusesTheExchangeWithoutAnOrg(t *testing.T) {
	cp := &stubCP{}
	srv := httptest.NewServer(cp.handler(t))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tok, []byte("sa-jwt"), 0o600)
	c := &Client{BaseURL: srv.URL, OrgID: "  ", ClusterID: "gpu", TokenPath: tok}
	_, err := c.Pull(context.Background(), "", ExecutorInfo{})
	if !errors.Is(err, ErrNoOrg) || !strings.Contains(err.Error(), "org_id") {
		t.Fatalf("pull without an org = %v, want ErrNoOrg naming org_id", err)
	}
	if len(cp.exchanges) != 0 || len(cp.pulls) != 0 {
		t.Errorf("sent %d exchanges and %d pulls without an org", len(cp.exchanges), len(cp.pulls))
	}
}

func TestBuffer_BoundedAndDeduped(t *testing.T) {
	b := Buffer{Max: 2}
	mk := func(id string) Report {
		return Report{Action: mlremediate.Action{ID: id}, Transition: TransitionProposed, OccurrenceID: OccurrenceOnce}
	}
	b.Add(mk("a"))
	b.Add(mk("a"))
	b.Add(mk("b"))
	b.Add(mk("c"))
	if b.Len() != 2 || b.Dropped() != 1 {
		t.Fatalf("len %d dropped %d", b.Len(), b.Dropped())
	}
	got := b.Peek(10)
	if got[0].Action.ID != "b" || got[1].Action.ID != "c" {
		t.Errorf("kept %v", got)
	}
	b.Ack(got[:1])
	if b.Len() != 1 || b.Peek(1)[0].Action.ID != "c" {
		t.Errorf("after ack: %v", b.Peek(5))
	}
}

// A failed send keeps the reports for the next flush.
func TestFlush_KeepsReportsOnFailure(t *testing.T) {
	cp := &stubCP{failNext: 1}
	e, _ := newTestExecutor(t, cp, gpuNode("a", true), gpuNode("b", false))
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	e.Flush(ctx)
	if e.Queued() != 1 || len(cp.reports) != 0 {
		t.Fatalf("queued %d sent %d after a failure", e.Queued(), len(cp.reports))
	}
	e.Flush(ctx)
	if e.Queued() != 0 || len(cp.reports) != 1 {
		t.Fatalf("queued %d sent %d after recovery", e.Queued(), len(cp.reports))
	}
}

// The delivered key, when mounted, is used instead of the exchange (R3 b).
func TestClient_KeyFallback(t *testing.T) {
	cp := &stubCP{}
	srv := httptest.NewServer(cp.handler(t))
	defer srv.Close()
	key := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(key, []byte("rlat_key"), 0o600)
	c := &Client{BaseURL: srv.URL, ClusterID: "gpu", TokenPath: "/nonexistent", KeyPath: key}
	if _, err := c.Pull(context.Background(), "", ExecutorInfo{}); err != nil {
		t.Fatal(err)
	}
	if len(cp.exchanges) != 0 || cp.auth[0] != "Bearer rlat_key" {
		t.Errorf("exchanges %d auth %v", len(cp.exchanges), cp.auth)
	}
}

// Key-only (credential = "key"): before the first delivery a call fails with
// ErrNoKey and never exchanges the ServiceAccount token; once the key lands
// it is used, and a renewal is read on the next call.
func TestClient_KeyOnly(t *testing.T) {
	cp := &stubCP{}
	srv := httptest.NewServer(cp.handler(t))
	defer srv.Close()
	dir := t.TempDir()
	sa, key := filepath.Join(dir, "sa"), filepath.Join(dir, "key")
	_ = os.WriteFile(sa, []byte("sa-token"), 0o600)
	c := &Client{BaseURL: srv.URL, ClusterID: "gpu", TokenPath: sa, KeyPath: key, KeyOnly: true}
	if _, err := c.Pull(context.Background(), "", ExecutorInfo{}); !errors.Is(err, ErrNoKey) {
		t.Fatalf("pull before delivery = %v, want ErrNoKey", err)
	}
	if len(cp.exchanges) != 0 || len(cp.auth) != 0 {
		t.Fatalf("key-only exchanged (%d) or called (%v) before delivery", len(cp.exchanges), cp.auth)
	}
	_ = os.WriteFile(key, []byte("rlat_key_1\n"), 0o600)
	if _, err := c.Pull(context.Background(), "", ExecutorInfo{}); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(key, []byte("rlat_key_2"), 0o600)
	if _, err := c.Pull(context.Background(), "", ExecutorInfo{}); err != nil {
		t.Fatal(err)
	}
	if len(cp.exchanges) != 0 || len(cp.auth) != 2 || cp.auth[0] != "Bearer rlat_key_1" || cp.auth[1] != "Bearer rlat_key_2" {
		t.Errorf("exchanges %d auth %v", len(cp.exchanges), cp.auth)
	}
}

// Pull and Report name both clusters: the connected cluster the token is
// bound to (clusterId) and the policy's cluster, its kube context
// (policyCluster), which the control plane keys signals and actions by. An
// executor with no policy cluster sends no policyCluster key at all.
func TestClient_SendsThePolicyCluster(t *testing.T) {
	cp := &stubCP{}
	srv := httptest.NewServer(cp.handler(t))
	defer srv.Close()
	key := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(key, []byte("rlat_key"), 0o600)
	c := &Client{BaseURL: srv.URL, ClusterID: "gpu-east", PolicyCluster: "gke_acme_h100", TokenPath: "/nonexistent", KeyPath: key}
	if _, err := c.Pull(context.Background(), "", ExecutorInfo{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Report(context.Background(), "d", "act", []Report{{Transition: TransitionProposed}}); err != nil {
		t.Fatal(err)
	}
	if p := cp.pulls[0]; p.ClusterID != "gpu-east" || p.PolicyCluster != "gke_acme_h100" {
		t.Errorf("pull = %+v", p)
	}
	if r := cp.reportReqs[0]; r.ClusterID != "gpu-east" || r.PolicyCluster != "gke_acme_h100" {
		t.Errorf("report = %+v", r)
	}
	raw, _ := json.Marshal(pullRequest{ClusterID: "gpu-east"})
	if strings.Contains(string(raw), "policyCluster") {
		t.Errorf("an executor with no policy cluster sends one: %s", raw)
	}
}

func TestClient_PullCarriesTheSelfCheck(t *testing.T) {
	cp := &stubCP{work: Work{Cursor: "c1", Signals: []Signal{{FindingID: "f", RuleID: "xid-drain-node", Node: "a"}}}}
	e, _ := newTestExecutor(t, cp)
	w, err := e.CP.Pull(context.Background(), "c0", ExecutorInfo{Version: "v1", PolicyDigest: "d", Mode: "recommend", Leader: "pod-a",
		Permissions: []string{"list nodes"}})
	if err != nil || w.Cursor != "c1" || len(w.Signals) != 1 {
		t.Fatalf("pull = %+v, %v", w, err)
	}
	p := cp.pulls[0]
	if p.Cursor != "c0" || p.ClusterID != "gpu" || p.Executor.Leader != "pod-a" || p.Executor.Permissions[0] != "list nodes" {
		t.Errorf("pull request = %+v", p)
	}
	raw, _ := json.Marshal(p)
	for _, k := range []string{`"clusterId"`, `"policyDigest"`, `"rbac"`, `"leader"`} {
		if !strings.Contains(string(raw), k) {
			t.Errorf("wire lacks %s: %s", k, raw)
		}
	}
}

// Pulled signals become findings, and a stale one (older than
// signal_max_age) triggers nothing.
func TestInput_SignalsBecomeFindings(t *testing.T) {
	cp := &stubCP{}
	e, _ := newTestExecutor(t, cp, gpuNode("a", false), gpuNode("b", false))
	now := e.now()
	e.signals = []Signal{{FindingID: "fresh", RuleID: "xid-drain-node", Node: "a", ObservedAt: now.Add(-time.Minute)},
		{FindingID: "stale", RuleID: "xid-drain-node", Node: "b", ObservedAt: now.Add(-time.Hour)}}
	in, err := e.Input(context.Background())
	if err != nil || len(in.Findings) != 2 {
		t.Fatalf("findings %v %v", in.Findings, err)
	}
	res := mlremediate.Plan(in)
	if len(res.Actions) != 1 || res.Actions[0].Subject.Name != "a" {
		t.Errorf("actions = %+v, want one cordon of a", res.Actions)
	}
}

func TestFormatRules(t *testing.T) {
	got := FormatRules([]authorizationv1.ResourceRule{
		{Verbs: []string{"list", "watch"}, APIGroups: []string{""}, Resources: []string{"nodes"}},
		{Verbs: []string{"get"}, APIGroups: []string{"coordination.k8s.io"}, Resources: []string{"leases"}, ResourceNames: []string{"forge-ml-remediator"}},
	}, "ns")
	want := []string{"get leases.coordination.k8s.io:forge-ml-remediator -n ns", "list nodes -n ns", "watch nodes -n ns"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("FormatRules = %v, want %v", got, want)
	}
}

func TestLoadPolicy(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "p.json")
	b, _ := json.Marshal(mlremediate.DefaultPolicy("ctx"))
	_ = os.WriteFile(good, b, 0o600)
	if p, err := LoadPolicy(good); err != nil || p.Cluster != "ctx" {
		t.Fatalf("LoadPolicy = %+v, %v", p, err)
	}
	// Compound durations, as KCL renders them (kcl/tests/positive_ml_remediation.k
	// declares signal_max_age = "1h30m"), load: a valid declaration never
	// renders an executor that exits at startup.
	compound := mlremediate.DefaultPolicy("ctx")
	compound.SignalMaxAge = "1h30m"
	compound.Rules[1].After = "1m30s"
	compoundPath := filepath.Join(dir, "compound.json")
	b, _ = json.Marshal(compound)
	_ = os.WriteFile(compoundPath, b, 0o600)
	if p, err := LoadPolicy(compoundPath); err != nil || p.SignalMaxAge != "1h30m" || p.Rules[1].After != "1m30s" {
		t.Fatalf("LoadPolicy(compound durations) = %+v, %v", p, err)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"schema":"nope"}`), 0o600)
	if _, err := LoadPolicy(bad); err == nil {
		t.Error("an invalid policy loaded")
	}
}

// An act policy the executor cannot carry out (no namespaces, no rules) is
// refused here, where it is loaded, while Policy.Validate keeps accepting it.
func TestLoadPolicy_ActNeedsNamespacesAndRules(t *testing.T) {
	dir := t.TempDir()
	load := func(mut func(*mlremediate.Policy)) error {
		p := mlremediate.DefaultPolicy("ctx")
		p.Mode, p.Namespaces = mlremediate.ModeAct, []string{"research"}
		mut(&p)
		if err := p.Validate(); err != nil {
			t.Fatalf("Policy.Validate refused %+v: %v", p, err)
		}
		f := filepath.Join(dir, "p.json")
		b, _ := json.Marshal(p)
		_ = os.WriteFile(f, b, 0o600)
		_, err := LoadPolicy(f)
		return err
	}
	if err := load(func(*mlremediate.Policy) {}); err != nil {
		t.Errorf("act with namespaces and rules: %v", err)
	}
	if err := load(func(p *mlremediate.Policy) { p.Namespaces = []string{} }); err == nil || !strings.Contains(err.Error(), "needs namespaces") {
		t.Errorf("act without namespaces: %v", err)
	}
	if err := load(func(p *mlremediate.Policy) { p.Rules = []mlremediate.Rule{} }); err == nil || !strings.Contains(err.Error(), "no rules") {
		t.Errorf("act without rules: %v", err)
	}
}

// A rule's `after` elapses by the clock alone: with no control plane and no
// cluster change after the fault, the executor still replans once the
// deadline passes and proposes.
func TestStart_ReplansOnAQuietClusterOnceAfterElapses(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	bad := gpuNode("a", true)
	bad.Status.Conditions[1].LastTransitionTime = metav1.NewTime(t0)
	e, _ := newTestExecutor(t, &stubCP{}, bad, gpuNode("b", false), runPod("w-0", "a"))
	e.Policy.Rules[0].After = "5m"
	// reads counts the clock's reads: the first is Start's own first plan.
	var now, reads atomic.Int64
	now.Store(t0.Add(time.Minute).UnixNano())
	e.Now = func() time.Time { reads.Add(1); return time.Unix(0, now.Load()).UTC() }
	e.CP = &Client{} // offline: the pull loop ends at once
	e.Debounce, e.Replan = time.Millisecond, 5*time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.Start(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	planned := func() bool {
		for _, r := range e.History() {
			if r.Transition == TransitionProposed {
				return true
			}
		}
		return false
	}
	// Start's first plan reads the clock at minute 1, before the deadline:
	// nothing proposed.
	testkit.Eventually(t, "Start's first plan", func() bool { return reads.Load() > 0 })
	if planned() {
		t.Fatal("proposed before the rule's after elapsed")
	}
	// Minute 6: no Kubernetes event and no pull follow; only the Replan
	// tick plans again.
	now.Store(t0.Add(6 * time.Minute).UnixNano())
	testkit.Eventually(t, "a proposal once after elapsed", planned)
}
