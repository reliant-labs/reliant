package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

type lifecycleCall struct {
	proc string
	req  map[string]any
}

type fakeLifecycleCaller struct {
	calls   []lifecycleCall
	replies map[string]string // by short procedure name
	errs    map[string]error
	// statuses answers GetStatus in order; the last repeats.
	statuses []string
}

func (f *fakeLifecycleCaller) Call(_ context.Context, proc string, req, out any) error {
	m, _ := req.(map[string]any)
	f.calls = append(f.calls, lifecycleCall{proc, m})
	short := proc[strings.LastIndex(proc, "/")+1:]
	if err := f.errs[short]; err != nil {
		return err
	}
	reply := f.replies[short]
	if short == "GetStatus" && len(f.statuses) > 0 {
		reply = f.statuses[0]
		if len(f.statuses) > 1 {
			f.statuses = f.statuses[1:]
		}
	}
	if reply == "" {
		reply = "{}"
	}
	return jsonUnmarshalString(reply, out)
}

const twoDeployments = `{"deployments":[
 {"id":"dep_api","name":"api","tier":"DEPLOY_TIER_BACKEND","runState":"DEPLOY_RUN_STATE_SUSPENDED","observed":{"state":"DEPLOY_OBSERVED_STATE_READY"}},
 {"id":"dep_web","name":"web","tier":"DEPLOY_TIER_STATIC","runState":"DEPLOY_RUN_STATE_SUSPENDED","observed":{"state":"DEPLOY_OBSERVED_STATE_READY"}}]}`

func TestRunLifecycle_StopWholeEnvCallsSetEnvironmentRunState(t *testing.T) {
	f := &fakeLifecycleCaller{replies: map[string]string{"SetEnvironmentRunState": twoDeployments}}
	var out bytes.Buffer
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateSuspended, lifecycleOptions{Env: "prod"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0].proc != procSetEnvironmentRunState {
		t.Fatalf("calls = %+v", f.calls)
	}
	if f.calls[0].req["environmentId"] != "env_1" || f.calls[0].req["runState"] != "DEPLOY_RUN_STATE_SUSPENDED" {
		t.Errorf("body = %v", f.calls[0].req)
	}
	for _, want := range []string{"api", "web", "suspended"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

// A stop that suspends a database says what starting it will delete. One that
// suspends none, and a start, say nothing.
func TestRunLifecycle_StopSaysWhatADatabaseLoses(t *testing.T) {
	const withDatabase = `{"deployments":[
 {"id":"dep_api","name":"api","tier":"DEPLOY_TIER_BACKEND"},
 {"id":"dep_db","name":"shop","tier":"DEPLOY_TIER_DATABASE"}]}`
	for name, tc := range map[string]struct {
		reply, runState string
		want            bool
	}{
		"stop with a database":    {withDatabase, runStateSuspended, true},
		"stop without a database": {twoDeployments, runStateSuspended, false},
		"start with a database":   {withDatabase, runStateRunning, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeLifecycleCaller{replies: map[string]string{"SetEnvironmentRunState": tc.reply}}
			var out bytes.Buffer
			if err := runLifecycleRunState(context.Background(), f, "env_1", tc.runState, lifecycleOptions{Env: "prod"}, &out); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(out.String(), "note: the data of shop is kept"); got != tc.want {
				t.Errorf("note printed = %v, want %v:\n%s", got, tc.want, out.String())
			}
		})
	}
}

func TestRunLifecycle_StartTargetResolvesNameToDeploymentID(t *testing.T) {
	f := &fakeLifecycleCaller{replies: map[string]string{
		"ListDeployments": twoDeployments,
		"Scale":           `{"deployment":{"id":"dep_web","name":"web","runState":"DEPLOY_RUN_STATE_RUNNING"}}`,
	}}
	var out bytes.Buffer
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateRunning, lifecycleOptions{Env: "prod", Target: "web"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || f.calls[0].proc != procListDeployments || f.calls[1].proc != procScale {
		t.Fatalf("calls = %+v", f.calls)
	}
	if f.calls[1].req["deploymentId"] != "dep_web" || f.calls[1].req["runState"] != "DEPLOY_RUN_STATE_RUNNING" {
		t.Errorf("scale body = %v", f.calls[1].req)
	}
}

func TestRunLifecycle_UnknownTargetListsDeployments(t *testing.T) {
	f := &fakeLifecycleCaller{replies: map[string]string{"ListDeployments": twoDeployments}}
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateRunning, lifecycleOptions{Env: "prod", Target: "nope"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "api, web") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunLifecycle_BillingRefusalOnStartIsARunbook(t *testing.T) {
	refusal := &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: "billing_not_entitled", Message: "your plan does not include running 3 workloads"}
	f := &fakeLifecycleCaller{errs: map[string]error{"SetEnvironmentRunState": refusal}}
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateRunning, lifecycleOptions{Env: "prod"}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("expected refusal")
	}
	for _, want := range []string{"your plan does not include running 3 workloads", "billing_not_entitled", "fix:", "Nothing was started"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q:\n%v", want, err)
		}
	}
}

