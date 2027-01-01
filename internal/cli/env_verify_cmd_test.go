package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kclrender"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	vDigestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	vDigestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// verifyHooks answers each workload's hooks and records every hook run, so a
// test can assert verify ran nothing but status and plan.
type verifyHooks struct {
	status map[string]string // workload -> stdout ("" = exit 1)
	plan   map[string]int    // workload -> exit code
	ran    []string          // "<workload>:<hook>"
	env    map[string]map[string]string
}

func (h *verifyHooks) RunHook(_ context.Context, inv deploytarget.HookInvocation) (int, error) {
	w, hook := inv.Env["FORGE_WORKLOAD"], inv.Env["FORGE_HOOK"]
	h.ran = append(h.ran, w+":"+hook)
	if h.env == nil {
		h.env = map[string]map[string]string{}
	}
	h.env[w+":"+hook] = inv.Env
	switch hook {
	case deploytarget.HookStatus:
		out, ok := h.status[w]
		if !ok || out == "" {
			return 1, nil
		}
		_, _ = io.WriteString(inv.Stdout, out)
		return 0, nil
	case deploytarget.HookPlan:
		code := h.plan[w]
		_, _ = fmt.Fprintf(inv.Stdout, "plan of %s\n", w)
		return code, nil
	}
	return 0, nil
}

// writeCountingBindings is a FULL bindingStore — Append included — so the test
// can prove verify never reaches the write half even when handed one.
type writeCountingBindings struct {
	current release.Promotion
	bound   bool
	appends int
}

func (b *writeCountingBindings) Current(context.Context, string) (release.Promotion, bool, error) {
	return b.current, b.bound, nil
}

func (b *writeCountingBindings) Append(_ context.Context, p release.Promotion, _ appendGuard) (release.Promotion, error) {
	b.appends++
	return p, nil
}

func (b *writeCountingBindings) Location() string { return "test ledger" }

var _ bindingStore = (*writeCountingBindings)(nil)

type fixedLister struct {
	images []cluster.WorkloadImage
	err    error
}

func (l fixedLister) ListWorkloadImages(context.Context, string, string) ([]cluster.WorkloadImage, error) {
	return l.images, l.err
}

func externalWorkload(name, image string, rt deploytarget.ExternalRuntime) WorkloadEntity {
	return WorkloadEntity{
		Name:    name,
		Image:   image,
		Runtime: RuntimeEntity{Type: RuntimeExternal, External: &rt},
		Spec:    deployv1alpha1.WorkloadSpec{Image: image},
	}
}

func statusDoc(d string) string { return fmt.Sprintf(`{"digest":%q,"health":"healthy"}`, d) }

type verifyFixture struct {
	entities *KCLEntities
	bindings *writeCountingBindings
	hooks    *verifyHooks
	lister   fixedLister
	diffs    []clusterLiveDiff
	diffErr  error
	renders  int
	// releases is the env's release ledger; nil reads none.
	releases releaseLedger
}

func (f *verifyFixture) deps() envVerifyDeps {
	return envVerifyDeps{
		Render: func(context.Context, string, string) (*KCLEntities, error) {
			f.renders++
			return f.entities, nil
		},
		Ledger: func(context.Context, string, string, *KCLEntities) (envPromotionReader, envLedger, error) {
			return f.bindings, envLedger{Bindings: f.bindings, Releases: f.releases}, nil
		},
		Hooks:  deploytarget.ExternalHooks{Runner: f.hooks, Stderr: io.Discard},
		Lister: f.lister,
		LiveDiff: func(context.Context, string, string, string, envLedger) ([]clusterLiveDiff, error) {
			return f.diffs, f.diffErr
		},
		Secrets: func(*KCLEntities) hookSecretResolver { return nil },
		Stderr:  io.Discard,
	}
}

func boundTo(digests map[string]string) *writeCountingBindings {
	return &writeCountingBindings{bound: true, current: release.Promotion{Release: "v1.4.0", Resolved: digests}}
}

