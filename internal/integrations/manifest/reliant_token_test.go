package manifest

import (
	"strings"
	"testing"
)

// reliantTokenManifest declares an api_key Reliant mints, as reliant_cloud
// does. Each case of TestReliantTokenRules edits one line of it.
const reliantTokenManifest = `
id: rcloud
version: 1
display_name: RCloud
connection:
  base_url: https://admin.reliant.example
  auth:
    - api_key:
        in: header
        name: Authorization
        prefix: "Bearer "
        reliant_token: { scopes: [vuln:read] }
actions:
  - id: findings.list
    placement: server
    params: { type: object }
    request: { method: GET, path: /findings }
`

func TestReliantTokenRules(t *testing.T) {
	m, err := Parse([]byte(reliantTokenManifest), TrustCurated)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	a, _ := Method(m.GetConnection(), AuthAPIKey)
	if got := a.GetApiKey().GetReliantToken().GetScopes(); len(got) != 1 || got[0] != "vuln:read" {
		t.Fatalf("reliant_token.scopes = %v", got)
	}
	withOptional, err := Parse([]byte(strings.Replace(reliantTokenManifest, "scopes: [vuln:read] }",
		"scopes: [vuln:read], optional_scopes: [deploy:read, obs:read, tests:read] }", 1)), TrustCurated)
	if err != nil {
		t.Fatalf("Parse with optional_scopes: %v", err)
	}
	a, _ = Method(withOptional.GetConnection(), AuthAPIKey)
	if got := a.GetApiKey().GetReliantToken().GetOptionalScopes(); strings.Join(got, ",") != "deploy:read,obs:read,tests:read" {
		t.Fatalf("reliant_token.optional_scopes = %v", got)
	}

	for name, tc := range map[string]struct {
		trust      Trust
		old, new   string
		wantSubstr string
	}{
		"a user manifest may not ask Reliant to mint": {
			trust: TrustUser, wantSubstr: "curated",
		},
		"the origin must be literal": {
			trust:      TrustCurated,
			old:        "  base_url: https://admin.reliant.example\n",
			new:        "  base_url: \"https://{{ connection.params.region }}.reliant.example\"\n  connection_params: [{ name: region }]\n",
			wantSubstr: "literal connection.base_url",
		},
		"no extra hosts": {
			trust:      TrustCurated,
			old:        "  base_url: https://admin.reliant.example\n",
			new:        "  base_url: https://admin.reliant.example\n  allowed_hosts: [elsewhere.example]\n",
			wantSubstr: "allowed_hosts",
		},
		"an unknown scope": {
			trust: TrustCurated, old: "[vuln:read]", new: "[vuln:raed]", wantSubstr: `"vuln:raed" is not an access-token scope`,
		},
		"no scopes": {
			trust: TrustCurated, old: "[vuln:read]", new: "[]", wantSubstr: "at least one scope",
		},
		"a scope twice": {
			trust: TrustCurated, old: "[vuln:read]", new: "[vuln:read, vuln:read]", wantSubstr: "listed twice",
		},
		"an unknown optional scope": {
			trust: TrustCurated, old: "scopes: [vuln:read] }", new: "scopes: [vuln:read], optional_scopes: [deploy:raed] }",
			wantSubstr: `optional_scopes: "deploy:raed" is not an access-token scope`,
		},
		"a scope both required and optional": {
			trust: TrustCurated, old: "scopes: [vuln:read] }", new: "scopes: [vuln:read], optional_scopes: [deploy:read, vuln:read] }",
			wantSubstr: `optional_scopes: "vuln:read" is listed twice`,
		},
		"only optional scopes": {
			trust: TrustCurated, old: "scopes: [vuln:read] }", new: "scopes: [], optional_scopes: [deploy:read] }",
			wantSubstr: "at least one scope",
		},
	} {
		t.Run(name, func(t *testing.T) {
			doc := reliantTokenManifest
			if tc.old != "" {
				if !strings.Contains(doc, tc.old) {
					t.Fatalf("case edits %q, which the manifest does not contain", tc.old)
				}
				doc = strings.Replace(doc, tc.old, tc.new, 1)
			}
			_, err := Parse([]byte(doc), tc.trust)
			if err == nil || !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("Parse error = %v, want one containing %q", err, tc.wantSubstr)
			}
		})
	}
}