func TestRunLifecycle_WaitPollsUntilObservedMatches(t *testing.T) {
	progressing := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_PROGRESSING"}}}]}`
	suspended := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_SUSPENDED"}}}]}`
	f := &fakeLifecycleCaller{
		replies:  map[string]string{"SetEnvironmentRunState": twoDeployments},
		statuses: []string{progressing, suspended},
	}
	var out bytes.Buffer
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateSuspended,
		lifecycleOptions{Env: "prod", Wait: true, Timeout: time.Minute, Interval: time.Millisecond}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "api=progressing") || !strings.Contains(out.String(), "every deployment is suspended") {
		t.Errorf("progress not printed:\n%s", out.String())
	}
}

// The operator suspends a workload by holding it at phase Pending with
// Suspended=True, and the control plane reports that as observed PENDING plus
// a suspend reason, never SUSPENDED (bug report cf768c43: every
// `env stop --wait` timed out on an env the platform had suspended). The
// reason is the suspension.
func TestRunLifecycle_WaitReadsASuspendReasonAsSuspended(t *testing.T) {
	stopping := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_READY"}}}]}`
	held := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_PENDING","suspendReason":"DEPLOY_SUSPEND_REASON_OWNER"}}}]}`
	f := &fakeLifecycleCaller{
		replies:  map[string]string{"SetEnvironmentRunState": twoDeployments},
		statuses: []string{stopping, held},
	}
	var out bytes.Buffer
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateSuspended,
		lifecycleOptions{Env: "prod", Wait: true, Timeout: time.Minute, Interval: time.Millisecond}, &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "api=suspended") || !strings.Contains(out.String(), "every deployment is suspended") {
		t.Errorf("progress:\n%s", out.String())
	}
	// A pending deployment with no reason is still converging, not suspended.
	pending := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_PENDING","suspendReason":"DEPLOY_SUSPEND_REASON_UNSPECIFIED"}}}]}`
	f = &fakeLifecycleCaller{replies: map[string]string{"SetEnvironmentRunState": twoDeployments}, statuses: []string{pending}}
	err = runLifecycleRunState(context.Background(), f, "env_1", runStateSuspended,
		lifecycleOptions{Env: "prod", Wait: true, Timeout: 20 * time.Millisecond, Interval: 5 * time.Millisecond}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("pending with no suspend reason must keep waiting: %v", err)
	}
	// A stale suspend reason beside any state but PENDING is a workload still
	// running or failing, not a confirmed stop: keep waiting.
	for _, state := range []string{"READY", "PROGRESSING", "DEGRADED", "FAILED"} {
		stale := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_` + state + `","suspendReason":"DEPLOY_SUSPEND_REASON_OWNER"}}}]}`
		f = &fakeLifecycleCaller{replies: map[string]string{"SetEnvironmentRunState": twoDeployments}, statuses: []string{stale}}
		err = runLifecycleRunState(context.Background(), f, "env_1", runStateSuspended,
			lifecycleOptions{Env: "prod", Wait: true, Timeout: 20 * time.Millisecond, Interval: 5 * time.Millisecond}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Errorf("%s with a stale suspend reason must keep waiting: %v", state, err)
		}
	}
}