func runVerify(t *testing.T, f *verifyFixture, opts envVerifyOptions) (envVerifyDocument, error) {
	t.Helper()
	opts.Env, opts.JSON = "prod", true
	var out bytes.Buffer
	err := runEnvVerify(context.Background(), &out, opts, f.deps())
	var doc envVerifyDocument
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
		t.Fatalf("--json printed no document (%v):\n%s", jerr, out.String())
	}
	if doc.ExitCode != exitCodeForError(err) {
		t.Errorf("document exit_code %d, process would exit %d", doc.ExitCode, exitCodeForError(err))
	}
	return doc, err
}

func rowOf(t *testing.T, doc envVerifyDocument, name string) envVerifyRow {
	t.Helper()
	for _, r := range doc.Workloads {
		if r.Workload == name {
			return r
		}
	}
	t.Fatalf("no row for %s in %+v", name, doc.Workloads)
	return envVerifyRow{}
}

var fullHooks = deploytarget.ExternalRuntime{
	Status: []string{"status"}, Plan: []string{"plan"}, Deploy: []string{"deploy"}, Health: []string{"health"},
}

func TestEnvVerify_ExternalMatch(t *testing.T) {
	f := &verifyFixture{
		entities: &KCLEntities{Project: "acme", Workloads: []WorkloadEntity{externalWorkload("api", "ghcr.io/acme/api:v1", fullHooks)}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/api": vDigestA}),
		hooks:    &verifyHooks{status: map[string]string{"api": statusDoc(vDigestA)}, plan: map[string]int{"api": 0}},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if err != nil || doc.ExitCode != exitOK || !doc.OK {
		t.Fatalf("all match must exit 0: err=%v doc=%+v", err, doc)
	}
	r := rowOf(t, doc, "api")
	if r.State != verifyMatch || r.Image.Expected != vDigestA || r.Image.Running != vDigestA || r.Config.State != verifyMatch {
		t.Errorf("row = %+v", r)
	}
	// The plan ran against the PINNED image, with the promotion's release.
	env := f.hooks.env["api:plan"]
	if env["FORGE_IMAGE"] != "ghcr.io/acme/api@"+vDigestA || env["FORGE_DIGEST"] != vDigestA || env["FORGE_RELEASE"] != "v1.4.0" {
		t.Errorf("plan env = %v", env)
	}
	if doc.Release != "v1.4.0" || doc.Summary.Match != 1 {
		t.Errorf("doc = %+v", doc)
	}
}

func TestEnvVerify_ImageDriftExits1(t *testing.T) {
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("api", "ghcr.io/acme/api", fullHooks)}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/api": vDigestA}),
		hooks:    &verifyHooks{status: map[string]string{"api": statusDoc(vDigestB)}, plan: map[string]int{"api": 0}},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitWrong {
		t.Fatalf("drift must exit 1, got %d (%v)", exitCodeForError(err), err)
	}
	if r := rowOf(t, doc, "api"); r.Image.State != verifyDrift || r.Image.Running != vDigestB || r.State != verifyDrift {
		t.Errorf("row = %+v", r)
	}
}

func TestEnvVerify_ConfigDriftShowsThePlan(t *testing.T) {
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("api", "ghcr.io/acme/api", fullHooks)}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/api": vDigestA}),
		hooks:    &verifyHooks{status: map[string]string{"api": statusDoc(vDigestA)}, plan: map[string]int{"api": 2}},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitWrong {
		t.Fatalf("config drift must exit 1, got %v", err)
	}
	r := rowOf(t, doc, "api")
	if r.Image.State != verifyMatch || r.Config.State != verifyDrift || r.Config.Output != "plan of api" {
		t.Errorf("row = %+v", r)
	}
}

// A missing hook is UNVERIFIED, never "no diff" — and a record-only binding
// (no hooks at all) is unverified on both checks.
func TestEnvVerify_MissingHooksAreUnverified(t *testing.T) {
	statusOnly := deploytarget.ExternalRuntime{Status: []string{"status"}}
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{
			externalWorkload("api", "ghcr.io/acme/api", statusOnly),
			externalWorkload("worker", "ghcr.io/acme/worker", deploytarget.ExternalRuntime{}),
		}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/api": vDigestA, "ghcr.io/acme/worker": vDigestA}),
		hooks:    &verifyHooks{status: map[string]string{"api": statusDoc(vDigestA)}},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("unverified must exit 2, got %d (%v)", exitCodeForError(err), err)
	}
	api := rowOf(t, doc, "api")
	if api.Image.State != verifyMatch || api.Config.State != verifyUnverified || !strings.Contains(api.Config.Detail, "no plan hook") {
		t.Errorf("api = %+v", api)
	}
	worker := rowOf(t, doc, "worker")
	if worker.Image.State != verifyUnverified || worker.Config.State != verifyUnverified || worker.State != verifyUnverified {
		t.Errorf("worker (record-only) = %+v", worker)
	}
	if doc.Summary.Unverified != 2 || doc.Summary.Match != 0 {
		t.Errorf("summary = %+v: a partly checked row is not a match", doc.Summary)
	}
}

