//go:build e2e && ml_serving_e2e

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// The model the e2e serves: facebook/opt-125m at a pinned revision (~251 MB,
// no safetensors on main, so the pickle weights; `forge ml model push` warns).
const (
	mlServingHFRepo     = "facebook/opt-125m"
	mlServingHFRevision = "27dcfa74d334bc871f3234de431e71c6eeba5dd6"
	// The CPU vLLM image, by digest (amd64, AVX2 works with --dtype float32).
	mlServingVLLMDigestRef = "vllm/vllm-openai-cpu@sha256:b14c3a46a4b08852b32528643e070d57f3731cccb0fa33ef86d4f3b3f8ac36c4"
	mlServingVLLMTag       = "vllm/vllm-openai-cpu:v0.34.0-x86_64"
	// Optional: a directory holding the model files, instead of downloading.
	mlServingModelDirEnv = "FORGE_ML_SERVING_MODEL_DIR"
	// Optional: leave the cluster up after the run, to debug it.
	mlServingKeepEnv = "FORGE_ML_SERVING_KEEP"
	// The regressed candidate's context: every "long" eval prompt (55+ tokens)
	// is refused, every "short" one still fits.
	mlServingRegressedMaxModelLen = "48"
)

var mlServingModelFiles = []string{
	"config.json", "generation_config.json", "merges.txt", "special_tokens_map.json",
	"tokenizer_config.json", "vocab.json", "pytorch_model.bin",
}

