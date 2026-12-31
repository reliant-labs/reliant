package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

var updateAppLifecycleGoldens = flag.Bool("update-app-lifecycle", false, "rewrite the forge app / forge env retained golden files")

// fakeAppCaller answers control-plane rpcs by short procedure name. envErrs
// fails one env's call: key "<Rpc>/<environmentId>". seq answers an rpc's
// successive calls in turn (a nil entry succeeds), ahead of errs. scopes is
// what the command asked a credential helper for.
type fakeAppCaller struct {
	calls   []lifecycleCall
	replies map[string]string
	errs    map[string]error
	envErrs map[string]error
	seq     map[string][]error
	scopes  []string
}

func (f *fakeAppCaller) Call(_ context.Context, proc string, req, out any) error {
	m, _ := req.(map[string]any)
	f.calls = append(f.calls, lifecycleCall{proc, m})
	short := proc[strings.LastIndex(proc, "/")+1:]
	if id, ok := m["environmentId"].(string); ok {
		if err := f.envErrs[short+"/"+id]; err != nil {
			return err
		}
	}
	if q := f.seq[short]; len(q) > 0 {
		f.seq[short] = q[1:]
		if q[0] != nil {
			return q[0]
		}
	} else if err := f.errs[short]; err != nil {
		return err
	}
	reply := f.replies[short]
	if reply == "" {
		reply = "{}"
	}
	return jsonUnmarshalString(reply, out)
}

func (f *fakeAppCaller) called(short string) []lifecycleCall {
	var out []lifecycleCall
	for _, c := range f.calls {
		if strings.HasSuffix(c.proc, "/"+short) {
			out = append(out, c)
		}
	}
	return out
}

const shopEnvs = `{"environments":[
 {"id":"env_stg","name":"staging","project":"shop"},
 {"id":"env_prod","name":"prod","project":"shop"},
 {"id":"env_other","name":"prod","project":"other"}]}`

// runAppCLI runs `forge <args>` against f, as app "shop" on a fake control
// plane, with stdin as the typed confirmation. It returns stdout and the
// error.
func runAppCLI(t *testing.T, f *fakeAppCaller, interactive bool, stdin string, args ...string) (string, error) {
	t.Helper()
	return runAppCLISetup(t, f, interactive, stdin, nil, args...)
}

