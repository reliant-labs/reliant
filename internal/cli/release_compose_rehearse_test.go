package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/secretroll"
)

// composePlanProject is a project whose one release consumer is a Go consumer
// of the project image (a GoBuild workload on a cluster), the shape of every
// control-plane server, with a control plane declared at an address nothing
// answers: a plan that reached it would fail.
func composePlanProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir, map[string]string{
		"forge.yaml": "name: compplan\nmodule_path: example.com/compplan\n",
		"go.mod":     "module example.com/compplan\n\ngo 1.23\n",
		"cmd/compplan/main.go": `package main

func main() {}
`,
		"Dockerfile":         "FROM scratch\nCOPY bin/compplan /app/compplan\nENTRYPOINT [\"/app/compplan\"]\n",
		".gitignore":         ".forge/\nbin/\n**/kcl.mod.lock\n",
		"deploy/kcl/kcl.mod": "[package]\nname = \"compplan\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n\n[dependencies]\n",
		"deploy/kcl/prod/main.k": `import forge
import forge.workloads as fw

_target = forge.ClusterTarget {cluster = "k3d-compplan", namespace = "app", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "compplan"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "http://127.0.0.1:1", token_env = "COMPPLAN_CP_TOKEN"}
    workloads = [fw.Workload {
        name = "api"
        image = "registry.test/compplan"
        build = forge.GoBuild {cmd = "./cmd/compplan", output_name = "compplan"}
        release_dependencies = {}
        runtime = forge.OnCluster {target = _target}
    }]
})
`,
	})
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/acme/compplan.git")
	return dir
}

// TestEnvBuildPlanRunsSnapshotCompositionChecks is the release train's cut,
// verbatim (control-plane scripts/rc/build-argv.sh), under --plan: `env build
// prod --release <v> --no-generate --snapshot-bootstrap --target all`. Its plan
// must run the composition's binding and seal checks, which the cut runs after
// its builds, with no ledger, registry, docker or credential
// (FORGE_LEDGER=machine).
//
// The regression it pins: compositionResultMatches expected the project
// image's Go recipe untrimmed while the build compiles it trimmed (#1380), so
// every cut refused "selected build-backed slot api/container:api lacks this
// invocation's immutable output" (#3304). A plan that stopped at the build set
// passed; this one fails without #3304.
func TestEnvBuildPlanRunsSnapshotCompositionChecks(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL and preflights a Go build in a temp git project; runs in task test")
	}
	t.Chdir(composePlanProject(t))
	useLedgerHome(t, t.TempDir())
	t.Setenv(ledgerSelectionEnv, string(ledgerSelectMachine))
	t.Setenv(allowVersionSkewEnv, "1")

	out, err := runForge(t, "env", "build", "prod", "--release", "v0.1.0", "--no-generate", "--plan", "--json", "--snapshot-bootstrap", "--target", "all")
	if err != nil {
		t.Fatalf("the plan of the train's cut failed: %v\n%s", err, out)
	}
	var doc struct {
		Schema               string `json:"schema"`
		CurrentPromotionID   string `json:"current_promotion_id"`
		Pending              bool   `json:"pending"`
		Approvable           bool   `json:"approvable"`
		CompositionChecked   bool   `json:"composition_checked"`
		CompositionUnchecked string `json:"composition_unchecked"`
		Selected             []struct {
			Workload string `json:"workload"`
		} `json:"selected"`
	}
	start := strings.Index(out, "{")
	if start < 0 {
		t.Fatalf("no JSON plan document on stdout:\n%s", out)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out[start:])), &doc); err != nil {
		t.Fatalf("plan document: %v\n%s", err, out)
	}
	if doc.Schema != "forge.dev/composition-preflight/v1" || !doc.Pending || doc.Approvable || doc.CurrentPromotionID != "unbound" {
		t.Errorf("the preflight document's existing fields changed: %+v", doc)
	}
	if !doc.CompositionChecked || doc.CompositionUnchecked != "" {
		t.Errorf("the plan did not run the composition checks: checked=%v, unchecked %q", doc.CompositionChecked, doc.CompositionUnchecked)
	}
	if len(doc.Selected) != 1 || doc.Selected[0].Workload != "api" {
		t.Errorf("selected = %+v, want the one consumer api", doc.Selected)
	}
}

// TestEnvBuildPlanComposesASecretRoller: forge renders the roller into every
// env with a followed store name, and a composition refuses an image no
// consumer declares. SecretRoller.release_owner is how the env declares it.
func TestEnvBuildPlanComposesASecretRoller(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL and preflights a Go build in a temp git project; runs in task test")
	}
	const follow = `
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _target, gcp_service_account = "eso@acme-prod.iam.gserviceaccount.com"}]
    required_secrets = [forge.ExternalSecret {
        name = "read-token"
        namespace = "app"
        keys = ["token"]
        source = forge.StoreSource {
            store = forge.GCPSecretManagerStore {project = "acme-prod"}
            data = {"token" = "READ_TOKEN"}
            follow = ["READ_TOKEN"]
        }
    }]
`
	const owner = `
    secret_roller = forge.SecretRoller {release_owner = "roller"}
    manifests = [forge.Manifests {
        name = "roller"
        objects = []
        release_inputs = {"container:roll" = "` + secretroll.DefaultImage + `"}
        release_dependencies = {}
    }]
`
	plan := func(t *testing.T, declared string) (string, error) {
		dir := composePlanProject(t)
		main := filepath.Join(dir, "deploy", "kcl", "prod", "main.k")
		src, err := os.ReadFile(main)
		if err != nil {
			t.Fatal(err)
		}
		writeTreeFileT(t, main, strings.Replace(string(src), "    workloads = [", declared+"    workloads = [", 1))
		gitIn(t, dir, "commit", "-aqm", "follow a store name")
		t.Chdir(dir)
		useLedgerHome(t, t.TempDir())
		t.Setenv(ledgerSelectionEnv, string(ledgerSelectMachine))
		t.Setenv(allowVersionSkewEnv, "1")
		return runForge(t, "env", "build", "prod", "--release", "v0.1.0", "--no-generate", "--plan", "--json", "--snapshot-bootstrap", "--target", "all")
	}
	t.Run("without an owner it is refused", func(t *testing.T) {
		if out, err := plan(t, follow); err == nil || !strings.Contains(err.Error(), "undeclared runtime image slot container:roll") {
			t.Fatalf("err = %v\n%s", err, out)
		}
	})
	t.Run("with an owner it composes", func(t *testing.T) {
		if out, err := plan(t, follow+owner); err != nil || !strings.Contains(out, `"composition_checked":true`) {
			t.Fatalf("err = %v\n%s", err, out)
		}
	})
}

// Without --plan a composition still needs a ledger with seals: only a plan,
// which records nothing, runs on this machine's ledger.
func TestEnvBuildSnapshotCompositionStillRefusesAMachineLedger(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL in a temp git project; runs in task test")
	}
	t.Chdir(composePlanProject(t))
	useLedgerHome(t, t.TempDir())
	t.Setenv(ledgerSelectionEnv, string(ledgerSelectMachine))
	t.Setenv(allowVersionSkewEnv, "1")

	out, err := runForge(t, "env", "build", "prod", "--release", "v0.1.0", "--no-generate", "--snapshot-bootstrap", "--target", "all")
	if err == nil || !strings.Contains(err.Error(), "file-ledger adapter is not yet available") {
		t.Fatalf("a real cut on the machine ledger: err = %v, want the file-ledger refusal\n%s", err, out)
	}
}
