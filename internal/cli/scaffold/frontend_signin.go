package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
)

// growSignInForNativeFrontend gives a project born without browser sign-in the
// login broker a native app signs in through, when a mobile frontend is
// scaffolded into it. `forge project new` with no --frontend declares no
// users (no identity.k, no oidc_*/idp_* config fields), so without this the
// app would have no handoff to sign in against and the author would grow the
// broker by hand (`forge skill load auth/no-sign-in`).
//
// It writes the same declarations `forge project new --frontend` does: the
// broker's config fields, deploy/kcl/identity.k, idp-steps.yaml and, in every
// env, the identity (and in dev the IdP and mail catcher it runs on). The
// next `forge generate` births login_broker.go and the Sessions wiring from
// them. The forge.ClientApp (declareFrontendInKCL) then derives the handoff
// allowlist, and with no web frontend the built-in sign-in pages.
//
// Only an app that opted in grows it (`sign_in = True` on its forge.ClientApp,
// which the scaffold writes); an app the author declared without it signs
// nobody in, so it gets no broker.
//
// The project's own choices are honored: --auth-mode none (nobody signs in),
// --disable sign_in (features.sign_in pinned off: another provider signs
// users in), a project that already declares users or the broker's fields
// (nothing is overwritten; identity.k existing IS the decision), and one that
// pins its own issuer (jwt_issuer / jwt_jwks_url in an env's config). Each is
// reported rather than silently skipped. Re-running is a no-op.
func growSignInForNativeFrontend(root string, cfg *config.ProjectConfig, inv codegen.Inventory, frontendName string) error {
	if !frontendSignsIn(root, cfg.Name, frontendName) {
		fmt.Printf("\n📱 No login broker was added for this mobile app: its forge.ClientApp does not set `sign_in = True`,\n" +
			"   so the app does not sign in. Set it (and `forge skill load auth/no-sign-in` adds the broker) to opt in.\n")
		return nil
	}
	if reason := signInGrowthDeclined(root, cfg, inv); reason != "" {
		if reason != signInAlreadyDeclared {
			fmt.Printf("\n📱 No login broker was added for this mobile app: %s\n"+
				"   Native sign-in needs one: `forge skill load auth/no-sign-in` adds it by hand.\n", reason)
		}
		return nil
	}
	if codegenOff(cfg) {
		return nil
	}
	status, err := generator.ScaffoldSignInConfigFields(root, cfg.ModulePath)
	if err != nil {
		return err
	}
	if status == generator.SignInFieldsNoAnchor {
		fmt.Printf("\n📱 No login broker was added for this mobile app: the config proto is not the scaffolded shape " +
			"(the broker's idp_*/oidc_* fields could not be placed). Declare them by hand: `forge skill load auth/no-sign-in`.\n")
		return nil
	}
	if err := generator.ScaffoldIdentityKCL(root, cfg.Name); err != nil {
		return err
	}
	if err := generator.ScaffoldIDPSteps(root, cfg.Name); err != nil {
		return err
	}
	declareIdentityInKCL(root, cfg.Name)
	bindAPIForBroker(root, cfg.Name)
	fmt.Printf("\n📱 This project had no sign-in, so a mobile app has nothing to sign in against: added the login broker's\n" +
		"   config fields, deploy/kcl/identity.k and idp-steps.yaml, and the identity in every env's main.k.\n" +
		"   `forge generate` births internal/app/login_broker.go; with no web frontend the broker serves built-in\n" +
		"   sign-in pages the app opens in the system browser. Opt out with --disable sign_in at project creation.\n")
	if hasWebFrontend(cfg) {
		fmt.Printf("   This project also has a web frontend, so the built-in pages stay off: the app signs in through that\n" +
			"   frontend's /auth/sign-in (scaffold it with --auth-mode native), or set BUILTIN_AUTH_PAGES=true on the api.\n")
	}
	return nil
}