// runAppCLISetup is runAppCLI with setup run after the seams are installed.
func runAppCLISetup(t *testing.T, f *fakeAppCaller, interactive bool, stdin string, setup func(), args ...string) (string, error) {
	t.Helper()
	prevResolve, prevInteractive, prevStdin, prevName, prevPreflight := resolveAppTarget, lifecycleInteractive, lifecycleStdin, hostedProjectName, appTeardownPreflight
	t.Cleanup(func() {
		resolveAppTarget, lifecycleInteractive, lifecycleStdin, hostedProjectName, appTeardownPreflight = prevResolve, prevInteractive, prevStdin, prevName, prevPreflight
	})
	hostedProjectName = func() string { return "shop" }
	resolveAppTarget = func(_, _, _ string, scopes []string) (appTarget, error) {
		f.scopes = scopes
		return appTarget{Client: f, Endpoint: "https://cp.example", Project: "shop"}, nil
	}
	lifecycleInteractive = func() bool { return interactive }
	lifecycleStdin = strings.NewReader(stdin)
	appTeardownPreflight = func(context.Context, string) error { return nil }
	if setup != nil {
		setup()
	}

	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// appGolden compares a run's stdout and error with testdata/app_lifecycle/name.
func appGolden(t *testing.T, name, stdout string, err error) {
	t.Helper()
	got := "--- stdout\n" + stdout + "--- error\n"
	if err != nil {
		got += err.Error() + "\n"
	}
	path := filepath.Join("testdata", "app_lifecycle", name)
	if *updateAppLifecycleGoldens {
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if wErr := os.WriteFile(path, []byte(got), 0o644); wErr != nil {
			t.Fatal(wErr)
		}
	}
	want, rErr := os.ReadFile(path)
	if rErr != nil {
		t.Fatalf("%v (run with -update-app-lifecycle)", rErr)
	}
	if string(want) != got {
		t.Errorf("%s differs\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

// ---------------------------------------------------------------------------
// stop

func TestAppStop_StopsEveryEnvOfTheApp(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{"ListEnvironments": shopEnvs, "SetEnvironmentRunState": twoDeployments}}
	out, err := runAppCLI(t, f, true, "shop\n", "app", "stop")
	appGolden(t, "stop.golden", out, err)
	calls := f.called("SetEnvironmentRunState")
	if len(calls) != 2 {
		t.Fatalf("SetEnvironmentRunState calls = %+v, want one per env of app shop", calls)
	}
	for i, id := range []string{"env_prod", "env_stg"} {
		if calls[i].req["environmentId"] != id || calls[i].req["runState"] != runStateSuspended {
			t.Errorf("call %d = %v, want %s suspended", i, calls[i].req, id)
		}
	}
}

// An env the caller may not write is reported and left running; the others
// are still stopped, and the command fails.
func TestAppStop_RefusedEnvIsLeftRunning(t *testing.T) {
	f := &fakeAppCaller{
		replies: map[string]string{"ListEnvironments": shopEnvs, "SetEnvironmentRunState": twoDeployments},
		envErrs: map[string]error{"SetEnvironmentRunState/env_prod": &cloud.Error{Code: cloud.CodePermissionDenied, Message: "deploy:write on prod is required"}},
	}
	out, err := runAppCLI(t, f, false, "", "app", "stop", "--yes")
	if err == nil {
		t.Fatal("a refused env must fail the command")
	}
	appGolden(t, "stop_partial.golden", out, err)
	if n := len(f.called("SetEnvironmentRunState")); n != 2 {
		t.Errorf("SetEnvironmentRunState calls = %d, want both envs tried", n)
	}
}

func TestAppStop_MismatchedConfirmationStopsNothing(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{"ListEnvironments": shopEnvs}}
	out, err := runAppCLI(t, f, true, "prod\n", "app", "stop")
	appGolden(t, "stop_mismatch.golden", out, err)
	if n := len(f.called("SetEnvironmentRunState")); n != 0 {
		t.Fatalf("SetEnvironmentRunState called %d times despite a mismatched confirmation", n)
	}
}

func TestAppStop_NoEnvsIsANoOp(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{"ListEnvironments": `{"environments":[]}`}}
	out, err := runAppCLI(t, f, true, "", "app", "stop")
	if err != nil || !strings.Contains(out, "nothing to stop") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

// Without a terminal and without --yes, every confirming verb refuses before
// it resolves a credential or calls anything.
func TestAppLifecycle_NonInteractiveWithoutYesRefusesFirst(t *testing.T) {
	for _, args := range [][]string{
		{"app", "stop"}, {"app", "teardown"}, {"app", "delete"}, {"env", "retained", "purge", "rdb_1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := &fakeAppCaller{}
			_, err := runAppCLI(t, f, false, "", args...)
			if err == nil || !strings.Contains(err.Error(), "without confirmation") || !strings.Contains(err.Error(), "--yes") {
				t.Fatalf("err = %v", err)
			}
			if len(f.calls) != 0 {
				t.Errorf("calls = %+v, want none", f.calls)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// teardown

func TestAppTeardown_DeletesEveryEnvWithItsData(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{
		"ListEnvironments": shopEnvs, "ListDeployments": twoDeployments, "ListDomains": `{"domains":[]}`,
	}}
	out, err := runAppCLI(t, f, true, "shop\n", "app", "teardown")
	appGolden(t, "teardown.golden", out, err)
	calls := f.called("DeleteEnvironment")
	if len(calls) != 2 {
		t.Fatalf("DeleteEnvironment calls = %+v", calls)
	}
	for _, c := range calls {
		if c.req["force"] != true {
			t.Errorf("delete %v without force", c.req)
		}
		if _, asked := c.req["keepData"]; asked {
			t.Errorf("a default teardown asked to keep the data: %v", c.req)
		}
	}
}

func TestAppTeardown_KeepDataRetainsEveryEnvsDatabases(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{
		"ListEnvironments": shopEnvs, "ListDeployments": twoDeployments, "ListDomains": `{"domains":[]}`,
	}}
	out, err := runAppCLI(t, f, false, "", "app", "teardown", "--yes", "--keep-data")
	appGolden(t, "teardown_keep_data.golden", out, err)
	for _, c := range f.called("DeleteEnvironment") {
		if c.req["keepData"] != true {
			t.Errorf("delete %v without keepData", c.req)
		}
	}
}

// A bound custom domain would make the control plane refuse that env's
// delete halfway through the loop, so nothing is deleted and the fix is named.
func TestAppTeardown_BoundDomainDeletesNothing(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{
		"ListEnvironments": shopEnvs, "ListDeployments": twoDeployments,
		"ListDomains": `{"domains":[{"hostname":"shop.example","binding":{"environmentId":"env_prod"}},{"hostname":"elsewhere.example","binding":{"environmentId":"env_other"}}]}`,
	}}
	out, err := runAppCLI(t, f, true, "shop\n", "app", "teardown")
	appGolden(t, "teardown_bound_domain.golden", out, err)
	if n := len(f.called("DeleteEnvironment")); n != 0 {
		t.Fatalf("DeleteEnvironment called %d times with a domain bound", n)
	}
}

// A domain list that cannot be read — no domain service at all, a bare 404,
// or the service failing — leaves the preview incomplete: a bound env would be
// refused halfway through the deletes, so nothing is deleted.
func TestAppTeardown_UnreadableDomainsDeleteNothing(t *testing.T) {
	for _, tc := range []struct {
		name, golden string
		err          error
	}{
		{"unimplemented", "teardown_domains_unimplemented.golden", &cloud.Error{Code: cloud.CodeUnimplemented, HTTPStatus: 501}},
		{"bare 404", "teardown_domains_unimplemented.golden", &cloud.Error{HTTPStatus: 404}},
		{"unavailable", "", &cloud.Error{Code: cloud.CodeUnavailable, HTTPStatus: 503, Message: "domain service down"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAppCaller{
				replies: map[string]string{"ListEnvironments": shopEnvs, "ListDeployments": twoDeployments},
				errs:    map[string]error{"ListDomains": tc.err},
			}
			out, err := runAppCLI(t, f, false, "", "app", "teardown", "--yes")
			if err == nil || !strings.Contains(err.Error(), "preview is incomplete; nothing was deleted") {
				t.Fatalf("err = %v", err)
			}
			if tc.golden != "" {
				appGolden(t, tc.golden, out, err)
			}
			if n := len(f.called("DeleteEnvironment")); n != 0 {
				t.Fatalf("DeleteEnvironment called %d times with the domains unread", n)
			}
		})
	}
}

func TestAppTeardown_PreflightRefusalDeletesNothing(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{"ListEnvironments": shopEnvs}}
	_, err := runAppCLISetup(t, f, false, "", func() {
		appTeardownPreflight = func(_ context.Context, env string) error {
			if env == "prod" {
				return errors.New("env \"prod\" also runs parts on clusters you operate")
			}
			return nil
		}
	}, "app", "teardown", "--yes")
	if err == nil || !strings.Contains(err.Error(), "clusters you operate") {
		t.Fatalf("err = %v, want the preflight refusal", err)
	}
	if n := len(f.called("DeleteEnvironment")); n != 0 {
		t.Fatalf("DeleteEnvironment called %d times after a preflight refusal", n)
	}
}

func TestAppTeardown_RefusedEnvIsReported(t *testing.T) {
	f := &fakeAppCaller{
		replies: map[string]string{"ListEnvironments": shopEnvs, "ListDeployments": twoDeployments, "ListDomains": `{"domains":[]}`},
		envErrs: map[string]error{"DeleteEnvironment/env_stg": &cloud.Error{Code: cloud.CodePermissionDenied, Message: "only an org owner or admin may delete an environment"}},
	}
	out, err := runAppCLI(t, f, false, "", "app", "teardown", "--yes")
	if err == nil {
		t.Fatal("a refused env must fail the teardown")
	}
	appGolden(t, "teardown_partial.golden", out, err)
}

func TestAppTeardown_MismatchedConfirmationDeletesNothing(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{
		"ListEnvironments": shopEnvs, "ListDeployments": twoDeployments, "ListDomains": `{"domains":[]}`,
	}}
	_, err := runAppCLI(t, f, true, "staging\n", "app", "teardown")
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.called("DeleteEnvironment")); n != 0 {
		t.Fatalf("DeleteEnvironment called %d times despite a mismatched confirmation", n)
	}
}

