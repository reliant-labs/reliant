package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/configproto"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/templates"
)

// The identity splice finds its anchors in every env template forge ships, and
// writes what `forge project new --frontend` renders for a project with users.
func TestSpliceIdentityIntoEnvKCL_EveryScaffoldedEnv(t *testing.T) {
	for _, env := range []string{"dev", "staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			in := renderNoFrontendEnv(t, scaffoldedEnvTemplate(env), env)
			if strings.Contains(in, "identity = ") || strings.Contains(in, "import ..identity") {
				t.Fatalf("precondition: a no-frontend %s env declares an identity", env)
			}
			out, status := spliceIdentityIntoEnvKCL(in, "acme", env)
			if status != frontendKCLApplied {
				t.Fatalf("splice did not apply (status %d): an anchor moved in the %s env template", status, env)
			}
			wants := []string{"import ..identity as idn\n"}
			if env == "dev" {
				wants = append(wants, `identity = idn.IDENTITY | {runtime = forge.IdentityOnHost {infra = "idp"}}`,
					`engine = "zitadel"`, `engine = "mailpit"`, `plugin.resolve_port("acme-dev-idp", 8080)`, "infra += [")
			} else {
				wants = append(wants, "identity = idn.IDENTITY\n")
			}
			for _, want := range wants {
				if !strings.Contains(out, want) {
					t.Errorf("%s: spliced env lacks %q:\n%s", env, want, out)
				}
			}
			if env == "dev" && strings.Index(out, "_idp_port =") > strings.Index(out, "_bundle = forge.Bundle") {
				t.Error("dev: the IdP port must be declared before the bundle that reads it")
			}
			if again, st := spliceIdentityIntoEnvKCL(out, "acme", env); st != frontendKCLAlreadyDeclared || again != out {
				t.Errorf("second splice must be a no-op, status %d", st)
			}
		})
	}
}

// An env that already declares an identity (the author's, or a project with
// users) is left byte-for-byte.
func TestSpliceIdentityIntoEnvKCL_KeepsAnExistingIdentity(t *testing.T) {
	in := renderNoFrontendEnv(t, scaffoldedEnvTemplate("staging"), "staging")
	in = strings.Replace(in, "    secret_provider = ", "    identity = mine.IDENTITY\n    secret_provider = ", 1)
	if out, st := spliceIdentityIntoEnvKCL(in, "acme", "staging"); st != frontendKCLAlreadyDeclared || out != in {
		t.Errorf("an env with its own identity was changed (status %d)", st)
	}
	// A commented-out example is not a declaration.
	commented := renderNoFrontendEnv(t, scaffoldedEnvTemplate("staging"), "staging")
	commented = strings.Replace(commented, "    secret_provider = ", "    # identity = idn.IDENTITY\n    secret_provider = ", 1)
	if _, st := spliceIdentityIntoEnvKCL(commented, "acme", "staging"); st != frontendKCLApplied {
		t.Errorf("a commented identity counted as declared (status %d)", st)
	}
}