func TestRunLifecycle_WaitTimesOutNonZero(t *testing.T) {
	stuck := `{"deployments":[{"deployment":{"name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_PROGRESSING"}}}]}`
	f := &fakeLifecycleCaller{replies: map[string]string{"SetEnvironmentRunState": twoDeployments}, statuses: []string{stuck}}
	err := runLifecycleRunState(context.Background(), f, "env_1", runStateSuspended,
		lifecycleOptions{Env: "prod", Wait: true, Timeout: 20 * time.Millisecond, Interval: 5 * time.Millisecond}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
}

// The default delete destroys the data and says so; it never asks the control
// plane to keep it.
func TestRunEnvDelete_CallsDeleteEnvironmentForce(t *testing.T) {
	f := &fakeLifecycleCaller{replies: map[string]string{"ListDeployments": twoDeployments}}
	var out bytes.Buffer
	if err := runEnvDelete(context.Background(), f, "env_1", "preview", envDeleteOptions{Yes: true}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	last := f.calls[len(f.calls)-1]
	if last.proc != procDeleteEnvironment || last.req["environmentId"] != "env_1" || last.req["force"] != true {
		t.Errorf("delete call = %+v", last)
	}
	if _, asked := last.req["keepData"]; asked {
		t.Errorf("a default delete asked to keep the data: %+v", last.req)
	}
	for _, want := range []string{"AND its managed databases' data", "IRREVERSIBLE", "--keep-data", "release images"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("delete summary is missing %q:\n%s", want, out.String())
		}
	}
}

// --keep-data asks the control plane to retain the databases and says what
// that costs.
func TestRunEnvDelete_KeepDataRetainsTheDatabases(t *testing.T) {
	f := &fakeLifecycleCaller{replies: map[string]string{"ListDeployments": twoDeployments}}
	var out bytes.Buffer
	if err := runEnvDelete(context.Background(), f, "env_1", "preview", envDeleteOptions{Yes: true, KeepData: true}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	last := f.calls[len(f.calls)-1]
	if last.proc != procDeleteEnvironment || last.req["keepData"] != true {
		t.Errorf("delete call = %+v, want keepData=true", last)
	}
	for _, want := range []string{"Kept (--keep-data)", "billed as storage", "NOT reattached"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("--keep-data summary is missing %q:\n%s", want, out.String())
		}
	}
}

func TestRunEnvDelete_TypedNameMustMatch(t *testing.T) {
	f := &fakeLifecycleCaller{replies: map[string]string{"ListDeployments": twoDeployments}}
	err := runEnvDelete(context.Background(), f, "env_1", "preview", envDeleteOptions{}, strings.NewReader("prod\n"), &bytes.Buffer{})
	if err == nil {
		t.Fatal("a wrong typed name must abort")
	}
	for _, c := range f.calls {
		if c.proc == procDeleteEnvironment {
			t.Fatal("DeleteEnvironment was called despite a mismatched confirmation")
		}
	}
	f = &fakeLifecycleCaller{replies: map[string]string{"ListDeployments": twoDeployments}}
	if err := runEnvDelete(context.Background(), f, "env_1", "preview", envDeleteOptions{}, strings.NewReader("preview\n"), &bytes.Buffer{}); err != nil {
		t.Fatalf("matching name should proceed: %v", err)
	}
}

func TestEnvDelete_NonInteractiveWithoutYesFailsFastBeforeAnyNetwork(t *testing.T) {
	oldResolve, oldInteractive := resolveLifecycleTarget, lifecycleInteractive
	t.Cleanup(func() { resolveLifecycleTarget, lifecycleInteractive = oldResolve, oldInteractive })
	resolved := false
	resolveLifecycleTarget = func(context.Context, string, string, string, string) (lifecycleTarget, error) {
		resolved = true
		return lifecycleTarget{}, errors.New("must not be reached")
	}
	lifecycleInteractive = func() bool { return false }

	cmd := newEnvDeleteCmd()
	cmd.SetArgs([]string{"preview"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err = %v, want a --yes refusal", err)
	}
	if resolved {
		t.Error("the refusal must happen before resolving the control plane")
	}
}

func TestRequireHostedEnv_RefusesLocalAndPointsAtDown(t *testing.T) {
	for _, parts := range []placementSummary{{}, {Cluster: true}} {
		err := requireHostedEnv("dev", "delete", parts)
		if err == nil || !strings.Contains(err.Error(), "forge env down dev") {
			t.Errorf("parts %+v: err = %v", parts, err)
		}
	}
	if err := requireHostedEnv("prod", "stop", placementSummary{Hosted: true}); err != nil {
		t.Errorf("hosted env refused: %v", err)
	}
}

// A MIXED env (hosted parts beside cluster parts) is a hosted env for
// stop/start, which act on the hosted parts only, and is refused for delete,
// which would drop the ledger of the cluster parts it never tears down.
func TestRequireHostedEnv_MixedEnv(t *testing.T) {
	mixed := placementSummary{Hosted: true, Cluster: true}
	for _, verb := range []string{"stop", "start"} {
		if err := requireHostedEnv("prod", verb, mixed); err != nil {
			t.Errorf("%s on a mixed env refused: %v", verb, err)
		}
	}
	err := requireHostedEnv("prod", "delete", mixed)
	if err == nil || !strings.Contains(err.Error(), "clusters you operate") {
		t.Fatalf("delete on a mixed env: err = %v, want the cluster-parts refusal", err)
	}
}

func TestEnvDownHelpSaysItNeverTouchesHosted(t *testing.T) {
	long := newEnvDownCmd().Long
	for _, want := range []string{"never touches a HOSTED environment", "forge env stop", "forge env delete"} {
		if !strings.Contains(long, want) {
			t.Errorf("env down --help missing %q", want)
		}
	}
}

// Wire check against the real client: the body forge sends is proto3 JSON.
func TestLifecycle_RealClientSendsProto3JSON(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b := new(bytes.Buffer)
		_, _ = b.ReadFrom(r.Body)
		gotBody = b.String()
		_, _ = w.Write([]byte(`{"deployments":[]}`))
	}))
	t.Cleanup(srv.Close)
	ep, _ := cloud.ResolveEndpoint("prod", &cloud.Declaration{Endpoint: srv.URL})
	c := cloud.NewClient(ep, cloud.Credential{Token: "t"})
	if err := runLifecycleRunState(context.Background(), c, "env_9", runStateSuspended, lifecycleOptions{Env: "prod"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(gotPath, "DeployService/SetEnvironmentRunState") || !strings.Contains(gotBody, `"environmentId":"env_9"`) || !strings.Contains(gotBody, `"runState":"DEPLOY_RUN_STATE_SUSPENDED"`) {
		t.Errorf("path=%s body=%s", gotPath, gotBody)
	}
}

func jsonUnmarshalString(s string, out any) error { return json.Unmarshal([]byte(s), out) }

// undeclaredDeleteProject is a project whose hosted env prod-web is no longer
// declared (no deploy/kcl/prod-web/), bound to the control planes named.
func undeclaredDeleteProject(t *testing.T, bound ...string) {
	t.Helper()
	isolatedCredentials(t)
	t.Setenv("FORGE_CREDENTIAL_HELPER", "")
	t.Setenv(cloud.DefaultTokenEnv, "")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "forge.yaml"), []byte("name: shop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "deploy", "kcl", "prod"), 0o755); err != nil {
		t.Fatal(err)
	}
	if len(bound) > 0 {
		ids := map[string]string{}
		for i, url := range bound {
			ids[url] = "project-" + strconv.Itoa(i)
		}
		raw, _ := json.Marshal(ids)
		if err := os.MkdirAll(filepath.Join(root, ".forge"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, hostedProjectBindingFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	withProjectName(t, "shop")
}

// envListServer is a control plane holding hosted env prod-web.
func envListServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/controlplane.v1.DeployService/ListEnvironments" {
			t.Errorf("unexpected call %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"environments":[{"id":"env_9","name":"prod-web","project":"shop"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A hosted env that outlived its deploy/kcl/<env>/ is still deletable: it is
// looked up by name on the control plane the project is bound to, or the one
// --endpoint names (forge reports b9f2c42c, 8bc7f067).
func TestEnvDelete_ResolvesAnUndeclaredEnvByName(t *testing.T) {
	srv := envListServer(t)

	t.Run("on the one bound control plane", func(t *testing.T) {
		undeclaredDeleteProject(t, srv.URL)
		got, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", "")
		if err != nil || got.EnvironmentID != "env_9" || got.Endpoint != srv.URL {
			t.Fatalf("target = %+v, %v; want env_9 on %s", got, err, srv.URL)
		}
	})
	t.Run("on --endpoint, one of several bound", func(t *testing.T) {
		undeclaredDeleteProject(t, srv.URL, "https://other.example")
		got, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", srv.URL)
		if err != nil || got.EnvironmentID != "env_9" {
			t.Fatalf("target = %+v, %v; want env_9", got, err)
		}
	})
	t.Run("an env the control plane does not have either", func(t *testing.T) {
		undeclaredDeleteProject(t, srv.URL)
		_, err := resolveDeclaredLifecycleTarget(t.Context(), "gone", "delete", "tok", "")
		if err == nil || !strings.Contains(err.Error(), "nothing to delete") {
			t.Fatalf("err = %v; want nothing to delete", err)
		}
	})
}

func TestEnvDelete_UndeclaredEnvNeedsOneControlPlane(t *testing.T) {
	t.Run("none bound: Reliant cloud is asked", func(t *testing.T) {
		cloudCP := controlPlaneServer(t, map[string]string{
			"ListEnvironments": `{"environments":[{"id":"env_9","name":"prod-web","project":"shop"}]}`,
		})
		useUnboundControlPlane(t, cloudCP.URL)
		undeclaredDeleteProject(t)
		got, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", "")
		if err != nil || got.EnvironmentID != "env_9" || got.Endpoint != cloudCP.URL {
			t.Fatalf("target = %+v, %v; want env_9 on Reliant cloud (%s)", got, err, cloudCP.URL)
		}
	})
	t.Run("several bound", func(t *testing.T) {
		undeclaredDeleteProject(t, "https://a.example", "https://b.example")
		_, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", "")
		if err == nil || !strings.Contains(err.Error(), "https://a.example, https://b.example") {
			t.Fatalf("err = %v; want both control planes named", err)
		}
	})
	t.Run("--endpoint that would leak the credential", func(t *testing.T) {
		undeclaredDeleteProject(t)
		for _, ep := range []string{
			"http://admin.example.com",
			"ftp://admin.example.com",
			"admin.example.com",
			"https://user:pw@admin.example.com",
		} {
			_, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", ep)
			if err == nil || !strings.Contains(err.Error(), "--endpoint") {
				t.Fatalf("endpoint %q: err = %v; want it refused before any credential is sent", ep, err)
			}
		}
	})
	t.Run("--endpoint the project was never bound to", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		undeclaredDeleteProject(t, "https://a.example")
		_, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", srv.URL)
		if err == nil || !strings.Contains(err.Error(), "not a control plane this project has used") {
			t.Fatalf("err = %v; want an unbound --endpoint refused", err)
		}
		if called {
			t.Fatal("an unbound --endpoint was contacted; nothing may be sent to it")
		}
	})
	t.Run("an env name that escapes deploy/kcl", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		undeclaredDeleteProject(t, srv.URL)
		// deploy/kcl/prod/../prod exists, so a traversal name would stat as declared.
		for _, env := range []string{"../kcl/prod", "prod/../prod", "..", ".", "", `..\prod`} {
			for _, verb := range []string{"delete", "stop"} {
				_, err := resolveDeclaredLifecycleTarget(t.Context(), env, verb, "tok", "")
				if err == nil || !strings.Contains(err.Error(), "is not an environment name") {
					t.Fatalf("%s %q: err = %v; want the name refused before rendering", verb, env, err)
				}
			}
		}
		if called {
			t.Fatal("a traversal env name reached the control plane; nothing may be sent")
		}
	})
	t.Run("--endpoint on a declared env", func(t *testing.T) {
		undeclaredDeleteProject(t)
		_, err := resolveDeclaredLifecycleTarget(t.Context(), "prod", "delete", "tok", "https://a.example")
		if err == nil || !strings.Contains(err.Error(), "drop --endpoint") {
			t.Fatalf("err = %v; want --endpoint refused for a declared env", err)
		}
	})
}

// TestEnvDelete_MonitoringOnlyEnvDocument pins TL-58: a monitoring-only env
// `forge obs init` registered is declared by deploy/envs/<env>.yaml, places
// nothing on the control plane, and is still deleted through its declaration
// — by name, on the control plane the document names, with no --endpoint.
func TestEnvDelete_MonitoringOnlyEnvDocument(t *testing.T) {
	srv := envListServer(t)
	undeclaredDeleteProject(t)
	doc := "apiVersion: forge.dev/env/v1\nproject: \"shop\"\nenv: \"prod-web\"\n" +
		"control_plane: {endpoint: \"" + srv.URL + "\"}\nobservability:\n  enabled: true\n  destination: {token_from_control_plane: true}\n"
	if err := os.MkdirAll(filepath.Join("deploy", "envs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("deploy", "envs", "prod-web.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "delete", "tok", "")
	if err != nil || got.EnvironmentID != "env_9" || got.Endpoint != srv.URL {
		t.Fatalf("target = %+v, %v; want env_9 on the document's control plane %s", got, err, srv.URL)
	}
	// stop/start still need a hosted part: there is nothing to suspend.
	if _, err := resolveDeclaredLifecycleTarget(t.Context(), "prod-web", "stop", "tok", ""); err == nil {
		t.Error("stop resolved a monitoring-only env; want it refused (it runs nothing on the control plane)")
	}
}
