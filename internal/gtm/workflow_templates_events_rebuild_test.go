// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/gtm"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// field reads k of a map CEL returned, whatever its key type.
func field(v any, k string) any {
	switch m := v.(type) {
	case map[string]any:
		return m[k]
	case map[any]any:
		return m[k]
	}
	return nil
}

// allNodes walks a seed's nodes, inline bodies included.
func allNodes(t *testing.T, def string) []map[string]any {
	t.Helper()
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(def), &doc))
	var out []map[string]any
	var visit func(nodes []any)
	visit = func(nodes []any) {
		for _, n := range nodes {
			node := n.(map[string]any)
			out = append(out, node)
			if inline, ok := node["inline"].(map[string]any); ok {
				visit(inline["nodes"].([]any))
			}
		}
	}
	visit(doc["nodes"].([]any))
	return out
}

// Rebuild outreach: a machine run whose only requests to anything of the
// prospect's are reads of its public repository; the clone and the static
// build run with no credentials, the docker deploy with an empty home and
// an allowlisted environment; the observing step has only fetch and never the brief;
// notes are saved into no campaign, emails only as COLD_OUTREACH in REVIEW.
func TestRebuildOutreachTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "rebuild-outreach")
	assert.True(t, seed.NeedsMachine, "it clones and builds on a machine")
	assert.False(t, seed.NeedsMCP)
	assert.Equal(t, gtm.WorkflowDrafter, seed.Purpose)
	for _, s := range []string{"I deployed your repo", "I tried deploying your repo", "content scan", "never blamed on their code", "72 hours", "never uses their secrets or data", "never load-tests", "never requests their site", "Nothing is sent"} {
		assert.Contains(t, seed.DescriptionMD, s)
	}
	assert.Contains(t, seed.Definition, "default: 2", "max_prospects: high touch, low volume")

	assert.Equal(t, []string{"get_gtm_campaign_brief", "list_gtm_prospects", "list_gtm_calendar"}, agentTools(t, nodes["pick"]))
	assert.Equal(t, []string{"fetch"}, agentTools(t, nodes["observe"]))
	observe := nodes["observe"]["thread"].(map[string]any)
	assert.Equal(t, "new", observe["mode"], "the observing step starts from nothing")
	prompt := observe["inject"].(map[string]any)["content"].(string)
	assert.NotContains(t, prompt, "brief", "the observing step never sees the private brief")
	assert.Contains(t, prompt, "never their site, app or anything they run, nor the deployed URL")
	assert.Equal(t, []string{"list_gtm_prospects", "save_gtm_prospect"}, agentTools(t, nodes["record"]))
	assert.Equal(t, map[string]any{"campaign_id": ""}, boundParams(nodes["record"], "save_gtm_prospect"))
	for _, id := range []string{"draft", "redraft"} {
		for _, tool := range agentTools(t, nodes[id]) {
			assert.False(t, strings.HasPrefix(tool, "save_") || strings.HasPrefix(tool, "attach_") || strings.HasPrefix(tool, "send_"), "%s may not write: %s", id, tool)
		}
	}
	assert.Equal(t, []string{"save_gtm_item", "attach_gtm_asset"}, agentTools(t, nodes["save"]))
	assert.Equal(t, map[string]any{"id": "", "status": "REVIEW", "format": "COLD_OUTREACH"}, boundParams(nodes["save"], "save_gtm_item"))

	runs := map[string]map[string]any{}
	for _, n := range allNodes(t, seed.Definition) {
		switch n["type"] {
		case "action":
			// GitHub's public API, read with no credential, is the only
			// request the workflow makes itself.
			with := n["with"].(map[string]any)
			assert.Equal(t, "http/request@1", n["uses"], n["id"])
			assert.Equal(t, "GET", with["method"], n["id"])
			assert.Equal(t, false, with["follow_redirects"], n["id"])
			assert.True(t, strings.HasPrefix(with["url"].(string), "{{ 'https://api.github.com/repos/' + iter.item.repo"), n["id"])
			assert.NotContains(t, with["headers"], "Authorization")
		case "run":
			runs[n["id"].(string)] = n
		}
	}
	require.Len(t, runs, 5, "clone, two deploys, inspect, clean")
	creds := func(id string) string { return runs[id]["args"].(map[string]any)["credentials"].(string) }
	cmd := func(id string) string { return runs[id]["args"].(map[string]any)["command"].(string) }
	for _, id := range []string{"clone", "inspect", "clean"} {
		assert.Equal(t, "none", creds(id), id)
	}
	for _, id := range []string{"deploy_image", "deploy_static"} {
		assert.Equal(t, "inherit", creds(id), "%s: the container engine; their code runs only in the container", id)
		assert.NotContains(t, cmd(id), "--privileged", id)
		assert.NotContains(t, cmd(id), "/var/run/docker.sock", id)
		assert.Contains(t, cmd(id), `--mount "type=bind,src=$d.forge,dst=/forge-home" -e FORGE_HOME=/forge-home`, "%s: the claim outlives the container", id)
	}
	assert.Regexp(t, `docker run --rm --mount "type=bind,src=\$d,dst=/work" [^\n]*node:22-bookworm \\\s+npx -y @reliantlabs/forge@latest env deploy prod --claimable`, cmd("deploy_static"),
		"a static build runs in a container, never on the machine")
	assert.Contains(t, cmd("deploy_static"), `--user "$(id -u):$(id -g)" -e HOME=/tmp`, "the daemon owns the claim and npm has a writable home")
	assert.Contains(t, cmd("inspect"), `export FORGE_HOME="$d.forge"`, "inspect reads the claim the deploy left")
	assert.Contains(t, cmd("clean"), `"$d.forge"`)
	assert.Contains(t, cmd("deploy_image"), `docker run --rm --runtime=sysbox-runc --mount "type=bind,src=$d,dst=/work"`)
	assert.NotContains(t, cmd("deploy_image"), "--privileged")
	assert.NotContains(t, cmd("deploy_image"), "/var/run/docker.sock")
	assert.Contains(t, cmd("clone"), "-name '.env*' ! -name '*.example'", "committed env files are deleted before anything runs")
	assert.Contains(t, cmd("clone"), "origin '{{ iter.item.sha }}'", "the pinned commit")
	assert.Contains(t, cmd("inspect"), "obs check prod")
	assert.Equal(t, 1, strings.Count(cmd("inspect"), "curl "), "GETs of the deploy itself, in one place")
	assert.Contains(t, cmd("inspect"), `for i in 1 2 3 4 5 6 7 8 9 10 11 12; do`, "bounded: it waits for the deploy to answer")
	assert.Regexp(t, `if \[ "\$ok" = 1 \]; then\s+get >>"\$d.probes"; get >>"\$d.probes"\s+timeout 900 [^\n]*obs check prod`, cmd("inspect"), "obs check only once the deploy answered")
	assert.Contains(t, cmd("inspect"), "obs check prod --wait --json", "obs check only once the deploy answered")
	assert.Contains(t, cmd("inspect"), `"$url"`)
	for id, n := range runs {
		assert.NotEmpty(t, n["timeout"], id)
	}
}

