package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kclrender"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

func TestDispatchRuntime_External(t *testing.T) {
	rt, err := dispatchRuntime("api", json.RawMessage(`{"type":"external","status":["./status"],"deploy":["helm","upgrade"],"plan":null,"env":{"A":"1"},"pass_env":true,"timeout":60,"platform":"arm64"}`))
	if err != nil {
		t.Fatal(err)
	}
	x := rt.External
	if rt.Type != RuntimeExternal || x == nil || x.Plan != nil || len(x.Deploy) != 2 || !x.PassEnv || x.Timeout != 60 || x.ImagePlatform() != "arm64" {
		t.Fatalf("decoded %+v / %+v", rt, x)
	}
	// The Go half of the schema's checks runs on decode.
	if _, err := dispatchRuntime("api", json.RawMessage(`{"type":"external","deploy":[]}`)); err == nil || !strings.Contains(err.Error(), "empty argv") {
		t.Errorf("an empty hook must be refused at decode, got %v", err)
	}
}

type mapResolver map[string]string

func (m mapResolver) Resolve(name string) (string, bool) { v, ok := m[name]; return v, ok }

func TestExternalSpecFor_PassEnv(t *testing.T) {
	w := WorkloadEntity{
		Name:    "api",
		Runtime: RuntimeEntity{Type: RuntimeExternal, External: &deploytarget.ExternalRuntime{PassEnv: true}},
		Spec: deployv1alpha1.WorkloadSpec{Image: "ghcr.io/acme/api@sha256:aa", Env: []deployv1alpha1.EnvVar{
			{Name: "LOG_LEVEL", Value: "info"},
			{Name: "DB_PASSWORD", SecretRef: &deployv1alpha1.SecretKeyRef{Name: "db", Key: "password"}},
			{Name: "API_KEY", SecretRef: &deployv1alpha1.SecretKeyRef{Name: "api", Key: "key"}},
		}},
	}
	var warn bytes.Buffer
	s := externalSpecFor("prod", w, &KCLEntities{Project: "acme"}, mapResolver{"DB_PASSWORD": "s3cret"}, &warn)
	if s.Project != "acme" || s.EnvName != "prod" || s.Image != "ghcr.io/acme/api@sha256:aa" {
		t.Errorf("spec = %+v", s)
	}
	if s.WorkloadEnv["LOG_LEVEL"] != "info" || s.WorkloadEnv["DB_PASSWORD"] != "s3cret" {
		t.Errorf("workload env = %v", s.WorkloadEnv)
	}
	if _, passed := s.WorkloadEnv["API_KEY"]; passed {
		t.Error("an unresolved secret must not be passed (empty would read as a real value)")
	}
	if !strings.Contains(warn.String(), "API_KEY") {
		t.Errorf("an unresolved secret must be named; warned %q", warn.String())
	}
	w.Runtime.External.PassEnv = false
	if s := externalSpecFor("prod", w, nil, mapResolver{}, nil); s.WorkloadEnv != nil {
		t.Errorf("pass_env off must pass nothing, got %v", s.WorkloadEnv)
	}
}

func TestBuildDeployGroups_ExternalGroup(t *testing.T) {
	rt := deploytarget.ExternalRuntime{Deploy: []string{"./deploy.sh"}}
	entities := &KCLEntities{Project: "acme", Workloads: []WorkloadEntity{
		{Name: "api", Runtime: RuntimeEntity{Type: RuntimeExternal, External: &rt}, Spec: deployv1alpha1.WorkloadSpec{Image: "ghcr.io/acme/api@sha256:aa"}},
		{Name: "worker", Runtime: RuntimeEntity{Type: RuntimeExternal, External: &deploytarget.ExternalRuntime{}}, Spec: deployv1alpha1.WorkloadSpec{Image: "ghcr.io/acme/worker:v1"}},
	}}
	groups, err := buildDeployGroupsForEnv("prod", entities, "acme", "v1.2.3", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].ProviderID != deploytarget.ExternalProviderID || len(groups[0].Services) != 2 {
		t.Fatalf("groups = %+v", groups)
	}
	stampExternalRelease(kclrender.WithRelease(context.Background(), "v1.2.3"), entities, groups, nil, false, io.Discard)
	api := groups[0].Services[0].External
	if api.Workload != "api" || api.EnvName != "prod" || api.Version != "v1.2.3" || api.Release != "v1.2.3" || api.Digest() != "sha256:aa" {
		t.Errorf("api spec = %+v", api)
	}
	if !groups[0].Services[1].External.Runtime.RecordOnly() {
		t.Error("worker binds no hooks: record-only")
	}
}