func TestEnvVerify_HookErrorsAreErrorsNotMatches(t *testing.T) {
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("api", "ghcr.io/acme/api", fullHooks)}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/api": vDigestA}),
		// status exits 1; plan exits 7 (neither 0 nor 2).
		hooks: &verifyHooks{status: map[string]string{}, plan: map[string]int{"api": 7}},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("hook errors must exit 2, got %v", err)
	}
	r := rowOf(t, doc, "api")
	if r.Image.State != verifyError || r.Config.State != verifyError || r.State != verifyError {
		t.Errorf("row = %+v", r)
	}
	if !strings.Contains(r.Config.Detail, "exited 7") {
		t.Errorf("config detail = %q", r.Config.Detail)
	}
}

// Before any forge release exists the expected digest comes from --image;
// without it, there is nothing to compare against and the row says so.
func TestEnvVerify_ImageFlagStandsInForAPromotion(t *testing.T) {
	newFixture := func() *verifyFixture {
		return &verifyFixture{
			entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("api", "ghcr.io/acme/api:v1", fullHooks)}},
			bindings: &writeCountingBindings{},
			hooks:    &verifyHooks{status: map[string]string{"api": statusDoc(vDigestB)}, plan: map[string]int{"api": 0}},
		}
	}
	doc, err := runVerify(t, newFixture(), envVerifyOptions{})
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("no promotion and no --image: want 2, got %v", err)
	}
	if r := rowOf(t, doc, "api"); r.Image.State != verifyUnverified || r.Image.Running != vDigestB || !strings.Contains(r.Image.Detail, "--image api=") {
		t.Errorf("row = %+v", r)
	}

	f := newFixture()
	doc, err = runVerify(t, f, envVerifyOptions{Images: map[string]string{"api": "ghcr.io/acme/api@" + vDigestB}})
	if err != nil {
		t.Fatalf("--image matching what runs: %v (%+v)", err, doc)
	}
	if got := f.hooks.env["api:plan"]["FORGE_IMAGE"]; got != "ghcr.io/acme/api@"+vDigestB {
		t.Errorf("plan FORGE_IMAGE = %q, want the --image ref", got)
	}
}

func TestEnvVerify_ParseImageFlags(t *testing.T) {
	if _, err := parseVerifyImages([]string{"api=ghcr.io/acme/api:v1"}); err == nil {
		t.Error("a tag proves nothing; --image must require a digest")
	}
	if _, err := parseVerifyImages([]string{"api=ghcr.io/a@" + vDigestA, "api=ghcr.io/b@" + vDigestA}); err == nil {
		t.Error("a workload named twice must be refused")
	}
	got, err := parseVerifyImages([]string{"api=ghcr.io/a/api@" + vDigestA})
	if err != nil || got["api"] != "ghcr.io/a/api@"+vDigestA {
		t.Errorf("got %v %v", got, err)
	}
	f := &verifyFixture{entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("api", "ghcr.io/acme/api", fullHooks)}}, bindings: &writeCountingBindings{}, hooks: &verifyHooks{}}
	if _, err := runVerify(t, f, envVerifyOptions{Images: map[string]string{"nope": "x@" + vDigestA}}); exitCodeForError(err) != exitWrong || !strings.Contains(err.Error(), `no workload "nope"`) {
		t.Errorf("an --image for an undeclared workload: %v", err)
	}
}

