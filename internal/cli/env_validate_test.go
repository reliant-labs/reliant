package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// observeOnlyDoc is what `forge project new --kind observe` writes, plus the
// heartbeats a team adds by hand for its scheduled jobs.
const observeOnlyDoc = `apiVersion: forge.dev/env/v1
project: "acme"
env: "prod"
control_plane: {}
observability:
  enabled: true
  destination: {token_from_control_plane: true}
  alerts:
    heartbeats:
      - {name: "purge-expired", every: "24h", grace: "30m"}
workloads:
  - name: "app"
    runtime: {type: external}
`

// observeOnlyRepo is a repo with env documents and no forge.yaml, the shape
// `--kind observe` leaves behind.
func observeOnlyRepo(t *testing.T, docs map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range docs {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runEnvValidateCmd(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	t.Chdir(dir)
	cmd := newEnvValidateCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.ExecuteContext(context.Background())
	code := 0
	if err != nil {
		code = 1
		var ec *exitCodeError
		if errors.As(err, &ec) {
			code = ec.code
		}
	}
	return out.String(), code
}

// Dogfood 0c270717: an env document (heartbeats added by hand to an
// observe-only repo) had no offline check — `env render` needs a forge.yaml
// and `obs init` registers the env with a control plane. `forge env validate`
// checks it with neither.
func TestEnvValidate_ObserveOnlyRepoNeedsNoForgeYAML(t *testing.T) {
	dir := observeOnlyRepo(t, map[string]string{"deploy/envs/prod.yaml": observeOnlyDoc})
	out, code := runEnvValidateCmd(t, dir, "--json")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
	var report envValidateReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("not the --json report: %v\n%s", err, out)
	}
	if !report.Valid || len(report.Envs) != 1 {
		t.Fatalf("report = %+v", report)
	}
	if v := report.Envs[0]; v.Env != "prod" || v.DeclaredBy != "deploy/envs/prod.yaml" || !v.Valid || v.Workloads != 1 || len(v.Errors) != 0 {
		t.Errorf("prod = %+v", v)
	}
}

// A mistake is reported per field, with the field's path, and exits 1; the
// file can be named by path as well as by env.
func TestEnvValidate_ReportsEachSchemaErrorByField(t *testing.T) {
	bad := strings.Replace(observeOnlyDoc, `every: "24h"`, `every: 24`, 1)
	bad = strings.Replace(bad, "{type: external}", "{type: externall}", 1)
	dir := observeOnlyRepo(t, map[string]string{"deploy/envs/prod.yaml": bad, "deploy/envs/staging.yaml": strings.ReplaceAll(observeOnlyDoc, `"prod"`, `"staging"`)})

	for _, args := range [][]string{{"--json"}, {"--json", "deploy/envs/prod.yaml"}} {
		out, code := runEnvValidateCmd(t, dir, args...)
		if code != exitWrong {
			t.Fatalf("%v: exit %d, want 1:\n%s", args, code, out)
		}
		var report envValidateReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		var prod *envValidation
		for i := range report.Envs {
			if report.Envs[i].Env == "prod" {
				prod = &report.Envs[i]
			} else if !report.Envs[i].Valid {
				t.Errorf("%v: %s should be valid, reported %+v", args, report.Envs[i].Env, report.Envs[i])
			}
		}
		if prod == nil || prod.Valid || report.Valid {
			t.Fatalf("%v: report = %+v", args, report)
		}
		joined := strings.Join(prod.Errors, "\n")
		for _, want := range []string{"workloads[0].runtime.type", "observability.alerts.heartbeats[0].every"} {
			if !strings.Contains(joined, want) {
				t.Errorf("%v: errors lack %q:\n%s", args, want, joined)
			}
		}
	}

	out, _ := runEnvValidateCmd(t, dir, "prod")
	if !strings.Contains(out, "FAIL  prod  deploy/envs/prod.yaml") || !strings.Contains(out, "workloads[0].runtime.type") {
		t.Errorf("text report:\n%s", out)
	}
}

// An env declared twice, an env not declared at all, and a repo with no env.
func TestEnvValidate_RefusesWhatNoRenderCouldRead(t *testing.T) {
	dir := observeOnlyRepo(t, map[string]string{
		"deploy/envs/prod.yaml":  observeOnlyDoc,
		"deploy/kcl/prod/main.k": "output = {}\n",
		"deploy/envs/README.md":  "not a document\n",
	})
	out, code := runEnvValidateCmd(t, dir, "prod")
	if code != exitWrong || !strings.Contains(out, "declared twice") {
		t.Errorf("declared twice: exit %d\n%s", code, out)
	}
	out, code = runEnvValidateCmd(t, dir, "nope")
	if code != exitWrong || !strings.Contains(out, `env "nope" is not declared here`) {
		t.Errorf("undeclared: exit %d\n%s", code, out)
	}
	if out, code = runEnvValidateCmd(t, t.TempDir()); code != exitUndetermined {
		t.Errorf("no env: exit %d, want 2\n%s", code, out)
	}
}

// unboundClusterDoc passes the env schema and lowers, and is refused only by
// the render's own post-parse check: a control-plane env placing a workload
// on a cluster no declaration binds to a connected cluster.
const unboundClusterDoc = `apiVersion: forge.dev/env/v1
project: "acme"
env: "prod"
control_plane: {}
workloads:
  - name: "api"
    image: "ghcr.io/acme/api:v1"
    runtime: {type: cluster, cluster: "prod-eks", namespace: "acme"}
`

// validateJSON runs `env validate --json args...` and returns its exit code
// and the one env it reports.
func validateJSON(t *testing.T, dir string, args ...string) (envValidation, int) {
	t.Helper()
	out, code := runEnvValidateCmd(t, dir, append([]string{"--json"}, args...)...)
	var report envValidateReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || len(report.Envs) != 1 {
		t.Fatalf("%v: not a one-env --json report (%v):\n%s", args, err, out)
	}
	return report.Envs[0], code
}

// Review of #3616 [B1]: a document named by path was only parsed into the
// entity model, so the render's post-parse refusals never ran on it and
// `env validate deploy/envs/prod.yaml` said valid for a declaration that
// `env validate prod` (and every deploy) refuses. By name, by path relative
// or absolute, and as a draft outside deploy/envs/, the refusal is the same.
func TestEnvValidate_ByPathAppliesTheRendersRefusals(t *testing.T) {
	dir := observeOnlyRepo(t, map[string]string{
		"deploy/envs/prod.yaml": unboundClusterDoc,
		"drafts/prod.yaml":      unboundClusterDoc,
	})
	byName, code := validateJSON(t, dir, "prod")
	if code != exitWrong || byName.Valid || !strings.Contains(strings.Join(byName.Errors, "\n"), "prod-eks") {
		t.Fatalf("by name: exit %d, %+v; want the unbound cluster refused", code, byName)
	}
	for _, arg := range []string{"deploy/envs/prod.yaml", filepath.Join(dir, "deploy", "envs", "prod.yaml"), "drafts/prod.yaml"} {
		byPath, code := validateJSON(t, dir, arg)
		if code != exitWrong || byPath.Valid {
			t.Errorf("%s: exit %d, %+v; want it refused as by name", arg, code, byPath)
			continue
		}
		if strings.Join(byPath.Errors, "\n") != strings.Join(byName.Errors, "\n") {
			t.Errorf("%s: errors differ from by name:\nby path: %q\nby name: %q", arg, byPath.Errors, byName.Errors)
		}
	}
}

// Review of #3616 [B1]: an env declared by both a document and KCL is a load
// error for every command; naming the document by path reported it valid.
func TestEnvValidate_ByPathRefusesAnEnvAlsoDeclaredInKCL(t *testing.T) {
	dir := observeOnlyRepo(t, map[string]string{
		"deploy/envs/prod.yaml":  observeOnlyDoc,
		"deploy/kcl/prod/main.k": "output = {}\n",
	})
	byName, _ := validateJSON(t, dir, "prod")
	for _, arg := range []string{"deploy/envs/prod.yaml", filepath.Join(dir, "deploy", "envs", "prod.yaml")} {
		byPath, code := validateJSON(t, dir, arg)
		if code != exitWrong || byPath.Valid || !strings.Contains(strings.Join(byPath.Errors, "\n"), "declared twice") {
			t.Errorf("%s: exit %d, %+v; want declared twice", arg, code, byPath)
			continue
		}
		if strings.Join(byPath.Errors, "\n") != strings.Join(byName.Errors, "\n") || byPath.DeclaredBy != byName.DeclaredBy {
			t.Errorf("%s: differs from by name:\nby path: %+v\nby name: %+v", arg, byPath, byName)
		}
	}
}

// An env declared only by forge.yaml's legacy `envs:` shorthand is an env
// every `forge obs` verb resolves; `env validate` checked only env documents
// and KCL, so it said there was no env to validate (exit 2), and named one was
// "not declared here".
func TestEnvValidate_ForgeYAMLEnvsShorthand(t *testing.T) {
	dir := observeOnlyRepo(t, map[string]string{
		"forge.yaml": "name: acme\nenvs: [prod, staging]\nmonitoring:\n  endpoint: https://otel.example.com:4318\n",
		// staging is declared twice: forge.yaml envs: and a document.
		"deploy/envs/staging.yaml": strings.ReplaceAll(observeOnlyDoc, `"prod"`, `"staging"`),
	})
	out, code := runEnvValidateCmd(t, dir, "--json")
	if code != exitWrong {
		t.Fatalf("exit %d, want 1 (staging is declared twice):\n%s", code, out)
	}
	var report envValidateReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("not the --json report: %v\n%s", err, out)
	}
	byEnv := map[string]envValidation{}
	for _, v := range report.Envs {
		byEnv[v.Env] = v
	}
	prod, ok := byEnv["prod"]
	if !ok || !prod.Valid || prod.DeclaredBy != "forge.yaml" || prod.Workloads != 0 {
		t.Fatalf("prod = %+v (report %+v)", prod, report)
	}
	if notes := strings.Join(prod.Notes, "\n"); !strings.Contains(notes, "legacy envs:") || !strings.Contains(notes, "https://otel.example.com:4318") {
		t.Errorf("prod notes:\n%s", notes)
	}
	if staging := byEnv["staging"]; staging.Valid || !strings.Contains(strings.Join(staging.Errors, "\n"), "declared twice") {
		t.Errorf("staging = %+v", staging)
	}

	out, code = runEnvValidateCmd(t, dir, "prod")
	if code != 0 || !strings.Contains(out, "ok    prod  forge.yaml") || !strings.Contains(out, "note: ") {
		t.Errorf("prod by name: exit %d\n%s", code, out)
	}
}

// A forge.yaml that does not load fails the report: the envs it declares
// cannot be read, so "valid" would be a guess.
func TestEnvValidate_ForgeYAMLThatDoesNotLoadFails(t *testing.T) {
	dir := observeOnlyRepo(t, map[string]string{
		"forge.yaml":            "name: acme\nenvs: [Prod_1]\n",
		"deploy/envs/prod.yaml": observeOnlyDoc,
	})
	out, code := runEnvValidateCmd(t, dir, "--json")
	if code != exitWrong {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	var report envValidateReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("not the --json report: %v\n%s", err, out)
	}
	if report.Valid || !strings.Contains(strings.Join(report.ConfigErrors, "\n"), "Prod_1") {
		t.Errorf("report = %+v", report)
	}
}