// A rootful engine must leave the static deploy's private claim readable by
// the non-root daemon after the container exits, without loosening its mode.
func TestRebuildStaticClaimHandoff(t *testing.T) {
	testkit.Slow(t, "real non-root container credential handoff")
	if os.Getuid() == 0 {
		t.Skip("requires a non-root daemon to detect root-owned credentials")
	}
	if out, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
		t.Skipf("container engine unavailable: %v: %s", err, out)
	}
	// The static deploy's image comes from a registry. A pull the registry
	// fails (main at c45047e12: "docker: NotFound: content digest … not
	// found") is the host missing the image, not the handoff failing.
	const image = "node:22-bookworm"
	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		if out, err := exec.Command("docker", "pull", "--quiet", image).CombinedOutput(); err != nil {
			t.Skipf("container image %s unavailable: docker pull: %v: %s", image, err, out)
		}
	}
	seed, _ := seedNodes(t, "rebuild-outreach")
	commands := map[string]string{}
	for _, n := range allNodes(t, seed.Definition) {
		if n["id"] == "deploy_static" || n["id"] == "inspect" {
			commands[n["id"].(string)] = n["args"].(map[string]any)["command"].(string)
		}
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".cache", "gtm-rebuild", "static")
	require.NoError(t, os.MkdirAll(dir, 0700))
	// Keep the exact Docker invocation; replace only forge's network deploy
	// with a fixture writing the same private credential mode. Also exercise
	// npm's writable HOME requirement for an arbitrary numeric UID.
	prefix, _, ok := strings.Cut(commands["deploy_static"], "npx -y")
	require.True(t, ok)
	deploy := prefix + `sh -ceu 'mkdir -p "$HOME/.npm"; umask 077; printf claim-fixture > "$FORGE_HOME/credentials.json"'`
	cmd := exec.Command("sh", "-c", strings.ReplaceAll(deploy, "{{ iter.item.slug }}", "static"))
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	// Run inspect's path/home setup in a separate daemon process, after the
	// container has been removed, with no chmod/chown handoff.
	prefix, _, ok = strings.Cut(commands["inspect"], "env -u FORGE_CREDENTIAL_HELPER")
	require.True(t, ok)
	inspect := prefix + `cat "$FORGE_HOME/credentials.json"`
	cmd = exec.Command("sh", "-c", strings.ReplaceAll(inspect, "{{ iter.item.slug }}", "static"))
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "claim-fixture", string(out))
	info, err := os.Stat(dir + ".forge/credentials.json")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

// Even if forge chooses a host build for a mixed Dockerfile/static repo,
// that build must not inherit credentials or the daemon's credential files.
func TestRebuildMixedRepositoryEnvironment(t *testing.T) {
	testkit.Slow(t, "real isolated container build")
	if testing.Short() {
		t.Skip("child process reads fixture repository files")
	}
	seed, _ := seedNodes(t, "rebuild-outreach")
	var command string
	for _, n := range allNodes(t, seed.Definition) {
		if n["id"] == "deploy_image" {
			command = n["args"].(map[string]any)["command"].(string)
		}
	}
	require.NotEmpty(t, command)
	for _, framework := range []string{"vite", "next"} {
		t.Run(framework, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, ".cache", "gtm-rebuild", "mixed")
			require.NoError(t, os.MkdirAll(dir, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"`+framework+`":"*"}}`), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(home, "credential"), []byte("secret"), 0600))
			// A real container boundary, not an npx stub: a lifecycle script
			// attempts the daemon credential's absolute path and host socket.
			if _, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
				t.Skip("container engine unavailable: " + err.Error())
			}
			// deploy_image runs under sysbox; an engine without that
			// runtime cannot start the container at all.
			if out, err := exec.Command("docker", "info", "--format", "{{json .Runtimes}}").Output(); err != nil || !strings.Contains(string(out), `"sysbox-runc"`) {
				t.Skipf("container engine has no sysbox-runc runtime: %v: %s", err, out)
			}
			probe := `#!/bin/sh
[ ! -r '` + filepath.Join(home, "credential") + `' ] || exit 11
[ ! -S /var/run/docker.sock ] || exit 12
[ -z "${GH_TOKEN+x}${FORGE_CREDENTIAL_HELPER+x}" ] || exit 13
echo isolated-host-build
`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "probe.sh"), []byte(probe), 0700))
			// Exercise the exact outer invocation, replacing only the work
			// inside the container with the malicious lifecycle fixture.
			prefix, _, ok := strings.Cut(command, " sh -ceu '")
			require.True(t, ok)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"`+framework+`":"*"},"scripts":{"build":"sh /work/probe.sh"}}`), 0600))
			invocation := prefix + ` npm run build`
			cmd := exec.Command("sh", "-c", strings.ReplaceAll(invocation, "{{ iter.item.slug }}", "mixed"))
			cmd.Env = append(os.Environ(), "HOME="+home, "GH_TOKEN=secret", "FORGE_CREDENTIAL_HELPER=secret")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			assert.Contains(t, string(out), "isolated-host-build")
		})
	}
}