// ---------------------------------------------------------------------------
// delete

const scheduledDeletion = `{"deletion":{"project":"shop","scheduledAt":"2026-11-18T10:00:00Z","purgeAfter":"2026-11-25T10:00:00Z","scheduledBy":"usr_ada"}}`

func TestAppDelete_SchedulesAfterTheTypedName(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{
		"ListEnvironments":    shopEnvs,
		"ScheduleAppDeletion": `{"deletion":{"project":"shop","scheduledAt":"2026-11-18T10:00:00Z","purgeAfter":"2026-11-25T10:00:00Z","scheduledBy":"usr_ada"},"stoppedDeploymentIds":["dep_api","dep_web","dep_stg"]}`,
	}}
	out, err := runAppCLI(t, f, true, "shop\n", "app", "delete")
	appGolden(t, "delete.golden", out, err)
	calls := f.called("ScheduleAppDeletion")
	if len(calls) != 1 || calls[0].req["project"] != "shop" {
		t.Fatalf("ScheduleAppDeletion calls = %+v", calls)
	}
}

func TestAppDelete_MismatchedConfirmationSchedulesNothing(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{"ListEnvironments": shopEnvs}}
	_, err := runAppCLI(t, f, true, "nope\n", "app", "delete")
	if err == nil || !strings.Contains(err.Error(), "nothing was scheduled") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.called("ScheduleAppDeletion")); n != 0 {
		t.Fatal("ScheduleAppDeletion was called despite a mismatched confirmation")
	}
}