// frontendSignsIn reports whether any env declares the ClientApp of
// frontendName with `sign_in = True`: native sign-in is an explicit opt-in,
// and the broker is grown only for an app that opted in.
func frontendSignsIn(root, projectName, frontendName string) bool {
	files, _ := filepath.Glob(filepath.Join(root, "deploy", "kcl", "*", "main.k"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && clientAppSignsIn(string(b), projectName, frontendName) {
			return true
		}
	}
	return false
}

func hasWebFrontend(cfg *config.ProjectConfig) bool {
	for _, f := range cfg.Frontends {
		if f.Type != "react-native" {
			return true
		}
	}
	return false
}

// signInAlreadyDeclared is signInGrowthDeclined's answer for a project that
// has its sign-in already: nothing to grow, nothing to say.
const signInAlreadyDeclared = "already"

func codegenOff(cfg *config.ProjectConfig) bool {
	return cfg.Features.Pinned(config.FeatureCodegen) && !cfg.Features.CodegenEnabled()
}

// signInGrowthDeclined names why the project must not be given a login broker,
// or "" when it may. signInAlreadyDeclared means it has one (or has said how
// it signs in) and needs nothing.
func signInGrowthDeclined(root string, cfg *config.ProjectConfig, inv codegen.Inventory) string {
	switch {
	case cfg.Features.Pinned(config.FeatureSignIn) && !cfg.Features.SignInEnabled():
		return "features.sign_in is pinned off (--disable sign_in): your own provider signs users in."
	case codegen.ProjectDeclaredAuthNone(root):
		return "the project was created with --auth-mode none: nobody signs in."
	case codegen.ProjectDeclaresIdentity(root):
		return signInAlreadyDeclared
	case config.DeclaresSignInConfigFields(root):
		return "the config proto already declares the broker's fields without a deploy/kcl/identity.k: wire the identity you sign in against yourself."
	case projectPinsIssuer(root):
		return "an env's config sets jwt_issuer or jwt_jwks_url, so your own issuer signs users in."
	case len(inv) == 0 && !cfg.Features.MigrationsEnabled():
		return "the project has no backend to host it."
	case !devEnvHasDatabase(root):
		return "the dev env declares no database, and the broker keeps its sessions in one."
	}
	return ""
}

var pinnedIssuerRE = regexp.MustCompile(`(?m)^\s*(jwt_issuer|jwt_jwks_url)\s*=\s*"[^"]`)

// projectPinsIssuer reports whether any env's config.k pins an issuer, which
// is how a project brings its own (identity.k's own doc says so).
func projectPinsIssuer(root string) bool {
	files, _ := filepath.Glob(filepath.Join(root, "deploy", "kcl", "*", "config.k"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && pinnedIssuerRE.MatchString(codegen.StripKCLProse(string(b))) {
			return true
		}
	}
	return false
}

func devEnvHasDatabase(root string) bool {
	b, err := os.ReadFile(filepath.Join(root, "deploy", "kcl", codegen.DevEnvName, "main.k"))
	return err == nil && strings.Contains(codegen.StripKCLProse(string(b)), "_postgres_port =")
}

// declareIdentityInKCL declares the identity in every env's main.k, advisory
// like declareFrontendInKCL: an env that is missing, restructured past the
// anchors, or already declares one is left as it is and the lines to add are
// printed.
func declareIdentityInKCL(root, projectName string) {
	envs, err := os.ReadDir(filepath.Join(root, "deploy", "kcl"))
	if err != nil {
		return
	}
	for _, env := range envs {
		if !env.IsDir() {
			continue
		}
		rel := filepath.Join("deploy", "kcl", env.Name(), "main.k")
		path := filepath.Join(root, rel)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		updated, status := spliceIdentityIntoEnvKCL(string(raw), projectName, env.Name())
		switch status {
		case frontendKCLApplied:
			if err := atomicfile.WriteFile(path, []byte(updated), 0o644); err != nil {
				fmt.Printf("\n⚠️  could not update %s: %v\n%s\n", rel, err, identityStanzaHint(rel, env.Name()))
				continue
			}
			fmt.Printf("   - %s (identity declared)\n", rel)
		case frontendKCLNoAnchor:
			fmt.Printf("\n📝 %s\n", identityStanzaHint(rel, env.Name()))
		}
	}
}

// bindAPIForBroker binds each env's `_api` workload. The login broker lives in
// the binary's `server` root, and a project born with no service binds `_api`
// nowhere (scaffoldEnvBindings), so without this `forge env up` runs no server,
// no broker, and the app's API origin has nothing to resolve to. Advisory like
// declareIdentityInKCL: an env that already binds `_api`, or cannot be edited
// unambiguously, is left as it is.
func bindAPIForBroker(root, projectName string) {
	envs, err := os.ReadDir(filepath.Join(root, "deploy", "kcl"))
	if err != nil {
		return
	}
	for _, env := range envs {
		if !env.IsDir() {
			continue
		}
		rel := filepath.Join("deploy", "kcl", env.Name(), "main.k")
		res, err := codegen.AppendEnvAPIBinding(root, projectName, env.Name())
		switch {
		case err != nil:
			fmt.Printf("\n⚠️  could not update %s: %v\n   Bind the API by hand: add `%s(%s)` to its `_workloads` list.\n",
				rel, err, codegen.EnvBinder(env.Name(), codegen.WorkloadKindService), codegen.APIWorkloadIdent)
		case res.Applied:
			fmt.Printf("   - %s (the API, which hosts the login broker, bound: %s(%s))\n", rel, res.Binder, res.Bound)
		case res.NoServer:
			fmt.Printf("\n📝 %s declares no workload running the binary's `server`, which hosts the login broker.\n"+
				"   Bind one in %s to run it there: `_api`, a fw.Workload of the project binary with `config_gen.root_of(\"server\")`.\n",
				rel, env.Name())
		}
	}
}

func identityStanzaHint(rel, env string) string {
	if env == codegen.DevEnvName {
		return "Declare the identity in " + rel + " by hand (forge could not place it unambiguously): `import ..identity as idn`, a forge.HostInfra `idp` (engine \"zitadel\") and `mail` (engine \"mailpit\") in `infra`, and `identity = idn.IDENTITY | {runtime = forge.IdentityOnHost {infra = \"idp\"}}` in the bundle (`forge skill load auth/dev-loop`)."
	}
	return "Declare the identity in " + rel + " by hand (forge could not place it unambiguously): `import ..identity as idn` and `identity = idn.IDENTITY` in the bundle."
}

var (
	workloadsImportLine = regexp.MustCompile(`(?m)^import \.\.workloads as wl\n`)
	identityDeclared    = regexp.MustCompile(`(?m)^\s*identity\s*=`)
	identityImported    = regexp.MustCompile(`(?m)^import \.\.identity as idn\b`)
)

const identityImportBlock = "\n# The users — declared once, shared by every env; only where they run differs.\nimport ..identity as idn\n"

// spliceIdentityIntoEnvKCL is the pure core of declareIdentityInKCL: the
// import, in dev the IdP and mail ports, and the identity, written as the env
// templates render them for a project with users.
func spliceIdentityIntoEnvKCL(content, projectName, env string) (string, frontendKCLStatus) {
	stripped := codegen.StripKCLProse(content)
	if identityDeclared.MatchString(stripped) {
		return content, frontendKCLAlreadyDeclared
	}
	bundles := regexp.MustCompile(`(?m)^_bundle = forge\.Bundle \{`).FindAllStringIndex(content, -1)
	secrets := bundleSecretProviderLine.FindAllStringIndex(content, -1)
	imports := workloadsImportLine.FindAllStringIndex(content, -1)
	if len(bundles) != 1 || len(secrets) != 1 || secrets[0][0] < bundles[0][0] || (len(imports) != 1 && !identityImported.MatchString(stripped)) {
		return content, frontendKCLNoAnchor
	}
	dev := env == codegen.DevEnvName
	if dev && !strings.Contains(stripped, "_postgres_port =") {
		return content, frontendKCLNoAnchor
	}

	var entry, declaration strings.Builder
	if dev {
		fmt.Fprintf(&declaration, "# The dev IdP's origin must stay stable BETWEEN runs. resolve_port chooses\n"+
			"# a free port once, then reuses its reservation even while the IdP answers.\n"+
			"_idp_port = plugin.resolve_port(%q, 8080)\n"+
			"_idp_origin = \"http://localhost:${_idp_port}\"\n\n"+
			"# The dev mail catcher's SMTP port. Its web UI is on this port + 7000.\n"+
			"_mail_port = plugin.resolve_port(%q, 1025)\n\n",
			projectName+"-"+env+"-idp", projectName+"-"+env+"-mail")
		entry.WriteString("    # The dev identity provider and mail catcher, supervised host processes;\n" +
			"    # `idp-steps.yaml` is the IdP's declarative bootstrap.\n" +
			"    infra += [\n" +
			"        forge.HostInfra {\n            name = \"idp\"\n            engine = \"zitadel\"\n            port = _idp_port\n            idp_database_port = _postgres_port\n        }\n" +
			"        forge.HostInfra {\n            name = \"mail\"\n            engine = \"mailpit\"\n            port = _mail_port\n        }\n" +
			"    ]\n" +
			"    # THE USERS, declared once in deploy/kcl/identity.k and run here on the dev IdP above.\n" +
			"    identity = idn.IDENTITY | {runtime = forge.IdentityOnHost {infra = \"idp\"}}\n")
	} else {
		entry.WriteString("    # THE USERS (deploy/kcl/identity.k), hosted: the control plane gives this\n" +
			"    # env its own identity instance and delivers its issuer, audience, client\n" +
			"    # id and broker token to the API (forge.IdentityRef): nothing is copied by hand.\n")
		if strings.Contains(stripped, "claimable = True") {
			entry.WriteString("    identity = idn.IDENTITY | {signup = \"open\"}\n")
		} else {
			entry.WriteString("    identity = idn.IDENTITY\n")
		}
	}

	// Insert from the end backwards so the earlier offsets stay valid.
	out := content[:secrets[0][0]] + entry.String() + content[secrets[0][0]:]
	if declaration.Len() > 0 {
		out = out[:bundles[0][0]] + declaration.String() + out[bundles[0][0]:]
	}
	if !identityImported.MatchString(stripped) {
		at := imports[0][1]
		out = out[:at] + identityImportBlock + out[at:]
	}
	return out, frontendKCLApplied
}