// The workflow keeps a sound repository, one per company, and skips a
// repository it may not deploy, each with its reason.
func TestRebuildTargetsAndEligibility(t *testing.T) {
	_, nodes := seedNodes(t, "rebuild-outreach")
	pick := []any{
		map[string]any{"contact_id": "C0", "account": "Example", "repo": "https://github.com/Example/app.git", "context": "Makes apps."},
		map[string]any{"contact_id": "C1", "account": "Example", "repo": "example/other"},
		map[string]any{"contact_id": "C2", "account": "Bad", "repo": "acme/../etc"},
		map[string]any{"contact_id": "C3", "account": "GPL Co", "repo": "gpl/app"},
		map[string]any{"contact_id": "C4", "account": "Over", "repo": "over/cap"},
	}
	ctx := &wfcel.NodeResolutionContext{
		Inputs: map[string]any{"max_prospects": 2, "licenses": "MIT, Apache-2.0", "max_repo_mb": 200},
		Nodes:  map[string]any{"pick": map[string]any{"completed": true, "response": map[string]any{"targets": pick}}},
	}
	ctx.Inputs["max_prospects"] = 1
	picked := teardownEval(t, output(nodes["picked"], "targets"), ctx).([]any)
	require.Len(t, picked, 3, "three candidates for one prospect, for the ledger to claim from")
	assert.Equal(t, "Example/app", picked[0].(map[string]any)["repo"])
	assert.Equal(t, "C3", picked[1].(map[string]any)["contact_id"], "C1 is the same company, C2 has no sound repository")
	assert.Equal(t, "C4", picked[2].(map[string]any)["contact_id"])
	ctx.Nodes["picked"] = map[string]any{"targets": picked}
	ctx.Nodes["claim"] = map[string]any{"is_error": false, "data": map[string]any{"claimed": []any{"C0", "C3"}}}
	targets := teardownEval(t, output(nodes["targets"], "targets"), ctx).([]any)
	require.Len(t, targets, 2, "only what the ledger claimed")

	sha := strings.Repeat("a", 40)
	ctx.Nodes["targets"] = map[string]any{"targets": targets}
	ctx.Nodes["lookup"] = map[string]any{"_results": map[string]any{
		"C0": map[string]any{"contact_id": "C0", "facts": map[string]any{"read": true, "status": 200, "license": "MIT", "private": false, "archived": false, "fork": false, "disabled": false, "size_kb": 1200, "branch": "main", "sha": sha}},
		"C3": map[string]any{"contact_id": "C3", "facts": map[string]any{"read": true, "status": 200, "license": "GPL-3.0", "private": false, "archived": false, "fork": false, "disabled": false, "size_kb": 10, "branch": "main", "sha": sha}},
	}}
	got := teardownEval(t, output(nodes["eligible"], "targets"), ctx).([]any)
	require.Len(t, got, 2)
	ok, gpl := got[0].(map[string]any), got[1].(map[string]any)
	assert.Equal(t, "", ok["skip"])
	assert.Equal(t, "example-app-aaaaaaa", ok["slug"])
	assert.Equal(t, sha, ok["sha"])
	assert.Equal(t, "its license (GPL-3.0) is not one of: MIT, Apache-2.0", gpl["skip"])

	for _, tc := range []struct {
		facts map[string]any
		why   string
	}{
		{map[string]any{"read": false, "status": 404}, "its GitHub page could not be read (HTTP 404)"},
		{map[string]any{"read": true, "status": 200, "license": "MIT", "private": false, "archived": true, "fork": false, "disabled": false, "size_kb": 1, "sha": sha}, "it is archived"},
		{map[string]any{"read": true, "status": 200, "license": "MIT", "private": false, "archived": false, "fork": true, "disabled": false, "size_kb": 1, "sha": sha}, "it is a fork"},
		{map[string]any{"read": true, "status": 200, "license": "NOASSERTION", "private": false, "archived": false, "fork": false, "disabled": false, "size_kb": 1, "sha": sha}, "GitHub detects no license in it"},
		{map[string]any{"read": true, "status": 200, "license": "mit", "private": false, "archived": false, "fork": false, "disabled": false, "size_kb": 300 * 1024, "sha": sha}, "it is larger than 200 MB"},
		{map[string]any{"read": true, "status": 200, "license": "Apache-2.0", "private": false, "archived": false, "fork": false, "disabled": false, "size_kb": 1, "sha": ""}, "its current commit could not be read"},
	} {
		ctx.Nodes["lookup"] = map[string]any{"_results": map[string]any{"C0": map[string]any{"contact_id": "C0", "facts": tc.facts}}}
		got := teardownEval(t, output(nodes["eligible"], "targets"), ctx).([]any)
		assert.Equal(t, tc.why, got[0].(map[string]any)["skip"])
	}
}