func TestAppDelete_AlreadyScheduledShowsItAndAsksNothing(t *testing.T) {
	f := &fakeAppCaller{replies: map[string]string{"GetAppDeletion": scheduledDeletion}}
	out, err := runAppCLI(t, f, true, "", "app", "delete")
	appGolden(t, "delete_already_scheduled.golden", out, err)
	if n := len(f.called("ScheduleAppDeletion")); n != 0 {
		t.Fatal("an already-scheduled app was scheduled again")
	}
}

// A control plane without app deletion: the read finds it before the prompt,
// and nothing is changed. Both spellings of "no such rpc" count.
func TestAppDelete_UnimplementedIsReportedBeforeThePrompt(t *testing.T) {
	for name, unserved := range map[string]error{
		"unimplemented": &cloud.Error{Code: cloud.CodeUnimplemented, HTTPStatus: 501},
		"bare 404":      &cloud.Error{HTTPStatus: 404},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeAppCaller{errs: map[string]error{"GetAppDeletion": unserved}}
			out, err := runAppCLI(t, f, true, "shop\n", "app", "delete")
			appGolden(t, "delete_unimplemented.golden", out, err)
			if len(f.calls) != 1 {
				t.Errorf("calls = %+v, want only the GetAppDeletion probe", f.calls)
			}
		})
	}
}

// The control plane's refusals of an app deletion that lacks the app's own
// step-up, and of one that lacks a protected environment's.
var (
	errAppStepUpRequired = &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: reasonStepUpRequired,
		Message: "deleting app shop needs a step-up: confirm with a code (BeginAppStepUp/CompleteAppStepUp) first"}
	errEnvStepUpRequired = &cloud.Error{Code: cloud.CodeFailedPrecondition, Reason: reasonStepUpRequired,
		Message: "this environment is protected: confirm with a step-up code (BeginStepUp/CompleteStepUp) first"}
)

const (
	scheduledReply   = `{"deletion":{"project":"shop","scheduledAt":"2026-11-18T10:00:00Z","purgeAfter":"2026-11-25T10:00:00Z","scheduledBy":"usr_ada"},"stoppedDeploymentIds":["dep_api"]}`
	stepUpChallenge  = `{"sentTo":"a***@example.com","expiresAt":"2026-11-18T10:10:00Z"}`
	stepUpGrantReply = `{"validUntil":"2026-11-18T10:15:00Z"}`
)

// procs is the short names of f's calls, in order.
func (f *fakeAppCaller) procs() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c.proc[strings.LastIndex(c.proc, "/")+1:])
	}
	return out
}

func stepUpFake() *fakeAppCaller {
	return &fakeAppCaller{
		replies: map[string]string{"ListEnvironments": shopEnvs, "ScheduleAppDeletion": scheduledReply,
			"BeginAppStepUp": stepUpChallenge, "CompleteAppStepUp": stepUpGrantReply},
		seq: map[string][]error{"ScheduleAppDeletion": {errAppStepUpRequired, nil}},
	}
}

// The feature: the control plane asks for the app's step-up, forge has it
// email a code, asks for the code on the terminal, redeems it and schedules.
func TestAppDelete_StepUpAsksForTheEmailedCodeThenSchedules(t *testing.T) {
	f := stepUpFake()
	out, err := runAppCLI(t, f, true, "shop\n123456\n", "app", "delete")
	appGolden(t, "delete_step_up_interactive.golden", out, err)
	want := "GetAppDeletion,ListEnvironments,ScheduleAppDeletion,BeginAppStepUp,CompleteAppStepUp,ScheduleAppDeletion"
	if got := strings.Join(f.procs(), ","); got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
	if c := f.called("CompleteAppStepUp"); c[0].req["code"] != "123456" || c[0].req["project"] != "shop" {
		t.Errorf("CompleteAppStepUp = %v, want the typed code for app shop", c[0].req)
	}
	if !slices.Equal(f.scopes, []string{"deploy:read", "deploy:write"}) {
		t.Errorf("credential helper asked for %v, want deploy:read and deploy:write alone", f.scopes)
	}
}

