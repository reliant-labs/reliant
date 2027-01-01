package deploytarget

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeHooks is a HookRunner that answers by FORGE_HOOK and records every
// invocation, so a test states what each hook does without exec'ing anything.
type fakeHooks struct {
	// status answers are consumed in order; the last one repeats.
	status []fakeAnswer
	plan   fakeAnswer
	deploy fakeAnswer
	health fakeAnswer
	calls  []HookInvocation
}

type fakeAnswer struct {
	stdout string
	code   int
	err    error
}

func (f *fakeHooks) RunHook(_ context.Context, inv HookInvocation) (int, error) {
	f.calls = append(f.calls, inv)
	var a fakeAnswer
	switch inv.Env["FORGE_HOOK"] {
	case HookStatus:
		if len(f.status) == 0 {
			return -1, errors.New("fake: no status answer")
		}
		a = f.status[0]
		if len(f.status) > 1 {
			f.status = f.status[1:]
		}
	case HookPlan:
		a = f.plan
	case HookDeploy:
		a = f.deploy
	case HookHealth:
		a = f.health
	}
	if a.err != nil {
		return -1, a.err
	}
	_, _ = io.WriteString(inv.Stdout, a.stdout)
	return a.code, nil
}

func (f *fakeHooks) hooksRun() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c.Env["FORGE_HOOK"])
	}
	return out
}

func TestExternalUploadEvidenceBeforeLaterFailure(t *testing.T) {
	for _, stage := range []string{"health", "later service", "deploy"} {
		t.Run(stage, func(t *testing.T) {
			fake := &fakeHooks{}
			app := fullSpec()
			app.Workload = "app"
			app.Runtime.Status = nil
			app.Runtime.Irreversible = "store upload"
			group := extGroup(app)
			switch stage {
			case "health":
				fake.health.code = 1
			case "later service":
				// An invalid following service fails after app's hook.
				group.Services = append(group.Services, ResolvedService{Name: "broken"})
			case "deploy":
				fake.deploy.code = 1
			}
			var uploaded []string
			ctx := WithExternalUploadRecorder(context.Background(), func(_ context.Context, name string) error {
				if got := fake.hooksRun(); got[len(got)-1] != HookDeploy {
					t.Fatalf("evidence recorded after %v, not immediately after deploy", got)
				}
				uploaded = append(uploaded, name)
				return nil
			})
			err := (ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: io.Discard}).Deploy(ctx, group)
			if err == nil {
				t.Fatal("expected apply failure")
			}
			if stage == "deploy" {
				if len(uploaded) != 0 {
					t.Fatalf("failed upload recorded: %v", uploaded)
				}
			} else if len(uploaded) != 1 || uploaded[0] != "app" {
				t.Fatalf("successful upload not recorded: %v", uploaded)
			}
		})
	}
}

const (
	extDigestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	extDigestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func statusJSON(digest string) string {
	return fmt.Sprintf(`{"digest":%q,"version":"v1","health":"healthy"}`, digest)
}

func fullSpec() ExternalSpec {
	return ExternalSpec{
		Runtime: ExternalRuntime{
			Status: []string{"./status.sh"},
			Plan:   []string{"helm", "diff", "--set", "image=$FORGE_IMAGE"},
			Deploy: []string{"helm", "upgrade", "--set", "image=${FORGE_IMAGE}"},
			Health: []string{"curl", "-f", "https://x/readyz"},
			Env:    map[string]string{"KUBECONFIG": "/k", "SHARED": "runtime"},
		},
		EnvName:     "prod",
		Workload:    "api",
		Project:     "acme",
		ProjectDir:  "/repo",
		Image:       "ghcr.io/acme/api@" + extDigestB,
		Version:     "v1.2.3",
		Release:     "20261111.1",
		WorkloadEnv: map[string]string{"SHARED": "workload", "LOG_LEVEL": "info"},
	}
}

func extGroup(specs ...ExternalSpec) ServiceGroup {
	g := ServiceGroup{Env: "prod", ProviderID: ExternalProviderID}
	for i := range specs {
		s := specs[i]
		g.Services = append(g.Services, ResolvedService{Name: s.Workload, External: &s})
	}
	return g
}

func TestExternalRuntime_ValidateMirrorsTheSchema(t *testing.T) {
	cases := []struct {
		name string
		rt   ExternalRuntime
		want string
	}{
		{"record-only", ExternalRuntime{}, ""},
		{"full", ExternalRuntime{Status: []string{"s"}, Plan: []string{"p"}, Deploy: []string{"d"}, Health: []string{"h"}, Platform: "arm64"}, ""},
		{"empty argv", ExternalRuntime{Deploy: []string{}}, "OnExternal.deploy is an empty argv"},
		{"blank program", ExternalRuntime{Status: []string{"", "x"}}, "OnExternal.status[0] is empty"},
		{"reserved env", ExternalRuntime{Env: map[string]string{"FORGE_IMAGE": "x"}}, "OnExternal.env may not set [FORGE_IMAGE]"},
		{"platform", ExternalRuntime{Platform: "386"}, "OnExternal.platform must be"},
	}
	for _, c := range cases {
		err := c.rt.Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.want)
		}
	}
	if !(ExternalRuntime{}).RecordOnly() || (ExternalRuntime{Health: []string{"h"}}).RecordOnly() {
		t.Error("RecordOnly must be true exactly when no hook is declared")
	}
}