// The evidence: each outcome is decided by the workflow (a content-scan
// refusal, a deploy that never answers and a platform refusal are ours,
// never their code's); the claim link never reaches the evidence; the
// observations kept quote the evidence word for word; a build that failed in
// their repository is a "tried" email with the fix, a healthy deploy a
// "deployed" one with the claim link; and the emails are checked by mode.
func TestRebuildEvidenceFindingsAndEmailChecks(t *testing.T) {
	_, nodes := seedNodes(t, "rebuild-outreach")
	sha := strings.Repeat("c", 40)
	claim := "https://forge.example/claim/abc123"
	base := map[string]any{"account": "Example", "context": "", "license": "MIT", "sha": sha, "skip": "", "slug": "x"}
	eligible := []any{
		merge(base, map[string]any{"contact_id": "C0", "repo": "example/app"}),
		merge(base, map[string]any{"contact_id": "C1", "repo": "busy/app"}),
		merge(base, map[string]any{"contact_id": "C2", "repo": "broken/app"}),
		merge(base, map[string]any{"contact_id": "C3", "repo": "gpl/app", "skip": "its license (GPL-3.0) is not one of: MIT"}),
		merge(base, map[string]any{"contact_id": "C4", "repo": "scanned/app"}),
		merge(base, map[string]any{"contact_id": "C5", "repo": "slow/app"}),
		merge(base, map[string]any{"contact_id": "C6", "repo": "registry/app"}),
		merge(base, map[string]any{"contact_id": "C7", "repo": "plain/lib"}),
	}
	healthy := map[string]any{"published": true, "url": "https://example-app.forge.example", "claim_url": claim, "expires_at": "2027-01-04T09:00:00Z",
		"probes": []any{"503 0.100s text/plain", "200 1.912s text/html", "200 0.081s text/html"}, "probes_sent": 4, "answered": true,
		"obs_exit": 0, "obs_verdict": "", "obs_reason": "", "obs_summary": "", "obs_err": ""}
	build := map[string]any{
		"C0": map[string]any{"contact_id": "C0", "clone_exit": 0, "kind": "dockerfile", "removed": 1, "deploy_exit": 0,
			"deploy_log": "Step 4/9 : RUN npm ci\nclaim it at " + claim + "\nRESULT: ok env=prod url=https://example-app.forge.example release=r1", "inspect": healthy},
		"C1": map[string]any{"contact_id": "C1", "clone_exit": 0, "kind": "dockerfile", "removed": 0, "deploy_exit": 4,
			"deploy_log": "RESULT: failed stage=claim reason=\"claimable_throttled\"", "inspect": map[string]any{}},
		"C2": map[string]any{"contact_id": "C2", "clone_exit": 0, "kind": "dockerfile", "removed": 0, "deploy_exit": 1,
			"deploy_log": "ERROR: failed to solve: lstat /src/web/dist: no such file or directory\nRESULT: failed stage=build env=prod reason=\"docker build: exit status 1\"",
			"inspect":    map[string]any{"published": false, "last_attempt_error": "build failed"}},
		// Built, then refused by the platform's content scan (seen 2026-12-15).
		"C4": map[string]any{"contact_id": "C4", "clone_exit": 0, "kind": "dockerfile", "removed": 0, "deploy_exit": 1,
			"deploy_log": "built image sha256:abc\nRESULT: failed stage=publish env=prod reason=\"publish refused (claimable_content_refused)\"", "inspect": map[string]any{"published": false}},
		// Published with a claim link, then 503 for every GET (seen 2026-12-15).
		"C5": map[string]any{"contact_id": "C5", "clone_exit": 0, "kind": "dockerfile", "removed": 0, "deploy_exit": 0,
			"deploy_log": "RESULT: ok env=prod url=https://slow-app.forge.example release=r1",
			"inspect":    merge(healthy, map[string]any{"probes": []any{"503 0.090s text/plain", "503 0.088s text/plain", "503 0.091s text/plain"}, "probes_sent": 12, "answered": false, "obs_exit": -1})},
		"C6": map[string]any{"contact_id": "C6", "clone_exit": 0, "kind": "dockerfile", "removed": 0, "deploy_exit": 1,
			"deploy_log": "ERROR: failed to solve: failed to fetch base image: 503 Service Unavailable\nRESULT: failed stage=build env=prod reason=\"docker build: exit status 1\"", "inspect": map[string]any{"published": false}},
		"C7": map[string]any{"contact_id": "C7", "clone_exit": 0, "kind": "none", "removed": 0, "deploy_exit": -1, "deploy_log": "", "inspect": map[string]any{}},
	}
	ctx := &wfcel.NodeResolutionContext{
		Inputs: voiceTestInputs(map[string]any{"max_chars": 1200}),
		Nodes: map[string]any{
			"eligible": map[string]any{"targets": eligible},
			"build":    map[string]any{"_results": build},
		},
	}
	ev := teardownEval(t, output(nodes["evidence"], "targets"), ctx).([]any)
	require.Len(t, ev, 7, "the skipped repository was never built")
	by := map[string]map[string]any{}
	for _, e := range ev {
		by[e.(map[string]any)["contact_id"].(string)] = e.(map[string]any)
	}
	for cid, want := range map[string]string{"C0": "healthy", "C1": "platform_failed", "C2": "build_failed", "C4": "scan_refused", "C5": "unhealthy", "C6": "build_failed", "C7": "nothing_to_deploy"} {
		assert.Equal(t, want, by[cid]["outcome"], cid)
	}
	for _, cid := range []string{"C1", "C4", "C5"} {
		assert.Equal(t, true, by[cid]["ours"], "%s: decided by the workflow, never by a model", cid)
	}
	c0 := by["C0"]
	assert.Equal(t, claim, c0["claim_url"])
	assert.NotContains(t, c0["text"], claim, "the claim link is never evidence")
	assert.Contains(t, c0["text"], "[claim link]")
	assert.Contains(t, c0["text"], "1 committed .env file(s) were deleted before the build.")
	assert.Contains(t, c0["text"], "GETs of the deploy: 4 sent, the last: 503 0.100s text/plain; 200 1.912s text/html; 200 0.081s text/html")
	assert.Equal(t, `RESULT: failed stage=build env=prod reason="docker build: exit status 1"`, by["C2"]["result"])
	// Only exit 0 proves health, not regression, inconclusive, auth refusal
	// or either the obs wait timeout or the outer process timeout.
	for exit, want := range map[int]string{0: "healthy", 1: "regressed", 2: "unverified", 8: "unverified", 124: "unverified", -1: "unverified"} {
		candidate := merge(build["C0"].(map[string]any), map[string]any{"inspect": merge(healthy, map[string]any{"obs_exit": exit, "obs_err": "forge obs needs you signed in"})})
		ctx.Nodes["build"] = map[string]any{"_results": map[string]any{"C0": candidate}}
		assert.Equal(t, want, teardownEval(t, output(nodes["evidence"], "targets"), ctx).([]any)[0].(map[string]any)["outcome"], "obs exit %d", exit)
	}
	ctx.Nodes["build"] = map[string]any{"_results": build}

	ctx.Nodes["evidence"] = map[string]any{"targets": ev}
	ctx.Nodes["observe"] = map[string]any{"completed": true, "response": map[string]any{"prospects": []any{
		map[string]any{"contact_id": "C0", "side": "none", "observations": []any{
			map[string]any{"kind": "deployed", "statement": "It came up as it is; the first answer took 1.9 s.", "excerpt": "200 1.912s text/html"},
			map[string]any{"kind": "observed", "statement": "Invented.", "excerpt": "p95 latency 40ms on /api"},
			map[string]any{"kind": "broke", "statement": "Not a healthy deploy's kind.", "excerpt": "Step 4/9 : RUN npm ci"},
		}},
		map[string]any{"contact_id": "C1", "side": "theirs", "observations": []any{map[string]any{"kind": "broke", "statement": "x", "excerpt": "claimable_throttled", "fix": "y"}}},
		map[string]any{"contact_id": "C2", "side": "theirs", "side_reason": "Their Dockerfile copies a build output it never builds.", "observations": []any{
			map[string]any{"kind": "broke", "statement": "The Docker build copies web/dist, which the build never makes.", "excerpt": "lstat /src/web/dist: no such file or directory", "fix": "Run npm run build in the builder stage before the COPY."},
		}},
		map[string]any{"contact_id": "C5", "side": "theirs", "observations": []any{map[string]any{"kind": "broke", "statement": "Their app is down.", "excerpt": "503 0.090s text/plain", "fix": "z"}}},
		map[string]any{"contact_id": "C6", "side": "ours", "side_reason": "The base image registry answered 503.", "observations": []any{
			map[string]any{"kind": "broke", "statement": "The base image could not be fetched.", "excerpt": "failed to fetch base image: 503 Service Unavailable", "fix": "Retry."},
		}},
	}}}
	targets := teardownEval(t, output(nodes["findings"], "targets"), ctx).([]any)
	skipped := teardownEval(t, output(nodes["findings"], "skipped"), ctx).([]any)
	require.Len(t, targets, 7)
	f := map[string]map[string]any{}
	for _, x := range targets {
		f[x.(map[string]any)["contact_id"].(string)] = x.(map[string]any)
	}
	assert.Equal(t, "ready", f["C0"]["status"])
	assert.Equal(t, "deployed", f["C0"]["mode"])
	require.Len(t, f["C0"]["observations"], 1, "an excerpt not in the evidence, and a kind the outcome cannot have, are dropped")
	assert.Equal(t, "o1", field(f["C0"]["observations"].([]any)[0], "id"))
	assert.Equal(t, "2027-01-04", f["C0"]["expires_on"])
	for _, fld := range []string{"notes_section", "evidence_md"} {
		assert.NotContains(t, f["C0"][fld], claim, fld)
	}
	assert.True(t, strings.HasPrefix(f["C0"]["notes_section"].(string), "## Rebuild "))
	assert.Equal(t, "ready", f["C2"]["status"], "a build that failed in their repository, with its fix, is a hook")
	assert.Equal(t, "tried", f["C2"]["mode"])
	for _, cid := range []string{"C1", "C4", "C5", "C6"} {
		assert.Equal(t, "ours", f[cid]["status"], "%s: no email, and never their code's fault", cid)
		assert.Contains(t, f[cid]["notes_section"], "Not a problem in their repository. No email.", cid)
	}
	assert.Contains(t, f["C4"]["notes_section"], "content scan refused")
	assert.Contains(t, f["C5"]["notes_section"], "never answered 2xx or 3xx (12 tried)")
	assert.Equal(t, "none", f["C7"]["status"])
	require.Len(t, skipped, 1)
	assert.Contains(t, skipped[0].(map[string]any)["notes_section"], "was not deployed because its license (GPL-3.0)")

	ctx.Nodes["findings"] = map[string]any{"targets": targets, "skipped": skipped}
	split := map[string]any{}
	for _, name := range []string{"ready", "ours", "none", "notes"} {
		split[name] = teardownEval(t, output(nodes["split"], name), ctx)
	}
	require.Len(t, split["ready"], 2)
	require.Len(t, split["ours"], 4)
	require.Len(t, split["notes"], 8, "every target's section, the skipped one's too")
	ctx.Nodes["split"] = split

	good := map[string]any{"contact_id": "C0", "channel_id": "ch-email", "lead_observation_id": "o1", "angle_key": "deploys",
		"email_subject": "your app, running", "claims_checked": true,
		"body_md": "Hi Ada,\n\nI deployed your repo example/app as it is and it came up. The first answer took 1.9 s. It is live for 72 hours: " + claim + " (claiming it is free).\n\nSean"}
	tried := map[string]any{"contact_id": "C2", "channel_id": "ch-email", "lead_observation_id": "o1", "angle_key": "deploys",
		"email_subject": "web/dist in your Dockerfile", "claims_checked": true,
		"body_md": "Hi Bo,\n\nI tried deploying your repo broken/app and the Docker build stopped: it copies web/dist, which it never builds. Running npm run build in the builder stage fixes it.\n\nSean"}
	checks := teardownEval(t, output(nodes["check"], "results"), withSelect(ctx, []any{
		good,
		tried,
		merge(good, map[string]any{"body_md": "Hi Ada,\n\nWe are the best deploy tool \u2014 try us at " + claim + "."}),
		merge(tried, map[string]any{"body_md": "Hi Bo,\n\nI deployed your repo broken/app. Claim it here."}),
		merge(good, map[string]any{"contact_id": "C5"}),
		merge(good, map[string]any{"contact_id": "C4"}),
	})).([]any)
	require.Len(t, checks, 6)
	assert.Empty(t, checks[0].(map[string]any)["violations"])
	assert.Empty(t, checks[1].(map[string]any)["violations"])
	bad := strings.Join(toStrings(checks[2].(map[string]any)["violations"]), "; ")
	for _, s := range []string{`no opening "I deployed your repo"`, "not named", "no expiry", "an em dash", "a superlative"} {
		assert.Contains(t, bad, s)
	}
	badTried := strings.Join(toStrings(checks[3].(map[string]any)["violations"]), "; ")
	for _, s := range []string{`no opening "I tried deploying your repo"`, "a claim offer for a deploy not live", `"I deployed" for a failed deploy`} {
		assert.Contains(t, badTried, s)
	}
	for _, i := range []int{4, 5} {
		assert.Contains(t, toStrings(checks[i].(map[string]any)["violations"]), "a contact_id not given", "no email when the failure was ours")
	}
}

