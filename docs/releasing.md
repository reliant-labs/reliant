# Releasing forge and propagating the bump

forge ships **one** Go module, `github.com/reliant-labs/forge`, tagged `vX.Y.Z`.
It carries both the CLI (reliant embeds it) and the `pkg/*` runtime libraries
generated projects import.

Consumers: **reliant** and **control-plane** each require that one module. The
managed workspace **daemon image** is the reliant binary cross-compiled
(`control-plane/docker/Dockerfile.reliant.dev` COPYs it) — so its forge version
flows transitively from reliant's `go.mod`; there is **no forge pin in any
Dockerfile** to bump.

See `docs/versioning.md` for the dev-vs-release dependency model. This file is
the operational checklist for cutting a version.

## 0. Who releases: the RC train

**Maintainers and agents do not cut forge releases by hand.** The Reliant workflow
`rc-train` (control-plane `.reliant/workflows/rc-train.yaml`, driving
`scripts/rc/rc.sh`; design in control-plane `docs/design/release-train.md`) does.
Every 10 minutes it reads the three mains; when a main moved and 2h passed, or a PR
labelled `release:asap` merged, it cuts a release-candidate set — a forge commit
`F` and matching reliant and control-plane commits — gates it, and promotes the
first green set. Promotion pushes the final tags, forge's with
`scripts/release-forge.sh --commit F vX.Y.Z` (the version the train computed for `F`; see
below), then opens one pull request per consumer moving its pin to the promoted
set. It replaced the `release`, `release-forge` and `pin-bot` workflows.