// --code redeems the code without asking for a new one or prompting: the
// re-run of a run that had no terminal.
func TestAppDelete_CodeFlagCompletesWithoutATerminal(t *testing.T) {
	f := stepUpFake()
	out, err := runAppCLI(t, f, false, "", "app", "delete", "--yes", "--code", "654321")
	appGolden(t, "delete_step_up_code.golden", out, err)
	want := "GetAppDeletion,ListEnvironments,ScheduleAppDeletion,CompleteAppStepUp,ScheduleAppDeletion"
	if got := strings.Join(f.procs(), ","); got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
	if c := f.called("CompleteAppStepUp"); c[0].req["code"] != "654321" {
		t.Errorf("CompleteAppStepUp = %v, want --code's", c[0].req)
	}
}

// A live step-up from an earlier run needs no code: the first schedule
// succeeds, and --code goes unused.
func TestAppDelete_LiveStepUpSendsNoCode(t *testing.T) {
	f := stepUpFake()
	f.seq = nil
	if _, err := runAppCLI(t, f, false, "", "app", "delete", "--yes", "--code", "654321"); err != nil {
		t.Fatal(err)
	}
	if n := len(f.called("BeginAppStepUp")) + len(f.called("CompleteAppStepUp")); n != 0 {
		t.Errorf("step-up rpcs called %d times with a step-up live", n)
	}
}

// With no terminal and no --code, forge has the code sent, says where, and
// stops with exit 9: a person must read the email.
func TestAppDelete_NoTerminalSendsTheCodeAndNeedsAPerson(t *testing.T) {
	f := stepUpFake()
	out, err := runAppCLI(t, f, false, "", "app", "delete", "--yes")
	appGolden(t, "delete_step_up_no_tty.golden", out, err)
	if got := exitCodeForError(err); got != exitNeedsHuman {
		t.Errorf("exit = %d, want %d (%v)", got, exitNeedsHuman, err)
	}
	if n := len(f.called("CompleteAppStepUp")); n != 0 {
		t.Error("redeemed a code nobody entered")
	}
	if n := len(f.called("ScheduleAppDeletion")); n != 1 {
		t.Errorf("ScheduleAppDeletion calls = %d, want the one refused", n)
	}
}

// A code an earlier run sent a moment ago is still the one: the too-soon
// refusal is not an error, and forge asks for that code.
func TestAppDelete_CodeSentAMomentAgoIsAskedFor(t *testing.T) {
	f := stepUpFake()
	f.errs = map[string]error{"BeginAppStepUp": &cloud.Error{Code: cloud.CodeResourceExhausted,
		Message: "a step-up code was sent a moment ago; wait a minute before asking for another"}}
	out, err := runAppCLI(t, f, true, "shop\n111222\n", "app", "delete")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, "less than a minute ago") {
		t.Errorf("out = %s", out)
	}
	if c := f.called("CompleteAppStepUp"); len(c) != 1 || c[0].req["code"] != "111222" {
		t.Errorf("CompleteAppStepUp = %+v", c)
	}
}

func TestAppDelete_StepUpRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		stdin string
		errs  map[string]error
		want  []string
	}{
		{"invalid code", []string{"app", "delete", "--yes", "--code", "000000"}, "",
			map[string]error{"CompleteAppStepUp": &cloud.Error{Code: cloud.CodePermissionDenied, Message: "the step-up code is not valid; request a new one"}},
			[]string{"did not accept the step-up code", "not valid", "re-run `forge app delete --yes` without --code"}},
		{"no step-up rpc", []string{"app", "delete"}, "shop\n",
			map[string]error{"BeginAppStepUp": &cloud.Error{Code: cloud.CodeUnimplemented, HTTPStatus: 501}},
			[]string{"does not serve DeployService/BeginAppStepUp", "forge app teardown"}},
		{"bare 404 step-up rpc", []string{"app", "delete", "--yes", "--code", "1"}, "",
			map[string]error{"CompleteAppStepUp": &cloud.Error{HTTPStatus: 404}},
			[]string{"does not serve DeployService/CompleteAppStepUp"}},
		{"no mailer", []string{"app", "delete"}, "shop\n",
			map[string]error{"BeginAppStepUp": &cloud.Error{Code: cloud.CodeUnavailable, Message: "a step-up code cannot be sent to this account right now"}},
			[]string{"cannot send a step-up code", "verified email address"}},
		{"bound token refused at the step-up", []string{"app", "delete"}, "shop\n",
			map[string]error{"BeginAppStepUp": personLoginRequired("is bound to a daemon session")},
			[]string{"refused to step up for the deletion of app \"shop\"", "bound to a daemon session", "runs `reliant forge app delete` (or `--cancel`) in their own terminal"}},
		{"too soon without a terminal", []string{"app", "delete", "--yes"}, "",
			map[string]error{"BeginAppStepUp": &cloud.Error{Code: cloud.CodeResourceExhausted, Message: "a step-up code was sent a moment ago"}},
			[]string{"less than a minute ago", "`forge app delete --yes --code-stdin`"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stepUpFake()
			f.errs = tc.errs
			_, err := runAppCLI(t, f, tc.stdin != "", tc.stdin, tc.args...)
			if err == nil {
				t.Fatal("want a refusal")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err lacks %q:\n%v", w, err)
				}
			}
			if n := len(f.called("ScheduleAppDeletion")); n != 1 {
				t.Errorf("ScheduleAppDeletion calls = %d, want only the refused one", n)
			}
		})
	}
}