// Event finder v2: the digest goes to the Inbox by default, each new event
// with its add-to-calendar links, and each call for papers closing within
// cfp_todo_days is its own to-do, keyed so it is asked once.
func TestEventFinderInboxDigest(t *testing.T) {
	seed, nodes := seedNodes(t, "event-finder")
	assert.Equal(t, int32(3), seed.Version, "a SEED row of v1 (Slack only) or v2 is refreshed")
	assert.Contains(t, seed.Definition, "default: inbox")
	notify := nodes["notify"]
	assert.Equal(t, "notify", notify["tool"])
	assert.Contains(t, notify["condition"], "inputs.deliver != 'slack'")
	assert.Contains(t, notify["params"].(map[string]any)["dedupe_key"], "gtm-event-finder:", "a retried run sends one notice")
	assert.Contains(t, nodes["post"]["condition"], "inputs.deliver != 'inbox'")
	todo := inlineNode(t, nodes["cfp_todos"], "todo")
	assert.Equal(t, "ask_question", todo["type"])
	args := todo["args"].(map[string]any)
	assert.Equal(t, true, args["async"])
	assert.Equal(t, "gtm-cfp:{{ iter.item.id }}:{{ iter.item.cfp_deadline }}", args["key"])

	// Deadlines a day or more out, so a run across midnight UTC (when the
	// template's now() is a day later than this) keeps them open.
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	soon := time.Now().UTC().AddDate(0, 0, 10).Format(time.DateOnly)
	ctx := &wfcel.NodeResolutionContext{
		Inputs: map[string]any{"cfp_todo_days": 30},
		Nodes: map[string]any{"cfps": map[string]any{"is_error": false, "data": map[string]any{"events": []any{
			map[string]any{"id": "E1", "name": "KCD [Florida]", "cfp_deadline": soon, "cfp_url": "https://kcd.example/cfp", "status": "SUGGESTED"},
			map[string]any{"id": "E2", "name": "Closed", "cfp_deadline": "2000-01-01", "status": "CONSIDERING"},
			map[string]any{"id": "E3", "name": "Odd link", "cfp_deadline": tomorrow, "cfp_url": "javascript:alert(1)", "status": "REGISTERED"},
		}}}},
	}
	cfps := teardownEval(t, output(nodes["due"], "cfps"), ctx).([]any)
	require.Len(t, cfps, 2, "a deadline already past is no to-do")
	assert.Equal(t, "KCD (Florida)", cfps[0].(map[string]any)["name"], "no Markdown link syntax from a feed")
	assert.Equal(t, "", cfps[1].(map[string]any)["cfp_url"], "only an http(s) link")

	calURL := gtm.GoogleCalendarURL(gtm.EventFields{Name: "KCD Florida", StartsOn: time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC)})
	ctx.Nodes["due"] = map[string]any{"cfps": cfps}
	ctx.Nodes["summary"] = map[string]any{"created": []any{
		map[string]any{"event_id": "E1", "name": "KCD Florida", "starts_on": "2027-01-14", "city": "Miami", "placement": "HOME", "calendar_url": calURL},
	}}
	digest := teardownEval(t, output(nodes["inbox"], "digest"), ctx).(string)
	assert.Contains(t, digest, "- **KCD Florida**, 2027-01-14, Miami. [Add to Google Calendar]("+calURL+") · [Download .ics](/gtm/events?event=E1)")
	assert.Contains(t, digest, "### Calls for papers closing within 30 days")
	assert.Contains(t, digest, "- **KCD (Florida)**: closes "+soon+" ([call for papers](https://kcd.example/cfp))")
	assert.Contains(t, digest, "Nothing was registered, paid or submitted.")
}