// The FORGE_* names are a contract stated twice — in the KCL schema (which
// refuses them in OnExternal.env) and here (which sets them). Read the KCL
// list and hold the two equal.
func TestExternalHookEnvMatchesKCL(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "kcl", "workload.k"))
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)EXTERNAL_HOOK_ENV: \[str\] = \[(.*?)\]`).FindSubmatch(src)
	if block == nil {
		t.Fatal("kcl/workload.k declares no EXTERNAL_HOOK_ENV list")
	}
	var kcl []string
	for _, m := range regexp.MustCompile(`"([A-Z_]+)"`).FindAllSubmatch(block[1], -1) {
		kcl = append(kcl, string(m[1]))
	}
	if !slices.Equal(kcl, ExternalHookEnvNames()) {
		t.Errorf("kcl EXTERNAL_HOOK_ENV = %v, Go sets %v: keep them equal", kcl, ExternalHookEnvNames())
	}
	set := fullSpec().forgeEnv(HookDeploy, ExternalStatus{})
	for _, n := range ExternalHookEnvNames() {
		if _, ok := set[n]; !ok {
			t.Errorf("documented variable %s is never set for a hook", n)
		}
	}
	if len(set) != len(ExternalHookEnvNames()) {
		t.Errorf("a hook gets %d FORGE_* variables, the contract documents %d", len(set), len(ExternalHookEnvNames()))
	}
}

func TestExpandHookArgv_OnlyForgeNamesAndOneArgumentEach(t *testing.T) {
	vars := map[string]string{"FORGE_IMAGE": "ghcr.io/a/b@" + extDigestA, "FORGE_ENV": "prod env; rm -rf /"}
	got := expandHookArgv([]string{"deploy", "--image=$FORGE_IMAGE", "${FORGE_ENV}", "$HOME", "$FORGE_UNKNOWN", "${PATH}"}, vars)
	want := []string{"deploy", "--image=ghcr.io/a/b@" + extDigestA, "prod env; rm -rf /", "$HOME", "$FORGE_UNKNOWN", "${PATH}"}
	if !slices.Equal(got, want) {
		t.Errorf("expandHookArgv = %q\nwant %q", got, want)
	}
}

func TestHookEnv_ForgeWinsAndPassEnvIsOptIn(t *testing.T) {
	s := fullSpec()
	env := s.hookEnv(HookDeploy, ExternalStatus{Digest: extDigestA})
	if env["SHARED"] != "runtime" || env["LOG_LEVEL"] != "" {
		t.Errorf("pass_env off: workload env leaked into the hook: %v", env)
	}
	s.Runtime.PassEnv = true
	env = s.hookEnv(HookDeploy, ExternalStatus{Digest: extDigestA})
	if env["SHARED"] != "workload" || env["LOG_LEVEL"] != "info" {
		t.Errorf("pass_env on: want the workload env over the runtime env, got %v", env)
	}
	s.WorkloadEnv["FORGE_IMAGE"] = "evil"
	env = s.hookEnv(HookDeploy, ExternalStatus{Digest: extDigestA})
	if env["FORGE_IMAGE"] != s.Image || env["FORGE_DIGEST"] != extDigestB || env["FORGE_PREVIOUS_DIGEST"] != extDigestA ||
		env["FORGE_RELEASE"] != "20261111.1" || env["FORGE_VERSION"] != "v1.2.3" || env["FORGE_WORKLOAD"] != "api" ||
		env["FORGE_ENV"] != "prod" || env["FORGE_PROJECT"] != "acme" || env["FORGE_PROJECT_DIR"] != "/repo" || env["FORGE_HOOK"] != HookDeploy {
		t.Errorf("FORGE_* must be forge's and win: %v", env)
	}
}

func TestParseExternalStatus(t *testing.T) {
	st, err := ParseExternalStatus([]byte("  " + `{"digest":"ghcr.io/a/b@` + extDigestA + `","version":"v2","image":"ghcr.io/a/b","health":"Degraded"}` + "\n"))
	if err != nil || st.Digest != extDigestA || st.Version != "v2" || st.ObservedHealth() != HealthDegraded {
		t.Fatalf("parse = %+v, %v", st, err)
	}
	if st, _ := ParseExternalStatus([]byte(`{"digest":"` + extDigestA + `","health":"great"}`)); st.ObservedHealth() != HealthUnknown {
		t.Error("an unrecognised health must read as unknown, never healthy")
	}
	for name, in := range map[string]string{
		"no json":    "deployed v2",
		"two values": statusJSON(extDigestA) + statusJSON(extDigestB),
		"trailing }": statusJSON(extDigestA) + "}",
		"trailing ]": statusJSON(extDigestA) + " ]",
		"trailing 1": statusJSON(extDigestA) + "\n1",
		"tag digest": `{"digest":"v1.2.3"}`,
	} {
		if _, err := ParseExternalStatus([]byte(in)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// An inherited FORGE_* variable must not survive beside the overlay's: a
// child's getenv returns the first occurrence, so a duplicate would let the
// parent's FORGE_IMAGE override the release's pinned image.
func TestHookEnviron_OverlayReplacesInherited(t *testing.T) {
	base := []string{"PATH=/bin", "FORGE_IMAGE=evil@sha256:0", "HOME=/h", "FORGE_ENV=dev", "NOEQUALS"}
	got := hookEnviron(base, map[string]string{"FORGE_IMAGE": "good@" + extDigestA, "FORGE_ENV": "prod"})
	want := []string{"PATH=/bin", "HOME=/h", "NOEQUALS", "FORGE_ENV=prod", "FORGE_IMAGE=good@" + extDigestA}
	if !slices.Equal(got, want) {
		t.Fatalf("hookEnviron = %q\nwant          %q", got, want)
	}
	if got := hookEnviron(base, nil); !slices.Equal(got, base) {
		t.Errorf("an empty overlay must pass the environment through; got %q", got)
	}
}

func TestExternalProvider_RecordOnlyRunsNothing(t *testing.T) {
	fake := &fakeHooks{}
	var out bytes.Buffer
	s := fullSpec()
	s.Runtime = ExternalRuntime{}
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(s)); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("record-only ran hooks: %v", fake.hooksRun())
	}
	if !strings.Contains(out.String(), "record-only") {
		t.Errorf("record-only must say so; printed %q", out.String())
	}
}

func TestExternalProvider_DeployRunsStatusDeployHealthStatus(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: statusJSON(extDigestA)}, {stdout: statusJSON(extDigestB)}}}
	var out bytes.Buffer
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(fullSpec())); err != nil {
		t.Fatal(err)
	}
	if got := fake.hooksRun(); !slices.Equal(got, []string{HookStatus, HookDeploy, HookHealth, HookStatus}) {
		t.Fatalf("hooks run = %v", got)
	}
	deploy := fake.calls[1]
	if deploy.Env["FORGE_PREVIOUS_DIGEST"] != extDigestA {
		t.Errorf("FORGE_PREVIOUS_DIGEST = %q, want what status read before the deploy", deploy.Env["FORGE_PREVIOUS_DIGEST"])
	}
	if deploy.Argv[3] != "image=ghcr.io/acme/api@"+extDigestB || deploy.Dir != "/repo" {
		t.Errorf("deploy argv/dir = %q %q", deploy.Argv, deploy.Dir)
	}
	if !strings.Contains(out.String(), "running "+extDigestB) {
		t.Errorf("a confirmed deploy names the digest now running; printed %q", out.String())
	}
}

func TestExternalProvider_DeployFailureStopsBeforeHealth(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: statusJSON(extDigestA)}}, deploy: fakeAnswer{code: 3}}
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: io.Discard}
	err := p.Deploy(context.Background(), extGroup(fullSpec()))
	if err == nil || !strings.Contains(err.Error(), "deploy hook exited 3") {
		t.Fatalf("err = %v", err)
	}
	if slices.Contains(fake.hooksRun(), HookHealth) {
		t.Error("health ran after a failed deploy")
	}
}

func TestExternalProvider_HealthFailureFailsTheDeploy(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: statusJSON(extDigestA)}}, health: fakeAnswer{code: 1}}
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: io.Discard}
	if err := p.Deploy(context.Background(), extGroup(fullSpec())); err == nil || !strings.Contains(err.Error(), "health hook exited 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestExternalProvider_UnconvergedStatusWarnsNotFails(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: statusJSON(extDigestA)}}}
	var out bytes.Buffer
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(fullSpec())); err != nil {
		t.Fatalf("an asynchronous applier that has not converged yet is a warning: %v", err)
	}
	if !strings.Contains(out.String(), "warning") || !strings.Contains(out.String(), "forge env verify prod") {
		t.Errorf("printed %q", out.String())
	}
}

func TestExternalProvider_DryRunRunsNothing(t *testing.T) {
	fake := &fakeHooks{}
	var out bytes.Buffer
	g := extGroup(fullSpec())
	g.DryRun = true
	if err := (ExternalProvider{Hooks: ExternalHooks{Runner: fake}, Out: &out}).Deploy(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 || !strings.Contains(out.String(), "would run deploy hook") {
		t.Errorf("dry run ran %v, printed %q", fake.hooksRun(), out.String())
	}
}

func TestExternalProvider_Observe(t *testing.T) {
	ctx := context.Background()
	noStatus := fullSpec()
	noStatus.Workload, noStatus.Runtime.Status = "worker", nil

	// No workload is readable: unsupported, every item unknown with a reason.
	obs, err := (ExternalProvider{Hooks: ExternalHooks{Runner: &fakeHooks{}}}).Observe(ctx, extGroup(noStatus))
	if !errors.Is(err, ErrObservationUnsupported) || len(obs.Items) != 1 || obs.Items[0].Health != HealthUnknown || obs.Items[0].Detail == "" {
		t.Fatalf("no status hook: obs=%+v err=%v", obs, err)
	}

	// One readable, one not: the readable one reports its digest; the other
	// is unknown with a reason, never dropped.
	fake := &fakeHooks{status: []fakeAnswer{{stdout: statusJSON(extDigestA)}}}
	obs, err = (ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}}).Observe(ctx, extGroup(fullSpec(), noStatus))
	if err != nil {
		t.Fatal(err)
	}
	if obs.ProviderID != ExternalProviderID || obs.ObservedAt.IsZero() || len(obs.Items) != 2 {
		t.Fatalf("obs = %+v", obs)
	}
	if obs.Items[0].Digest != extDigestA || obs.Items[0].Health != HealthHealthy {
		t.Errorf("api = %+v", obs.Items[0])
	}
	if obs.Items[1].Health != HealthUnknown || !strings.Contains(obs.Items[1].Detail, "no status hook") {
		t.Errorf("worker = %+v", obs.Items[1])
	}

	// A status hook that fails is an error and an unknown item.
	fake = &fakeHooks{status: []fakeAnswer{{code: 1}}}
	obs, err = (ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}}).Observe(ctx, extGroup(fullSpec()))
	if err == nil || obs.Items[0].Health != HealthUnknown {
		t.Errorf("failing status: obs=%+v err=%v", obs, err)
	}
}

func TestExternalHooks_Plan(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		code    int
		want    PlanOutcome
		wantErr bool
	}{{0, PlanNoChange, false}, {2, PlanChanges, false}, {1, PlanNoChange, true}} {
		fake := &fakeHooks{plan: fakeAnswer{stdout: "~ image", code: c.code}}
		var out bytes.Buffer
		got, err := (ExternalHooks{Runner: fake}).Plan(ctx, fullSpec(), &out)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("exit %d: outcome %v err %v", c.code, got, err)
		}
		if out.String() != "~ image" {
			t.Errorf("exit %d: the plan's own output must reach the caller, got %q", c.code, out.String())
		}
	}
	s := fullSpec()
	s.Runtime.Plan = nil
	if _, err := (ExternalHooks{Runner: &fakeHooks{}}).Plan(ctx, s, io.Discard); !errors.Is(err, ErrNoHook) {
		t.Errorf("no plan hook: err = %v, want ErrNoHook", err)
	}
}

// The production runner, for real: argv with no shell, the env overlay, the
// exit code as an answer rather than an error, and a timeout as an error.
func TestExecHookRunner(t *testing.T) {
	if testing.Short() {
		t.Skip("execs sh; runs in task test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	ctx := context.Background()
	var out bytes.Buffer
	code, err := ExecHookRunner{}.RunHook(ctx, HookInvocation{
		Argv:   []string{"sh", "-c", `printf %s "$FORGE_IMAGE"; exit 2`},
		Env:    map[string]string{"FORGE_IMAGE": "img; echo injected"},
		Stdout: &out, Stderr: io.Discard,
	})
	if err != nil || code != 2 || out.String() != "img; echo injected" {
		t.Errorf("code=%d err=%v out=%q", code, err, out.String())
	}
	code, err = ExecHookRunner{}.RunHook(ctx, HookInvocation{Argv: []string{"sleep", "5"}, Stdout: io.Discard, Stderr: io.Discard, Timeout: 50e6})
	if err == nil || code != -1 {
		t.Errorf("timeout: code=%d err=%v", code, err)
	}
	if _, err := (ExecHookRunner{}).RunHook(ctx, HookInvocation{Argv: []string{"forge-no-such-hook-binary"}, Stdout: io.Discard, Stderr: io.Discard}); err == nil {
		t.Error("a missing program must be an error, not an exit code")
	}
}

// appSpec is an external workload with no image whose release names one file
// artifact: an app build addressed by its build number.
func appSpec() ExternalSpec {
	s := fullSpec()
	s.Workload, s.Image = "ios-app", ""
	s.Runtime.Deploy = []string{"fastlane", "pilot", "upload", "--ipa", "$FORGE_ARTIFACT_FILE", "--build-number", "$FORGE_ARTIFACT_VERSION"}
	s.Artifact = &ExternalArtifact{Name: "ios-app/build/Acme.ipa", Version: "1234", URI: "https://example.test/1234",
		Integrity: "sha256:" + strings.Repeat("c", 64), File: "/repo/ios/build/Acme.ipa"}
	return s
}

func appStatus(version string) string { return `{"version":"` + version + `","health":"healthy"}` }

// A workload with no image is deployed by its artifact: the hooks are handed
// the release's file, and the status hook's version (not a digest) is what a
// deploy reads before and confirms after.
func TestExternalProvider_DeploysAnArtifactAddressedWorkloadByVersion(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: appStatus("1233")}, {stdout: appStatus("1234")}}}
	var out bytes.Buffer
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(appSpec())); err != nil {
		t.Fatal(err)
	}
	if got := fake.hooksRun(); !slices.Equal(got, []string{HookStatus, HookDeploy, HookHealth, HookStatus}) {
		t.Fatalf("hooks run = %v", got)
	}
	deploy := fake.calls[1]
	for name, want := range map[string]string{
		"FORGE_ARTIFACT":           "ios-app/build/Acme.ipa",
		"FORGE_ARTIFACT_VERSION":   "1234",
		"FORGE_ARTIFACT_URI":       "https://example.test/1234",
		"FORGE_ARTIFACT_INTEGRITY": "sha256:" + strings.Repeat("c", 64),
		"FORGE_ARTIFACT_FILE":      "/repo/ios/build/Acme.ipa",
		"FORGE_PREVIOUS_VERSION":   "1233",
		"FORGE_PREVIOUS_DIGEST":    "",
		"FORGE_IMAGE":              "",
	} {
		if got := deploy.Env[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !slices.Equal(deploy.Argv, []string{"fastlane", "pilot", "upload", "--ipa", "/repo/ios/build/Acme.ipa", "--build-number", "1234"}) {
		t.Errorf("deploy argv = %q", deploy.Argv)
	}
	if !strings.Contains(out.String(), "running 1234") {
		t.Errorf("a confirmed deploy names the version now running; printed %q", out.String())
	}
}

// A version that did not move is a warning (a store still processing the
// build), exactly as an unconverged digest is.
func TestExternalProvider_UnconvergedVersionWarns(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: appStatus("1233")}}}
	var out bytes.Buffer
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(appSpec())); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "status reports 1233 running, not 1234") {
		t.Errorf("printed %q", out.String())
	}
}

// An image-pinned workload stays digest-addressed even when the release also
// carries a file for it: the image is what runs.
func TestExternalSpec_AddressedByVersionOnlyWithoutAnImage(t *testing.T) {
	if !appSpec().AddressedByVersion() {
		t.Error("an image-less workload with a versioned artifact is addressed by version")
	}
	s := fullSpec()
	s.Artifact = appSpec().Artifact
	if s.AddressedByVersion() {
		t.Error("a pinned image wins over the artifact")
	}
	s.Image = "ghcr.io/acme/app:v1"
	if s.AddressedByVersion() {
		t.Error("a tagged, unpinned image must not use the artifact's version as its identity")
	}
	s = appSpec()
	s.Artifact = nil
	if s.AddressedByVersion() {
		t.Error("no artifact, no version identity")
	}
}

// gitSpec is an external workload with no image and no file artifact whose
// release was cut from a clean commit: a platform that builds from git (a
// Git-backed Render service) is deployed and read back by that commit.
func gitSpec() ExternalSpec {
	s := fullSpec()
	s.Workload, s.Image, s.Artifact = "web", "", nil
	s.Commit = strings.Repeat("b", 40)
	s.Runtime.Deploy = []string{"render", "deploys", "create", "srv-1", "--commit", "$FORGE_RELEASE_COMMIT"}
	return s
}

func gitStatus(commit string) string { return `{"commit":"` + commit + `","health":"healthy"}` }

// The hooks are handed the release's commit, and a deploy confirms the commit
// the status hook reports (an abbreviation of it counts), as it confirms a
// digest or an artifact's version.
func TestExternalProvider_DeploysACommitAddressedWorkload(t *testing.T) {
	fake := &fakeHooks{status: []fakeAnswer{{stdout: gitStatus(strings.Repeat("a", 40))}, {stdout: gitStatus("bbbbbbb")}}}
	var out bytes.Buffer
	p := ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(gitSpec())); err != nil {
		t.Fatal(err)
	}
	deploy := fake.calls[1]
	if got := deploy.Env["FORGE_RELEASE_COMMIT"]; got != strings.Repeat("b", 40) {
		t.Errorf("FORGE_RELEASE_COMMIT = %q", got)
	}
	if !slices.Equal(deploy.Argv, []string{"render", "deploys", "create", "srv-1", "--commit", strings.Repeat("b", 40)}) {
		t.Errorf("deploy argv = %q", deploy.Argv)
	}
	if !strings.Contains(out.String(), "running "+strings.Repeat("b", 40)) {
		t.Errorf("a confirmed deploy names the commit now running; printed %q", out.String())
	}

	fake = &fakeHooks{status: []fakeAnswer{{stdout: gitStatus(strings.Repeat("a", 40))}}}
	out.Reset()
	p = ExternalProvider{Hooks: ExternalHooks{Runner: fake, Stderr: io.Discard}, Out: &out}
	if err := p.Deploy(context.Background(), extGroup(gitSpec())); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "status reports "+strings.Repeat("a", 40)+" running, not "+strings.Repeat("b", 40)) {
		t.Errorf("an unconverged commit warns; printed %q", out.String())
	}
}

// Commit identity is the last resort: an image or a versioned artifact wins,
// and a release with no clean commit has none.
func TestExternalSpec_AddressedByCommit(t *testing.T) {
	if !gitSpec().AddressedByCommit() {
		t.Error("an image-less, artifact-less workload with a release commit is addressed by commit")
	}
	s := gitSpec()
	s.Image = "ghcr.io/acme/web@sha256:" + strings.Repeat("d", 64)
	if s.AddressedByCommit() {
		t.Error("an image wins over the commit")
	}
	s = appSpec()
	s.Commit = strings.Repeat("b", 40)
	if s.AddressedByCommit() {
		t.Error("a versioned artifact wins over the commit")
	}
	s = gitSpec()
	s.Commit = ""
	if s.AddressedByCommit() {
		t.Error("no commit, no commit identity")
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{{"abcdef0", "ABCDEF0123", true}, {"abcdef", "abcdef0123", false}, {"abcdef0123", "abcdef0124", false}, {"", "", false}} {
		if got := SameCommit(c.a, c.b); got != c.want {
			t.Errorf("SameCommit(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