// A protected environment's step-up is not the app's: forge sends no app
// code and says each protected env needs its own.
func TestAppDelete_ProtectedEnvStepUpIsNotTheAppStepUp(t *testing.T) {
	f := &fakeAppCaller{
		replies: map[string]string{"ListEnvironments": shopEnvs},
		errs:    map[string]error{"ScheduleAppDeletion": errEnvStepUpRequired},
	}
	out, err := runAppCLI(t, f, false, "", "app", "delete", "--yes")
	appGolden(t, "delete_step_up.golden", out, err)
	if n := len(f.called("BeginAppStepUp")); n != 0 {
		t.Error("asked for an app code for a protected environment's step-up")
	}
}

// The app step-up redeemed, the retry still refused for one: reported, and
// tried once only.
func TestAppDelete_StepUpStillRequiredAfterTheCodeIsReported(t *testing.T) {
	f := stepUpFake()
	f.seq = map[string][]error{"ScheduleAppDeletion": {errAppStepUpRequired, errAppStepUpRequired}}
	_, err := runAppCLI(t, f, false, "", "app", "delete", "--yes", "--code", "1")
	if err == nil || !strings.Contains(err.Error(), "--code-stdin") || !strings.Contains(err.Error(), "protected environment") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.called("ScheduleAppDeletion")); n != 2 {
		t.Errorf("ScheduleAppDeletion calls = %d, want 2", n)
	}
}

func TestAppDeleteCancel_RunsTheStepUp(t *testing.T) {
	f := &fakeAppCaller{
		replies: map[string]string{"GetAppDeletion": scheduledDeletion, "CompleteAppStepUp": stepUpGrantReply,
			"CancelAppDeletion": `{}`},
		seq: map[string][]error{"CancelAppDeletion": {errAppStepUpRequired, nil}},
	}
	out, err := runAppCLI(t, f, false, "", "app", "delete", "--cancel", "--code", "424242")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	want := "GetAppDeletion,CancelAppDeletion,CompleteAppStepUp,CancelAppDeletion,ListEnvironments"
	if got := strings.Join(f.procs(), ","); got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
	if !strings.Contains(out, "Cancelled the deletion") {
		t.Errorf("out = %s", out)
	}

	// No terminal, no --code: the code is sent and the re-run is named.
	f = &fakeAppCaller{
		replies: map[string]string{"GetAppDeletion": scheduledDeletion, "BeginAppStepUp": stepUpChallenge},
		errs:    map[string]error{"CancelAppDeletion": errAppStepUpRequired},
	}
	_, err = runAppCLI(t, f, false, "", "app", "delete", "--cancel")
	if exitCodeForError(err) != exitNeedsHuman || !strings.Contains(err.Error(), "`forge app delete --cancel --code-stdin`") {
		t.Fatalf("exit %d, err = %v", exitCodeForError(err), err)
	}
}

func TestAppDelete_CodeStdin(t *testing.T) {
	for _, refused := range []bool{false, true} {
		name := "accepted"
		if refused {
			name = "refused"
		}
		t.Run(name, func(t *testing.T) {
			const code = "738291"
			f := stepUpFake()
			if refused {
				f.errs = map[string]error{"CompleteAppStepUp": &cloud.Error{
					Code: cloud.CodePermissionDenied, Message: "invalid code " + code}}
			}
			out, err := runAppCLI(t, f, false, code+"\n", "app", "delete", "--yes", "--code-stdin")
			if refused != (err != nil) {
				t.Fatalf("unexpected result: %v", err)
			}
			calls := f.called("CompleteAppStepUp")
			if len(calls) != 1 || calls[0].req["code"] != code {
				t.Fatal("stdin code was not redeemed")
			}
			if len(f.called("BeginAppStepUp")) != 0 {
				t.Fatal("sent a new code instead of redeeming stdin")
			}
			if strings.Contains(out, code) || (err != nil && strings.Contains(err.Error(), code)) {
				t.Fatal("code leaked into output or retry diagnostics")
			}
		})
	}
}