// bornWithoutSignInProject writes the files `forge project new <name>` (no
// frontend) leaves that growSignInForNativeFrontend reads, plus any extra.
func bornWithoutSignInProject(t *testing.T, extra func(root string)) (root string, cfg *config.ProjectConfig) {
	t.Helper()
	root = withTempProject(t, freshServiceForgeYAML)
	markServiceProject(t, root)
	for _, env := range []string{"dev", "staging", "prod"} {
		dir := filepath.Join(root, "deploy", "kcl", env)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := renderNoFrontendEnv(t, scaffoldedEnvTemplate(env), env)
		if err := os.WriteFile(filepath.Join(dir, "main.k"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The scaffold declares the app (sign_in = True) before it grows the broker.
	DeclareFrontendInKCL(root, "demo", "mobile", "rn", 0, nil)
	layout := configproto.For("demo")
	data := layout.TemplateData("github.com/example/demo")
	data.NoSignIn = true
	body, err := templates.ProjectTemplates().Render("config.proto.tmpl", data)
	if err != nil {
		t.Fatal(err)
	}
	protoPath := filepath.Join(root, filepath.FromSlash(layout.RootPath()))
	if err := os.MkdirAll(filepath.Dir(protoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protoPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/example/demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if extra != nil {
		extra(root)
	}
	cfg, err = generator.ReadProjectConfig(filepath.Join(root, "forge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return root, cfg
}

func serverInventory() codegen.Inventory {
	return codegen.Inventory{{Name: "api", Kind: config.ComponentKindServer}}
}

// A mobile frontend scaffolded into a project born without sign-in grows the
// broker's declarations, once.
func TestGrowSignInForNativeFrontend_GrowsAProjectBornWithoutSignIn(t *testing.T) {
	root, cfg := bornWithoutSignInProject(t, nil)
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	if !config.DeclaresSignInConfigFields(root) {
		t.Error("the broker's config fields were not declared")
	}
	for _, rel := range []string{"deploy/kcl/identity.k", "idp-steps.yaml"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s was not written: %v", rel, err)
		}
	}
	snapshot := map[string]string{}
	for _, rel := range []string{"deploy/kcl/dev/main.k", "deploy/kcl/staging/main.k", "deploy/kcl/prod/main.k", "deploy/kcl/identity.k", "idp-steps.yaml", configproto.For("demo").RootPath()} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		snapshot[rel] = string(b)
		if strings.HasSuffix(rel, "main.k") && !strings.Contains(string(b), "identity = idn.IDENTITY") {
			t.Errorf("%s declares no identity", rel)
		}
	}
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	for rel, want := range snapshot {
		if b, _ := os.ReadFile(filepath.Join(root, rel)); string(b) != want {
			t.Errorf("a second run rewrote %s", rel)
		}
	}
}

// --auth-mode none, --disable sign_in, an issuer of the author's own, and a
// project that already has users each keep forge from adding a broker.
func TestGrowSignInForNativeFrontend_HonorsTheOptOuts(t *testing.T) {
	cases := []struct {
		name  string
		extra func(root string)
		// wantGrown is whether the project may get the broker; wantFiles is
		// whether the grown declarations may exist.
		wantGrown bool
	}{
		{"born without sign-in", nil, true},
		{"--disable sign_in", func(root string) {
			p := filepath.Join(root, "forge.yaml")
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, append(b, []byte("features:\n  sign_in: false\n")...), 0o644)
		}, false},
		{"--auth-mode none", func(root string) {
			p := filepath.Join(root, "deploy", "kcl", "dev", "main.k")
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, append(b, []byte("\n"+codegen.AuthNoneDeclaration+"\n")...), 0o644)
		}, false},
		{"own issuer", func(root string) {
			p := filepath.Join(root, "deploy", "kcl", "dev", "config.k")
			_ = os.WriteFile(p, []byte("app_config = {\n    jwt_issuer = \"https://tenant.example.auth0.com/\"\n}\n"), 0o644)
		}, false},
		{"already has users", func(root string) {
			if err := generator.ScaffoldIdentityKCL(root, "demo"); err != nil {
				panic(err)
			}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, cfg := bornWithoutSignInProject(t, tc.extra)
			before, _ := os.ReadFile(filepath.Join(root, configproto.For("demo").RootPath()))
			if got := signInGrowthDeclined(root, cfg, serverInventory()) == ""; got != tc.wantGrown {
				t.Fatalf("may grow = %v, want %v", got, tc.wantGrown)
			}
			if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(filepath.Join(root, configproto.For("demo").RootPath()))
			if grew := string(before) != string(after); grew != tc.wantGrown {
				t.Errorf("config proto grew = %v, want %v", grew, tc.wantGrown)
			}
			if !tc.wantGrown && tc.name != "already has users" {
				for _, rel := range []string{"deploy/kcl/identity.k", "idp-steps.yaml"} {
					if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
						t.Errorf("%s was written despite the opt-out", rel)
					}
				}
			}
			for _, env := range []string{"dev", "staging", "prod"} {
				if b, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", env, "main.k")); tc.name != "already has users" && strings.Contains(string(b), "identity = idn.IDENTITY") != tc.wantGrown {
					t.Errorf("%s env identity declared = %v, want %v", env, !tc.wantGrown, tc.wantGrown)
				}
			}
		})
	}
}

// declareAPIInEnvs gives the env fixtures the `_api` declaration a real
// project's envs carry (the fixture template data leaves it out), and the
// project name the config declares.
func declareAPIInEnvs(root string) {
	stanza := codegen.APIWorkloadStanzaFor("github.com/example/demo", "demo", true) + "\n\n"
	for _, env := range []string{"dev", "staging", "prod"} {
		p := filepath.Join(root, "deploy", "kcl", env, "main.k")
		b, _ := os.ReadFile(p)
		out := strings.ReplaceAll(string(b), "acme", "demo")
		out = strings.Replace(out, "_workloads = [\n", stanza+"_workloads = [\n", 1)
		_ = os.WriteFile(p, []byte(out), 0o644)
	}
}

// The broker runs in the binary's `server`, which a project born with no
// service binds nowhere: growing the broker binds each env's `_api` the way
// that env binds a service, and an env the author already bound is left alone.
func TestGrowSignInForNativeFrontend_BindsTheAPIInEveryEnv(t *testing.T) {
	root, cfg := bornWithoutSignInProject(t, declareAPIInEnvs)
	envMain := func(env string) string {
		b, err := os.ReadFile(filepath.Join(root, "deploy", "kcl", env, "main.k"))
		if err != nil {
			t.Fatal(err)
		}
		return codegen.StripKCLProse(string(b))
	}
	for _, env := range []string{"dev", "staging", "prod"} {
		if strings.Contains(envMain(env), "(_api)") {
			t.Fatalf("precondition: a project born without a service binds _api in %s", env)
		}
	}
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	for env, binder := range map[string]string{"dev": "_on_host", "staging": "_hosted", "prod": "_hosted"} {
		if got := strings.Count(envMain(env), binder+"(_api)"); got != 1 {
			t.Errorf("%s binds %s(_api) %d times, want once:\n%s", env, binder, got, envMain(env))
		}
	}
	snapshot := map[string]string{}
	for _, env := range []string{"dev", "staging", "prod"} {
		snapshot[env] = envMain(env)
	}
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	for env, want := range snapshot {
		if envMain(env) != want {
			t.Errorf("a second run rewrote %s", env)
		}
	}
}

func TestGrowSignInForNativeFrontend_KeepsAnAPIBindingTheAuthorMade(t *testing.T) {
	root, cfg := bornWithoutSignInProject(t, func(root string) {
		declareAPIInEnvs(root)
		p := filepath.Join(root, "deploy", "kcl", "dev", "main.k")
		b, _ := os.ReadFile(p)
		mine := strings.Replace(string(b), "_workloads = [\n", "_workloads = [\n    _on_k3d(_api)\n", 1)
		if mine == string(b) {
			t.Fatal("precondition: the dev env has no _workloads list to bind into")
		}
		if err := os.WriteFile(p, []byte(mine), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "dev", "main.k"))
	body := codegen.StripKCLProse(string(b))
	if !strings.Contains(body, "_on_k3d(_api)") || strings.Contains(body, "_on_host(_api)") {
		t.Errorf("the author's own _api binding was displaced:\n%s", body)
	}
}

// With --disable sign_in or --auth-mode none no broker is grown, so no env is
// bound to run a server for it.
func TestGrowSignInForNativeFrontend_OptOutsBindNoAPI(t *testing.T) {
	root, cfg := bornWithoutSignInProject(t, func(root string) {
		p := filepath.Join(root, "forge.yaml")
		b, _ := os.ReadFile(p)
		_ = os.WriteFile(p, append(b, []byte("features:\n  sign_in: false\n")...), 0o644)
	})
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "dev", "main.k"))
	if strings.Contains(codegen.StripKCLProse(string(b)), "(_api)") {
		t.Error("the API was bound although no broker was grown")
	}
}

