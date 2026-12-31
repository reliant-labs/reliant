// Copyright (c) 2025 Reliant Labs
package projectconfig

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestLoadRecommendedMCPs(t *testing.T) {
	cfg, err := LoadRecommendedMCPs()
	if err != nil {
		t.Fatalf("Failed to load recommended MCPs: %v", err)
	}

	if len(cfg.Recommended) == 0 {
		t.Fatal("Expected at least one recommended MCP, got 0")
	}

	t.Logf("Loaded %d recommended MCPs:", len(cfg.Recommended))
	for _, rec := range cfg.Recommended {
		t.Logf("  - %s (%s): %s", rec.Name, rec.Category, rec.DisplayName)

		// Verify required fields
		if rec.Name == "" {
			t.Errorf("MCP has empty name")
		}
		if rec.DisplayName == "" {
			t.Errorf("MCP %s has empty display name", rec.Name)
		}
		if rec.Config.Type == "stdio" && rec.Config.Command == "" {
			t.Errorf("MCP %s has empty command for stdio transport", rec.Name)
		}
		if (rec.Config.Type == "sse" || rec.Config.Type == "http") && rec.Config.URL == "" {
			t.Errorf("MCP %s has empty URL for %s transport", rec.Name, rec.Config.Type)
		}

		// Test conversion to MCPServer
		server := rec.Config.ToMCPServer()
		if server.Command != rec.Config.Command {
			t.Errorf("Conversion failed for %s: command mismatch", rec.Name)
		}
	}
}

func TestRecommendedMCPs_NoSharedContext7Key(t *testing.T) {
	cfg, err := LoadRecommendedMCPs()
	if err != nil {
		t.Fatalf("Failed to load recommended MCPs: %v", err)
	}

	var context7 *RecommendedMCP
	for i := range cfg.Recommended {
		if cfg.Recommended[i].Name == "context7" {
			context7 = &cfg.Recommended[i]
			break
		}
	}
	if context7 == nil {
		t.Fatal("context7 recommended MCP not found")
	}

	if !context7.SetupRequired {
		t.Fatal("context7 should require setup")
	}

	fieldRequired := false
	for _, field := range context7.ConfigFields {
		if field.Key == "CONTEXT7_API_KEY" {
			fieldRequired = field.Required
		}
	}
	if !fieldRequired {
		t.Fatal("CONTEXT7_API_KEY field should be required")
	}

	if val := context7.Config.Env["CONTEXT7_API_KEY"]; val != "" {
		t.Fatalf("expected empty CONTEXT7_API_KEY default, got %q", val)
	}
}

func TestRecommendedMCPs_SerenaHasNoYFlag(t *testing.T) {
	cfg, err := LoadRecommendedMCPs()
	if err != nil {
		t.Fatalf("Failed to load recommended MCPs: %v", err)
	}

	for _, rec := range cfg.Recommended {
		if rec.Name != "serena" {
			continue
		}
		for _, arg := range rec.Config.Args {
			if arg == "-y" {
				t.Fatal("serena recommended config should not include -y for uvx")
			}
		}
		return
	}

	t.Fatal("serena recommended MCP not found")
}

func TestRecommendedMCPs_BundledSkillsSchema(t *testing.T) {
	cfg, err := LoadRecommendedMCPs()
	if err != nil {
		t.Fatalf("Failed to load recommended MCPs: %v", err)
	}

	var githubRec *RecommendedMCP
	for i := range cfg.Recommended {
		if cfg.Recommended[i].Name == "github" {
			githubRec = &cfg.Recommended[i]
			break
		}
	}
	if githubRec == nil {
		t.Fatal("github recommended MCP not found")
	}
	if githubRec.Bundles == nil || len(githubRec.Bundles.Skills) == 0 {
		t.Fatal("github recommended MCP should include bundled skills")
	}

	skill := githubRec.Bundles.Skills[0]
	if skill.Name == "" {
		t.Fatal("bundled skill should have a name")
	}
	if len(skill.Files) == 0 {
		t.Fatal("bundled skill should include files")
	}
	if skill.Files[0].Path == "" || skill.Files[0].Content == "" {
		t.Fatal("bundled skill file path/content must be non-empty")
	}
}

// pinnedVersion is an exact release: never a range, a dist-tag or a git ref.
var pinnedVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// envReference is a ${VAR} or $VAR the daemon expands at launch.
var envReference = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)