// Event calendar: no model; it writes only to a calendar the enabling
// person's account owns, invites nobody, never deletes, and finds what an
// earlier run made by the GTM event's notes or the calendar event's marker.
func TestEventCalendarTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "event-calendar")
	assert.False(t, seed.NeedsMachine)
	assert.NotContains(t, seed.Definition, "campaign_id")
	assert.NotContains(t, seed.Definition, "autopilot-agent", "no model")
	assert.Contains(t, seed.DescriptionMD, "no campaign to set")
	uses := map[string]bool{}
	for _, n := range allNodes(t, seed.Definition) {
		if n["type"] != "action" {
			continue
		}
		uses[n["uses"].(string)] = true
		with := n["with"].(map[string]any)
		assert.NotContains(t, with, "attendees", n["id"])
		assert.NotContains(t, with, "connection", "the enabling person's own connection")
		if n["uses"] == "google_calendar/event.create@1" || n["uses"] == "google_calendar/event.update@1" {
			assert.Equal(t, "none", with["send_updates"], "Google emails no one")
			assert.Equal(t, "{{ iter.item.calendar }}", with["calendar_id"])
		}
	}
	assert.Equal(t, map[string]bool{"google_calendar/calendar.list@1": true, "google_calendar/event.get@1": true, "google_calendar/event.list@1": true,
		"google_calendar/event.create@1": true, "google_calendar/event.update@1": true}, uses, "it never deletes")
	assert.Equal(t, map[string]any{"min_access_role": "owner"}, nodes["whoami"]["with"])
	assert.Equal(t, []any{"CONSIDERING", "REGISTERED"}, nodes["events"]["params"].(map[string]any)["statuses"])

	owned := []any{
		map[string]any{"id": "ada@example.com", "primary": true},
		map[string]any{"id": "team123@group.calendar.google.com", "primary": false},
	}
	events := []any{
		map[string]any{"id": "E1", "name": "KCD Florida", "status": "REGISTERED", "starts_on": "2027-01-14", "ends_on": "2027-01-15", "city": "Miami", "country": "US",
			"url": "https://kcd.example", "cfp_url": "https://kcd.example/cfp", "cfp_deadline": "2026-12-20", "revision": 3},
		map[string]any{"id": "E2", "name": "Online thing", "status": "CONSIDERING", "starts_on": "2027-02-01", "online": true},
		map[string]any{"id": "bad id!", "name": "x", "starts_on": "2027-02-01"},
	}
	ctx := &wfcel.NodeResolutionContext{
		Inputs: map[string]any{"calendar_id": "primary"},
		Nodes: map[string]any{
			"whoami": map[string]any{"is_error": false, "data": map[string]any{"items": owned}},
			"events": map[string]any{"is_error": false, "data": map[string]any{"events": events}},
		},
	}
	assert.Equal(t, "ada@example.com", teardownEval(t, output(nodes["plan"], "calendar"), ctx))
	ctx.Inputs["calendar_id"] = "team123@group.calendar.google.com"
	assert.Equal(t, "team123@group.calendar.google.com", teardownEval(t, output(nodes["plan"], "calendar"), ctx))
	ctx.Inputs["calendar_id"] = "someone-else@example.com"
	assert.Equal(t, "", teardownEval(t, output(nodes["plan"], "calendar"), ctx), "only a calendar the account owns")

	planned := teardownEval(t, output(nodes["plan"], "events"), ctx).([]any)
	require.Len(t, planned, 2)
	e1, e2 := planned[0].(map[string]any), planned[1].(map[string]any)
	assert.Equal(t, "KCD Florida", e1["summary"])
	assert.Equal(t, "2027-01-14", e1["start"])
	assert.Equal(t, "2027-01-16", e1["end"], "an all-day event ends the day after its last day")
	assert.Equal(t, "Miami, US", e1["location"])
	assert.True(t, strings.HasSuffix(e1["description"].(string), "Reliant GTM event E1"))
	assert.Equal(t, "Online thing (considering)", e2["summary"])
	assert.Equal(t, "2027-02-02", e2["end"])
	assert.Equal(t, "Online", e2["location"])

	// The loop body, for E1 on ada's calendar.
	sync := nodes["sync"]
	item := merge(e1, map[string]any{"calendar": "ada@example.com"})
	body := &wfcel.NodeResolutionContext{Inputs: map[string]any{"item": item}, Nodes: map[string]any{}}
	eval := func(node, out string) any { return teardownEval(t, output(inlineNode(t, sync, node), out), body) }
	prefix := "Google Calendar ada@example.com: event "
	body.Nodes["known"] = map[string]any{"notes": "Booth 4.\n\n" + prefix + "abc123xyz (put there by the event calendar workflow, 2026-12-01)", "revision": 3, "prefix": prefix}
	assert.Equal(t, "abc123xyz", eval("recorded", "event_id"))
	body.Nodes["known"] = map[string]any{"notes": "Google Calendar bo@example.com: event zzz999zzz", "revision": 3, "prefix": prefix}
	assert.Equal(t, "", eval("recorded", "event_id"), "another person's calendar is not ours")

	same := map[string]any{"id": "abc123xyz", "status": "confirmed", "summary": e1["summary"], "start": map[string]any{"date": "2027-01-14"}, "end": map[string]any{"date": "2027-01-16"},
		"location": "Miami, US", "description": e1["description"]}
	for _, tc := range []struct {
		name     string
		recorded string
		nodes    map[string]any
		mode     string
	}{
		{"recorded unrelated personal event", "abc123xyz", map[string]any{"get": map[string]any{"is_error": false, "data": merge(same, map[string]any{"description": "Personal appointment"})}}, "calendar event marker mismatch, left alone"},
		{"recorded different GTM event", "abc123xyz", map[string]any{"get": map[string]any{"is_error": false, "data": merge(same, map[string]any{"description": "Reliant GTM event E10"})}}, "calendar event marker mismatch, left alone"},
		{"recorded missing marker", "abc123xyz", map[string]any{"get": map[string]any{"is_error": false, "data": map[string]any{"id": "abc123xyz"}}}, "calendar event marker mismatch, left alone"},
		{"recorded and unchanged", "abc123xyz", map[string]any{"get": map[string]any{"is_error": false, "data": same}}, "up to date"},
		{"recorded and renamed in GTM", "abc123xyz", map[string]any{"get": map[string]any{"is_error": false, "data": merge(same, map[string]any{"summary": "KCD Florida (considering)"})}}, "update"},
		{"recorded, deleted by the person", "abc123xyz", map[string]any{"get": map[string]any{"is_error": true, "status_code": 410}}, "deleted on the calendar, left alone"},
		{"recorded, cancelled", "abc123xyz", map[string]any{"get": map[string]any{"is_error": false, "data": merge(same, map[string]any{"status": "cancelled"})}}, "deleted on the calendar, left alone"},
		{"not recorded, found by its marker", "", map[string]any{"find": map[string]any{"is_error": false, "data": map[string]any{"items": []any{same}}}}, "up to date"},
		{"not recorded, a look-alike is not ours", "", map[string]any{"find": map[string]any{"is_error": false, "data": map[string]any{"items": []any{merge(same, map[string]any{"description": "Reliant GTM event E10"})}}}}, "create"},
		{"not recorded, nothing there", "", map[string]any{"find": map[string]any{"is_error": false, "data": map[string]any{"items": []any{}}}}, "create"},
		{"search failed", "", map[string]any{"find": map[string]any{"is_error": true}}, "failed to search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body.Nodes = map[string]any{"recorded": map[string]any{"event_id": tc.recorded}}
			for k, v := range tc.nodes {
				body.Nodes[k] = v
			}
			body.Nodes["decide"] = map[string]any{"current": eval("decide", "current"), "problem": eval("decide", "problem")}
			assert.Equal(t, tc.mode, eval("act", "mode"))
		})
	}
	note := inlineNode(t, sync, "note")
	assert.Equal(t, "save_gtm_event", note["tool"])
	params := note["params"].(map[string]any)
	assert.Equal(t, "{{ nodes.known.revision }}", params["expected_revision"], "at the revision read")
	assert.NotContains(t, params, "status", "it never moves an event's status")
}