func TestAppDelete_CodeWithStatusIsRefused(t *testing.T) {
	f := &fakeAppCaller{}
	_, err := runAppCLI(t, f, false, "", "app", "delete", "--status", "--code", "1")
	if err == nil || !strings.Contains(err.Error(), "--status changes nothing") || len(f.calls) != 0 {
		t.Fatalf("err = %v, calls = %v", err, f.calls)
	}
}

// personLoginRequired and adminRequired are control-plane#4025's refusals of
// who is asking, as it sends them.
func personLoginRequired(what string) *cloud.Error {
	return &cloud.Error{Code: cloud.CodePermissionDenied, Reason: reasonAppDeletionPersonLoginRequired,
		Message: "deleting an app needs your own sign-in as an org owner or admin; this token " + what +
			". Run `reliant auth login` in your own terminal, or `forge login`, and retry"}
}

func adminRequired(why string) *cloud.Error {
	return &cloud.Error{Code: cloud.CodePermissionDenied, Reason: reasonAppDeletionAdminRequired,
		Message: "deleting an app needs an org owner or admin, and " + why}
}

// Every refusal of who is asking names the fix that applies, and never sends
// a person who is already signed in round to sign in again for nothing.
func TestAppDelete_PermissionDeniedNamesTheFix(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     *cloud.Error
		want    []string
		notWant []string
	}{
		// control-plane#4025's refusals, verbatim.
		// An agent's forge under Reliant: its daemon's session answers
		// whatever the person signs in with (0d322fce), so the refusal says
		// why and where to run it instead, never to sign in and retry here.
		{"bound token", personLoginRequired("is bound to a daemon session"),
			[]string{"this token is bound to a daemon session", "even after `reliant auth login`", "7-day grace window",
				"cannot be undone", "in their own terminal", "`forge login` for standalone forge", "Reliant web app", "`forge app teardown`"},
			[]string{"predates", "below admin", "then re-run this"}},
		{"automation token", personLoginRequired("is an org automation token, which acts as no one"),
			[]string{"which acts as no one", "Run `reliant auth login` in your own terminal"}, []string{"predates"}},
		{"mcp token", personLoginRequired("was issued to an MCP client"),
			[]string{"issued to an MCP client", "Run `reliant auth login` in your own terminal"}, []string{"predates"}},
		{"below admin", adminRequired("you are not one in this organization"),
			[]string{"you are not one in this organization", "member below admin", "an owner or admin runs it"}, []string{"reliant auth login"}},
		{"personal token below admin", adminRequired("the person this token acts as is not one in its organization"),
			[]string{"acts as is not one", "member below admin"}, []string{"reliant auth login"}},
		{"no deploy:write scope", &cloud.Error{Code: cloud.CodePermissionDenied,
			Message: "this machine credential does not carry the deploy:write scope"},
			[]string{"does not carry the deploy:write scope", "org automation token", "below admin"}, []string{"predates"}},
		{"no deploy:write grant", &cloud.Error{Code: cloud.CodePermissionDenied,
			Message: "the person this token acts as does not hold deploy:write in its organization"},
			[]string{"does not hold deploy:write", "below admin"}, []string{"predates"}},
		// A control plane that predates the reasons.
		{"bound token, older control plane", &cloud.Error{Code: cloud.CodePermissionDenied,
			Message: "a token bound to a daemon cannot delete an app"},
			[]string{"a token bound to a daemon", "in their own terminal", "`forge app teardown`"}, []string{"then re-run this"}},
		{"machine credential, older control plane", &cloud.Error{Code: cloud.CodePermissionDenied,
			Message: "deleting an app needs a signed-in org owner or admin; machine credentials cannot schedule or cancel it"},
			[]string{"machine credentials cannot", "Run `reliant auth login` in your own terminal", "predates"}, []string{"ask one"}},
		{"no reason, unrecognized", &cloud.Error{Code: cloud.CodePermissionDenied, Message: "insufficient role"},
			[]string{"insufficient role", "org automation token", "below admin"}, []string{"ask one"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAppCaller{
				replies: map[string]string{"ListEnvironments": shopEnvs},
				errs:    map[string]error{"ScheduleAppDeletion": tc.err},
			}
			_, err := runAppCLI(t, f, false, "", "app", "delete", "--yes")
			if err == nil {
				t.Fatal("want the refusal")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err lacks %q:\n%v", w, err)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(err.Error(), w) {
					t.Errorf("err has %q:\n%v", w, err)
				}
			}
		})
	}
}

func TestAppDelete_NotFoundIsNotUnimplemented(t *testing.T) {
	f := &fakeAppCaller{errs: map[string]error{"GetAppDeletion": &cloud.Error{Code: cloud.CodeNotFound, HTTPStatus: 404, Message: "app shop"}}}
	_, err := runAppCLI(t, f, false, "", "app", "delete", "--status")
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v", err)
	}
}