// packageSpecs returns every npm and PyPI package an entry launches: the
// package named after npx or uvx, in its command or in a shell script arg.
func packageSpecs(cfg MCPServerConfig) (npm, pypi []string) {
	tokens := []string{cfg.Command}
	for _, arg := range cfg.Args {
		tokens = append(tokens, strings.Fields(arg)...)
	}
	firstNonFlag := func(rest []string) string {
		for _, tok := range rest {
			if !strings.HasPrefix(tok, "-") {
				return tok
			}
		}
		return ""
	}
	for i, tok := range tokens {
		rest := tokens[i+1:]
		switch tok {
		case "npx":
			npm = append(npm, firstNonFlag(rest))
		case "uvx":
			if len(rest) >= 2 && rest[0] == "--from" {
				pypi = append(pypi, rest[1])
			} else {
				pypi = append(pypi, firstNonFlag(rest))
			}
		}
	}
	return npm, pypi
}

func loadRecommendedForTest(t *testing.T) []RecommendedMCP {
	t.Helper()
	cfg, err := LoadRecommendedMCPs()
	if err != nil {
		t.Fatalf("Failed to load recommended MCPs: %v", err)
	}
	return cfg.Recommended
}

// An unpinned package changes under users without a release of Reliant: a
// git HEAD or @latest is how serena and chrome-devtools drifted, and an
// open-ended dependency is how zen and sqlite started crashing.
func TestRecommendedMCPs_PackagesArePinned(t *testing.T) {
	t.Parallel()
	for _, rec := range loadRecommendedForTest(t) {
		if rec.Config.Type != string(MCPStdio) {
			continue
		}
		npm, pypi := packageSpecs(rec.Config)
		if len(npm)+len(pypi) == 0 {
			t.Errorf("%s: launches no npx or uvx package this test can check; teach packageSpecs its runner", rec.Name)
		}
		for _, spec := range npm {
			at := strings.LastIndex(spec, "@")
			if at <= 0 || !pinnedVersion.MatchString(spec[at+1:]) {
				t.Errorf("%s: npm package %q is not pinned to an exact version (name@1.2.3)", rec.Name, spec)
			}
		}
		for _, spec := range pypi {
			name, version, ok := strings.Cut(spec, "==")
			if !ok || name == "" || !pinnedVersion.MatchString(version) {
				t.Errorf("%s: PyPI package %q is not pinned to an exact version (name==1.2.3)", rec.Name, spec)
			}
		}
	}
}

// The setup wizard reads and edits only an http server's first header, and
// replaces all of them with that one when the user touches the auth
// controls. A second header would be lost, so read-only switches go in the URL.
func TestRecommendedMCPs_HTTPEntriesHaveAURLAndOneHeader(t *testing.T) {
	t.Parallel()
	for _, rec := range loadRecommendedForTest(t) {
		if rec.Config.Type != string(MCPHTTP) && rec.Config.Type != string(MCPSse) {
			continue
		}
		if !strings.HasPrefix(rec.Config.URL, "https://") {
			t.Errorf("%s: URL %q must be https", rec.Name, rec.Config.URL)
		}
		if len(rec.Config.Headers) != 1 {
			t.Errorf("%s: has %d headers, want exactly one", rec.Name, len(rec.Config.Headers))
		}
	}
}

// The daemon fills ${VAR} in a URL or header from the server's own env block,
// which the setup wizard fills from configFields. A reference to anything
// else would be filled from the user's whole environment, or not at all. An
// arg is expanded too, which would put a secret in the process list, so args
// hold no reference at all.
func TestRecommendedMCPs_EveryReferenceIsADeclaredSetting(t *testing.T) {
	t.Parallel()
	for _, rec := range loadRecommendedForTest(t) {
		fields := make(map[string]bool, len(rec.ConfigFields))
		for _, field := range rec.ConfigFields {
			fields[field.Key] = true
		}
		refs := envReference.FindAllStringSubmatch(rec.Config.URL, -1)
		for _, value := range rec.Config.Headers {
			refs = append(refs, envReference.FindAllStringSubmatch(value, -1)...)
		}
		for _, ref := range refs {
			name := ref[1]
			if _, declared := rec.Config.Env[name]; !declared {
				t.Errorf("%s: ${%s} is not a key of its env block", rec.Name, name)
			}
			if !fields[name] {
				t.Errorf("%s: ${%s} is not a configField, so setup never asks for it", rec.Name, name)
			}
		}
		for _, arg := range rec.Config.Args {
			if strings.Contains(arg, "$") {
				t.Errorf("%s: arg %q holds a $, which the daemon expands into the command line", rec.Name, arg)
			}
		}
	}
}