func TestEnvVerify_ClusterWorkloads(t *testing.T) {
	web := WorkloadEntity{
		Name:    "web",
		Image:   "ghcr.io/acme/web",
		Runtime: RuntimeEntity{Type: RuntimeCluster, Cluster: &ClusterRuntime{Cluster: "gke_prod", Namespace: "acme"}},
		Spec:    deployv1alpha1.WorkloadSpec{Image: "ghcr.io/acme/web:v1"},
	}
	running := fixedLister{images: []cluster.WorkloadImage{{Kind: "Deployment", Name: "web", Container: "web", Image: "ghcr.io/acme/web@" + vDigestA}}}

	// Matching image, bundle diff clean.
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{web}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/web": vDigestA}),
		hooks:    &verifyHooks{}, lister: running,
		diffs: []clusterLiveDiff{{Cluster: "gke_prod", Changed: []string{}}},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if err != nil {
		t.Fatalf("cluster match: %v %+v", err, doc)
	}

	// The bundle cannot be found: config is "not verifiable without a build".
	f.diffs, f.diffErr = nil, errors.New("no bundle is recorded for release v1.4.0")
	doc, err = runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("no bundle: want 2, got %v", err)
	}
	if r := rowOf(t, doc, "web"); r.Image.State != verifyMatch || r.Config.State != verifyUnverified || !strings.Contains(r.Config.Detail, "not verifiable without a build") {
		t.Errorf("row = %+v", r)
	}

	// The live diff names changed objects: drift, with them listed.
	f.diffs, f.diffErr = []clusterLiveDiff{{Cluster: "gke_prod", Changed: []string{"apps.v1.Deployment.acme.web"}}}, nil
	doc, err = runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitWrong {
		t.Fatalf("live drift: want 1, got %v", err)
	}
	if r := rowOf(t, doc, "web"); r.Config.State != verifyDrift || r.Config.Output != "apps.v1.Deployment.acme.web" {
		t.Errorf("row = %+v", r)
	}
}

func TestEnvVerify_OtherRuntimes(t *testing.T) {
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{
			{Name: "local", Runtime: RuntimeEntity{Type: RuntimeHost, Host: &HostRuntime{}}},
			{Name: "site", Runtime: RuntimeEntity{Type: RuntimeHosted, Hosted: &HostedRuntime{}}},
		}},
		bindings: &writeCountingBindings{}, hooks: &verifyHooks{},
	}
	doc, err := runVerify(t, f, envVerifyOptions{})
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("a hosted workload verify cannot read is unverified (2), got %v", err)
	}
	if r := rowOf(t, doc, "local"); r.State != verifySkipped {
		t.Errorf("host = %+v", r)
	}
	if r := rowOf(t, doc, "site"); r.State != verifyUnverified || !strings.Contains(r.Image.Detail, "forge env status prod") {
		t.Errorf("hosted = %+v", r)
	}
}

// THE GUARANTEE: verify builds, pushes, records and deploys nothing. It runs
// only the read-only hooks, never appends to the ledger even when handed a
// store that could, renders once, and writes no file into the project.
func TestEnvVerify_HasNoSideEffects(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	f := &verifyFixture{
		entities: &KCLEntities{Workloads: []WorkloadEntity{
			externalWorkload("api", "ghcr.io/acme/api", fullHooks),
			externalWorkload("worker", "ghcr.io/acme/worker", fullHooks),
		}},
		bindings: boundTo(map[string]string{"ghcr.io/acme/api": vDigestA, "ghcr.io/acme/worker": vDigestA}),
		hooks: &verifyHooks{
			status: map[string]string{"api": statusDoc(vDigestA), "worker": statusDoc(vDigestB)},
			plan:   map[string]int{"api": 0, "worker": 2},
		},
	}
	_, _ = runVerify(t, f, envVerifyOptions{})
	for _, ran := range f.hooks.ran {
		if strings.HasSuffix(ran, ":deploy") || strings.HasSuffix(ran, ":health") {
			t.Errorf("verify ran %s: only status and plan are read-only", ran)
		}
	}
	if f.bindings.appends != 0 {
		t.Errorf("verify appended %d promotion(s) to the ledger", f.bindings.appends)
	}
	if f.renders != 1 {
		t.Errorf("verify rendered %d times; one plain render, never a build render", f.renders)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("verify wrote into the project directory: %v", names)
	}
}

