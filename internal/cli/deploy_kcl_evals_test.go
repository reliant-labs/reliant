package cli

// How often one whole `forge env deploy` evaluates the env's KCL, and what
// else it calls: the real command and the real KCL, against a fake control
// plane and a fake kubectl.

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// evalCountProject is an env only the env's own rules can cover: it imports
// another forge project and reads files.
func evalCountProject(t *testing.T, endpoint string) string {
	t.Helper()
	app := kclInputsProject(t)
	if err := os.RemoveAll(filepath.Join(app, "deploy", "kcl", "dev")); err != nil {
		t.Fatal(err)
	}
	writeKCLFiles(t, app, map[string]string{
		"forge.yaml": "name: acme\nmodule_path: example.com/app\n",
		"deploy/kcl/prod/main.k": `import file
import forge
import forge.workloads as fw
import lib.alerts
import shared.workloads as swl

_target = forge.ClusterTarget {cluster = "gke_acme", namespace = "acme-prod", connected_cluster = "acme"}
_bundle = forge.Bundle {
    project = "acme"
    env = "prod"
    applier = "forge"
    control_plane = forge.ControlPlane {endpoint = "` + endpoint + `", token_env = "ACME_TOKEN"}
    cluster_target = _target
    delivery_policy = forge.DeliveryPolicy {
        provenance_sbom = forge.Control {mode = "audit"}
        vuln_gate = forge.VulnPolicy {mode = "audit"}
    }
    workloads = [fw.Workload {
        name = swl.api
        image = "localhost:5000/acme/api:v1"
        ports = [fw.Port {name = "http", port = 8080}]
        env = {ALERT = alerts.alert("a"), GO = file.read("go.mod")}
        runtime = forge.OnCluster {target = _target}
    }]
}

output = forge.render(_bundle)
`,
	})
	return app
}

// countKCLEvals counts the evaluation children a command starts.
func countKCLEvals(t *testing.T) *atomic.Int64 {
	t.Helper()
	prev := newKCLEvalProcess
	t.Cleanup(func() { newKCLEvalProcess = prev })
	var n atomic.Int64
	newKCLEvalProcess = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		n.Add(1)
		return prev(ctx, name, args...)
	}
	return &n
}

// deployCalls is what one command did.
type deployCalls struct {
	evals   int64
	summary string
	rpcs    []string // control-plane procedures, sorted, each once
	verbs   []string // kubectl verbs that got past the write fence, likewise
}

// runCountedDeploy runs `forge env deploy prod` with f in a new project, with
// release v1 cut and nothing promoted yet.
func runCountedDeploy(t *testing.T, mode string, f deployCmdFlags) deployCalls {
	t.Helper()
	resetDevStackGlobals(t)
	isolatedCredentials(t)
	t.Setenv("ACME_TOKEN", "rlat_test")
	t.Setenv(kclEvalCacheEnv, mode)
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	stubHostedBundleRegistry(t, fake)
	store, _ := newHostedTestStore(t, fake)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, procListClusters) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"clusters":[{"id":"cl_1","name":"acme"}]}`)
			return
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	r := ociRelease("v1", map[string]string{"localhost:5000/acme/api": sha("1")})
	r.SetProvenance(deployTestProvenance())
	if _, err := store.Cut(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	fake.calls = nil
	prevResolves, prevPlatforms := releaseImageResolves, hostedPlatformResolver
	releaseImageResolves = func(context.Context, string) (bool, error) { return true, nil }
	hostedPlatformResolver = func(context.Context, string) ([]string, error) { return []string{"linux/amd64"}, nil }
	t.Cleanup(func() { releaseImageResolves, hostedPlatformResolver = prevResolves, prevPlatforms })

	app := evalCountProject(t, srv.URL)
	bin := t.TempDir()
	log := filepath.Join(bin, "kubectl.log")
	script := `#!/bin/sh
echo "$*" >> '` + log + `'
case " $* " in
*" get-contexts "*) echo gke_acme ;;
*" api-resources "*) cat <<'EOT'
namespaces ns v1 false Namespace get,list
services svc v1 true Service get,list
serviceaccounts sa v1 true ServiceAccount get,list
deployments deploy apps/v1 true Deployment get,list
networkpolicies netpol networking.k8s.io/v1 true NetworkPolicy get,list
poddisruptionbudgets pdb policy/v1 true PodDisruptionBudget get,list
EOT
;;
*" json "*) echo '{"items":[]}' ;;
*" apply "*) awk '/^[^ ]/ {m = $1 == "metadata:"; next_in = m} /^kind:/ {k = tolower($2)}
	m && /^ / {match($0, /^ +/); if (next_in) {ind = RLENGTH; next_in = 0}; if (RLENGTH == ind && $1 == "name:") print k "/" $2 " serverside-applied"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(app)
	useLedgerHome(t, t.TempDir())
	n := countKCLEvals(t)
	ctx := withKCLEvalCache(context.Background()) // the command keeps the one it is given
	f.rolloutMode = string(cluster.RolloutSkip)
	var err error
	out, stderr := captureStdoutAndStderr(t, func() { err = dispatchDeployCmd(ctx, "prod", f) })
	calls, _ := os.ReadFile(log)
	if err != nil {
		t.Fatalf("deploy: %v\n%s\n%s\nkubectl:\n%s", err, out, stderr, calls)
	}
	got := deployCalls{evals: n.Load(), summary: kclEvalCacheFrom(ctx).summary()}
	seen := map[string]bool{}
	for _, c := range fake.calls {
		seen[c[strings.LastIndex(c, "/")+1:]] = true
	}
	got.rpcs = slices.Sorted(maps.Keys(seen))
	clear(seen)
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		args := strings.Fields(line)
		for len(args) > 2 && strings.HasPrefix(args[0], "-") {
			args = args[2:]
		}
		if len(args) > 0 {
			seen[args[0]] = true
		}
	}
	got.verbs = slices.Sorted(maps.Keys(seen))
	return got
}