// configFields are what setup asks for and, when required, what InstallServer
// refuses to save without (internal/handlers/mcp, preflightMCPServer). Each
// must land in the env block the server reads, empty in the catalog so no
// user inherits another's value, and its validation must compile for both
// the wizard and the server.
func TestRecommendedMCPs_ConfigFieldsAreEnvKeys(t *testing.T) {
	t.Parallel()
	for _, rec := range loadRecommendedForTest(t) {
		if len(rec.ConfigFields) > 0 && !rec.SetupRequired && slices.ContainsFunc(rec.ConfigFields, func(f ConfigField) bool { return f.Required }) {
			t.Errorf("%s: has required configFields but is not setupRequired", rec.Name)
		}
		for _, field := range rec.ConfigFields {
			value, ok := rec.Config.Env[field.Key]
			if !ok {
				t.Errorf("%s: configField %s is not a key of its env block", rec.Name, field.Key)
			} else if value != "" {
				t.Errorf("%s: configField %s has the catalog default %q, want empty", rec.Name, field.Key, value)
			}
			if field.ValidationRegex != "" {
				if _, err := regexp.Compile(field.ValidationRegex); err != nil {
					t.Errorf("%s: configField %s validationRegex does not compile: %v", rec.Name, field.Key, err)
				}
			}
		}
	}
}

func TestRecommendedMCPs_SerenaIsDirScoped(t *testing.T) {
	t.Parallel()
	for _, rec := range loadRecommendedForTest(t) {
		if rec.Name != "serena" {
			continue
		}
		if !rec.Config.DirScoped || !rec.Config.ToMCPServer().DirScoped {
			t.Fatal("serena must be dirScoped: every project would otherwise share one index")
		}
		return
	}
	t.Fatal("serena recommended MCP not found")
}

func TestRecommendedMCP_Matches(t *testing.T) {
	t.Parallel()
	stdio := RecommendedMCP{Config: MCPServerConfig{Command: "npx", Args: []string{"-y", "pkg@1.0.0"}, Type: "stdio"}}
	http := RecommendedMCP{Config: MCPServerConfig{Type: "http", URL: "https://mcp.example.com/mcp?ref=${REF}", Args: []string{}}}
	const hostedURL = "https://mcp.example.com/mcp"
	hosted := RecommendedMCP{Config: MCPServerConfig{Type: "http", URL: hostedURL, Headers: map[string]string{"Authorization": "Bearer ${KEY}"}}}
	sending := func(headers map[string]string) MCPServer {
		return MCPServer{Type: MCPHTTP, URL: hostedURL, Headers: headers}
	}
	for _, tt := range []struct {
		name   string
		rec    RecommendedMCP
		server MCPServer
		want   bool
	}{
		{"same command and args", stdio, MCPServer{Command: "npx", Args: []string{"-y", "pkg@1.0.0"}, Env: []string{"K=v"}}, true},
		{"older version of the package", stdio, MCPServer{Command: "npx", Args: []string{"-y", "pkg"}}, false},
		{"another command", stdio, MCPServer{Command: "node", Args: []string{"-y", "pkg@1.0.0"}}, false},
		{"stdio config for an http entry", http, MCPServer{Command: "npx"}, false},
		{"same URL as written, a header the entry does not send", http, MCPServer{Type: MCPHTTP, URL: "https://mcp.example.com/mcp?ref=${REF}", Headers: map[string]string{"X": "y"}}, true},
		{"URL edited by the user", http, MCPServer{Type: MCPHTTP, URL: "https://mcp.example.com/mcp"}, false},
		{"the entry's header", hosted, sending(map[string]string{"Authorization": "Bearer ${KEY}"}), true},
		{"the entry's header in another case", hosted, sending(map[string]string{"authorization": "Bearer ${KEY}"}), true},
		{"the entry's header and one more", hosted, sending(map[string]string{"Authorization": "Bearer ${KEY}", "X-Team": "a"}), true},
		{"a credential from another variable", hosted, sending(map[string]string{"Authorization": "Bearer ${OTHER}"}), false},
		{"a literal credential", hosted, sending(map[string]string{"Authorization": "Bearer token"}), false},
		{"the credential in another header", hosted, sending(map[string]string{"X-Api-Key": "${KEY}"}), false},
		{"two spellings of the header that disagree", hosted, sending(map[string]string{"Authorization": "Bearer ${KEY}", "authorization": "Bearer ${OTHER}"}), false},
		{"no header", hosted, sending(nil), false},
	} {
		if got := tt.rec.Matches(tt.server); got != tt.want {
			t.Errorf("%s: Matches = %v, want %v", tt.name, got, tt.want)
		}
	}
}