// `forge env verify` is registered, and it is the parity command — not the
// release half `forge env status` absorbed.
func TestEnvVerify_IsTheParityCommand(t *testing.T) {
	env := newEnvCmd()
	found, _, err := env.Find([]string{"verify"})
	if err != nil || found.Name() != "verify" {
		t.Fatalf("`forge env verify` must resolve: %v", err)
	}
	if !strings.Contains(found.Long, "NO side effects") || found.Flags().Lookup("image") == nil {
		t.Errorf("`forge env verify` is not the parity command: %q", found.Short)
	}
}

// appRelease is release v1.4.0 recording one file for the image-less
// ios-app workload: its build, by build number.
func appRelease(version string) oneRelease {
	return oneRelease{rel: &release.Release{Version: "v1.4.0", Artifacts: map[string]release.Artifact{
		"ios-app/build/Acme.ipa": {Kind: release.KindFile, Mode: release.ModeShared, Version: version, Integrity: "sha256:" + strings.Repeat("c", 64)},
	}}}
}

func TestEnvVerify_ImageWithArtifactRequiresAPin(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("pinned=%t", pinned), func(t *testing.T) {
			const repo = "ghcr.io/acme/ios-app"
			pins := map[string]string{}
			if pinned {
				pins[repo] = vDigestA
			}
			project := t.TempDir()
			t.Chdir(project)
			file := filepath.Join(projectDirForKCL(), "build", "Acme.ipa")
			writeArtifactFixture(t, file, "ipa-bytes")
			w := externalWorkload("ios-app", repo+":v1", fullHooks)
			w.Build = BuildConfigEntity{Type: "shell", Shell: &ShellBuild{Cmd: "true"}, Outputs: []BuildOutput{{Path: "build/Acme.ipa"}}}
			rel := appRelease("1234")
			a := rel.rel.Artifacts["ios-app/build/Acme.ipa"]
			a.Integrity, a.URI = sha256Hex(t, "ipa-bytes"), "https://example.test/1234"
			rel.rel.Artifacts["ios-app/build/Acme.ipa"] = a
			f := &verifyFixture{
				entities: &KCLEntities{Project: "acme", Workloads: []WorkloadEntity{w}},
				bindings: boundTo(pins), releases: rel,
				hooks: &verifyHooks{status: map[string]string{"ios-app": `{"version":"1234","digest":"` + vDigestA + `","health":"healthy"}`}},
			}
			doc, err := runVerify(t, f, envVerifyOptions{})
			r := rowOf(t, doc, "ios-app")
			if pinned {
				if err != nil || r.Image.State != verifyMatch || r.Image.Expected != vDigestA {
					t.Fatalf("pinned image: row = %+v, err = %v", r, err)
				}
			} else if exitCodeForError(err) != exitUndetermined || r.Image.State != verifyUnverified || r.Image.Expected != "" || !strings.Contains(r.Image.Detail, "no expected digest") {
				t.Fatalf("no promotion pin must not match the artifact version: row = %+v, err = %v", r, err)
			}

			// Compare verify's read-only hooks with the deploy hook's environment
			// for the same release, including when an image pin is present.
			groups, err := buildDeployGroupsForEnv("prod", f.entities, "acme", "v1.4.0", false)
			if err != nil {
				t.Fatal(err)
			}
			groups[0].Services[0].External.ProjectDir = projectDirForKCL()
			stampExternalRelease(kclrender.WithRelease(context.Background(), "v1.4.0"), f.entities, groups,
				func(context.Context, string) (*release.Release, error) {
					return f.releases.Get(context.Background(), "v1.4.0")
				}, false, io.Discard)
			deployHooks := &verifyHooks{}
			if err := (deploytarget.ExternalHooks{Runner: deployHooks, Stderr: io.Discard}).Deploy(context.Background(), *groups[0].Services[0].External, deploytarget.ExternalStatus{}); err != nil {
				t.Fatal(err)
			}
			for _, hook := range []string{"status", "plan"} {
				for key, want := range map[string]string{
					"FORGE_ARTIFACT": "ios-app/build/Acme.ipa", "FORGE_ARTIFACT_VERSION": "1234",
					"FORGE_ARTIFACT_INTEGRITY": a.Integrity,
					"FORGE_ARTIFACT_URI":       a.URI, "FORGE_ARTIFACT_FILE": file,
				} {
					if got := f.hooks.env["ios-app:"+hook][key]; got != want || got != deployHooks.env["ios-app:deploy"][key] {
						t.Errorf("%s %s = %q, want %q and deploy parity", hook, key, got, want)
					}
				}
			}
		})
	}
}