**web-runtime** (`@reliantlabs/forge-web-runtime` on npm) ships with forge, and its
version is computed, never bumped in a pull request. `scripts/release-web-runtime.sh
--commit <sha>` publishes it when what it ships (`web-runtime/` minus tests and the
manifests' version fields) changed since its last `web-runtime/v*` tag, and publishes
nothing otherwise. The bump keeps `^` ranges working: before 1.0, a breaking change (a
`type!:` title or a `BREAKING CHANGE:` footer on a commit touching `web-runtime/`) bumps
the minor and anything else the patch; from 1.0, breaking → major, `feat` → minor, else
patch. `web-runtime/package.json`'s version is a floor: raise it in a pull request only
to declare a version the titles do not say (it is published even when nothing else
changed). The scaffold floor `webRuntimePublishedRange` names only versions npm
serves, because `forge generate` raises every consumer to it: **raise
`webRuntimePublishedRange` only after npm serves that version; the release bookkeeping
does it.** `internal/generator/webruntime_published_versions.txt` lists every published
version, is written by the release, never by hand, and the `-short` test
`TestWebRuntimeFloorIsAPublishedVersion` fails a floor it does not list (npm has never
served 0.12.1 or 0.13.0, so "at most the newest" is not enough). A breaking runtime
change therefore lands in two steps: first the runtime change, with no generator code
that needs it, declaring the new minor (major from 1.0) as `web-runtime/package.json`'s
version (forge's own release refuses a `!` title within v1, so the runtime's manifest
is what says the change breaks; the release judges that, not the floor); the release
publishes it from a commit whose floor is still the previous window, which
`release-web-runtime.sh` notes rather than refuses, and its bookkeeping raises the
floor. Until then `TestWebRuntimePublishedRangeTracksPackage` lets the floor lag a
`package.json` version npm does not serve yet, never exceed it. Generator code that is
gated on the runtime the manifest declares (inert below the new version) may land in
the first step; code that needs the new API unconditionally waits for the second, a
pull request after the bookkeeping. A
floor above the computed version, or not `^X.Y.Z`, is refused before anything is
published. The script pushes the `web-runtime/vX.Y.Z`
tag, whose `release-web-runtime.yml` run publishes it (npm trusted publishing), and
returns only once npm serves it. `--plan` prints the decision; `--dry-run` also
validates the package.

Two callers run it, so nobody has to:

- **The train's cut**, for the set's forge commit `F`, before reliant and the control
  plane are pinned to `F`. A pin regenerates their code from `F`, which may need `F`'s
  runtime, so the runtime must be on npm first. The cut then pins every consumer the
  control plane's `deploy/release-pipeline.yaml` declares (`npm:`) to that version, and
  so do the pin pull requests after promotion. A publish that fails fails the cut.
- **Every forge release** (`release-forge.sh`, the train's finalize and a hand cut),
  before its tag. At a train release the cut already published it, so this proves npm
  serves it; at a hand cut it publishes. If it cannot, the release stops before forge's
  tag: a forge whose runtime is not on npm is not released. The bookkeeping pull request
  then writes the version into `web-runtime/package.json` and the scaffold floor
  `webRuntimePublishedRange`, and adds it to
  `internal/generator/webruntime_published_versions.txt`, so forge never scaffolds a
  range npm cannot meet. This bookkeeping is the only writer of the floor and the list;
  the train's cut publishes the runtime but raises neither.

A tag whose publish failed (`release-web-runtime.yml` red) is reported on every re-run
until npm serves it. Re-run that workflow run; never move or delete the tag.

Need a forge change released sooner: label its PR **`release:asap`**. One release of
the repository runs at a time (`scripts/release-lock.sh`, a lock ref on origin), and
`release-forge.sh` refuses a tag that already exists, locally or on origin, before it
builds anything. The steps below are what the train runs, for whoever fixes it, and
what an owner-authorized hand release runs.

## 1. Tag forge — ONE command, and nothing is pushed to `main`

```sh
cd forge
task release:forge -- --dry-run   # optional: every validation, no side effects
task release:forge                # cuts the version the PR titles compute
task release:forge -- --commit <sha>   # a specific green commit of main instead
```

**A release never pushes to `main`.** `main` merges only through the merge queue
(the `main` ruleset), and the release does not need an exception to it:

- the tag goes on a commit `main` **already has** — by default the newest commit of
  `main`'s first-parent history whose main gate passed (the proof
  `scripts/check-release-tests.sh` reads: the commit's note on
  `refs/notes/ci-full`; `FORGE_RELEASE_GREEN_DEPTH` commits are
  searched, default 40), or the one `--commit` names. `main` keeps merging while a
  release is cut, and the tag stays reachable from it;
- the **bookkeeping** — `VERSION`, `internal/buildinfo/VERSION`, `NEXT_VERSION`,
  `CHANGELOG.md`, `npm/package.json` — is committed on top of that commit, pushed to
  `release/vX.Y.Z` together with the tag (one atomic push), and lands as the pull
  request `chore: release vX.Y.Z`, through review and the merge queue like any
  other change: the script never arms auto-merge; pr-review does, on a pass.

So the tagged tree still names the previous version in `VERSION`. Nothing reads that
file for a release: the archives are stamped with `-X main.Version=vX.Y.Z`
(`scripts/build-release-assets.sh`), `go install …@vX.Y.Z` reports the module
version, and `release-npm.yml` takes the version from the tag.

The release is cut in a private worktree at that commit, never in your checkout:
uncommitted work there cannot block a release or be swept into one, and the
worktree is removed when the script exits.

If origin refuses the push, the script deletes the local tag it made and says
which refusal it was: origin already has the tag (another cut released it: fetch
it, do not re-cut), a `release/vX.Y.Z` branch is left from an earlier attempt, or
the push itself was refused (a ruleset, a permission, the network).

**The version is computed: real semver, major locked at 1** (owner, 2026-11-05).
`scripts/semver-next.sh` reads the squash commits (the merged PR titles) since
the newest final `vX.Y.Z` tag: any `feat` makes the release a minor (`vX.Y+1.0`),
anything else a patch (`vX.Y.Z+1`), and a breaking change (`feat!:`, `fix!:`, a
`BREAKING CHANGE:` footer) **refuses the release**, naming the PR. Within v1 a
public surface (CLI command or flag, `forge.yaml`/KCL schema, proto annotation,
generated-code contract) is never removed or changed incompatibly:
deprecate it, keep the old path working, and remove it only in a future major,
which only the owner cuts (`--owner-override vX.Y.Z`). The Go API of `pkg/` is
not a public surface: an incompatible change to it ships in a minor, under a `feat`
title, never in a patch (`docs/versioning.md`). The same script, and the same rules, cut reliant and
control-plane.

**`NEXT_VERSION` names the next feature release (the next minor).** Lint rollout
rows (`nextRelease`) and codemods (`releasekey.Next`) for unreleased work resolve
to it (next section). Migration playbooks (`migrations/<version>/`) are keyed to
it by name, and their test fails one past it. They arrive with `feat` PRs, so the
release that carries them is the minor `NEXT_VERSION` names. A fix-only patch release leaves `NEXT_VERSION` alone; a
final release at or past it writes the minor after it in the bookkeeping commit.
An explicit version must be the computed one, `NEXT_VERSION` (what the release
train passes, having computed and refused at its own cut), or a pre-release of
either; anything else needs `--owner-override`. A release past `NEXT_VERSION` is
refused (the keys above would ship under a version they do not name, and a lint
rule's `GatesFrom`, the release after `NEXT_VERSION`, could be reached the day it
ships): move `NEXT_VERSION` and the keys first. The base is the newest final tag
the released commit descends from, never a tag on another branch, and a commit
older than a release (a final tag on a later commit) is refused whatever version
is asked for: it would publish older source under a newer version.

**The release, not the pull request, says which version a lint rule or codemod
ships in.** A new rollout row says `IntroducedIn: nextRelease` (with a `Grace`
reason and no `Until`) and a new codemod `releasekey.Next`. `internal/releasekey`
answers it: `NEXT_VERSION` while no release has shipped the key, and the version
`internal/releasekey/released.txt` records once one has. The bookkeeping commit
writes that file (`internal/tools/releasekeys`) in the tree of the commit it
tags, so it records exactly the keys the tag carries. A key merged after that
commit, before or after the tag, is not recorded and belongs to the next release.
Nobody edits a key afterwards, and a version written by hand for a release not cut
yet fails `TestRolloutRowsAreWellFormed`, `TestReleaseKeyedUpgradesNameTheNextRelease`
and the pull request's `release-keys` check. That check used to compare the key
with `NEXT_VERSION`, which is itself stale until the bookkeeping merges: #3874
passed it five minutes after v1.49.0 was tagged and blocked every later release.

**A rollout row with a version must name a release that carries its rule.** Rows
older than `nextRelease` name one. Between a release's tag and its
`chore: release` bookkeeping, `NEXT_VERSION` still names the release just tagged, so a rule merged then is keyed to a release that cannot carry
it; and the cut tags `main`'s newest green commit, so a rule keyed to
`NEXT_VERSION` that merged after that commit misses its tag. Either way the rule
would first ship a release later than its row says and gate on arrival, and a
tagless clone (the merge queue's) cannot see it. So before it tags, the cut runs
`TestReleaseCutCarriesItsRolloutRows` (`internal/cli/lint`), with the tags
present, over two tables: the rows `origin/main` declares, and the rows of the
commit it tags, which are the ones the release ships and its binary enforces.
Each row naming the release being cut must be carried by the commit it tags, and
each row naming an earlier release by that release's tag. A final release also
may not gate any rule on arrival: every rule the tagged commit carries that the
release before it does not must warn through this release. Judging main's rows
alone let v1.34.0 gate `kubernetes-inventory-dead-declaration` on arrival: main's
row had been re-keyed (forge#3636), but the tagged commit predated that and still
keyed it to v1.33.0. A finding refuses the cut, naming the rows: cut a commit
that carries them and their rows, or key a row its tag never carried `nextRelease`
first. Only the owner cuts over it (`--owner-override`), and then
re-keys the rows once the bookkeeping lands.

What it does, in order:

1. picks the commit to tag (above) and checks it out in a private worktree;
   validates the version shape and that the tag does not already exist, and that
   every lint rollout row, on main and in that commit, names a release that
   carries its rule and gates no rule on arrival (above);
2. confirms against the module proxy that the version was never published at a
   **different** commit (see below), then requires forge main's gate to have
   passed the exact commit being tagged (`scripts/check-release-tests.sh`).
   That gate is control-plane's main-gate workflow, which runs `task gate`,
   `task gate:lint` and `task gate:build` on our own runners for every push to
   main and publishes its verdict as a git note on `refs/notes/ci-full` of
   github.com/reliant-labs/forge: a JSON object whose `schema` is
   `ci-full-note/v1`, whose `sha` is that commit and whose `result` is `pass`.
   A pull request's checks and Actions runs do not count. A missing, failed,
   unreadable or foreign note blocks the release before files change; wait for
   the main gate to publish one. The note is read through a scratch bare
   repository, so no `gh` is needed for this check (`gh` authentication is still
   required for GitHub publication);
3. writes the release's section of `CHANGELOG.md` (see below) and formats it
   with the prettier the pre-commit hook pins;
4. syncs `VERSION` and `internal/buildinfo/VERSION` — which must stay
   byte-identical, since `buildinfo` embeds a copy — and, when it moves
   `NEXT_VERSION`, records in `internal/releasekey/released.txt` the lint rules
   and codemods this release first ships;
5. builds the module and the release archives, and an SBOM of each archive's
   binary (below);
6. commits the bookkeeping, tags `vX.Y.Z` at the commit `main` already has, and
   pushes the tag and `release/vX.Y.Z` in a single atomic `git push` — never
   `main`;
7. opens the `chore: release vX.Y.Z` pull request from `release/vX.Y.Z`, non-draft,
   and stops there: pr-review reviews its head and queues it on a pass;
8. creates the GitHub release (`gh release create`) with that section as its notes,
   then scans the published binaries for known vulnerabilities once (below).

`--dry-run` runs every validation and every file edit in the private worktree,
prints the plan, then removes it — no commit, no tag, no push, no pull request.

**Checking the bookkeeping PR after a release.** pr-review starts on
`pull_request.opened` for any non-draft PR without `hold`, and passes only a
trusted author (its `trusted_authors`: `reliant-labs[bot]` and the org members). So
within a few minutes of a release the `chore: release vX.Y.Z` PR carries
`review:pending`, then `review:passed` + `merge:queue` with auto-merge armed by
`reliant-labs[bot]` at its reviewed head (`gh pr view <n> --json labels,autoMergeRequest`).
If it sits unlabelled, pr-review never saw it: add `review:pending` to re-request a
review. The tag and the GitHub release are already published by then, so a stuck
bookkeeping PR delays only `VERSION`/`CHANGELOG.md` on main, never the release.
Rolling this change back is reverting it, which brings back the script's own
`gh pr merge --squash --auto`.

### CHANGELOG.md and the GitHub release notes

`CHANGELOG.md` is written **only here**, never in a pull request —
`scripts/check-changelog-untouched.sh` fails a PR that edits it. The script
builds the new `## [vX.Y.Z] - <date>` section (`scripts/changelog-release.sh`)
from the squash commits `(#N)` between the previous `v*` tag and `HEAD` — the
merged PR titles, read from git so it works offline — and groups them by
conventional-commit type: `feat` → Added, `fix` → Fixed, everything else →
Changed. A commit with `!` after its type, a `BREAKING CHANGE:` footer, or a PR
labelled `breaking` (looked up with `gh pr list` when `gh` is available) goes
under **Breaking changes** instead. Whatever `## [Unreleased]` held is folded
into the section once and `[Unreleased]` is left empty, so **the PR title is the
changelog entry: write a good one.**

After the push, `gh release create vX.Y.Z --verify-tag --notes-file <section>`
publishes the same section. If that step fails the tag is already pushed and
immutable; the script says so, prints the retry command, and exits non-zero. A
section over GitHub's 125000-character body limit (the first release after the
old per-PR habit folds in a very long `[Unreleased]`) is published as the
generated bullets plus a link to `CHANGELOG.md`.

### The immutable-version gate

`proxy.golang.org` is immutable. Once it has served a version, that content is
permanent: deleting the tag and re-cutting it elsewhere does **not** change what
consumers download, and the version is burned forever. `pkg/v0.1.12` was burned
exactly this way — tagged, published, deleted, re-cut — and the symptom is
maddening from inside the repo, because `git show <tag>` plainly contains your
code while every consumer gets the old bytes.

So the script asks the proxy before a tag exists. A network failure is a hard
stop, not a pass; `--skip-proxy-check` is the only way past it, and only when
you have verified by hand that the version was never published.

It asks the proxy's cache (`/cached-only/<module>/@v/<version>.info`), never
the proxy itself: proxy.golang.org caches a 404 for an unrequested version for
up to 30 minutes, and a fetching `.info` request before the tag is pushed would
make the release uninstallable for that long. The cache is also the
authoritative answer: a version the proxy ever served stays in it, even after
its tag is deleted. `@v/list` is not consulted; a version missing from it is not
proof that it was never published.

### What this step used to involve

forge shipped a second module — `github.com/reliant-labs/forge/pkg`, tagged
`pkg/vX.Y.Z` — which the root module **required**. That require could not
resolve until the pkg tag was pushed, so releasing carried three extra
mechanisms, all of which are now gone:

- **a two-tag atomic push**, so a pkg tag could never ship without its root
  release (v0.0.4 shipped requiring `pkg v0.0.3` while `pkg/v0.0.4` existed, and
  no in-repo build could have noticed);
- **the `go.sum` trap** — an in-repo `go build ./...` passed with no `forge/pkg`
  hashes in `go.sum`, because `go.work` resolved `pkg` from disk, so the script
  made a temporary bare clone, tagged it locally, and resolved the not-yet-public
  version through `GOPROXY=direct` to record real hashes;
- **a bump of `defaultPublishedForgePkgVersion`**, the constant a dev build wrote
  into scaffolds as the forge/pkg pin.

A single module cannot require itself, so there is no unpushed version to
resolve, no second tag to order, and no hand-maintained pin to drift.
`scripts/release-pkg.sh` and `task release:pkg` are deleted.

### Installers (what the release script ships beyond the tag)

`release-forge.sh` also publishes what lets someone with no Go toolchain install
forge. All of it hangs off one naming contract, owned by
`scripts/build-release-assets.sh`: `forge_<os>_<arch>.tar.gz` for
linux/darwin/windows × amd64/arm64 (the binary, `LICENSE`, `NOTICE`) plus
`checksums.txt`, attached to the GitHub release. Change a name there and you must
change `install.sh`, `install.ps1`, `npm/lib/install.js` and
`scripts/render-homebrew-formula.sh` in the same pull request;
`internal/installers` fails if they drift.

| Channel                                                   | What the release does                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | Needs a human                                                                                                                                                                                                                                                                                                           |
| --------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `curl \| sh` (`install.sh`), `irm \| iex` (`install.ps1`) | Nothing: they read `main` and download the release's assets.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | No                                                                                                                                                                                                                                                                                                                      |
| GitHub release assets                                     | `build-release-assets.sh` runs before the bookkeeping commit; `gh release create` attaches the archives and `checksums.txt`; `release-attest.yml` then signs them (below).                                                                                                                                                                                                                                                                                                                                                                                | No                                                                                                                                                                                                                                                                                                                      |
| Homebrew `reliant-labs/reliant/forge`                     | Dispatches `forge-release-published` to `reliant-labs/homebrew-reliant`; its `update-forge-formula.yml` (also every 30 minutes) verifies the release's signature and checksums, renders `Formula/forge.rb` (`scripts/render-homebrew-formula.sh`), installs and tests it on macOS and Linux, and pushes it to the tap's `main` with the tap's deploy key. It closes the bump PRs a newer one supersedes, and opens an issue when the tap is more than 3h behind; the tap's hourly `drift-check.yml` does the same past 6h.                                | Only until a tap admin has run the tap's `scripts/setup-automation.sh`: without its deploy key (`gh secret list -R reliant-labs/homebrew-reliant` shows no `HOMEBREW_TAP_DEPLOY_KEY`), each bump is a PR that needs one approval. The workflow lives in the tap; `docs/installers/update-forge-formula.yml` mirrors it. |
| npm `@reliantlabs/forge`                                  | `npm/package.json` is synced in the bookkeeping commit. The GitHub release's `release: published` event runs `.github/workflows/release-npm.yml`, which publishes the shim at the tag's version with npm trusted publishing (OIDC) and waits for the registry to serve it.                                                                                                                                                                                                                                                                                | No, once the trusted publisher is registered (below).                                                                                                                                                                                                                                                                   |
| MCP registry `io.github.reliant-labs/forge`               | `npm/server.json` is synced in the bookkeeping commit. Once npm serves the version, the same `release-npm.yml` run sets the listing's versions from the tag, refuses one that disagrees with what npm serves, and publishes it with a pinned `mcp-publisher` logged in by GitHub OIDC (`login github-oidc`).                                                                                                                                                                                                                                              | No: the registry grants any reliant-labs workflow the `io.github.reliant-labs/*` namespace.                                                                                                                                                                                                                             |
| Gemini CLI extension (`gemini-extension.json`)            | Synced in the bookkeeping commit. `gemini extensions install https://github.com/reliant-labs/forge` reads `main`; the geminicli.com gallery crawls repositories with the `gemini-cli-extension` topic.                                                                                                                                                                                                                                                                                                                                                    | No                                                                                                                                                                                                                                                                                                                      |
| reliant-forge plugin (`plugins/reliant-forge`)            | Its three manifests (`.claude-plugin`, `.codex-plugin`, `.cursor-plugin`) are synced in the bookkeeping commit, and so is the exact npm version the plugin runs (`npx -y @reliantlabs/forge@X.Y.Z`; Anthropic's directory refuses an unpinned launcher), at final versions only. This repository is the plugin's marketplace for Claude Code, Codex and Cursor (`reliant-forge@reliant-labs`), read from `main`, so a moved version is what offers users the update. Directory listings (claude.ai, Cursor Marketplace, OpenAI) read the same repository. | No, once listed: each directory's first listing is a person's, through its web portal.                                                                                                                                                                                                                                  |

Re-run either channel for an existing release by hand:

```sh
gh workflow run update-forge-formula.yml --repo reliant-labs/homebrew-reliant -f version=X.Y.Z
gh workflow run release-npm.yml --repo reliant-labs/forge -f version=X.Y.Z -f dry_run=false
```

### SBOMs and the vulnerability scan

Every archive ships beside `<archive>.cdx.json` (`forge_linux_amd64.tar.gz.cdx.json`,
…): a CycloneDX 1.6 SBOM of the binary inside it, listing every Go module it links.
`release-forge.sh` makes them before the bookkeeping commit with
`forge vuln sbom --file <binary> --artifact <archive> --release vX.Y.Z`, the generator a
`forge env build --release` uses for a host binary (forge's pinned, sha256-verified syft). The
forge that runs it is the release's own build for the release machine, taken from the
archives just built, so the machine's installed forge does not matter;
`FORGE_RELEASE_SBOM_FORGE` names another. `gh release create` attaches them with the
archives. `checksums.txt` keeps listing the archives alone (installers and
`release-attest.yml` check exactly that set), and the attestation does not cover the
SBOMs.

After the GitHub release is out, the script scans the published binaries once with
grype (`forge vuln scan` over the directory holding them, so the shared database loads
once) and prints the summary, judged by the default `vuln_gate`. It is an audit: a
blocking finding, a timeout (`FORGE_RELEASE_VULN_TIMEOUT`, default 900s) or a scan that
cannot run is a warning and never fails or holds the release. Fix a finding in a later
release (`forge vuln patch`). An SBOM that cannot be generated is a warning too: that
archive ships without one, and the run names it. A dry run makes neither: rc-train
dry-runs every release before it cuts it.

### Signed release assets

`checksums.txt` is fetched from the release it describes, so on its own it
cannot detect tampering: whoever can write one release asset can rewrite both.
Every release is therefore signed as well:

- **Signing.** The release's `release: published` event runs
  `.github/workflows/release-attest.yml`. It checks the archives against
  `checksums.txt` and creates one keyless Sigstore attestation (`actions/attest`,
  predicate type `https://github.com/reliant-labs/forge/attestations/release-assets/v1`)
  over every archive and `checksums.txt`. It attaches that attestation as
  `forge-release.sigstore.json` and proves that `install.sh` accepts it. There is
  no key: the certificate names the workflow
  (`release-attest.yml@refs/tags/vX.Y.Z`, or `@refs/heads/main` for a backfill),
  and the signing is recorded in Rekor. A signature is never replaced. To sign a
  release that has none:
  `gh workflow run release-attest.yml --repo reliant-labs/forge -f version=vX.Y.Z`.
- **Verifying.** `install.sh` verifies the archive with
  `gh attestation verify --bundle` (gh 2.49+, offline from GitHub's API, so no
  login) or `cosign verify-blob-attestation`. It accepts only that workflow at a
  release tag or on main, and the signed predicate (`{repository, release,
commit}`) must name `reliant-labs/forge` and the tag being installed
  (`latest` is first resolved to its tag), so an older release's signed set
  replayed under a newer tag is refused. A signature that fails verification
  fails the install.
  A missing signature or a missing verifier only warns, unless
  `FORGE_REQUIRE_SIGNATURE=1` is set. `release-npm.yml` waits for the
  signature, verifies every asset with the same identity and the same release
  binding, and copies
  `checksums.txt` into the package as `lib/release-checksums.txt`. The shim then
  checks downloads against that pin, never against the release's own
  `checksums.txt`. The signer identity, predicate type and asset name are one
  contract across `install.sh` and both workflows;
  `internal/installers/signature_test.go` holds them equal.
- **What it does not prove.** The archives are built by `release-forge.sh`
  on the machine that cuts the release, not in Actions. The attestation therefore
  says "these are the assets forge's release published", not "this binary was
  built from commit X", and someone who can publish a whole new release gets
  their assets signed too. What it stops is changing the assets of a release
  that has already been signed. Building the archives in the signing workflow
  would close the rest.
- **Not yet covered.** `install.ps1` and the Homebrew formula still check only
  the sha256 at install time. The formula's sha256s, though, come from a
  verified `checksums.txt`: the tap's `.github/scripts/render-forge-formula.sh`
  verifies the release against this same signer identity and predicate type
  before it publishes a bump. That copy lives in the tap, out of
  `signature_test.go`'s reach, so a change to the signer contract must change
  the tap too.

`release-npm.yml` takes the version from the tag, not from `npm/package.json`
at the tagged commit (every release tags a commit whose manifest still names
the previous version; the bump is in the bookkeeping pull request), smoke-tests the packed tarball against the release's
archives, and is a no-op for a version the registry already serves.

**The npm trusted publisher.** There is no npm token anywhere: npm accepts a
publish of `@reliantlabs/forge` only from `reliant-labs/forge`'s
`release-npm.yml`, the same arrangement as `release-web-runtime.yml`. An npm
owner of the `@reliantlabs` scope registers it once, on the package's
**Settings → Trusted publishing** page (GitHub Actions; organization
`reliant-labs`, repository `forge`, workflow filename `release-npm.yml`, no
environment; allow `npm publish`), or from the command line:

```sh
npx npm@11 trust github @reliantlabs/forge --repo reliant-labs/forge --file release-npm.yml --allow-publish
```

npm only offers that page for a package that exists, so the very first version
is published by that owner from a checkout of `main`
(`cd npm && npm publish --access public`, with `npm/package.json` at the latest
release's version). A new registration expires unless a publish goes through
it within two days; the next release does that, so register it when one is due.
Renaming the workflow file breaks publishing until the registration is updated.

A prerelease tag gets assets but is never sent to Homebrew or npm.

If the GitHub release step fails after the tag is pushed, the script prints the
retry command; build the archives again with
`scripts/build-release-assets.sh vX.Y.Z dist/` and attach `dist/*` to it.

### The ML remediation executor image

forge publishes one runtime image into customer clusters: the ML remediation
executor, `ghcr.io/reliant-labs/forge-ml-remediator`
(`cmd/forge-ml-remediator`, docs/proposals/ml-remediation.md §2.2, R2).

- **Built and signed in Actions.** The release's `published` event runs
  `.github/workflows/release-ml-remediator.yml`. It checks out the tag,
  cross-compiles the static binary for linux/amd64 and linux/arm64 and builds
  the image on distroless static, non-root
  (`scripts/build-ml-remediator-image.sh --push`, `cmd/forge-ml-remediator/Dockerfile`),
  pushes `:<vX.Y.Z>`, signs the digest keyless with cosign (identity
  `release-ml-remediator.yml@refs/tags/vX.Y.Z`, recorded in Rekor), attests
  its build provenance (`actions/attest-build-provenance`, pushed to the
  registry), and verifies both; only then does it attach the digest or open
  the pin request. A tag already pushed is never rebuilt, nor signed or
  attested again by a run that did not build it: it is published only when it
  already carries this workflow's signature and build provenance from a run on
  the tag, at the tag's commit, and the run fails otherwise (an image a
  dispatch built, signed `@refs/heads/main`, is not re-published by a later
  run; delete its unattached tag from the registry to rebuild it). Each step is a
  subcommand of `scripts/release-component-image.sh` (from the workflow's own
  commit), tested hermetically by `scripts/test-release-component-image.sh`;
  the pin push authenticates through a credential helper reading `GH_TOKEN`
  from the environment, so the token is in no command's arguments.
  Backfill or retry: `gh workflow run release-ml-remediator.yml -f version=vX.Y.Z`.
- **Verify it** as a consumer: `cosign verify ghcr.io/reliant-labs/forge-ml-remediator@sha256:<d>
--certificate-identity-regexp '^https://github\.com/reliant-labs/forge/\.github/workflows/release-ml-remediator\.yml@refs/tags/'
--certificate-oidc-issuer https://token.actions.githubusercontent.com`, or
  `gh attestation verify oci://ghcr.io/reliant-labs/forge-ml-remediator@sha256:<d> --repo reliant-labs/forge`.
- **The pin trails by one release.** `ML_REMEDIATOR_IMAGE` in `kcl/base.k`
  is a digest-pinned reference, like `OTEL_COLLECTOR_IMAGE`. The image of
  release N is built from N's tag, so N's own embedded KCL cannot name its
  digest. The workflow attaches `forge-ml-remediator.digest` to the release
  and opens the pin pull request `fix(ml): pin the forge-ml-remediator image
of vX.Y.Z`, which writes the digest into `kcl/base.k`; release N+1 ships
  it. The pin request is opened with the `hold` label, or not at all, and its
  body says whether the registry serves the image without credentials. Take
  the label off once the image has been pulled by digest without signing in,
  for both platforms; a private one has to be made public by an organization
  owner first. **A release that
  changes no executor input opens no pin**: before pinning, the workflow
  compares this tag with the tag `kcl/base.k` already pins over the
  executor's inputs (the Go sources of every forge package
  `cmd/forge-ml-remediator` links, `go.mod`, `go.sum`, the Dockerfile and
  the build script; never `kcl/base.k` or the version stamp). So the
  release that ships a pin, which changes only `kcl/base.k`, attaches its
  digest and pins nothing, and merging a pin never causes another. The
  executor's
  control-plane RPCs are additive within major 1, so an executor one release
  older than the CLI that rendered it is supported.
- **A pin starts no executor.** A `forge.Remediation` renders its executor
  only where `forge.RemediationExecutor.image` names an image:
  `forge.ML_REMEDIATOR_IMAGE` for the pinned one, a mirror, or one built with
  `scripts/build-ml-remediator-image.sh --load <ref>`. That holds in every
  mode, with or without a `control_plane`; `forge env render` and `forge env
deploy` warn for a policy that names none, with the line to add. An env that
  names `forge.ML_REMEDIATOR_IMAGE` moves to the new image when it upgrades
  forge. An env with a `control_plane` also declares `org_id`: the control
  plane's token exchange needs the org, and an executor without it is refused
  at render.
- **Local check:** `task image:ml-remediator:check` builds the image for this
  machine's architecture and runs it. It pushes nothing.

### The forge-query image

`ghcr.io/reliant-labs/forge-query` (`cmd/forge-query`) is the component that
holds an env's database credentials and runs `forge db query`. It is published,
verified and pinned exactly as the executor's image above is, by
`.github/workflows/release-query-image.yml` running
`scripts/release-component-image.sh` with `COMPONENT=forge-query`: the pin is
`FORGE_QUERY_IMAGE` in `kcl/base.k`, the pin pull request
`fix(deploy): pin the forge-query image of vX.Y.Z`, and the attached file
`forge-query.digest`. A `forge.QueryComponent` that names no `image` runs the
pinned one, except beside a `control_plane`, where the render asks for the
image by name. So a pin changes no env that rendered before it. Backfill or
retry:
`gh workflow run release-query-image.yml -f version=vX.Y.Z`. Local check:
`task image:query:check`.

#### First publication and recovery

Before merging the first default-pin request (and on later image updates),
verify the release attachment against the registry and the release tag's commit.
Run these in a checkout with that release tag fetched, replacing `vX.Y.Z`:

```sh
version=vX.Y.Z
commit=$(git rev-parse "$version^{commit}")
gh release download "$version" --repo reliant-labs/forge --pattern forge-query.digest
ref=$(cat forge-query.digest)
digest=${ref##*@}
test "$ref" = "ghcr.io/reliant-labs/forge-query:$version@$digest"
test "$(docker buildx imagetools inspect "ghcr.io/reliant-labs/forge-query:$version" --format '{{.Manifest.Digest}}')" = "$digest"
cosign verify "$ref" \
  --certificate-identity "https://github.com/reliant-labs/forge/.github/workflows/release-query-image.yml@refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-sha "$commit"
gh attestation verify "oci://$ref" --repo reliant-labs/forge \
  --signer-workflow reliant-labs/forge/.github/workflows/release-query-image.yml \
  --source-ref "refs/tags/$version" --source-digest "$commit" --deny-self-hosted-runners
docker pull --platform linux/amd64 "$ref"
docker pull --platform linux/arm64 "$ref"
```

Confirm the proposed `FORGE_QUERY_IMAGE` equals the verified attachment. Pull
with the credentials available to the adopting environment (including an
unauthenticated pull if public access is required); registry metadata alone
is not proof of pullability. After adoption in a test environment, confirm the
query pod is Ready, run an authorized read-only `forge db query`, and confirm
an unauthorized identity is denied. A successful local image check does not
prove these external publication or adoption steps.

If publication stops after pushing the tag but before signing or attesting,
a retry deliberately refuses the unverified existing image. Do not sign it by
hand, bypass verification, or merge its pin. If it is an **unattached,
unadopted** partial publication, remove that version's image tag/version from
GHCR using the registry's package controls, confirm it is absent, then rerun
the release-tag workflow so it builds, signs and attests its own image. A
manual dispatch signs from its dispatch ref, not the release tag; an image
from that run is not sufficient for the strict tag-identity check above. If
the tag already has valid release-tag evidence, retrying can reuse it and
finish the attachment and pin request without rebuilding. Attachments are
not overwritten: investigate any mismatch rather than replacing evidence.
For an already attached or adopted bad image, retain the immutable evidence
and publish a corrected release instead of mutating that release's digest.

If adoption fails, stop promotion and revert the default-pin request in
`kcl/base.k` to the previous known-good `FORGE_QUERY_IMAGE`. For deployments
already using the new image, restore the previous verified digest in their
owned deployment manifest and redeploy; reverting the source pin alone does
not change running pods. Repeat the Ready, authorized-query and denial
checks on the rollback. This PR publishes the component, not a KCL deployment
block: the pin is for subsequent renderer adoption. On the first publication
there is no previous default image: restore the empty default pin and stop
adoption. For a manually deployed trial with no previous verified image,
remove the trial component deployment. This disables that component's query
path; it does not alter database data or credentials.

### The forge-dbdrill image

`ghcr.io/reliant-labs/forge-dbdrill` (`cmd/forge-dbdrill`) restores a
CloudNativePG database's newest backup into a throwaway cluster, checks it,
reports, and deletes it. It is published, verified and pinned as the two images
above are, by `.github/workflows/release-dbdrill-image.yml` running
`scripts/release-component-image.sh` with `COMPONENT=forge-dbdrill`: the pin is
`FORGE_DBDRILL_IMAGE` in `kcl/base.k`, the pin pull request
`fix(db): pin the forge-dbdrill image of vX.Y.Z`, and the attached file
`forge-dbdrill.digest`. Backfill or retry:
`gh workflow run release-dbdrill-image.yml -f version=vX.Y.Z`. Local check:
`task image:dbdrill:check`. Nothing renders it yet; its configuration file and
the permissions it needs are documented in `internal/dbdrill`.

## 2. Bump the consumers

Pre-launch, reliant and control-plane pin forge by **commit**, not by tag
(reliant `dev-docs/pinning.md` records why, and the switch back at launch). A
release tag is still a valid pin: both pin scripts take any ref.

```sh
cd reliant
make pin-forge REF=vX.Y.Z          # go.mod, go.sum, forge.yaml forge_version, regenerated output
go build ./...                     # then open the PR

cd ../control-plane                # AFTER reliant: control-plane depends on it
task pin:forge REF=vX.Y.Z          # go.mod, gen/go.mod and forge.yaml forge_version together
```

Each script resolves the ref against forge's remote rather than the local
`../forge` checkout, edits every pin together (a partial bump is the failure
they exist to prevent), and stops without committing. Commit and open the PR yourself.

`forge_version` in `forge.yaml` and the `go.mod` require are necessarily the
**same version** — one module, one version — and both repos' CI installs the
forge CLI from `forge_version` and fails when the two disagree, so there are no
per-workflow `go install ...@vX.Y.Z` pins to chase.

### The KCL module needs no tag

There is deliberately no `kcl-vX.Y.Z` step here. The forge KCL module is
embedded in the binary, and every render supplies it to KCL from the binary
doing the render, so a release publishes it automatically by shipping the
binary — a project pinned to the release renders against exactly its module.
Forge once scaffolded a published KCL git tag on release builds; the tag was
never pushed, and every project a released forge created could not resolve its
deploy manifests.

## 3. Forge's own CI needs no pin

Nothing to do here — this step is listed only because it used to exist.

`forge/.github/workflows/ci.yml` runs `go install ./cmd/forge`, building the
forge under test from the working tree. That is deliberate: installing a tag
would validate every PR against the LAST release, so no change to a template or
an emitter could ever go green until after it shipped.

## 4. Rebuild the daemon image

Once reliant's `go.mod` is on the new forge, the next daemon-image build (the
reliant binary → `Dockerfile.reliant.dev`) picks it up automatically. No manual
version edit; just rebuild/deploy per the normal flow.

## Note on history rewrites

If forge history is ever rewritten (e.g. redaction via `git filter-repo`), the
existing version tags move to new commit hashes. Force-push the moved tags, and
bump consumers to a **fresh** tag on the rewritten history — anything pinning the
moved tag will otherwise hit a go.sum/module-hash mismatch.
