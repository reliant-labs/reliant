# forge versioning: what a project pins, and what a dev build does instead

forge is **one Go module**, `github.com/reliant-labs/forge`. Generated projects
import `github.com/reliant-labs/forge/pkg/*` (serverkit, lifecyclekit, orm, observe,
testkit, ...) — those are packages inside that module, not a separate one.

This document is the canonical description of how that dependency is versioned.
The implementation lives in:

- `internal/buildinfo/buildinfo.go` — `InstallableVersion()`, the single
  predicate for "can a module proxy serve this build?"
- `internal/generator/project_pkgdep.go` — the scaffold-time decision.
- `internal/templates/project/go.mod.tmpl`, `gen-go.mod.tmpl` — what is emitted.
- `internal/cli/generate_pkg_compat.go` — the pre-codegen compatibility gate.
- `internal/cli/new.go` (`writeDevForgeGoWork`) — the dev-build source bridge.

## One version, by construction

There used to be two modules: the CLI, and a `github.com/reliant-labs/forge/pkg`
submodule holding the runtime libraries. They were released in lockstep, at the
same commit, with the same version — and keeping that true took three
hand-maintained syncs, two of which failed in production:

- the root module's `require forge/pkg` went stale, so `go install
.../cmd/forge@main` fetched an older pkg than main's code needed and forge's
  main branch was uninstallable;
- a hand-listed registry of "forge/pkg symbols the generator emits" went stale
  when `testkit.StubNotConfigured` was added, so `forge generate` rewrote a
  project tree and then failed its own validate.

Merging the modules makes both unrepresentable. The generator and the runtime it
generates calls into are now the same artifact at the same version, so there is
nothing left to keep in sync. Import paths did not change.

## What a scaffold pins

Whatever the running binary can honestly name as itself, and only when a module
proxy can serve it. That is exactly `buildinfo.InstallableVersion()`:

| How forge was built                            | What the project requires                                                                                            |
| ---------------------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `go install .../cmd/forge@v0.1.16` (a release) | `require github.com/reliant-labs/forge v0.1.16`                                                                      |
| `go install .../cmd/forge@main` or `@<sha>`    | the pseudo-version, verbatim — it is proxy-resolvable, and this is what a consumer in commit-pinning mode depends on |
| `go build ./cmd/forge` (local tree)            | **nothing**                                                                                                          |
| a dirty working tree                           | **nothing**                                                                                                          |

The last two rows are the important ones. A local or dirty build exists nowhere
a consumer could fetch it, so there is no version that describes it.

An EMBEDDED forge (`reliant forge …`) is judged by forge's own dependency entry,
never by the host's build stamps: a host built from a checkout that got forge
from the proxy (a go.sum hash, no `replace`) pins that forge version. Reading the
host's `vcs.*` stamps instead made every released reliant pin nothing.

A binary that can neither pin nor bridge (below) is refused by
`forge project new` before anything is written. It used to scaffold anyway, and
`go mod tidy` — with nothing requiring forge — resolved
`github.com/reliant-labs/forge/pkg/*` to the retired `forge/pkg` module, so the
project failed its first `forge generate`. `task build` and `task install`
stamp the source root for exactly this reason. forge used
to fall back to a `defaultPublishedForgePkgVersion` constant naming the last
release — which told projects to require a version that could not satisfy the
code being generated. That constant is gone, and an empty version now means
"this build needs a source bridge", never "use a default".

## The dev build's bridge

A binary installed with `task install:dev` carries `buildinfo.DevForgeRoot`: the
absolute path of the checkout it was built from, injected by ldflags from the
builder's own tree (never committed). An embedder that does not pass that ldflag
— reliant runs forge in-process — is covered by
`DiscoverDevForgeRootFromSource()`, which recovers the path the compiler baked
into forge's own source files.

With that path, a dev forge:

- **scaffolding a new project with `--link-forge`** writes a gitignored
  `go.work` into it that `use`s the forge checkout, so the project compiles
  against your source. Without the flag nothing is written — and a service
  scaffold from an unreleased build is refused, naming the flag;
- **generating into an existing project** that resolves forge from a proxy
  refuses _before_ codegen touches the tree, and prints the `go work use`
  command to run.

The bridge is **opt-in** because it used to be implicit, and that went wrong
quietly: a host binary embedding forge through a workspace is a dev build too,
so every project it scaffolded was bridged to whatever checkout that host
compiled from — on a shared machine, the main checkout everyone pulls into.
The library under those projects moved with each merge; the binary generating
their code did not. The `go.work` line is the record of the decision, and the
npm twin (`.forge-link/` for `@reliantlabs/forge-web-runtime`) follows it
rather than deciding again.

## Skew between the binary and a bridged checkout

A bridged project compiles generated code against the checkout, so the binary
must have been built from that same source. `forge generate` and `forge lint`
print one line, and `forge doctor` reports a `Forge Bridge` warning, whenever
it cannot show that:

- a binary that records its forge commit (`vcs.revision`, or a version naming
  one) is compared with the checkout's `HEAD` exactly; a dirty checkout
  matches only a dirty binary built from that tree after its newest edit;
- a binary that records none — forge embedded in a host through a workspace,
  where build info says `(devel)` and `vcs.*` describes the host — matches
  only if it was compiled from that checkout and neither `HEAD` nor any file
  has changed since the executable was written.

```
⚠️  forge skew: reliant (built 2026-10-01 01:31) records no forge commit, and go.work bridges /src/forge, which changed after it was built (now 750833054b78) — generated code and library differ. Fix: rebuild reliant from that checkout, or unbridge: go work edit -dropuse=/src/forge
```

## A forge that is not the project's hands the command over

The forge on PATH is routinely not the forge a project pins: a Reliant
workspace bundles one at image-build time, a laptop keeps whatever was last
installed, and every project pins its own `forge_version`. forge's templates,
KCL schemas and analyzers live inside the binary, so the wrong forge either
rewrites a project with the wrong output or fails with an error that blames
the project (`Cannot add member 'release_dependencies' to schema ...`).

So forge does not refuse and print a recipe. It runs the right forge. Before
any command runs inside a project that pins another forge — the writers
(`generate`, `scaffold`, the build/deploy commands), the KCL renderers, the
linters and the gate, and the reads too (`skill load`, `project shapes`, a
`--dry-run` plan: each is a function of the binary, and the wrong forge's
answer looks right) — forge execs the project's forge with the same arguments,
environment, stdio and exit status, and prints one line on stderr saying so:

```
forge: running forge_version v0.1.46-…, which forge.yaml pins (just built — this forge is v0.1.45-…; --allow-version-skew, or FORGE_ALLOW_VERSION_SKEW=1, runs it instead)
```

The line is news once: it prints on the run that built or downloaded the
pinned forge, and on the first hand-off from this forge to that pin on this
machine (a stamp under `<user cache dir>/forge/notices/`). Every later run is
handed to the same cached forge in silence, in any project or git worktree:
it runs exactly what forge.yaml pins. It never prints when the command is run
with `--quiet`, which promises only what failed. `FORGE_PIN_NOTICE=always`
prints it on every run; `forge version --pinned` answers which forge the
project runs at any time. The one-line notice under `--allow-version-skew`,
where a forge other than the pin does run, prints at most once a day per
project, pin and forge binary. A forge built from a local tree
is the exception: whoever built it means to run it, so its notice prints on
every run (still not under `--quiet`), says the build did not run, names the
forge and executable that did, and says when the build is of a modified
working tree, whose uncommitted changes therefore do not run:

```
forge: this forge is a local build (v1.13.2-0.…+dirty, from a modified working tree), but forge.yaml pins forge_version v1.13.1, so this command runs under the cached build of v1.13.1 (…/forge), not this build. Its uncommitted changes do not run. --allow-version-skew, or FORGE_ALLOW_VERSION_SKEW=1, runs this build instead
```

What reports a problem prints on
every run, `--quiet` included: the full skew warning (a forge nobody chose
runs the command), a pin that could not be obtained, and every refusal.

Which forge is "the project's", in order:

1. **A linked checkout.** A project whose go.work `use`s a forge checkout or whose
   go.mod directory-`replace`s it (the dev link) compiles against that source, so
   the forge it runs is a build of that checkout, rebuilt only when HEAD or its
   edits change. (If this binary already was built from it, nothing is done.)
2. **`.tools/bin/forge`**, when it reports the pinned version (what `task tools`
   and `scripts/install-tools.sh` install).
3. **The pinned version, from the cache** `<user cache dir>/forge/pinned/<version>/<os>-<arch>/`
   (`FORGE_PINNED_CACHE` moves it). A version names one release or commit, so an
   entry never goes stale, and the cache keeps the newest few versions. An entry
   is filled once, in a temp dir renamed into place only when complete, by:
   - **the release binary**, for a release version (`v1.14.0`, `v1.15.0-rc.1`):
     `forge_<os>_<arch>.tar.gz` (about 60 MB) from the GitHub release, verified
     against the checksums signed for it, which the `@reliantlabs/forge` npm
     package of that version carries (`lib/release-checksums.txt`). When that
     package cannot be had, the release's own `checksums.txt` is used with a
     warning; `FORGE_REQUIRE_SIGNATURE=1` refuses instead. A mismatch fails and is
     never answered with a build. `FORGE_RELEASE_BASE_URL` and `FORGE_NPM_REGISTRY`
     name mirrors. The scaffolded `scripts/forge.sh` fills the same entry the same
     way, so either serves the other;
   - **a build**, `go install github.com/reliant-labs/forge/cmd/forge@<forge_version>`,
     when no release serves the pin (a pseudo-version, a platform releases do not
     cover, a download that failed), saying why. It downloads about 1.5 GB of
     modules and links for a minute or more.

The decision is made before forge parses the command line (`forge` through its
entrypoint, a host such as `reliant forge` through `cli.HandOffToPinned`), so a
command or flag the pinned forge has and this one lacks still reaches the
pinned forge. `-C`/`--project-dir` names the project, and so the pin.

The commands about THIS forge or this machine always run here: `version`,
`help`, `completion`, `project upgrade` (it moves the pin, and must work when
the old pin cannot be built), `project new`, `report-bug`, `storage`, `slot`,
`env ps`, `env devstack`, `env down --all` (they span every project on the
machine), and `mcp`: a server whose every tool call names its own project, so
each call is checked against that project's pin instead. `env down <env>` is
handed over like `env up`: it renders the same project KCL, and an older forge
cannot (`Cannot add member 'startup_after' to schema 'OnHost'`) and leaves the
stack half-stopped.

**When the pinned forge cannot be had** — offline, a version nobody published,
a linked checkout that does not build — the command fails with the reason and
nothing runs. It never falls back to the forge you ran: that fallback is how a
stale forge rewrites a project. The one exception is `env down <env>`: a stop
must work offline and rewrites nothing, so it says the pin could not be had and
stops the stack with the forge you ran.

**A development forge against a published pin.** A forge built from a local
checkout, run in a project pinned to a release tag (forge's own e2e lanes, every
forge developer), keeps running the rewriting commands itself, with a warning;
the build/deploy commands are still handed over. That tolerance is for a
LOCAL build only: a forge that is a module version — `go install …@<pseudo>`,
or a host whose go.mod requires forge at a pseudo-version — is exactly the
commit it names, and is handed over like any other. (Forge report 86c6fd64: `reliant
forge generate` in a project pinned to v1.0.4 ran reliant's embedded
v0.1.47-0.… forge under that tolerance and rewrote hundreds of generated lines.)
Nor is a local build OLDER than the pin tolerated: a checkout behind the release
its project pins is a stale binary, and it is handed to the pin like any other
skew (forge report a54f6ab9: a v1.31.18 build regenerated a v1.32.0 project).

**Finding the pinned forge from outside the project.** The hand-off needs a
project around the command, so a tool that runs forge from elsewhere — a test
that execs forge from a temp directory, a script in another repo — asks for the
pinned forge's executable instead of digging through the build cache:

```bash
forge version --pinned -C path/to/project          # path, version, source
forge version --pinned --json -C path/to/project   # one forge.version.pinned/v1 document
```

It fetches or builds the pin exactly as the hand-off would (the linked
checkout, `.tools/bin/forge`, the cache, the release binary, a build), checks that it reports the
pinned version, and prints it instead of running it. This forge's own
executable is checked too: it is run, not vouched for, and when it reports
another version (a host replaced on disk since it started) it is not the
pin, which is then fetched or built like any other. `source` is `self` (this
forge already is the pin; `path` is its own executable), `tools`, `cache`,
`downloaded` or `built`; the document's `command` is the exec-ready prefix, `[path]`, or
`[path, "forge"]` when the forge is embedded (`reliant forge`). No project, no
`forge_version`, or a pin that cannot be had is an error. It is part of
`version`, so it is never handed off, and `FORGE_ALLOW_VERSION_SKEW` does not
change the answer. A host that embeds forge gets the same answer from
`cli.ResolvePinnedForgePath`. The cache layout (`FORGE_PINNED_CACHE`, else
`<user cache dir>/forge/pinned/…`) is forge's private business, shared only
with the `scripts/forge.sh` forge scaffolds, not an interface.

**A host that runs forge for itself.** A program that embeds forge and reads a
project's skills or status on its own account can ask for the published build of
`forge_version` only: `forgepin.ResolvePublished` in place of `forgepin.Resolve`,
and `FORGE_PINNED_PUBLISHED_ONLY=1` in the environment of the forge processes it
starts. Steps 1 and 2 above are then skipped, so the answer depends on
`forge_version` alone and not on the state of a checkout; a `+dirty` pin, which no
published build matches, is an error, and a host that embeds a local build of
forge gets the published one even where the versions match. forge's own repository
still runs the forge in hand: its pin records its scaffolds' vintage. The forge a
person runs keeps every source: the variable is the host's to set on its own child
processes, never on a shell.

**No pin.** Outside a project, or in one whose forge.yaml pins no
`forge_version`, the forge you ran runs. An embedded forge says which on stderr
(`reliant forge: not inside a forge project — running the forge built into
reliant, v1.0.5`), since nothing else on screen names it.

The explicit "run THIS forge" is `--allow-version-skew` or
`FORGE_ALLOW_VERSION_SKEW=1`: no hand-off, and the warn/refuse rules apply (a
rewriting command under the wrong forge is refused with the exact
`go run …@<pin>` line). The hand-off sets `FORGE_VERSION_DELEGATED=<pid>:<target>`
for the forge it starts, which then never hands off again, so the two cannot
loop. The marker is good for that one process: it names the pid it is for (the
exec'd process on Unix, whose parent is the relaying forge on Windows, which has
no `exec`), and the delegate removes it from its environment as it starts. So
nothing the delegate runs — `forge env up`'s services, a daemon, a `reliant
forge` in another project — inherits a pass on the pin check.

## The compatibility gate

`forge generate` checks, before writing anything, that the forge the project
compiles against can satisfy the code about to be generated:

- the project's forge must be **>=** the generating binary's version, since
  generated code can only call symbols that existed at the generator's version.
  A project resolving a NEWER forge is fine — that is the ordinary upgrade
  order;
- a project bridged to a local checkout always passes: it compiles against
  source, so there is no version to be behind;
- an unreleasable binary against a proxy-pinned project is refused, with the
  bridge command;
- a DIRECT require on the retired `forge/pkg` module is refused. Both
  `github.com/reliant-labs/forge` and `github.com/reliant-labs/forge/pkg`
  provide `forge/pkg/*` import paths, so requiring both makes every one of
  them ambiguous and nothing compiles. Only the project's own go.mod is read:
  forge does NOT inspect the dependency graph looking for it. It used to, and
  that failed a project's generate because one of its DEPENDENCIES had not
  bumped — a graph forge does not own, and advice the reader could not act on.
  `go.mod` resolution is sufficient: MVS selects one version of forge for the
  whole build, so the library side is coherent whatever individual pins say,
  and a genuine binary/library mismatch is an ordinary compile error that
  emit-validate-rollback already catches empirically.

This replaced a probe that compiled a throwaway program against a hand-listed
set of symbols. The inequality covers every symbol ever added, needs no registry
to keep current, and costs one `go list` instead of a `go build`.

## Releasing

`task release:forge` — one tag, on a green commit `main` already has, for the release `NEXT_VERSION` names; the version bump lands as a pull request. See `docs/releasing.md`.

## Semver at major 1: deprecate, never break

Owner decision, 2026-11-05: forge follows real semver, and its major stays at 1.
`scripts/semver-next.sh` (the same file in reliant and control-plane) computes each
release's version from the PR titles since the last final tag. Any `feat` makes
the release a minor (`v1.Y+1.0`); anything else makes it a patch. `NEXT_VERSION`
names the next minor, and the lint rollout table, codemods and playbooks are keyed
to it (`docs/releasing.md`).

A public surface never changes incompatibly within v1. The public surfaces are CLI
commands, flags, exit codes and `--json` document shapes (pin bots and consumer
scripts branch on them), the `forge.yaml` and KCL schemas, the proto options under
`proto/forge`, generated-code contracts, and lint rules a consumer's gate runs. To
retire something:

- keep the old path working beside the new one;
- mark it deprecated (`// Deprecated: use X.`, `[deprecated = true]`, a hidden flag
  that warns and names the replacement), for at least 2 minors;
- leave its removal to a future major.

**The Go API of `pkg/` is not a public surface** (owner, 2026-12-17). Its only
importers outside forge are reliant and control-plane, so an exported identifier
under `pkg/` may be renamed, moved, reshaped or removed in a minor (a `feat` title,
never a patch), with no deprecation period, approval label or codemod. Whoever
bumps the forge pin in reliant or control-plane fixes their importers then. Code that
generated projects get from forge's templates moves in the same pull request
(`forge generate` rewrites it), and a library no other module imports belongs in
`internal/`, not `pkg/`. Everything else above stays backward compatible.

A shipped skill's path is public too: prompts, Reliant workflows and other skills
load it by name. To rename one, move its directory and list the old path in the
new SKILL.md's `aliases:` frontmatter. `skill load`, `skill list --json`,
pkg/skills and the hosted MCP tools keep serving the old name, with a note naming
the new one (`internal/skillcatalog`; `TestShippedSkillAliasesAreUnambiguous`
fails an alias that shadows a real skill or is claimed twice).

A major (v2) stays possible, and only the owner cuts one. forge is upgraded by
agents, so a major's contract is its upgrade path, not stability: every break it
carries ships a `migrations/<version>` playbook that `forge project upgrade list`
surfaces, with the mechanical part as a codemod (or playbook `automation:` step)
that `forge project upgrade` applies itself, and the rest written as steps an agent
can follow. The consumer-facing statement of this policy is the `migration-upgrade`
skill's "Compatibility policy"; keep the two in step.

The gates hold this line. `scripts/check-compat.sh proto` fails an incompatible
change to `proto/forge` unless the owner accepted it with `breaking:approved`; the
reviewer treats any break of a public surface as a blocker; and
`scripts/semver-next.sh` refuses to cut a release over a breaking title. A new
or stricter lint rule is not a break, because it still warns before it gates
(`reliant.md`, "New lint rules warn before they gate").
