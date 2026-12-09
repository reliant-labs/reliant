package installers

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// readRepoFile returns rel's content, read by this process so Go's test cache
// sees it.
func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(repoFile(t, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// codeLines drops YAML comment lines, so a comment that names a forbidden
// spelling (to explain why it is absent) is not mistaken for using it.
func codeLines(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return out
}

// docs/installers/update-forge-formula.yml mirrors the tap's formula workflow
// (homebrew-reliant #142), so copying it into the tap must never bring back the
// version it replaced: that one opened an approval-only pull request for every
// release, nothing merged them, and `brew install reliant-labs/reliant/forge`
// stayed at 1.1.0 for a month while forge reached 1.30.1. This pins the
// self-publishing path: verify, then push with the tap's deploy key, close the
// pull requests a newer bump supersedes, and alarm on staleness measured from
// the first release the tap is missing.
//
// It also keeps an older lesson: ubuntu-latest's Homebrew is installed but NOT
// on PATH, so a bare `brew` step is "command not found" and no formula ever
// lands. Every brew call goes through the tap's brew-verify.sh, which puts it
// on PATH first.
func TestTapWorkflowMirrorPublishesThroughTheGate(t *testing.T) {
	body := readRepoFile(t, "docs/installers/update-forge-formula.yml")
	if !strings.Contains(body, "\n# ---- end of forge's header ----\n") {
		t.Fatal("update-forge-formula.yml lost the line that ends forge's header; the text below it must stay byte-identical to the tap's workflow")
	}
	lines := codeLines(body)
	code := strings.Join(lines, "\n")
	for _, want := range []string{
		"types: [forge-release-published]", // scripts/release-forge.sh's dispatch
		"schedule:",                        // the safety net for a lost dispatch
		".github/scripts/render-forge-formula.sh",
		".github/scripts/brew-verify.sh formula",
		"ssh-key: ${{ secrets.HOMEBREW_TAP_DEPLOY_KEY }}",
		".github/scripts/publish.sh formula",
		".github/scripts/supersede.sh formula",
		".github/scripts/behind-since.sh reliant-labs/forge",
		".github/scripts/staleness.sh forge",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("update-forge-formula.yml no longer runs %q", want)
		}
	}
	// A pull request is publish.sh's fallback when the deploy key is missing,
	// never the workflow's own way to publish.
	if strings.Contains(code, "gh pr create") {
		t.Errorf("update-forge-formula.yml opens a pull request itself; publishing goes through .github/scripts/publish.sh")
	}
	for _, line := range lines {
		if s := strings.TrimSpace(line); strings.HasPrefix(s, "brew ") {
			t.Errorf("line %q calls brew directly; go through .github/scripts/brew-verify.sh, which puts Homebrew on PATH", s)
		}
	}
}

// npm accepts a publish of @reliantlabs/forge only from the workflow registered
// as its trusted publisher: reliant-labs/forge's release-npm.yml. Renaming the
// file fails this read, and the registration must move with it
// (docs/releasing.md, "Installers").
func TestNpmPublishWorkflowUsesTrustedPublishing(t *testing.T) {
	body := strings.Join(codeLines(readRepoFile(t, ".github/workflows/release-npm.yml")), "\n")
	for _, want := range []string{
		"id-token: write",      // the OIDC token npm exchanges
		"types: [published]",   // after the release's archives exist
		`npm pkg set version=`, // the tag's version, not the tagged manifest's
		"npm publish --provenance --access public",
		"scripts/verify-npm-published.sh",
		// The MCP registry listing follows every npm release, logged in with
		// the same OIDC token, by a publisher pinned to its digest.
		"mcp-publisher login github-oidc",
		"mcp-publisher publish server.json",
		"sha256sum --strict -c -",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("release-npm.yml lacks %q", want)
		}
	}
	if !regexp.MustCompile(`(?m)^\s+MCP_PUBLISHER_SHA256: [0-9a-f]{64}$`).MatchString(body) {
		t.Errorf("release-npm.yml does not pin mcp-publisher's sha256 (MCP_PUBLISHER_SHA256)")
	}
	if !regexp.MustCompile(`(?m)^\s+MCP_PUBLISHER_VERSION: \d+\.\d+\.\d+$`).MatchString(body) {
		t.Errorf("release-npm.yml does not pin mcp-publisher's version (MCP_PUBLISHER_VERSION)")
	}
	// The listing is published only after npm serves the version it names:
	// the registry fetches the package to verify mcpName.
	if npm, mcp := strings.Index(body, "npm publish --provenance"), strings.Index(body, "mcp-publisher publish"); npm < 0 || mcp < npm {
		t.Errorf("release-npm.yml must publish the MCP registry listing after the npm package")
	}
	// Nothing of the listing's may gate the npm publish: installing
	// mcp-publisher downloads from github.com and validating calls the
	// registry, so either failing before npm's publish would keep the package
	// off npm for a listing problem.
	npm := strings.Index(body, "npm publish --provenance")
	for _, step := range []string{"mcp-publisher_linux_amd64.tar.gz", "mcp-publisher validate"} {
		if i := strings.Index(body, step); i < 0 || i < npm {
			t.Errorf("release-npm.yml runs %q before the npm publish; the MCP listing must not gate it", step)
		}
	}
	// A token would take precedence over the OIDC exchange and silently turn
	// this back into token auth.
	for _, banned := range []string{"NODE_AUTH_TOKEN", "NPM_TOKEN"} {
		if strings.Contains(body, banned) {
			t.Errorf("release-npm.yml sets %s; publishing must use trusted publishing only", banned)
		}
	}
}