// A workload with no image is verified by its release artifact's version:
// the status hook's `version` against the build number the release recorded.
func TestEnvVerify_ArtifactAddressedWorkloadComparesVersions(t *testing.T) {
	for _, tc := range []struct {
		name, running string
		state         verifyState
		exit          int
	}{
		{"match", "1234", verifyMatch, exitOK},
		{"drift", "1233", verifyDrift, exitWrong},
		{"no version", "", verifyUnverified, exitUndetermined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := `{"health":"healthy"}`
			if tc.running != "" {
				status = `{"version":"` + tc.running + `","health":"healthy"}`
			}
			rt := deploytarget.ExternalRuntime{Status: []string{"status"}, Plan: []string{"plan"}}
			f := &verifyFixture{
				entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("ios-app", "", rt)}},
				bindings: boundTo(nil),
				releases: appRelease("1234"),
				hooks:    &verifyHooks{status: map[string]string{"ios-app": status}, plan: map[string]int{"ios-app": 0}},
			}
			doc, err := runVerify(t, f, envVerifyOptions{})
			r := rowOf(t, doc, "ios-app")
			if r.Image.State != tc.state || r.Image.Expected != "1234" || r.Image.Running != tc.running {
				t.Fatalf("row image = %+v", r.Image)
			}
			if exitCodeForError(err) != tc.exit {
				t.Errorf("exit %d (%v), want %d", exitCodeForError(err), err, tc.exit)
			}
			if env := f.hooks.env["ios-app:status"]; env["FORGE_ARTIFACT_VERSION"] != "1234" || env["FORGE_ARTIFACT"] != "ios-app/build/Acme.ipa" {
				t.Errorf("status hook env = %v", env)
			}
		})
	}
}

// A workload with no image and no file artifact (a Git-backed platform, such
// as render.GitService) is verified by the commit its release was cut from:
// the status hook's `commit` against the release's, an abbreviation counting.
// A release cut from a dirty tree has no commit to compare.
func TestEnvVerify_CommitAddressedWorkloadComparesCommits(t *testing.T) {
	commit := strings.Repeat("b", 40)
	for _, tc := range []struct {
		name, running string
		dirty         bool
		state         verifyState
		exit          int
	}{
		{"match", commit, false, verifyMatch, exitOK},
		{"abbreviated", commit[:12], false, verifyMatch, exitOK},
		{"drift", strings.Repeat("a", 40), false, verifyDrift, exitWrong},
		{"no commit reported", "", false, verifyUnverified, exitUndetermined},
		{"dirty release", commit, true, verifyUnverified, exitUndetermined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := `{"health":"healthy"}`
			if tc.running != "" {
				status = `{"commit":"` + tc.running + `","health":"healthy"}`
			}
			rt := deploytarget.ExternalRuntime{Status: []string{"status"}, Plan: []string{"plan"}}
			rel := &release.Release{Version: "v1.4.0", RecordOnly: true,
				Provenance: &release.Provenance{Commit: commit, Dirty: tc.dirty}, Git: release.Git{Commit: commit, Dirty: tc.dirty}}
			f := &verifyFixture{
				entities: &KCLEntities{Workloads: []WorkloadEntity{externalWorkload("web", "", rt)}},
				bindings: boundTo(nil),
				releases: oneRelease{rel: rel},
				hooks:    &verifyHooks{status: map[string]string{"web": status}, plan: map[string]int{"web": 0}},
			}
			doc, err := runVerify(t, f, envVerifyOptions{})
			r := rowOf(t, doc, "web")
			if r.Image.State != tc.state {
				t.Fatalf("row image = %+v", r.Image)
			}
			if exitCodeForError(err) != tc.exit {
				t.Errorf("exit %d (%v), want %d", exitCodeForError(err), err, tc.exit)
			}
			want := commit
			if tc.dirty {
				want = ""
			}
			if got := f.hooks.env["web:status"]["FORGE_RELEASE_COMMIT"]; got != want {
				t.Errorf("FORGE_RELEASE_COMMIT = %q, want %q", got, want)
			}
		})
	}
}
