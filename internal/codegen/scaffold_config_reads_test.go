package codegen

import (
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// jwtFields is every field auth.go's JWT validator reads, under env names
// prefixed with prefix.
func jwtFields(prefix string) []ConfigField {
	var out []ConfigField
	for _, g := range jwtConfigFields {
		out = append(out, ConfigField{Name: strings.ToLower(g), GoName: g, GoType: "string", ProtoType: "string", EnvVar: prefix + strings.ToUpper(g)})
	}
	return out
}

// auth.go and login_broker.go read the config that declares their fields: a
// command config's, or — when no config the binary loads declares them — none.
func TestConfigDeclaring_TheConfigThatDeclaresTheScaffoldsFields(t *testing.T) {
	dir := t.TempDir()
	writeRootGo(t, dir)
	msgs := reliantShapedMessages()
	if typ, found := configDeclaringIn(msgs, dir, jwtConfigFields); found {
		t.Fatalf("no config declares the jwt_* fields, yet configDeclaringIn found %q", typ)
	}
	for i := range msgs {
		if msgs[i].Name == "ApiConfig" {
			msgs[i].Fields = append(msgs[i].Fields, jwtFields("API_")...)
		}
	}
	if typ, found := configDeclaringIn(msgs, dir, jwtConfigFields); !found || typ != "ApiConfig" {
		t.Fatalf("configDeclaringIn = %q, %v; want ApiConfig, the command config that declares them", typ, found)
	}
	app := []ConfigMessage{{Name: "AppConfig", Fields: jwtFields("")}}
	if typ, found := configDeclaringIn(app, dir, jwtConfigFields); !found || typ != "" {
		t.Fatalf("an AppConfig that declares them is the root config: %q, %v", typ, found)
	}
}

func renderFormatted(t *testing.T, tmpl string, data any) string {
	t.Helper()
	out, err := templates.ProjectTemplates().Render(tmpl, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.Source(out); err != nil {
		t.Fatalf("%s does not format: %v\n%s", tmpl, err, out)
	}
	return string(out)
}

func TestAuthScaffold_ReadsOnlyWhatItsConfigDeclares(t *testing.T) {
	none := renderFormatted(t, "app-auth.go.tmpl", AuthSetupTemplateData{Module: "example.com/rbc", Graph: true, NoJWTConfig: true})
	if regexp.MustCompile(`\bcfg\.[A-Z]`).MatchString(none) || strings.Contains(none, "oauth2") || !strings.Contains(none, "func SetupAuth(cfg *config.Config) (*auth.Authenticator, error) {\n\treturn nil, nil\n}") {
		t.Errorf("with no jwt_* settings SetupAuth reads none and builds no validator:\n%s", none)
	}
	cmd := renderFormatted(t, "app-auth.go.tmpl", AuthSetupTemplateData{Module: "example.com/rbc", Graph: true, AuthConfigType: "ApiConfig"})
	if !strings.Contains(cmd, "func SetupAuth(cfg *config.ApiConfig) (*auth.Authenticator, error) {") || !strings.Contains(cmd, "jwksURL := cfg.JwtJwksUrl") {
		t.Errorf("SetupAuth reads the command config that declares the jwt_* fields:\n%s", cmd)
	}
	providers := renderFormatted(t, "providers-graph.go.tmpl", providersGraphData{Module: "example.com/rbc", ConfigFields: map[string]bool{}, AuthConfigType: "ApiConfig", NoBrokerConfig: true})
	if !strings.Contains(providers, "Config *config.ApiConfig") || strings.Contains(providers, "LoginBroker") {
		t.Errorf("UserAuth takes the config SetupAuth reads, and no sign-in routes are wired without a broker config:\n%s", providers)
	}

	// A project whose own pkg/middleware declares no NewAuthInterceptor
	// gets forge's authn interceptor over the generated allow-list.
	own := renderFormatted(t, "providers-graph.go.tmpl", providersGraphData{Module: "example.com/rbc", ConfigFields: map[string]bool{"RateLimitRps": true, "RateLimitBurst": true}, NoProjectAuthInterceptor: true})
	if strings.Contains(own, "middleware.NewAuthInterceptor") || strings.Contains(own, "middleware.AuthDeps") || strings.Contains(own, "middleware.ClaimsFromContext") ||
		!strings.Contains(own, "authn.NewInterceptor(policy)") || !strings.Contains(own, "middleware.UnauthenticatedProcedures") {
		t.Errorf("without the project's NewAuthInterceptor, UserAuth calls forge's:\n%s", own)
	}
}

func TestProjectDeclaresAuthInterceptor(t *testing.T) {
	dir := t.TempDir()
	if !projectDeclaresAuthInterceptor(dir) {
		t.Error("a project with no pkg/middleware yet is about to get forge's")
	}
	mw := filepath.Join(dir, "pkg", "middleware")
	if err := os.MkdirAll(mw, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(mw, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("procedures_gen.go", "package middleware\n")
	write("claims.go", "package middleware\n\nfunc Other() {}\n")
	if projectDeclaresAuthInterceptor(dir) {
		t.Error("a middleware package of the project's own without NewAuthInterceptor")
	}
	write("middleware.go", "package middleware\n\nfunc NewAuthInterceptor(deps AuthDeps) {}\n")
	if !projectDeclaresAuthInterceptor(dir) {
		t.Error("forge's scaffolded middleware.go declares it")
	}
}

// TestProvidersGraph_EnricherComponentSeam pins the DB-backed enrich seam:
// with a middleware.go that declares ClaimsEnricher, UserAuthDeps takes an
// optional enricher component and hands it to the interceptor, so enrichment
// that reads the database is an ordinary component the graph wires. A
// middleware.go scaffolded before the seam gets neither, so it still compiles.
func TestProvidersGraph_EnricherComponentSeam(t *testing.T) {
	with := renderFormatted(t, "providers-graph.go.tmpl", providersGraphData{Module: "example.com/rbc", HasDatabase: true, ConfigFields: map[string]bool{}, ClaimsEnricher: true})
	for _, want := range []string{"// forge:optional-dep\n\tEnrich middleware.ClaimsEnricher", "middleware.AuthDeps{AnonymousOK: false, Enrich: d.Enrich}"} {
		if !strings.Contains(with, want) {
			t.Errorf("UserAuth does not take an enricher component (%q missing):\n%s", want, with)
		}
	}
	without := renderFormatted(t, "providers-graph.go.tmpl", providersGraphData{Module: "example.com/rbc", HasDatabase: true, ConfigFields: map[string]bool{}})
	if strings.Contains(without, "ClaimsEnricher") || strings.Contains(without, "d.Enrich") {
		t.Errorf("a middleware.go without the seam must not be named:\n%s", without)
	}
}

func TestProjectDeclaresClaimsEnricher(t *testing.T) {
	dir := t.TempDir()
	if !projectDeclaresClaimsEnricher(dir) {
		t.Error("a project with no pkg/middleware yet is about to get forge's, which declares it")
	}
	mw := filepath.Join(dir, "pkg", "middleware")
	if err := os.MkdirAll(mw, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(mw, "middleware.go")
	if err := os.WriteFile(path, []byte("package middleware\n\nfunc NewAuthInterceptor(deps AuthDeps) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if projectDeclaresClaimsEnricher(dir) {
		t.Error("a middleware.go scaffolded before the seam does not declare it")
	}
	if err := os.WriteFile(path, []byte("package middleware\n\ntype ClaimsEnricher interface {\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !projectDeclaresClaimsEnricher(dir) {
		t.Error("forge's scaffolded middleware.go declares it")
	}
}

// In development the session cookie is plain-named, and UserAuth reads
// Environment from the config SetupAuth takes — a binary_config project's
// command config as well as the root one. A config that declares no
// Environment gets no DevSessionCookie line (it would not compile).
func TestProvidersGraph_DevSessionCookieReadsTheAuthConfigsEnvironment(t *testing.T) {
	msgs := []ConfigMessage{
		{Name: "ApiConfig", Fields: append(jwtFields("API_"), ConfigField{Name: "environment", GoName: "Environment", GoType: "string", ProtoType: "string", EnvVar: "API_ENVIRONMENT"})},
		{Name: "WorkerConfig", Fields: jwtFields("WORKER_")},
	}
	for _, tc := range []struct {
		typ  string
		root map[string]bool
		want bool
	}{
		{"", map[string]bool{"Environment": true}, true},
		{"", map[string]bool{}, false},
		{"ApiConfig", map[string]bool{}, true},
		{"WorkerConfig", map[string]bool{"Environment": true}, false},
	} {
		if got := configTypeDeclares(msgs, tc.typ, tc.root, "Environment"); got != tc.want {
			t.Errorf("configTypeDeclares(%q, root %v) = %v, want %v", tc.typ, tc.root, got, tc.want)
		}
	}
	providers := renderFormatted(t, "providers-graph.go.tmpl", providersGraphData{Module: "example.com/rbc", ConfigFields: map[string]bool{}, AuthConfigType: "ApiConfig", NoBrokerConfig: true, DevSessionCookie: true})
	if !strings.Contains(providers, "Config *config.ApiConfig") || !strings.Contains(providers, `authDeps.DevSessionCookie = d.Config.Environment == "development"`) {
		t.Errorf("UserAuth sets DevSessionCookie from the command config SetupAuth reads:\n%s", providers)
	}
}

// Every graph providers.go hands the API listener the generated MCP table:
// providers.go is scaffold-once, and an rpc opted in after birth must be
// served without editing it. An empty table serves nothing (serverkit).
func TestProvidersGraph_MCPTableAlwaysWired(t *testing.T) {
	out := renderFormatted(t, "providers-graph.go.tmpl", providersGraphData{Module: "example.com/rbc", HasDatabase: true, ConfigFields: map[string]bool{}})
	for _, want := range []string{`"github.com/reliant-labs/forge/pkg/mcpkit"`, "MCP: &mcpkit.Config{", "Tools:             middleware.MCPTools(),", "AllowedOrigins:    d.ServerCfg.CORSOrigins,", "CredentialHeaders: []string{middleware.APIKeyHeader},"} {
		if !strings.Contains(out, want) {
			t.Errorf("providers.go lacks %q", want)
		}
	}
}
