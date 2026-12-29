---
name: cache
description: "Cacheable test runs — why task test carries no -count=1 (and test:integration keeps it), how a test declares what its child process reads (testkit.Inputs, testkit.DeclareInputs) or opts out (testkit.Uncached, FORGE_TEST_NONCE), the forge-test-cache-unsound lint, and forge.yaml ci.test.uncached."
---

# Cacheable runs: declared inputs key Go's test cache

The scaffolded `task test` carries no `-count=1`, like `task test:short`.
`task test:integration` and `test:e2e` keep it: their tests talk to services
and a running stack over the network, which Go's test cache cannot see and the
lint below does not check. A replay is a real pass when the
test's result depends only on what Go keys it on — the test binary, the
cacheable flags, and the files and env vars the test process reads — so a
test that depends on anything else says so, in one of three ways:

| The test… | Declare it with | What it does |
|---|---|---|
| is slow and its child process reads module files | `testkit.Slow(t, why, testkit.Inputs("deploy/**", "forge.yaml"))` | In the full tier, opens every file the globs match (and lists every directory they walk) from the module root, so an edit to one re-runs the test |
| is fast and its child process reads module files | `testkit.DeclareInputs(t, "db/migrations/*.sql")` | The same, at once, for a test that runs in `-short` too; call it before the child runs |
| depends on outside state no file names (a running service, a remote API) | `testkit.Uncached(t, "<what>")` | Reads `FORGE_TEST_NONCE`, which `forge test capture` (every scaffolded lane) sets afresh per run, so its package re-runs each time while the rest replay. Under plain `go test` the variable is unset and it caches as before: pass `-count=1` there |

A test that reads its inputs in-process needs none of them: the scaffolded
CRUD tests read `db/migrations` with `os.ReadFile` (or `go:embed`), which Go
already keys.

Globs are module-root-relative and slash-separated: `*` within one segment,
`**` across segments (never into `.git`). Go keys a file on its size and
modification time and a directory on its listing, so an added, removed or
edited input re-runs the test.

`forge lint --slow-tests` reports `forge-test-cache-unsound` for a test whose
body (or a same-package helper it calls) execs a child process
(`exec.Command` / `CommandContext`) with none of the three. A child that reads
nothing of the module is left alone: the test binary re-run as a helper, one
run in a directory the test created (`t.TempDir()`), `sleep` / `true` and their
kind, a shell running a script the test holds, a container run from an image
it names. It warns before it
gates (rollout), and is silenced with a reason like any rule:
`// forge:lint-disable-next-line forge-test-cache-unsound: <why>`.

A package not yet clean goes in `forge.yaml` until it is:

```yaml
ci:
  test:
    uncached: ["internal/render/...", "cmd/tool"]   # import path, tail, or /... subtree
```

`forge test capture` then runs the `go test` it wraps twice: every other
package as given, then those with `-count=1` (same flags; a `-coverprofile`
of theirs goes beside the first, `cover.uncached.out`). A command it cannot
split by package (`-C`, `-c`, `-o`, `-exec`, a `go list` failure) runs whole
with `-count=1`; one that sets its own `-count` runs as given. capture also
keeps the calling run's own paths (`GITHUB_STEP_SUMMARY`, `CI_LOG_DIR`) from a
`go test` child, so a test that reads one does not key its result on a value
no later run repeats.