// @reliantlabs/forge-web-runtime is published only by the workflow registered
// as its trusted publisher: reliant-labs/forge's release-web-runtime.yml, run
// by the web-runtime/v* tag that scripts/release-web-runtime.sh pushes (at a
// release train cut and at every forge release). Renaming the file or moving
// the publish to another trigger breaks publishing until the npm registration
// moves with it, so this pins the file, its trigger and the OIDC publish.
func TestWebRuntimePublishWorkflowUsesTrustedPublishing(t *testing.T) {
	body := strings.Join(codeLines(readRepoFile(t, ".github/workflows/release-web-runtime.yml")), "\n")
	for _, want := range []string{
		"id-token: write",          // the OIDC token npm exchanges
		`tags: ["web-runtime/v*"]`, // the tag release-web-runtime.sh pushes
		`npm pkg set version=`,     // the tag's computed version, not the tagged manifest's
		"npm publish --provenance --access public",
		"scripts/verify-npm-published.sh",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("release-web-runtime.yml lacks %q", want)
		}
	}
	for _, banned := range []string{"NODE_AUTH_TOKEN", "NPM_TOKEN"} {
		if strings.Contains(body, banned) {
			t.Errorf("release-web-runtime.yml sets %s; publishing must use trusted publishing only", banned)
		}
	}
	script := readRepoFile(t, "scripts/release-web-runtime.sh")
	if !strings.Contains(script, `WORKFLOW_FILE="release-web-runtime.yml"`) {
		t.Errorf("scripts/release-web-runtime.sh no longer waits on release-web-runtime.yml, the workflow npm trusts")
	}
}

// pinnedActionRef is an external action pinned to a full commit SHA. A tag or
// branch (`@v7`) is mutable: whoever controls the action's repository can move
// it, and the moved code runs with the publish job's OIDC token.
var pinnedActionRef = regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)

// The workflows that publish to npm hold an id-token: write credential, so
// every action they run must be pinned to an immutable commit.
func TestPublishWorkflowsPinActionsToCommitSHAs(t *testing.T) {
	for _, rel := range []string{
		".github/workflows/release-npm.yml",
		".github/workflows/release-web-runtime.yml",
	} {
		uses := 0
		for _, line := range codeLines(readRepoFile(t, rel)) {
			ref, ok := actionRef(line)
			if !ok {
				continue
			}
			uses++
			// A local action (./path) is code from this commit, already pinned.
			if strings.HasPrefix(ref, "./") {
				continue
			}
			if !pinnedActionRef.MatchString(ref) {
				t.Errorf("%s: uses %q; pin it to a full commit SHA (owner/repo@<40 hex> # vX.Y.Z)", rel, ref)
			}
		}
		if uses == 0 {
			t.Errorf("%s: found no `uses:` lines; has the file's shape changed?", rel)
		}
	}
}

// actionRef returns the reference of a `uses:` step key, without its trailing
// comment or quotes.
func actionRef(line string) (string, bool) {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "- ")
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), "uses:")
	if !ok {
		return "", false
	}
	if i := strings.Index(rest, "#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.Trim(strings.TrimSpace(rest), `"'`), true
}