// The Google Calendar link a digest carries matches the Events page's.
func TestGoogleCalendarURL(t *testing.T) {
	ends := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	cfp := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	u, err := url.Parse(gtm.GoogleCalendarURL(gtm.EventFields{
		Name: "KCD Florida & friends", StartsOn: time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC), EndsOn: &ends,
		City: "Miami", Country: "US", URL: "https://kcd.example", CFPURL: "https://kcd.example/cfp", CFPDeadline: &cfp,
	}))
	require.NoError(t, err)
	assert.Equal(t, "calendar.google.com", u.Host)
	q := u.Query()
	assert.Equal(t, "TEMPLATE", q.Get("action"))
	assert.Equal(t, "KCD Florida & friends", q.Get("text"))
	assert.Equal(t, "20270114/20270116", q.Get("dates"), "all-day, the end exclusive")
	assert.Equal(t, "Miami, US", q.Get("location"))
	assert.Equal(t, "Event: https://kcd.example\nCall for papers: https://kcd.example/cfp\nCFP closes 2026-12-20\nAdded from Reliant GTM.", q.Get("details"))

	start, end := time.Date(2027, 3, 5, 14, 0, 0, 0, time.UTC), time.Date(2027, 3, 5, 16, 30, 0, 0, time.UTC)
	u, err = url.Parse(gtm.GoogleCalendarURL(gtm.EventFields{Name: "Meetup", StartsOn: start, StartsAt: &start, EndsAt: &end, Online: true}))
	require.NoError(t, err)
	assert.Equal(t, "20270305T140000Z/20270305T163000Z", u.Query().Get("dates"))
	assert.Equal(t, "Online", u.Query().Get("location"))
}

// Investor finder: the brief only reaches the criteria step; the web step
// has only websearch and fetch; every request the workflow makes itself is
// a GET with no redirect followed; records are saved into no campaign; it
// drafts and sends nothing.
func TestInvestorFinderTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "investor-finder")
	assert.False(t, seed.NeedsMachine)
	assert.Equal(t, gtm.WorkflowOther, seed.Purpose)
	for _, s := range []string{"never guesses or completes an email", "segment fundraising", "max_new (default 10)", "drafts, contacts and sends nothing"} {
		assert.Contains(t, seed.DescriptionMD, s)
	}
	assert.Contains(t, seed.Definition, `cron: ["0 10 * * 1"]`)
	assert.Equal(t, []string{"get_gtm_campaign_brief", "get_gtm_positioning", "list_gtm_prospects"}, agentTools(t, nodes["criteria"]))
	assert.Equal(t, []string{"websearch", "fetch"}, agentTools(t, nodes["research"]))
	assert.Equal(t, map[string]any{"format": "html"}, boundParams(nodes["research"], "fetch"))
	research := nodes["research"]["thread"].(map[string]any)
	assert.Equal(t, "new", research["mode"])
	prompt := research["inject"].(map[string]any)["content"].(string)
	assert.NotContains(t, prompt, "brief", "the web step never sees the private brief")
	assert.Contains(t, prompt, "Never guess, construct or complete an address")
	assert.Equal(t, []string{"save_gtm_prospect"}, agentTools(t, nodes["record"]))
	assert.Equal(t, map[string]any{"campaign_id": "", "prospects": "{{ nodes.rows.rows }}"}, boundParams(nodes["record"], "save_gtm_prospect"))
	assert.Contains(t, seed.RequiredTools, "filter_new_gtm_prospects")
	assert.Equal(t, "filter_new_gtm_prospects", nodes["known"]["tool"])
	assert.Equal(t, "web", nodes["known"]["params"].(map[string]any)["source"])
	assert.NotContains(t, seed.Definition, "save_gtm_item")
	actions := 0
	for _, n := range allNodes(t, seed.Definition) {
		if n["type"] != "action" {
			continue
		}
		actions++
		with := n["with"].(map[string]any)
		assert.Equal(t, "http/request@1", n["uses"])
		assert.Equal(t, "GET", with["method"])
		assert.Equal(t, false, with["follow_redirects"])
	}
	assert.Equal(t, 3, actions, "the evidence page, the facts page and the contact page")
}

// The sources: https pages, one per firm and person (its source key),
// none the service says the org holds, at most twice max_new; when that
// read fails every one is kept (the bound save matches the held ones).
func TestInvestorFinderSources(t *testing.T) {
	_, nodes := seedNodes(t, "investor-finder")
	inv := func(firm, partner, url string) map[string]any {
		return map[string]any{"firm": firm, "partner": partner, "kind": "vc", "firm_url": "https://x.example", "evidence_url": url,
			"evidence_quote": "q", "why": "w", "stage_wording": "unknown", "check_wording": "unknown", "location_wording": "unknown", "contact_kind": "none"}
	}
	ctx := &wfcel.NodeResolutionContext{
		Inputs: map[string]any{"max_new": 1},
		Nodes: map[string]any{
			"research": map[string]any{"completed": true, "response": map[string]any{"investors": []any{
				inv("Acme Ventures", "Bo Li", "https://acme.example/portfolio"),
				inv("Acme Ventures", "Bo Li", "https://acme.example/team"),
				inv("Held VC", "Ana Ruiz", "https://held.example/"),
				inv("Solo Angel", "", "https://solo.example/"),
				inv("Plain", "", "http://plain.example/"),
				inv("Second", "", "https://second.example/a"),
				inv("Third", "", "https://third.example/a"),
			}}},
		},
	}
	cands := teardownEval(t, output(nodes["keys"], "candidates"), ctx).([]any)
	require.Len(t, cands, 6, "an http page is left out")
	assert.Equal(t, "investor:acme ventures|bo li", cands[0].(map[string]any)["key"])
	assert.Equal(t, "investor:solo angel|", cands[3].(map[string]any)["key"])
	ctx.Nodes["keys"] = map[string]any{"candidates": cands}
	assert.Equal(t, []any{"investor:acme ventures|bo li", "investor:held vc|ana ruiz", "investor:solo angel|", "investor:second|", "investor:third|"},
		teardownEval(t, nodes["known"]["params"].(map[string]any)["refs"].(string), ctx), "each key once")
	ctx.Nodes["known"] = map[string]any{"is_error": false, "data": map[string]any{"new_refs": []any{"investor:acme ventures|bo li", "investor:second|", "investor:third|"}}}
	got := teardownEval(t, output(nodes["sources"], "candidates"), ctx).([]any)
	require.Len(t, got, 2, "twice max_new")
	assert.Equal(t, "investor:acme ventures|bo li", got[0].(map[string]any)["key"])
	assert.Equal(t, "https://acme.example/portfolio", got[0].(map[string]any)["facts_url"], "facts default to the evidence page")
	assert.Equal(t, "investor:second|", got[1].(map[string]any)["key"], "held ones and a duplicate are left out")
	assert.EqualValues(t, 2, teardownEval(t, output(nodes["sources"], "already_held"), ctx))
	ctx.Nodes["known"] = map[string]any{"is_error": true}
	assert.Len(t, teardownEval(t, output(nodes["sources"], "candidates"), ctx), 2, "a failed read keeps everyone")

	// The rows the save is bound to carry the key as the source ref.
	ctx.Nodes["checked"] = map[string]any{"verified": []any{merge(got[0].(map[string]any), map[string]any{"email": "", "research_md": "md"})}}
	rows := teardownEval(t, output(nodes["rows"], "rows"), ctx).([]any)
	require.Len(t, rows, 1)
	row := rows[0].(map[string]any)
	assert.Equal(t, map[string]any{"kind": "web", "ref": "investor:acme ventures|bo li", "url": "https://acme.example/portfolio"}, row["source"])
	assert.Equal(t, "Bo Li", row["contact"].(map[string]any)["name"])
	assert.Equal(t, "fundraising", row["contact"].(map[string]any)["segment"])
	assert.Equal(t, "https://x.example", row["account"].(map[string]any)["website"])
}

