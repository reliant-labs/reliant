package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/release"
)

// pgoProject is a project whose cmd/<bin> dirs exist, the profiled ones with
// a default.pgo.
func pgoProject(t *testing.T, bins []string, profiled ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, b := range bins {
		cmd := filepath.Join(dir, "cmd", b)
		if err := os.MkdirAll(cmd, 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{"main.go": "package main\n"}
		if slices.Contains(profiled, b) {
			files["default.pgo"] = "profile of " + b
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(cmd, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

// cloudEnv is a deployed env running shop's binary; localEnv a dev loop.
func cloudEnv(name string, pgo *PGOConfig) *KCLEntities {
	return &KCLEntities{Project: "shop", Env: name, PGO: pgo, Workloads: []WorkloadEntity{
		clusterWL("api", "gke_acme_prod", "ns", pgoGo("./cmd/shop", nil)),
	}}
}

func localEnv(name string, pgo *PGOConfig) *KCLEntities {
	return &KCLEntities{Project: "shop", Env: name, PGO: pgo, Workloads: []WorkloadEntity{
		hostWL("api", pgoGo("./cmd/shop", nil)),
	}}
}

func renders(envs ...*KCLEntities) func() []envRender {
	return func() []envRender {
		var out []envRender
		for _, e := range envs {
			out = append(out, envRender{env: e.Env, entities: e})
		}
		return out
	}
}

func TestDecidePGO(t *testing.T) {
	preview := cloudEnv("pr-7", pgoOn())
	preview.Preview = &release.ShapePreview{Of: "prod"}
	ephemeral := cloudEnv("e2e", nil)
	ephemeral.Lifecycle = "ephemeral"
	for _, tc := range []struct {
		name   string
		env    *KCLEntities
		others []*KCLEntities
		on     bool
		reason string
		notice bool
	}{
		{name: "prod opts in", env: cloudEnv("prod", pgoOn()), on: true, reason: "env prod opts in"},
		{name: "staging follows prod's opt-in", env: cloudEnv("staging", nil), others: []*KCLEntities{localEnv("dev", nil), cloudEnv("prod", pgoOn())}, on: true, reason: "env prod opts in"},
		{name: "staging's own no wins", env: cloudEnv("staging", pgoOff()), others: []*KCLEntities{cloudEnv("prod", pgoOn())}, reason: "env staging turns it off"},
		{name: "dev never follows prod", env: localEnv("dev", nil), others: []*KCLEntities{cloudEnv("prod", pgoOn())}, reason: "env dev does not opt in"},
		{name: "dev may opt itself in", env: localEnv("dev", pgoOn()), on: true, reason: "env dev opts in"},
		{name: "an e2e env never follows prod", env: ephemeral, others: []*KCLEntities{cloudEnv("prod", pgoOn())}, reason: "env e2e does not opt in"},
		{name: "a preview does not inherit its parent's opt-in", env: preview, others: []*KCLEntities{cloudEnv("prod", pgoOn())}, reason: "env pr-7 does not opt in"},
		{
			name: "nobody declares it: as before, with a notice", env: cloudEnv("prod", nil), others: []*KCLEntities{localEnv("dev", nil), cloudEnv("staging", nil)},
			on: true, reason: "no deployed env declares it", notice: true,
		},
		{
			name: "dev's opt-in changes nothing for staging", env: cloudEnv("staging", nil), others: []*KCLEntities{localEnv("dev", pgoOn()), cloudEnv("prod", nil)},
			on: true, reason: "no deployed env declares it", notice: true,
		},
		{name: "a deployed env declared it and none opts in", env: cloudEnv("prod", nil), others: []*KCLEntities{localEnv("dev", pgoOn()), cloudEnv("staging", pgoOff())}, reason: "no deployed env opts in"},
		{name: "a build that names no env", env: nil, others: []*KCLEntities{cloudEnv("prod", pgoOn())}, on: true, reason: "env prod opts in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := ""
			if tc.env != nil {
				name = tc.env.Env
			}
			got := decidePGO(name, tc.env, renders(tc.others...))
			if got.On != tc.on || !strings.HasPrefix(got.Reason, tc.reason) || (got.Notice != "") != tc.notice {
				t.Errorf("decidePGO = %+v, want on=%v reason %q notice=%v", got, tc.on, tc.reason, tc.notice)
			}
		})
	}
	t.Run("an env that does not render never costs a profile", func(t *testing.T) {
		got := decidePGO("staging", cloudEnv("staging", nil), func() []envRender { return []envRender{{env: "prod", err: errors.New("mid-edit")}} })
		if !got.On || !strings.Contains(got.Reason, "prod") {
			t.Errorf("decidePGO = %+v", got)
		}
	})
}

// The flag each build passes. A profile in use is named on the command line,
// so a machine's GOFLAGS=-pgo=off cannot drop it; a profile the user names
// there is theirs.
func TestResolveBuildPGO_GoFlag(t *testing.T) {
	dir := pgoProject(t, []string{"shop"}, "shop")
	prod, staging, dev := cloudEnv("prod", pgoOn()), cloudEnv("staging", nil), localEnv("dev", nil)
	digest := pgoProfileDigest(dir, "cmd/shop/default.pgo")
	for _, tc := range []struct {
		name, goflags string
		env           *KCLEntities
		flag, record  string
	}{
		{"prod", "-trimpath", prod, "-pgo=auto", digest},
		{"prod on a machine with -pgo=off", "-pgo=off", prod, "-pgo=auto", digest},
		{"prod with the user's profile", "-pgo=/p.pgo", prod, "", ""},
		{"staging, for prod", "-pgo=off", staging, "-pgo=auto", digest},
		{"dev", "-trimpath", dev, "-pgo=off", release.PGOOff},
		{"dev with the user's -pgo=auto", "-pgo=auto", dev, "", digest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOFLAGS", tc.goflags)
			p := resolveBuildPGO(dir, tc.env.Env, "shop", tc.env, renders(prod, staging, dev))
			ts := p.targets(goBuildTargetsFromKCL(tc.env))
			if len(ts) != 1 || ts[0].pgoFlag != tc.flag || ts[0].pgoRecord != tc.record {
				t.Fatalf("target = %+v, want flag %q record %q", ts, tc.flag, tc.record)
			}
			args := goBuildArgs(ts[0], "bin/shop", false, versionInfo{})
			if tc.flag != "" && !slices.Contains(args, tc.flag) {
				t.Errorf("args lack %s: %v", tc.flag, args)
			}
		})
	}
}

// A project with no profile asks no other env and passes no flag.
func TestResolveBuildPGO_NoProfileCostsNothing(t *testing.T) {
	t.Setenv("GOFLAGS", "-trimpath")
	dir := pgoProject(t, []string{"shop"})
	e := cloudEnv("staging", nil)
	p := resolveBuildPGO(dir, "staging", "shop", e, func() []envRender {
		t.Error("rendered the other envs with no profile to decide about")
		return nil
	})
	if ts := p.targets(goBuildTargetsFromKCL(e)); ts[0].pgoFlag != "" || ts[0].pgoRecord != "" {
		t.Errorf("target = %+v", ts[0])
	}
	var out strings.Builder
	p.print(&out)
	if out.String() != "" {
		t.Errorf("printed %q", out.String())
	}
}

func TestBuildPGO_Print(t *testing.T) {
	dir := pgoProject(t, []string{"shop"}, "shop")
	line := func(e *KCLEntities, others ...*KCLEntities) string {
		var out strings.Builder
		resolveBuildPGO(dir, e.Env, "shop", e, renders(others...)).print(&out)
		return out.String()
	}
	if got := line(cloudEnv("staging", nil), cloudEnv("prod", pgoOn())); got != "[build]   PGO on: env prod opts in\n" {
		t.Errorf("staging = %q", got)
	}
	if got := line(localEnv("dev", nil)); got != "[build]   PGO off: env dev does not opt in\n" {
		t.Errorf("dev = %q", got)
	}
	if got := line(cloudEnv("prod", nil)); !strings.Contains(got, "PGO on: no deployed env declares it") || !strings.Contains(got, pgoOptIn) {
		t.Errorf("prod with nothing declared = %q", got)
	}
}

// Images: the project Dockerfile builds every cmd/<bin>, so an env that does
// not opt in turns each profiled one off, except a binary that opts itself in
// and one that shares its build arg. An env that opts in passes no arg.
func TestBuildPGO_DockerArgs(t *testing.T) {
	dir := pgoProject(t, []string{"shop", "my-app", "my_app", "plain"}, "shop", "my-app", "my_app")
	image := func(e *KCLEntities) *KCLEntities {
		e.Workloads = []WorkloadEntity{clusterWL("api", "k3d-x", "ns", pgoDocker(DockerBuild{PGO: map[string]PGOConfig{"./cmd/my-app": *pgoOn()}}))}
		return e
	}
	args := func(e *KCLEntities) (string, map[string]string) {
		p := resolveBuildPGO(dir, e.Env, "shop", e, renders())
		d := e.Workloads[0].Build.Docker
		argv, _ := serviceDockerBuildArgs(&config.ProjectConfig{Name: "shop"}, "svc", "Dockerfile", d, buildOptions{pgo: p}, "", "")
		return strings.Join(argv, " "), p.dockerRecord(d)
	}
	dev := &KCLEntities{Project: "shop", Env: "dev", Lifecycle: "local"}
	got, record := args(image(dev))
	if !strings.Contains(got, "FORGE_PGO_SHOP=off") || strings.Contains(got, "FORGE_PGO_MY_APP") || strings.Contains(got, "FORGE_PGO_PLAIN") {
		t.Errorf("dev args = %s", got)
	}
	if record["./cmd/shop"] != release.PGOOff || !release.ValidDigest(record["./cmd/my-app"]) {
		t.Errorf("dev record = %v", record)
	}
	// An env that turns PGO off reaches the image as one that never opted in.
	got, record = args(image(&KCLEntities{Project: "shop", Env: "staging", PGO: pgoOff()}))
	if !strings.Contains(got, "FORGE_PGO_SHOP=off") || record["./cmd/shop"] != release.PGOOff {
		t.Errorf("staging args = %s, record %v", got, record)
	}
	got, record = args(image(&KCLEntities{Project: "shop", Env: "prod", PGO: pgoOn()}))
	if strings.Contains(got, "FORGE_PGO") || !release.ValidDigest(record["./cmd/shop"]) {
		t.Errorf("prod args = %s, record %v", got, record)
	}
}

func TestBuildPGO_VariantFlags(t *testing.T) {
	t.Setenv("GOFLAGS", "-pgo=off")
	dir := pgoProject(t, []string{"shop"}, "shop")
	prod := cloudEnv("prod", pgoOn())
	p := resolveBuildPGO(dir, "prod", "shop", prod, renders())
	g := &GoBuild{Cmd: "./cmd/shop", Flags: []string{"-trimpath"}}
	if got := p.variantFlags(g, BuildVariant{}); !slices.Equal(got, []string{"-pgo=auto", "-trimpath"}) {
		t.Errorf("variant flags = %v", got)
	}
	if got := p.variantFlags(g, BuildVariant{EnvAtBuild: map[string]string{"GOFLAGS": "-pgo=off"}}); !slices.Equal(got, g.Flags) {
		t.Errorf("the variant's own -pgo must win, got %v", got)
	}
}

// Bundle.pgo is the default of the env's builds, field by field; a build's own
// answer wins, and one workload's opt-in answers for another that says nothing.
func TestResolvePGOBinaries_FollowsTheEnv(t *testing.T) {
	env := pgoOn()
	env.FromEnv, env.Since, env.MinWeight = "prod", "72h", "10s"
	got := pgoByPackage(t, &KCLEntities{Env: "staging", PGO: env, Workloads: []WorkloadEntity{
		clusterWL("api", "k3d-x", "ns", pgoGo("./cmd/shop", nil)),
		clusterWL("ctl", "k3d-x", "ns", pgoGo("./cmd/ctl", &PGOConfig{Enabled: pgoOff().Enabled, Since: "24h"})),
	}})
	shop, ctl := got["./cmd/shop"].PGO, got["./cmd/ctl"].PGO
	if shop.Choice == nil || !*shop.Choice || shop.FromEnv != "prod" || shop.Since.Hours() != 72 {
		t.Errorf("shop = %+v, want the env's", shop)
	}
	if ctl.Enabled || ctl.Since.Hours() != 24 || ctl.FromEnv != "prod" {
		t.Errorf("ctl = %+v, want its own enabled and since", ctl)
	}
	got = pgoByPackage(t, &KCLEntities{Env: "dev", Workloads: []WorkloadEntity{
		clusterWL("api", "k3d-x", "ns", pgoGo("./cmd/shop", nil)),
		clusterWL("worker", "k3d-x", "ns", pgoGo("./cmd/shop", pgoOn())),
	}})
	if c := got["./cmd/shop"].PGO.Choice; c == nil || !*c {
		t.Errorf("one workload's opt-in was lost: %+v", got)
	}
}

// The deploy warning reads the release's record.
func TestPGOPromotionNote(t *testing.T) {
	dir := pgoProject(t, []string{"shop"}, "shop")
	digest := pgoProfileDigest(dir, "cmd/shop/default.pgo")
	rel := func(state string) *release.Release {
		r := &release.Release{Version: "v2"}
		if state != "" {
			r.PGO = map[string]release.ImagePGO{"ghcr.io/acme/shop": {Binaries: map[string]string{"./cmd/shop": state}}}
		}
		return r
	}
	prod := cloudEnv("prod", pgoOn())
	if got := pgoPromotionNote("prod", prod, rel(release.PGOOff)); !strings.Contains(got, "release v2 was built without the profile of ./cmd/shop") || !strings.Contains(got, "forge env build prod") {
		t.Errorf("built without = %q", got)
	}
	if got := pgoPromotionNote("prod", prod, rel(digest)); got != "" {
		t.Errorf("built with a profile = %q", got)
	}
	// Not recorded is not "built without": nobody is warned about it.
	if got := pgoPromotionNote("prod", prod, rel("")); got != "" {
		t.Errorf("nothing recorded = %q", got)
	}
	if got := pgoPromotionNote("staging", cloudEnv("staging", nil), rel(release.PGOOff)); got != "" {
		t.Errorf("an env that does not opt in = %q", got)
	}
}

// The record travels from the build state into the release, and only for an
// image whose digest the release holds.
func TestHarvestReleasePGO(t *testing.T) {
	dir := t.TempDir()
	digest := "sha256:" + strings.Repeat("a", 64)
	want := map[string]string{"./cmd/shop": release.PGOOff}
	if err := WriteBuildState(dir, "staging", BuildState{Image: "ghcr.io/acme/shop", Tag: "v1", Pushed: true, Digest: digest, PGO: want}); err != nil {
		t.Fatal(err)
	}
	artifacts := harvestReleaseArtifacts(dir, "staging")
	got := harvestReleasePGO(dir, "staging", artifacts)
	if got["ghcr.io/acme/shop"].Binaries["./cmd/shop"] != release.PGOOff || release.ValidatePGO(got) != nil {
		t.Errorf("harvested %v", got)
	}
	if got := harvestReleasePGO(dir, "staging", nil); got != nil {
		t.Errorf("recorded an image the release does not hold: %v", got)
	}
}

// A hosted cut sends the record beside the release, never inside a snapshot
// document an older control plane would refuse, and reads back what a control
// plane returns.
func TestHostedCutSendsPGOBesideTheRelease(t *testing.T) {
	t.Parallel()
	r := release.Release{
		Version: "v1", Project: "p",
		Artifacts: map[string]release.Artifact{"api": {
			Kind: release.KindOCI, Mode: release.ModeShared,
			Digests: map[string]string{release.SharedVariant: "sha256:" + strings.Repeat("a", 64)},
		}},
		PGO: map[string]release.ImagePGO{"api": {Binaries: map[string]string{"./cmd/shop": release.PGOOff}}},
	}
	fake := &snapshotCaller{}
	if _, err := (&hostedStore{client: fake}).Cut(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(fake.cut["pgo"])
	if string(sent) != `{"api":{"binaries":{"./cmd/shop":"off"}}}` {
		t.Errorf("pgo = %s", sent)
	}

	snapshot := snapshotCatalogRelease(t)
	snapshot.PGO = r.PGO
	fake = &snapshotCaller{capable: true}
	if _, err := (&hostedStore{client: fake}).Cut(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(fake.cut["snapshotRelease"])
	if strings.Contains(string(doc), `"pgo"`) || fake.cut["pgo"] == nil {
		t.Errorf("the record must ride beside the snapshot document: %s, pgo %v", doc, fake.cut["pgo"])
	}

	row := wireRelease{Version: "v1", Artifacts: releaseToWire(r), PGO: r.PGO}
	if got, err := releaseFromWire(row); err != nil || got.PGO["api"].Binaries["./cmd/shop"] != release.PGOOff {
		t.Errorf("read back = %v, %v", got.PGO, err)
	}
	row.PGO = map[string]release.ImagePGO{"api": {Binaries: map[string]string{"./cmd/shop": "on"}}}
	if got, err := releaseFromWire(row); err != nil || got.PGO != nil {
		t.Errorf("a malformed record must be dropped: %v, %v", got.PGO, err)
	}
}