// The artifact a hook is handed is the one file the release recorded for the
// workload, with this checkout's copy only when its bytes are the release's;
// several files name none.
func TestExternalArtifactFor(t *testing.T) {
	project := t.TempDir()
	ensureLedgerReady(t, project)
	writeArtifactFixture(t, filepath.Join(project, "ios", "build", "Acme.ipa"), "ipa-bytes")
	entities := &KCLEntities{Workloads: []WorkloadEntity{
		{Name: "ios-app", Build: BuildConfigEntity{Type: "shell", Shell: &ShellBuild{Cmd: "true", Cwd: "ios"}, Outputs: []BuildOutput{{Path: "build/Acme.ipa"}}}},
	}}
	file := func(integrity string) release.Artifact {
		return release.Artifact{Kind: release.KindFile, Mode: release.ModeShared, Version: "1234", URI: "https://x/1234", Integrity: integrity}
	}
	rel := &release.Release{Version: "v1", Artifacts: map[string]release.Artifact{
		"ios-app/build/Acme.ipa": file(sha256Hex(t, "ipa-bytes")),
		"web/dist/app.tgz":       file(sha256Hex(t, "other")),
	}}
	var warn bytes.Buffer
	got := externalArtifactFor(context.Background(), project, "ios-app", rel, entities, true, &warn)
	want := &deploytarget.ExternalArtifact{Name: "ios-app/build/Acme.ipa", Version: "1234", URI: "https://x/1234",
		Integrity: sha256Hex(t, "ipa-bytes"), File: filepath.Join(project, "ios", "build", "Acme.ipa")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("artifact = %+v, want %+v", got, want)
	}

	if warn.Len() != 0 {
		t.Errorf("the checkout holds the release's bytes, yet it warned %q", warn.String())
	}

	// Rebuilt since the release (or a rollback to an older one): the
	// checkout's bytes are not the release's, so no file is handed over, and
	// the deploy says so before the hook runs, naming where the bytes are.
	rel.Artifacts["ios-app/build/Acme.ipa"] = file(sha256Hex(t, "the released bytes"))
	if got := externalArtifactFor(context.Background(), project, "ios-app", rel, entities, true, &warn); got == nil || got.File != "" {
		t.Fatalf("a checkout file that is not the release's was handed to the hook: %+v", got)
	}
	if w := warn.String(); !strings.Contains(w, "FORGE_ARTIFACT_FILE is empty") || !strings.Contains(w, "https://x/1234") || !strings.Contains(w, "release v1") {
		t.Errorf("a missing release file must be warned about with its URI, got %q", w)
	}

	// Two files for one workload: no guess.
	rel.Artifacts["ios-app/build/Acme.dSYM.zip"] = file(sha256Hex(t, "dsym"))
	warn.Reset()
	if got := externalArtifactFor(context.Background(), project, "ios-app", rel, entities, true, &warn); got != nil {
		t.Fatalf("two files: got %+v, want none", got)
	}
	if !strings.Contains(warn.String(), "records 2 files") {
		t.Errorf("warned %q", warn.String())
	}
	if got := externalArtifactFor(context.Background(), project, "api", rel, entities, true, &warn); got != nil {
		t.Errorf("a workload the release records no file for got %+v", got)
	}
}

// A deploy to a release hands each external workload the file the release
// recorded for it, read from the ledger once for the whole deploy.
func TestStampExternalRelease_HandsTheReleaseArtifactToTheHooks(t *testing.T) {
	rt := deploytarget.ExternalRuntime{Deploy: []string{"./upload.sh"}}
	entities := &KCLEntities{Project: "acme", Workloads: []WorkloadEntity{
		{Name: "ios-app", Runtime: RuntimeEntity{Type: RuntimeExternal, External: &rt}},
		{Name: "edge", Runtime: RuntimeEntity{Type: RuntimeExternal, External: &rt}},
	}}
	groups, err := buildDeployGroupsForEnv("prod", entities, "acme", "v2", false)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	reader := func(_ context.Context, version string) (*release.Release, error) {
		reads++
		return &release.Release{Version: version, Artifacts: map[string]release.Artifact{
			"ios-app/build/Acme.ipa": {Kind: release.KindFile, Mode: release.ModeShared, Version: "1234", Integrity: "sha256:" + strings.Repeat("c", 64)},
		}}, nil
	}
	stampExternalRelease(kclrender.WithRelease(context.Background(), "v2"), entities, groups, reader, false, io.Discard)
	byName := map[string]*deploytarget.ExternalSpec{}
	for _, s := range groups[0].Services {
		byName[s.Name] = s.External
	}
	if a := byName["ios-app"].Artifact; a == nil || a.Name != "ios-app/build/Acme.ipa" || a.Version != "1234" || !byName["ios-app"].AddressedByVersion() {
		t.Errorf("ios-app artifact = %+v", a)
	}
	if a := byName["edge"].Artifact; a != nil {
		t.Errorf("edge has no file in the release, got %+v", a)
	}
	if reads != 1 {
		t.Errorf("read the release %d times, want once per deploy", reads)
	}
}