// The quote gate: the evidence quote must be on its page; a stage, check
// size or location not on the facts page becomes "not stated"; a contact
// route that does not check out becomes none; an address is kept only when
// the investor's own page shows it.
func TestInvestorFinderGate(t *testing.T) {
	_, nodes := seedNodes(t, "investor-finder")
	gate := inlineNode(t, nodes["verify"], "gate")
	page := func(text string) map[string]any {
		return map[string]any{"is_error": false, "data": map[string]any{"status": 200, "text": text}}
	}
	evidence := `<p>We led the seed round of <b>Tracewell</b>, observability for AI agents.</p><p>We invest at pre-seed and seed.</p><p>Checks of $250k to $1M.</p>`
	item := map[string]any{"firm": "Acme Ventures", "partner": "Bo Li", "kind": "vc", "firm_url": "https://acme.example",
		"evidence_url": "https://acme.example/portfolio", "facts_url": "https://acme.example/portfolio",
		"evidence_quote": "We led the seed round of <b>Tracewell</b>", "why": "An observability seed.",
		"stage_wording": "We invest at pre-seed and seed.", "check_wording": "Checks of $1M to $5M.", "location_wording": "unknown",
		"contact_kind": "published_email", "contact_url": "https://acme.example/contact", "contact_quote": "Pitch us: pitch\x40acme.example", "contact_value": "pitch\x40acme.example",
		"key": "acme ventures|bo li"}
	eval := func(it map[string]any, nodesCtx map[string]any) (bool, map[string]any) {
		ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{"item": it}, Nodes: nodesCtx}
		return teardownEval(t, output(gate, "valid"), ctx).(bool), teardownEval(t, output(gate, "investor"), ctx).(map[string]any)
	}
	ok, got := eval(item, map[string]any{"evidence": page(evidence), "contact": page(`<p>Pitch us: pitch` + "\x40" + `acme.example</p>`)})
	assert.True(t, ok)
	assert.Equal(t, "We invest at pre-seed and seed.", got["stage"])
	assert.Equal(t, "not stated", got["check"], "a check size not on the page is never recorded")
	assert.Equal(t, "not stated", got["location"])
	assert.Equal(t, "published_email", got["contact_kind"])

	_, got = eval(item, map[string]any{"evidence": page(evidence), "contact": page(`<p>Pitch us through the form.</p>`)})
	assert.Equal(t, "none", got["contact_kind"], "an address the page does not show is never kept")
	assert.Equal(t, "", got["contact_value"])

	guessed := merge(item, map[string]any{"contact_quote": "Bo Li, partner", "contact_value": "bo\x40acme.example"})
	_, got = eval(guessed, map[string]any{"evidence": page(evidence), "contact": page(`<p>Bo Li, partner</p>`)})
	assert.Equal(t, "none", got["contact_kind"], "a constructed address is dropped")

	intro := merge(item, map[string]any{"contact_kind": "intro", "contact_url": item["evidence_url"], "contact_quote": "seed round of <b>Tracewell</b>", "contact_value": "Tracewell"})
	_, got = eval(intro, map[string]any{"evidence": page(evidence)})
	assert.Equal(t, "intro", got["contact_kind"])

	ok, _ = eval(merge(item, map[string]any{"evidence_quote": "We led the Series C of Tracewell"}), map[string]any{"evidence": page(evidence), "contact": page("")})
	assert.False(t, ok, "a quote not on the page drops the investor")
	ok, _ = eval(item, map[string]any{"evidence": map[string]any{"is_error": false, "data": map[string]any{"status": 301, "text": evidence}}})
	assert.False(t, ok, "a redirect is not the page")

	// The record the workflow builds, capped at max_new.
	ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{"max_new": 1}, Nodes: map[string]any{"verify": map[string]any{"_results": map[string]any{
		"a": map[string]any{"valid": true, "investor": merge(item, map[string]any{"stage": "We invest at pre-seed and seed.", "check": "not stated", "location": "not stated"})},
		"b": map[string]any{"valid": true, "investor": merge(item, map[string]any{"firm": "Other", "stage": "not stated", "check": "not stated", "location": "not stated", "contact_kind": "none", "contact_value": "", "contact_url": ""})},
		"c": map[string]any{"valid": false, "investor": merge(item, map[string]any{"firm": "Dropped"})},
	}}}}
	verified := teardownEval(t, output(nodes["checked"], "verified"), ctx).([]any)
	require.Len(t, verified, 1, "at most max_new")
	rec := verified[0].(map[string]any)
	md := rec["research_md"].(string)
	assert.Contains(t, md, "UNVERIFIED research from public pages fetched ")
	assert.Contains(t, md, `"We led the seed round of <b>Tracewell</b>" (https://acme.example/portfolio, fetched `)
	assert.Contains(t, md, "- Check size: not stated\n")
	ctx.Inputs["max_new"] = 5
	all := teardownEval(t, output(nodes["checked"], "verified"), ctx).([]any)
	require.Len(t, all, 2)
	for _, v := range all {
		r := v.(map[string]any)
		if r["firm"] == "Acme Ventures" {
			assert.Equal(t, "pitch\x40acme.example", r["email"], "a published address is the contact's email")
			assert.Contains(t, r["research_md"], "- Contact route: the address they publish")
		} else {
			assert.Equal(t, "", r["email"])
			assert.Contains(t, r["research_md"], "- Contact route: none published: look for a warm introduction")
		}
	}
	assert.Len(t, teardownEval(t, output(nodes["checked"], "rejected"), ctx), 1)
}