func TestAppDeleteStatus(t *testing.T) {
	t.Run("scheduled, purge started, secret destroy paused", func(t *testing.T) {
		f := &fakeAppCaller{replies: map[string]string{"GetAppDeletion": `{"deletion":{"project":"shop","scheduledAt":"2026-11-18T10:00:00Z",` +
			`"purgeAfter":"2026-11-25T10:00:00Z","scheduledBy":"usr_ada","purgeStartedAt":"2026-11-25T10:05:00Z","secretDestroyPaused":true}}`}}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--status")
		appGolden(t, "delete_status_paused.golden", out, err)
	})
	t.Run("nothing scheduled", func(t *testing.T) {
		f := &fakeAppCaller{}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--status")
		appGolden(t, "delete_status_none.golden", out, err)
	})
	t.Run("unimplemented", func(t *testing.T) {
		f := &fakeAppCaller{errs: map[string]error{"GetAppDeletion": &cloud.Error{Code: cloud.CodeUnimplemented}}}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--status")
		appGolden(t, "delete_unimplemented_status.golden", out, err)
	})
}

func TestAppDeleteCancel(t *testing.T) {
	// The control plane answers a cancel with an empty message: it clears the
	// schedule and starts nothing.
	t.Run("names the envs to start", func(t *testing.T) {
		f := &fakeAppCaller{replies: map[string]string{"GetAppDeletion": scheduledDeletion,
			"CancelAppDeletion": `{}`, "ListEnvironments": shopEnvs}}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--cancel")
		appGolden(t, "delete_cancel.golden", out, err)
		if calls := f.called("CancelAppDeletion"); len(calls) != 1 || calls[0].req["project"] != "shop" {
			t.Fatalf("CancelAppDeletion calls = %+v", calls)
		}
		if n := len(f.called("SetEnvironmentRunState")); n != 0 {
			t.Errorf("the cancel started %d env(s)", n)
		}
	})
	// The cancel stands whatever the read after it does.
	t.Run("envs unreadable", func(t *testing.T) {
		f := &fakeAppCaller{replies: map[string]string{"GetAppDeletion": scheduledDeletion, "CancelAppDeletion": `{}`},
			errs: map[string]error{"ListEnvironments": errors.New("connection reset")}}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--cancel")
		appGolden(t, "delete_cancel_envs_unreadable.golden", out, err)
	})
	t.Run("no envs", func(t *testing.T) {
		f := &fakeAppCaller{replies: map[string]string{"GetAppDeletion": scheduledDeletion,
			"CancelAppDeletion": `{}`, "ListEnvironments": `{"environments":[]}`}}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--cancel")
		if err != nil || !strings.Contains(out, "it is kept") || strings.Contains(out, "forge env start") {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})
	t.Run("nothing scheduled", func(t *testing.T) {
		f := &fakeAppCaller{}
		out, err := runAppCLI(t, f, false, "", "app", "delete", "--cancel")
		if err != nil || !strings.Contains(out, "nothing to cancel") {
			t.Fatalf("out = %q, err = %v", out, err)
		}
		if n := len(f.called("CancelAppDeletion")); n != 0 {
			t.Error("cancelled a deletion that was never scheduled")
		}
	})
	t.Run("unimplemented", func(t *testing.T) {
		f := &fakeAppCaller{errs: map[string]error{"GetAppDeletion": &cloud.Error{Code: cloud.CodeUnimplemented}}}
		_, err := runAppCLI(t, f, false, "", "app", "delete", "--cancel")
		if err == nil || !strings.Contains(err.Error(), "cannot delete apps") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestAppDelete_CancelAndStatusAreExclusive(t *testing.T) {
	_, err := runAppCLI(t, &fakeAppCaller{}, false, "", "app", "delete", "--cancel", "--status")
	if err == nil || !strings.Contains(err.Error(), "--cancel and --status") {
		t.Fatalf("err = %v", err)
	}
}

func TestRPCUnserved(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"unimplemented":       {&cloud.Error{Code: cloud.CodeUnimplemented}, true},
		"bare 404":            {&cloud.Error{HTTPStatus: 404}, true},
		"connect not_found":   {&cloud.Error{Code: cloud.CodeNotFound, HTTPStatus: 404}, false},
		"permission denied":   {&cloud.Error{Code: cloud.CodePermissionDenied, HTTPStatus: 403}, false},
		"not a control error": {context.Canceled, false},
	} {
		if got := rpcUnserved(tc.err); got != tc.want {
			t.Errorf("%s: rpcUnserved = %v, want %v", name, got, tc.want)
		}
	}
}