// What the cache answers is what the real KCL says at that moment, also after
// a file outside the env's own directory changed.
func TestKCLEvalCache_HitEqualsAFreshEvaluation(t *testing.T) {
	testkit.Slow(t, "evaluates KCL nine times")
	resetDevStackGlobals(t)
	kclplugin.Register()
	t.Setenv(kclEvalCacheEnv, kclEvalOn)
	app := kclInputsProject(t)
	writeKCLFiles(t, app, map[string]string{"deploy/kcl/prod/main.k": `import file
import lib.alerts
import ..lib.paths
import shared.workloads as swl

output = {api = swl.api, alert = alerts.alert("a"), schema_sql = paths.schema_sql, mod = file.read("go.mod")}
`})
	started := countKCLEvals(t)
	ctx := withKCLEvalCache(t.Context())
	seen := map[string]bool{}
	for _, change := range []map[string]string{
		{},
		{"sql/schema.sql": "create table u"},
		{"alerts/a.sql": "select 2"},
		{"../shared/deploy/kcl/names.k": "API = \"other\"\n"},
	} {
		writeKCLFiles(t, app, change)
		before := started.Load()
		first, err := evalProd(ctx, app, "env=prod")
		if err != nil {
			t.Fatal(err)
		}
		hit, err := evalProd(ctx, app, "env=prod")
		if err != nil {
			t.Fatal(err)
		}
		if n := started.Load() - before; n != 1 {
			t.Errorf("after %v: two evaluations started %d children, want 1", change, n)
		}
		fresh, err := evalProd(t.Context(), app, "env=prod")
		if err != nil {
			t.Fatal(err)
		}
		if first != fresh || hit != fresh {
			t.Errorf("after %v: the cache answered\n%s\n%s\na fresh evaluation says\n%s", change, first, hit, fresh)
		}
		if seen[fresh] {
			t.Errorf("%v did not change the result, so it proves nothing:\n%s", change, fresh)
		}
		seen[fresh] = true
	}
}

// Traversal can arrive as data rather than a source literal. On mode must
// evaluate again instead of returning output keyed only by the known prefix.
func TestKCLEvalCache_TraversalSuffixNeverReturnsStaleOutput(t *testing.T) {
	testkit.Slow(t, "evaluates real KCL with option and decoded traversal suffixes")
	resetDevStackGlobals(t)
	kclplugin.Register()
	t.Setenv(kclEvalCacheEnv, kclEvalOn)
	for name, expr := range map[string]string{
		"option":  `option("p")`,
		"decoded": `json.decode(file.read("paths.json"))["p"]`,
	} {
		t.Run(name, func(t *testing.T) {
			app := kclInputsProject(t)
			writeKCLFiles(t, app, map[string]string{
				"deploy/kcl/prod/main.k": "import file\nimport json\noutput = file.read(\"alerts/\" + " + expr + ")\n",
				"paths.json":             `{"p":"../other.sql"}`,
			})
			ctx := withKCLEvalCache(t.Context())
			started := countKCLEvals(t)
			var previous string
			for _, content := range []string{"select 1", "select 2"} {
				writeKCLFiles(t, app, map[string]string{"other.sql": content})
				out, err := evalProd(ctx, app, "p=../other.sql")
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out, content) || out == previous {
					t.Fatalf("evaluation = %q, want fresh content %q", out, content)
				}
				previous = out
			}
			if n := started.Load(); n != 2 {
				t.Errorf("started %d children, want 2", n)
			}
			if s := kclEvalCacheFrom(ctx).summary(); !strings.Contains(s, "only the evaluation knows") {
				t.Errorf("summary = %q, want unknown-path refusal", s)
			}
		})
	}
}