// TestE2EMLServingKServeCPU is the model-release path of ml-mvp §2, once, on
// a real throwaway k3d cluster with no GPU and no paid API:
//
//  1. `forge cluster up dev` installs cert-manager and KServe (Standard mode)
//     from the env's declared forge.Install charts (decision 45);
//  2. a modelcar image and a ModelPack (`forge ml model push`) are pushed to
//     the cluster's registry and declared by digest in a forge.Model; the
//     serving group is the customer's own ServingRuntime + InferenceService
//     YAML in a forge.Manifests with stamp_release and release_inputs;
//  3. release v1 is cut and deployed to dev, then promoted to staging (the
//     same release, no rebuild): the InferenceService is Ready, the predictor
//     pod runs the modelcar by digest, the object carries the release stamp,
//     the release records the model, and a completion succeeds;
//  4. a load of ≥ 50 completions, then `forge obs check staging --json`;
//  5. the eval gate: the harness runs as a Job (`forge ml eval run`), a
//     regressed candidate v2 fails `forge ml eval check` on its segment, the
//     verdict refuses `env deploy staging v2 --gate` when staging opts the
//     suite into required_gates and is display-only when it does not, and a
//     good v3 passes.
//
// Opt-in, because it pulls ~2 GB of images and starts vLLM on CPU. The opt-in
// is the ml_serving_e2e build tag, not an env var: e2e-suite.yml's shards
// compile -tags e2e alone, so the test is never selected there, rather than
// selected and skipped (its coverage ledger allows no skips). ci.yml's
// `go vet -tags e2e,ml_serving_e2e` keeps it compiling:
//
//	FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e,ml_serving_e2e -count=1 -timeout 90m -run TestE2EMLServing ./internal/cli/
//
// The cluster and its registry are named uniquely, created through their own
// kubeconfig file and deleted by exact name. The machine's kubeconfig is
// never read or written.
func TestE2EMLServingKServeCPU(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster and serves a model on CPU")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireK3dImages(t) // and a docker daemon

	h := newMLServingHarness(t)
	defer h.phase("total")()

	// ── 0. Inputs on the host: the model files, the vLLM image ───────────
	done := h.phase("inputs")
	modelDir := mlServingModelDir(t)
	h.ensureVLLMImage()
	done()

	// ── 1. The cluster and its add-ons, as dev declares them ─────────────
	done = h.phase("cluster up (cert-manager + KServe)")
	h.writeFixture(fixtureValues{maxModelLen: "512"})
	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-serving", "fmlserve")
	// The cluster itself is created here, from the same k3d config forge
	// reads, with a generous timeout: on a loaded host forge's create gives
	// k3d's client 10s before cancelling it, which can leave the server
	// load balancer unconfigured. `cluster up` then adopts the cluster and
	// installs the add-ons, which is the subject.
	h.run("k3d", "registry", "create", h.cluster+"-registry", "--delete-enabled",
		"--port", fmt.Sprintf("0.0.0.0:%d", h.regPort))
	h.run("k3d", append([]string{"cluster", "create", "--config", filepath.Join(h.projectDir, "deploy", "k3d-"+h.cluster+".yaml"),
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false", "--wait", "--timeout", "5m"},
		testdocker.K3dRuntimeLabels("cli-k3d-ml-serving")...)...)
	writeKubeconfig := h.run("k3d", "kubeconfig", "get", h.cluster)
	mlServeWriteFileE2E(h.t, h.kubeconfig, writeKubeconfig)
	h.forge("cluster", "up", "dev", "--wait")
	h.assertKServeStandard()
	done()

	done = h.phase("k3d image import (vLLM)")
	h.run("k3d", "image", "import", "-c", h.cluster, mlServingVLLMTag)
	done()

	// ── 2. The artifacts, by digest ──────────────────────────────────────
	done = h.phase("modelcar + ModelPack + harness push")
	h.modelcarRef = h.buildAndPush("modelcar", "mlserve/opt-modelcar", func(dir string) {
		mlServeCopyDirE2E(t, modelDir, filepath.Join(dir, "models"))
	})
	var pushed struct {
		Ref    string `json:"ref"`
		Digest string `json:"digest"`
	}
	mlServeMustJSON(t, h.forge("ml", "model", "push", modelDir, "--name", "opt",
		"--repository", h.localRepo("mlserve/models/opt"), "--json"), &pushed)
	h.modelPackRef, h.modelPackDigest = pushed.Ref, pushed.Digest
	h.harnessRef = h.buildAndPush("harness", "mlserve/eval-harness", func(dir string) {
		mlServeCopyFileE2E(t, filepath.Join(h.projectDir, "evals", "dataset.jsonl"), filepath.Join(dir, "dataset.jsonl"))
	})
	t.Logf("modelcar %s\nModelPack %s\nharness %s", h.modelcarRef, h.modelPackRef, h.harnessRef)
	done()

	// ── 3. v1: cut once, deploy dev, promote the same release to staging ─
	good := fixtureValues{maxModelLen: "512"}
	done = h.phase("v1 cut + deploy dev")
	h.writeFixture(good)
	h.forge("env", "build", "dev", "--release", "v1")
	h.forge("env", "deploy", "dev", "v1", "--yes")
	done()
	done = h.phase("v1 promote staging")
	h.forge("env", "deploy", "staging", "v1", "--yes")
	done()

	for _, ns := range []string{"ml-dev", "ml-staging"} {
		h.assertServing(ns, "v1")
	}
	var shown struct {
		Models []struct {
			Name           string `json:"name"`
			Digest         string `json:"digest"`
			ModelcarDigest string `json:"modelcar_digest"`
		} `json:"models"`
	}
	mlServeMustJSON(t, h.forge("env", "releases", "show", "staging", "v1", "--json"), &shown)
	if len(shown.Models) != 1 || shown.Models[0].Name != "opt" ||
		shown.Models[0].Digest != h.modelPackDigest || shown.Models[0].ModelcarDigest != mlServeDigestOf(h.modelcarRef) {
		t.Errorf("release v1 does not record model opt by its ModelPack %s and modelcar %s: %+v",
			h.modelPackDigest, mlServeDigestOf(h.modelcarRef), shown.Models)
	}

	// ── 4. Load, then the inference SLIs ─────────────────────────────────
	done = h.phase("load (60 completions) + obs check")
	h.load("ml-staging", 60)
	h.obsCheck("staging")
	done()

	// ── 5. The eval gate ─────────────────────────────────────────────────
	done = h.phase("eval baseline (staging v1)")
	baseline := h.evalRun("staging", "ml-staging")
	done()

	done = h.phase("v2 (regressed) cut + deploy dev + eval")
	regressed := fixtureValues{maxModelLen: mlServingRegressedMaxModelLen}
	h.writeFixture(regressed)
	h.forge("env", "build", "dev", "--release", "v2")
	h.forge("env", "deploy", "dev", "v2", "--yes")
	cand := h.evalRun("dev", "ml-dev")
	verdictV2, code := h.evalCheck("dev", cand, baseline)
	if code != 1 || verdictV2.Verdict != "regressed" || !mlServeContainsStr(verdictV2.Failing, "long/exact_match") {
		t.Errorf("v2 eval check: exit %d verdict %q failing %v; want exit 1, regressed, long/exact_match failing",
			code, verdictV2.Verdict, verdictV2.Failing)
	}
	done()

	done = h.phase("v2 gate: refused with the opt-in, admitted without")
	h.writeFixture(withGates(regressed, true))
	out, err := h.forgeErr("env", "deploy", "staging", "v2", "--yes", "--gate", verdictV2.path)
	if err == nil || !strings.Contains(out, "required_gate_failed") {
		t.Errorf("staging opts eval:opt-exact into required_gates, yet a regressed verdict was not refused required_gate_failed (err=%v):\n%s", err, out)
	}
	h.assertRelease("ml-staging", "v1")
	h.writeFixture(regressed)
	h.forge("env", "deploy", "staging", "v2", "--yes", "--gate", verdictV2.path)
	h.assertRelease("ml-staging", "v2")
	done()

	done = h.phase("v3 (good) cut + deploy dev + eval + gated promote")
	h.writeFixture(good)
	h.forge("env", "build", "dev", "--release", "v3")
	h.forge("env", "deploy", "dev", "v3", "--yes")
	cand = h.evalRun("dev", "ml-dev")
	verdictV3, code := h.evalCheck("dev", cand, baseline)
	if code != 0 || verdictV3.Verdict != "pass" {
		t.Errorf("v3 eval check: exit %d verdict %q (%s); want 0 pass", code, verdictV3.Verdict, verdictV3.Reason)
	}
	h.writeFixture(withGates(good, true))
	h.forge("env", "deploy", "staging", "v3", "--yes", "--gate", verdictV3.path)
	h.assertServing("ml-staging", "v3")
	done()
}

// ── harness ─────────────────────────────────────────────────────────────

type mlServingHarness struct {
	t          *testing.T
	forgeBin   string
	cluster    string
	kctx       string
	kubeconfig string
	ledger     string
	regPort    int
	projectDir string
	fixture    string

	modelcarRef, modelPackRef, modelPackDigest, harnessRef string
}

type fixtureValues struct {
	maxModelLen string
	gated       bool
}

func withGates(v fixtureValues, on bool) fixtureValues { v.gated = on; return v }

func newMLServingHarness(t *testing.T) *mlServingHarness {
	t.Helper()
	tmp := t.TempDir()
	h := &mlServingHarness{
		t:          t,
		forgeBin:   buildforgeBinary(t),
		cluster:    fmt.Sprintf("fmlserve-%d", time.Now().UnixNano()%1_000_000_000),
		kubeconfig: filepath.Join(tmp, "kubeconfig"),
		// THE LEDGER IS A TEMP DIR, never the developer's ~/.forge/ledger.
		ledger:  t.TempDir(),
		regPort: freePortE2E(t),
	}
	h.kctx = "k3d-" + h.cluster
	if v, err := exec.Command(h.forgeBin, "--version").CombinedOutput(); err == nil {
		t.Logf("forge under test: %s", strings.TrimSpace(string(v)))
	}
	fixture, err := filepath.Abs(filepath.Join("testdata", "ml_serving_e2e"))
	if err != nil {
		t.Fatal(err)
	}
	h.fixture = fixture
	t.Cleanup(h.teardown)

	dir := t.TempDir()
	runCmd(t, dir, h.forgeBin, "project", "new", "mlserve", "--mod", "example.com/mlserve")
	h.projectDir = filepath.Join(dir, "mlserve")
	// The scaffold's envs are replaced by the fixture's dev and staging.
	for _, env := range []string{"dev", "staging", "prod"} {
		_ = os.RemoveAll(filepath.Join(h.projectDir, "deploy", "kcl", env))
	}
	mlServeCopyFileE2E(t, filepath.Join(fixture, "evals", "dataset.jsonl"), filepath.Join(h.projectDir, "evals", "dataset.jsonl"))
	return h
}

// phase logs how long a phase took: `defer h.phase("x")()` or done := ….
func (h *mlServingHarness) phase(name string) func() {
	start := time.Now()
	h.t.Logf("▶ phase %s", name)
	return func() { h.t.Logf("⏱ phase %s: %s", name, time.Since(start).Round(time.Second)) }
}

func (h *mlServingHarness) teardown() {
	t := h.t
	if os.Getenv(mlServingKeepEnv) == "1" {
		t.Logf("%s=1: left cluster %s up (KUBECONFIG=%s); delete it with: k3d cluster delete %s && k3d registry delete k3d-%s-registry",
			mlServingKeepEnv, h.cluster, h.kubeconfig, h.cluster, h.cluster)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = withKubeconfigLock(func() error {
		out, err := exec.CommandContext(ctx, "k3d", "cluster", "delete", h.cluster).CombinedOutput()
		t.Logf("cleanup: k3d cluster delete %s: err=%v\n%s", h.cluster, err, out)
		return nil
	})
	out, err := exec.CommandContext(ctx, "k3d", "registry", "delete", "k3d-"+h.cluster+"-registry").CombinedOutput()
	t.Logf("cleanup: k3d registry delete k3d-%s-registry: err=%v %s", h.cluster, err, out)
	// k3d can report success while a node container survives (docker on a
	// loaded host fails the kill: "did not receive an exit event"): remove
	// what is left of THIS cluster, by its label and its registry's name,
	// retrying.
	for attempt := 0; attempt < 6; attempt++ {
		ids, _ := exec.CommandContext(ctx, "docker", "ps", "-aq", "--filter", "label=k3d.cluster="+h.cluster).Output()
		left := strings.Fields(string(ids))
		if exec.CommandContext(ctx, "docker", "container", "inspect", "k3d-"+h.cluster+"-registry").Run() == nil {
			left = append(left, "k3d-"+h.cluster+"-registry")
		}
		if len(left) == 0 {
			break
		}
		out, err := exec.CommandContext(ctx, "docker", append([]string{"rm", "-fv"}, left...)...).CombinedOutput()
		t.Logf("cleanup: docker rm -fv %v: err=%v %s", left, err, out)
		time.Sleep(5 * time.Second)
	}
	_ = exec.CommandContext(ctx, "docker", "volume", "rm", "k3d-"+h.cluster+"-images").Run()
	_ = exec.CommandContext(ctx, "docker", "network", "rm", "k3d-"+h.cluster).Run()
}

// writeFixture writes the fixture's k3d config and envs with v, and commits:
// a release cut pins the commit, and the tree a release is deployed from is
// the tree it was cut from.
func (h *mlServingHarness) writeFixture(v fixtureValues) {
	t := h.t
	t.Helper()
	sum, err := mlServeFileSHA256(filepath.Join(h.projectDir, "evals", "dataset.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	gates := ""
	if v.gated {
		gates = `required_gates = forge.RequiredGates {names = ["eval:opt-exact"]}`
	}
	harness := h.harnessRef
	if harness == "" {
		harness = h.localRepo("mlserve/eval-harness") + "@sha256:" + strings.Repeat("0", 64)
	}
	modelPack, modelcar := h.modelPackRef, h.modelcarRef
	if modelPack == "" { // before the push: cluster up renders the env too
		modelPack = h.localRepo("mlserve/models/opt") + "@sha256:" + strings.Repeat("0", 64)
		modelcar = h.localRepo("mlserve/opt-modelcar") + "@sha256:" + strings.Repeat("0", 64)
	}
	r := strings.NewReplacer(
		"@@CLUSTER@@", h.cluster,
		"@@REGISTRY_PORT@@", strconv.Itoa(h.regPort),
		"@@MODELPACK_REF@@", modelPack,
		"@@MODELCAR_REF@@", modelcar,
		"@@VLLM_IMAGE@@", mlServingVLLMTag,
		"@@MAX_MODEL_LEN@@", v.maxModelLen,
		"@@EVAL_SET_SHA256@@", sum,
		"@@HARNESS_REF@@", harness,
		"@@REQUIRED_GATES@@", gates,
	)
	for src, dst := range map[string]string{
		"deploy/k3d.yaml":           "deploy/k3d-" + h.cluster + ".yaml",
		"deploy/kcl/serving.k":      "deploy/kcl/serving.k",
		"deploy/kcl/dev/main.k":     "deploy/kcl/dev/main.k",
		"deploy/kcl/staging/main.k": "deploy/kcl/staging/main.k",
	} {
		raw, err := os.ReadFile(filepath.Join(h.fixture, src))
		if err != nil {
			t.Fatal(err)
		}
		mlServeWriteFileE2E(t, filepath.Join(h.projectDir, dst), r.Replace(string(raw)))
	}
	commitFluxE2EFixture(t, h.projectDir)
}

func (h *mlServingHarness) env() []string {
	return goexec.WithTrimpath(append(os.Environ(),
		"KUBECONFIG="+h.kubeconfig,
		"FORGE_LEDGER_HOME="+h.ledger,
		"GOFLAGS=",
		allowVersionSkewEnv+"=1",
	))
}

// forgeErr runs forge in the project and returns its combined output.
func (h *mlServingHarness) forgeErr(args ...string) (string, error) {
	h.t.Helper()
	cmd := exec.Command(h.forgeBin, args...)
	cmd.Dir = h.projectDir
	cmd.Env = h.env()
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	start := time.Now()
	err := cmd.Run()
	h.t.Logf("forge %s (%s, err=%v):\n%s", strings.Join(args, " "), time.Since(start).Round(time.Second), err, mlServeTailE2E(buf.String(), 60))
	return buf.String(), err
}

// forge runs forge and fails the test on a non-zero exit. With --json the
// returned text is stdout alone.
func (h *mlServingHarness) forge(args ...string) string {
	h.t.Helper()
	if mlServeContainsStr(args, "--json") {
		cmd := exec.Command(h.forgeBin, args...)
		cmd.Dir = h.projectDir
		cmd.Env = h.env()
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			h.t.Fatalf("forge %s: %v\n%s\n%s", strings.Join(args, " "), err, stdout.String(), stderr.String())
		}
		return stdout.String()
	}
	out, err := h.forgeErr(args...)
	if err != nil {
		h.t.Fatalf("forge %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (h *mlServingHarness) run(name string, args ...string) string {
	h.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+h.kubeconfig)
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

func (h *mlServingHarness) kubectl(args ...string) string {
	h.t.Helper()
	return h.run("kubectl", append([]string{"--context", h.kctx}, args...)...)
}

func (h *mlServingHarness) localRepo(repo string) string {
	return fmt.Sprintf("localhost:%d/%s", h.regPort, repo)
}

// ensureVLLMImage makes the CPU vLLM image present under its tag (k3d image
// import keeps tags, not registry digests), pulling it by digest once.
func (h *mlServingHarness) ensureVLLMImage() {
	if err := testhost.PullDockerImage(context.Background(), mlServingVLLMDigestRef); err != nil {
		h.t.Fatalf("pull the vLLM image: %v", err)
	}
	h.run("docker", "tag", mlServingVLLMDigestRef, mlServingVLLMTag)
}

// buildAndPush builds testdata/<name> (plus whatever fill adds) and pushes it
// to the cluster's registry, returning repo@digest.
func (h *mlServingHarness) buildAndPush(name, repo string, fill func(dir string)) string {
	t := h.t
	t.Helper()
	dir := t.TempDir()
	mlServeCopyDirE2E(t, filepath.Join(h.fixture, name), dir)
	fill(dir)
	tag := h.localRepo(repo) + ":e2e"
	h.run("docker", "build", "-q", "-t", tag, dir)
	out := h.run("docker", "push", tag)
	i := strings.LastIndex(out, "digest: sha256:")
	if i < 0 {
		t.Fatalf("docker push %s printed no digest:\n%s", tag, out)
	}
	return h.localRepo(repo) + "@" + strings.Fields(out[i+len("digest: "):])[0]
}

func (h *mlServingHarness) assertKServeStandard() {
	t := h.t
	t.Helper()
	h.kubectl("-n", "kserve", "rollout", "status", "deployment/kserve-controller-manager", "--timeout=15m")
	h.kubectl("-n", "cert-manager", "rollout", "status", "deployment/cert-manager-webhook", "--timeout=10m")
	deploy := h.kubectl("-n", "kserve", "get", "configmap", "inferenceservice-config", "-o", "jsonpath={.data.deploy}")
	if !strings.Contains(deploy, `"Standard"`) {
		t.Errorf("KServe's default deployment mode is not Standard: %s", deploy)
	}
	for _, label := range []string{"forge.dev/component=ml-kserve", "forge.dev/component=ml-cert-manager"} {
		if strings.TrimSpace(h.kubectl("get", "deployments", "-A", "-l", label, "-o", "name")) == "" {
			t.Errorf("no Deployment labelled %s: the add-on is not forge's install", label)
		}
	}
}

// assertServing: Ready, the modelcar by digest on the running predictor, the
// release stamp on the InferenceService, and a completion through the
// predictor Service.
func (h *mlServingHarness) assertServing(ns, release string) {
	t := h.t
	t.Helper()
	h.kubectl("-n", ns, "wait", "--for=condition=Ready", "inferenceservice/opt", "--timeout=20m")
	h.assertRelease(ns, release)

	var isvc struct {
		Metadata struct {
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	mlServeMustJSON(t, h.kubectl("-n", ns, "get", "inferenceservice", "opt", "-o", "json"), &isvc)
	inputs := map[string]string{}
	if raw := isvc.Metadata.Annotations["forge.dev/release-inputs"]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &inputs)
	}
	if got := inputs["input:opt"]; got != mlServeDigestOf(h.modelcarRef) {
		t.Errorf("%s InferenceService forge.dev/release-inputs = %q; want input:opt = the modelcar digest %s",
			ns, isvc.Metadata.Annotations["forge.dev/release-inputs"], mlServeDigestOf(h.modelcarRef))
	}

	images := h.kubectl("-n", ns, "get", "pods", "-l", "serving.kserve.io/inferenceservice=opt",
		"--field-selector=status.phase=Running",
		"-o", `jsonpath={range .items[*]}{range .spec.containers[*]}{.name}={.image}{"\n"}{end}{end}`)
	if !strings.Contains(images, "modelcar="+h.modelcarRef) {
		t.Errorf("%s predictor's modelcar container is not %s:\n%s", ns, h.modelcarRef, images)
	}

	h.withPredictor(ns, func(base string) {
		text, err := mlServeCompleteE2E(base, "The capital of France is")
		if err != nil {
			t.Errorf("%s: a completion through opt-predictor failed: %v", ns, err)
			return
		}
		t.Logf("%s completion: %q", ns, text)
	})
}

// assertRelease: the InferenceService carries release's S1 stamp.
func (h *mlServingHarness) assertRelease(ns, release string) {
	t := h.t
	t.Helper()
	got := h.kubectl("-n", ns, "get", "inferenceservice", "opt", "-o",
		`jsonpath={.metadata.labels.app\.kubernetes\.io/version} {.metadata.annotations.forge\.dev/release}`)
	if strings.TrimSpace(got) != release+" "+release {
		t.Errorf("%s InferenceService stamp (app.kubernetes.io/version, forge.dev/release) = %q; want %s twice", ns, got, release)
	}
}

// withPredictor port-forwards ns's predictor Service for fn.
func (h *mlServingHarness) withPredictor(ns string, fn func(base string)) {
	t := h.t
	t.Helper()
	port := freePortE2E(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pf := exec.CommandContext(ctx, "kubectl", "--context", h.kctx, "-n", ns, "port-forward",
		"svc/opt-predictor", fmt.Sprintf("%d:80", port))
	pf.Env = append(os.Environ(), "KUBECONFIG="+h.kubeconfig)
	if err := pf.Start(); err != nil {
		t.Fatalf("kubectl port-forward: %v", err)
	}
	defer func() { cancel(); _ = pf.Wait() }()
	base := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	deadline := time.Now().Add(time.Minute)
	for {
		resp, err := http.Get(base + "/models")
		if err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("port-forward to %s/opt-predictor never answered: %v", ns, err)
		}
		time.Sleep(time.Second)
	}
	fn(base)
}

// load sends n completions through ns's predictor, four at a time.
func (h *mlServingHarness) load(ns string, n int) {
	t := h.t
	t.Helper()
	h.withPredictor(ns, func(base string) {
		var failed atomic.Int32
		var wg sync.WaitGroup
		work := make(chan int)
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range work {
					if _, err := mlServeCompleteE2E(base, fmt.Sprintf("Request %d: once upon a", i)); err != nil {
						failed.Add(1)
					}
				}
			}()
		}
		for i := 0; i < n; i++ {
			work <- i
		}
		close(work)
		wg.Wait()
		if f := failed.Load(); f > 0 {
			t.Errorf("%d of %d load completions failed", f, n)
		}
	})
}

// obsCheck runs `forge obs check <env> --json` and requires an honest
// answer. An env forge applies directly to its own cluster, with no control
// plane and no telemetry destination, has no backend forge can read its
// metrics from (internal/obsbackend Resolve): the check must say so, exit 2
// (not proven), never pass.
func (h *mlServingHarness) obsCheck(env string) {
	t := h.t
	t.Helper()
	cmd := exec.Command(h.forgeBin, "obs", "check", env, "--json")
	cmd.Dir, cmd.Env = h.projectDir, h.env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var doc struct {
		ExitCode  int               `json:"exit_code"`
		Error     string            `json:"error"`
		Inference []json.RawMessage `json:"inference"`
	}
	_ = json.Unmarshal(stdout.Bytes(), &doc)
	t.Logf("forge obs check %s --json (err=%v):\n%s\n%s", env, err, stdout.String(), stderr.String())
	if len(doc.Inference) > 0 {
		return // a backend answered: the inference SLIs were judged
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Errorf("obs check %s had no inference data, yet did not exit 2 (not proven): %v", env, err)
	}
}

type evalVerdict struct {
	Verdict string   `json:"verdict"`
	Reason  string   `json:"reason"`
	Failing []string `json:"failing"`
	path    string
}

// evalRun runs the suite's harness as a Job against ns's predictor and
// returns the results file.
func (h *mlServingHarness) evalRun(env, ns string) string {
	h.t.Helper()
	out := filepath.Join(h.t.TempDir(), "results.jsonl")
	h.forge("ml", "eval", "run", env, "--suite", "opt-exact",
		"--endpoint", "http://opt-predictor."+ns+".svc.cluster.local/v1",
		"--model", "opt", "--model-digest", h.modelPackDigest,
		"--context", h.kctx, "--out", out)
	return out
}

// evalCheck judges candidate against baseline and returns the verdict and
// the exit code.
func (h *mlServingHarness) evalCheck(env, candidate, baseline string) (evalVerdict, int) {
	t := h.t
	t.Helper()
	cmd := exec.Command(h.forgeBin, "ml", "eval", "check", env, "--suite", "opt-exact",
		"--candidate", candidate, "--baseline", baseline, "--json")
	cmd.Dir, cmd.Env = h.projectDir, h.env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("forge ml eval check: %v", err)
	}
	t.Logf("forge ml eval check (exit %d):\n%s\n%s", code, stdout.String(), stderr.String())
	var v evalVerdict
	mlServeMustJSON(t, stdout.String(), &v)
	v.path = filepath.Join(t.TempDir(), "verdict.json")
	mlServeWriteFileE2E(t, v.path, stdout.String())
	return v, code
}

// ── small helpers ───────────────────────────────────────────────────────

// mlServingModelDir is a directory holding opt-125m's files: the one named
// by FORGE_ML_SERVING_MODEL_DIR, else a download of the pinned revision
// cached under the user cache dir (one 251 MB fetch per machine).
func mlServingModelDir(t *testing.T) string {
	t.Helper()
	if d := os.Getenv(mlServingModelDirEnv); d != "" {
		return d
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "forge-e2e", "opt-125m-"+mlServingHFRevision[:12])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range mlServingModelFiles {
		dst := filepath.Join(dir, f)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		url := fmt.Sprintf("https://huggingface.co/%s/resolve/%s/%s", mlServingHFRepo, mlServingHFRevision, f)
		if err := mlServeDownloadE2E(url, dst); err != nil {
			t.Fatalf("download %s: %v", url, err)
		}
	}
	return dir
}

func mlServeDownloadE2E(url, dst string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func mlServeCompleteE2E(base, prompt string) (string, error) {
	body, _ := json.Marshal(map[string]any{"model": "opt", "prompt": prompt, "max_tokens": 8, "temperature": 0})
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Post(base+"/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, raw)
	}
	var out struct {
		Choices []struct {
			Text string `json:"text"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return "", fmt.Errorf("not a completion: %s", raw)
	}
	return out.Choices[0].Text, nil
}

func mlServeDigestOf(ref string) string {
	if i := strings.LastIndex(ref, "@"); i >= 0 {
		return ref[i+1:]
	}
	return ""
}

func mlServeFileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func mlServeMustJSON(t *testing.T, raw string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		t.Fatalf("not JSON (%v):\n%s", err, raw)
	}
}

func mlServeContainsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func mlServeTailE2E(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = append([]string{fmt.Sprintf("… (%d lines)", len(lines)-n)}, lines[len(lines)-n:]...)
	}
	return strings.Join(lines, "\n")
}

func mlServeWriteFileE2E(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mlServeCopyFileE2E(t *testing.T, src, dst string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mlServeCopyDirE2E(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if info.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		mlServeCopyFileE2E(t, p, filepath.Join(dst, rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
