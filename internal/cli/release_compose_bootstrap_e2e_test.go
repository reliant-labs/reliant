//go:build e2e

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/pkg/release"
)

// TestE2ENightlySnapshotBootstrapBindsGoConsumerToProjectImage runs the release
// train's cut, `forge env build <env> --release <v> --no-generate
// --snapshot-bootstrap --target all`, through the real binary on a project
// whose one workload is a Go consumer of the project image (a GoBuild
// workload on a cluster), and requires the complete sealed snapshot to be
// recorded.
//
// WHY THIS EXISTS. The composition step (release_compose_outputs.go) binds
// each selected consumer to an output THIS invocation built. Its unit tests
// hand finishComposition buildResults they wrote themselves, so they never saw
// what buildParallel really returns: the project image's Go recipes trimmed
// (withTrimpath, #1380). The expected recipe was untrimmed, every Go consumer
// was refused with "lacks this invocation's immutable output", and the first
// real snapshot cut found it (control-plane v1.48.0-rc.2; fixed by #3304).
// Only the real path from `go build` through `docker build`/push to the
// composition shows what buildParallel returns, so this drives it end to end.
//
// Real: the KCL render, the host `go build`, `docker build` of the project
// image, the push to an OCI registry, the digest capture, the composition and
// the seal. Faked: the control plane (the hosted-ledger tests' fake, with the
// snapshot-seal capabilities) and the registry (an in-process OCI registry on
// a loopback port, which docker pushes to over plain HTTP).
func TestE2ENightlySnapshotBootstrapBindsGoConsumerToProjectImage(t *testing.T) {
	t.Parallel() // its own project, ledger, registry and control plane; binary shared via sync.Once
	requireTool(t, "git", "go")
	requireDockerDaemon(t)
	forgeBin := buildforgeBinary(t)

	// The hosted-ledger tests' fake control plane, plus what a snapshot cut
	// needs of a control plane: the snapshot capabilities, a CutRelease that
	// keeps the snapshot release document, and a RecordBundle that holds the
	// sealed bundle to the server's own checks (the snapshot layer, and the
	// cut -> seal association), as TestCompositionNativeBootstrapWorkerAndStaleBase's does.
	deploy := newFakeDeployService(map[string]string{})
	var sealed []release.BundleDoc
	cpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var body map[string]json.RawMessage
		_ = json.Unmarshal(raw, &body)
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch r.URL.Path {
		case "/" + cloud.ProcGetOrganization:
			reply(cloud.OrganizationReply(sbomE2EOrg))
			return
		case "/" + procDeployCapabilities:
			reply(map[string]any{"snapshotSchemaVersions": []string{release.SnapshotSchema}, "immutableSnapshotSeals": true, "frozenPromotionBundles": true})
			return
		case "/" + procCutRelease:
			if doc, ok := body["snapshotRelease"]; ok {
				var version string
				_ = json.Unmarshal(body["version"], &version)
				rel, err := snapshotReleaseFromJSON(doc, version)
				if err != nil {
					connectErr(w, http.StatusBadRequest, "invalid_argument", err.Error())
					return
				}
				deploy.mu.Lock()
				deploy.calls = append(deploy.calls, r.URL.Path)
				if prior, ok := deploy.releases[version]; ok {
					old, _ := snapshotReleaseFromJSON(prior.SnapshotRelease, version)
					if err := release.CheckRecut(old, rel); err != nil {
						deploy.mu.Unlock()
						connectErr(w, http.StatusConflict, "already_exists", err.Error())
						return
					}
				}
				wr := wireRelease{ID: "rel-" + version, Version: version, SnapshotRelease: doc}
				deploy.releases[version] = wr
				deploy.mu.Unlock()
				reply(map[string]any{"release": wr, "created": true})
				return
			}
		case "/controlplane.v1.DeployService/RecordBundle":
			var config, manifest, layer []byte
			_ = json.Unmarshal(body["config"], &config)
			_ = json.Unmarshal(body["manifest"], &manifest)
			_ = json.Unmarshal(body["manifestsLayer"], &layer)
			doc, err := release.DecodeBundleDoc(config)
			if err == nil && doc.Snapshot != nil {
				var repo string
				_ = json.Unmarshal(body["repository"], &repo)
				deploy.mu.Lock()
				defer deploy.mu.Unlock()
				deploy.calls = append(deploy.calls, r.URL.Path)
				wr, ok := deploy.releases[doc.Release]
				if !ok {
					connectErr(w, http.StatusBadRequest, "invalid_argument", "that version has not been cut")
					return
				}
				cut, err := snapshotReleaseFromJSON(wr.SnapshotRelease, doc.Release)
				if err == nil {
					err = release.ValidateSnapshotLayer(*doc.Snapshot, layer)
				}
				digest := release.SpecDigest(manifest)
				if err == nil {
					err = release.CheckSnapshotSeal(cut, doc, release.SnapshotSeal{Release: doc.Release, Project: doc.Project, Environment: doc.Env, SnapshotDigest: doc.SnapshotDigest, BundleDigest: digest})
				}
				if err != nil {
					t.Errorf("the control plane refuses the sealed snapshot: %v", err)
					connectErr(w, http.StatusBadRequest, "invalid_argument", err.Error())
					return
				}
				sealed = append(sealed, doc)
				reply(map[string]any{"bundle": map[string]any{
					"id": fmt.Sprintf("bundle-%d", len(sealed)), "environmentId": "env-prod-id", "releaseVersion": doc.Release,
					"digest": digest, "reference": repo + "@" + digest, "configDigest": doc.ConfigDigest, "shape": doc.Shape,
					"snapshot": doc.Snapshot, "snapshotDigest": doc.SnapshotDigest, "createdAt": "2026-12-01T00:00:00Z",
				}, "created": true})
				return
			}
		}
		deploy.ServeHTTP(w, r)
	}))
	t.Cleanup(cpSrv.Close)
	regSrv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(regSrv.Close)
	regURL, err := url.Parse(regSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// docker treats 127.0.0.0/8 as an insecure registry, so it pushes there
	// over plain HTTP with no daemon configuration.
	image := regURL.Host + "/compboot"

	state := t.TempDir()
	policy := filepath.Join(state, "storage.json")
	// The host disk reserve guards a developer machine's disk, not this
	// test's subject; a shared e2e runner may be below the default.
	if err := os.WriteFile(policy, []byte(`{"host_reserve_gib": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"COMPBOOT_CP_TOKEN=rlat_e2e",
		"FORGE_HOME=" + filepath.Join(state, "home"),
		"FORGE_LEDGER_HOME=" + filepath.Join(state, "ledger"),
		"FORGE_VULN_DB_DIR=" + filepath.Join(state, "vulndb"),
		"FORGE_SBOM_CACHE=" + filepath.Join(state, "sbom-cache"),
		"FORGE_STORAGE_POLICY=" + policy,
		// The binary under test is a source build; the fixture pins none.
		allowVersionSkewEnv + "=1",
		"GOFLAGS=",
		"GIT_AUTHOR_NAME=forge e2e", "GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=forge e2e", "GIT_COMMITTER_EMAIL=e2e@example.com",
	}
	calls := func() string {
		deploy.mu.Lock()
		defer deploy.mu.Unlock()
		return strings.Join(deploy.calls, ",")
	}
	run := func(dir string, name string, args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = goexec.WithTrimpath(append(os.Environ(), env...))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(dir string, name string, args ...string) {
		t.Helper()
		if out, err := run(dir, name, args...); err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
	}

	project := t.TempDir()
	// Every tag this build writes to the daemon, removed by exact name.
	t.Cleanup(func() {
		out, _ := exec.Command("docker", "image", "ls", "--format", "{{.Repository}}:{{.Tag}}", image).Output()
		for _, ref := range strings.Fields(string(out)) {
			_ = exec.Command("docker", "image", "rm", "--force", ref).Run()
		}
	})
	files := map[string]string{
		"forge.yaml": "name: compboot\nmodule_path: example.com/compboot\n",
		"go.mod":     "module example.com/compboot\n\ngo 1.23\n",
		"cmd/compboot/main.go": `package main

import "fmt"

func main() { fmt.Println("compboot") }
`,
		// The COPY pattern: the image ships the binary forge built on the host.
		"Dockerfile":         "FROM scratch\nCOPY bin/compboot /app/compboot\nENTRYPOINT [\"/app/compboot\"]\n",
		".dockerignore":      ".git\n.forge\n",
		".gitignore":         ".forge/\nbin/\n**/kcl.mod.lock\n",
		"deploy/kcl/kcl.mod": "[package]\nname = \"compboot\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n\n[dependencies]\n",
		"deploy/kcl/prod/main.k": fmt.Sprintf(`import forge
import forge.workloads as fw

_target = forge.ClusterTarget {cluster = "k3d-compboot", namespace = "app", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "compboot"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = %q, token_env = "COMPBOOT_CP_TOKEN", registry_host = %q}
    workloads = [fw.Workload {
        name = "api"
        image = %q
        build = forge.GoBuild {cmd = "./cmd/compboot", output_name = "compboot"}
        release_dependencies = {}
        runtime = forge.OnCluster {target = _target}
    }]
})
`, cpSrv.URL, regURL.Host, image),
	}
	for name, body := range files {
		p := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must(project, "git", "init", "--quiet", "--initial-branch=main")
	must(project, "git", "add", "-A")
	must(project, "git", "commit", "--quiet", "--no-verify", "-m", "a Go consumer of the project image")
	must(project, "git", "remote", "add", "origin", "https://github.com/acme/compboot.git")

	// control-plane's rc-train cut, verbatim (scripts/rc/build-argv.sh there).
	out, err := run(project, forgeBin, "env", "build", "prod", "--release", "v0.1.0", "--no-generate", "--snapshot-bootstrap", "--target", "all")
	if err != nil {
		t.Fatalf("the snapshot bootstrap cut failed: %v\n%s\ncontrol plane calls: %s", err, out, calls())
	}

	deploy.mu.Lock()
	docs := append([]release.BundleDoc(nil), sealed...)
	deploy.mu.Unlock()
	if len(docs) != 1 {
		t.Fatalf("sealed %d snapshot bundles, want 1\n%s\ncontrol plane calls: %s", len(docs), out, calls())
	}
	snap := docs[0].Snapshot
	if snap == nil {
		t.Fatalf("the sealed bundle carries no snapshot\n%s", out)
	}
	bound := false
	for _, b := range snap.Bindings {
		if b.Consumer.Workload != "api" {
			continue
		}
		a, ok := snap.Artifacts[b.Artifact]
		if !ok {
			t.Fatalf("api's binding %s names no artifact in the snapshot", b.Artifact)
		}
		if !strings.HasPrefix(a.Location, image) || !strings.HasPrefix(a.Content, "sha256:") {
			t.Errorf("api is bound to %s %s, want the project image %s this cut pushed, by digest", a.Location, a.Content, image)
		}
		bound = true
	}
	if !bound {
		t.Fatalf("the snapshot binds nothing to the Go consumer api: %+v\n%s", snap.Bindings, out)
	}
}