// Whatever a computed name is, "on" never answers with an old result: a
// protected one stays in its directory, and any other is evaluated each time.
func TestKCLEvalCache_ComputedNames(t *testing.T) {
	testkit.Slow(t, "evaluates KCL a dozen times")
	kclplugin.Register()
	const protected = `lambda name: str -> str { file.read("alerts/" + name.replace("/", "") + ".sql") }`
	for _, c := range []struct{ name, read, value, reached string }{
		{"climb", protected, `"../other"`, "alerts/..other.sql"},
		{"two dots", protected, `".."`, "alerts/...sql"},
		{"one dot", protected, `"."`, "alerts/..sql"},
		{"empty", protected, `""`, "alerts/.sql"},
		{"own replace", `lambda name -> str { file.read("alerts/" + name.replace("/", "") + ".sql") }`, `{replace = lambda a, b { "../other" }}`, "other.sql"},
	} {
		t.Run(c.name, func(t *testing.T) {
			resetDevStackGlobals(t)
			t.Setenv(kclEvalCacheEnv, kclEvalOn)
			app := kclInputsProject(t)
			writeKCLFiles(t, app, map[string]string{
				"deploy/kcl/prod/main.k": "import file\n_read = " + c.read + "\noutput = _read(" + c.value + ")\n",
			})
			ctx := withKCLEvalCache(t.Context())
			for _, want := range []string{"first", "second"} {
				writeKCLFiles(t, app, map[string]string{c.reached: want})
				if out, err := evalProd(ctx, app); err != nil || !strings.Contains(out, want) {
					t.Errorf("%s says %q, the evaluation says %q (%v)", c.reached, want, out, err)
				}
			}
			cached := !strings.Contains(kclEvalCacheFrom(ctx).summary(), "not cacheable")
			if want := c.read == protected; cached != want {
				t.Errorf("cacheable = %t, want %t", cached, want)
			}
		})
	}
}

// The protected form is safe only because KCL refuses, while it evaluates, a
// value of another type for a str parameter: a dict could bring a replace of
// its own.
func TestKCLRefusesADictForAStrParameter(t *testing.T) {
	testkit.Slow(t, "evaluates KCL")
	resetDevStackGlobals(t)
	kclplugin.Register()
	t.Setenv(kclEvalCacheEnv, kclEvalOn)
	app := kclInputsProject(t)
	writeKCLFiles(t, app, map[string]string{
		"other.sql": "outside the directory",
		"deploy/kcl/prod/main.k": `import file
_read = lambda name: str -> str { file.read("alerts/" + name.replace("/", "") + ".sql") }
_d: any = {replace = lambda a, b { "../other" }}
output = _read(_d)
`,
	})
	if _, err := kclProdFingerprint(t, app); err != nil {
		t.Fatalf("the form must be covered, or this proves nothing: %v", err)
	}
	out, err := evalProd(withKCLEvalCache(t.Context()), app)
	if err == nil || !strings.Contains(err.Error(), "expect str, got dict") || strings.Contains(out, "outside the directory") {
		t.Fatalf("evaluation = %q, %v; want KCL to refuse the dict", out, err)
	}
}

// A dry run evaluates the declaration nine times for two distinct inputs, and
// only reads: a call that is not listed here is a change to what it promises.
func TestDeployDryRun_KCLEvaluationsAndCalls(t *testing.T) {
	testkit.Slow(t, "evaluates KCL a dozen times and runs the whole deploy")
	requirePOSIXFake(t, "kubectl")
	kclplugin.Register()
	for mode, want := range map[string]int64{"": 9, kclEvalOn: 2} {
		t.Run("mode="+mode, func(t *testing.T) {
			got := runCountedDeploy(t, mode, deployCmdFlags{dryRun: true, tag: "v1"})
			if got.evals != want || !strings.Contains(got.summary, "9 asked for") || strings.Contains(got.summary, "not cacheable") {
				t.Errorf("%d evaluations (%s), want %d of 9", got.evals, got.summary, want)
			}
			if want := []string{"ListEnvironments", "ListPromotions"}; !slices.Equal(got.rpcs, want) {
				t.Errorf("control-plane calls = %v, want %v", got.rpcs, want)
			}
			if want := []string{"api-resources", "config"}; !slices.Equal(got.verbs, want) {
				t.Errorf("kubectl verbs = %v, want %v", got.verbs, want)
			}
		})
	}
}

// A release deploy, from the plan to the apply, evaluates KCL 34 times for
// four distinct inputs.
func TestDeployRelease_KCLEvaluations(t *testing.T) {
	testkit.Slow(t, "evaluates KCL dozens of times and runs the whole deploy")
	requirePOSIXFake(t, "kubectl")
	kclplugin.Register()
	for mode, want := range map[string]int64{"": 34, kclEvalOn: 4} {
		t.Run("mode="+mode, func(t *testing.T) {
			f := deployCmdFlags{}
			f.promote.version, f.promote.yes, f.promote.run.None = "v1", true, true
			got := runCountedDeploy(t, mode, f)
			if got.evals != want || !strings.Contains(got.summary, "34 asked for") || strings.Contains(got.summary, "not cacheable") {
				t.Errorf("%d evaluations (%s), want %d of 34", got.evals, got.summary, want)
			}
			if !slices.Contains(got.rpcs, "Promote") || !slices.Contains(got.verbs, "apply") {
				t.Errorf("the deploy did not promote and apply: %+v", got)
			}
		})
	}
}