// Native sign-in is an explicit opt-in: a mobile app whose ClientApp the
// author declared without `sign_in = True` signs nobody in, so no broker is
// grown for it, however it was scaffolded.
func TestGrowSignInForNativeFrontend_NeedsTheAppsOptIn(t *testing.T) {
	root, cfg := bornWithoutSignInProject(t, nil)
	for _, env := range []string{"dev", "staging", "prod"} {
		p := filepath.Join(root, "deploy", "kcl", env, "main.k")
		b, _ := os.ReadFile(p)
		if !strings.Contains(string(b), "    sign_in = True\n") {
			t.Fatalf("precondition: the scaffold's ClientApp in %s lacks sign_in = True:\n%s", env, b)
		}
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "    sign_in = True\n", "")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := os.ReadFile(filepath.Join(root, configproto.For("demo").RootPath()))
	if err := growSignInForNativeFrontend(root, cfg, serverInventory(), "mobile"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(root, configproto.For("demo").RootPath()))
	if string(before) != string(after) {
		t.Error("the config proto grew the broker's fields for an app that does not sign in")
	}
	for _, rel := range []string{"deploy/kcl/identity.k", "idp-steps.yaml"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			t.Errorf("%s was written for an app that does not sign in", rel)
		}
	}
}

func TestClientAppSignsIn(t *testing.T) {
	const decl = "_m = forge.ClientApp {\n    name = \"acme-mobile\"\n    platform = \"react-native\"\n    app_id = \"com.acme.mobile\"\n    release_health = forge.ClientAppReleaseHealth {min_sessions = 5}\n    frontend = \"mobile\"\n%s}\n"
	for _, tc := range []struct {
		name, extra string
		want        bool
	}{
		{"opted in", "    sign_in = True\n", true},
		{"opted in after a nested literal", "    sign_in=True\n", true},
		{"explicitly off", "    sign_in = False\n", false},
		{"unset", "", false},
		{"only a comment says so", "    # sign_in = True\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clientAppSignsIn(fmt.Sprintf(decl, tc.extra), "acme", "mobile"); got != tc.want {
				t.Errorf("clientAppSignsIn = %v, want %v", got, tc.want)
			}
		})
	}
	other := "_o = forge.ClientApp {\n    name = \"other\"\n    platform = \"ios\"\n    app_id = \"com.other.app\"\n    sign_in = True\n}\n"
	if clientAppSignsIn(other, "acme", "mobile") {
		t.Error("another app's sign_in counted for the frontend's app")
	}
}
