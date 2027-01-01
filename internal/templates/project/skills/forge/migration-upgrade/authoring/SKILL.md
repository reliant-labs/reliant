---
name: migration-upgrade/authoring
description: Author a per-release migration playbook for forge — codemod registration, frontmatter, portable state-based detection, and pruning the supported upgrade window.
---

# Authoring a migration skill (forge core authors)

Add a migration when a release changes the *shape* of a generated
artifact in a way user code or downstream tooling can observe. A new
annotation, a renamed helper, a changed file layout, a removed config
key — those need one. Pure internal refactors (swapping the regex engine
that parses proto annotations) do not.

## Where it goes and what it's called

One directory per RELEASE, named for that release:

```
internal/templates/project/skills/forge/migrations/v0.5.0/SKILL.md
```

The directory name IS the identifier: it's what `forge project upgrade
list` prints, what `forge project upgrade apply <id>` takes, and what
lands in `.forge/migrations.json`. One skill covers everything that
release broke — do not create a directory per individual change.

A change with its own detection may be a topic playbook,
`migrations/<version>/<topic>/SKILL.md`, id `<version>/<topic>`; a sub-skill
without `detection:` is a section of its release's playbook.

## Telling the agent what to do: commit trailers

A change a consumer's agent must act on carries an `Agent-Instructions:` (and,
for generated output, a `Generated-Change:`) commit trailer; the release
renders it into CHANGELOG.md and upgrade shows it. The contract:
`forge skill load migration-upgrade/range`.

## A breaking change registers its codemod, and upgrade runs it

A PR that breaks a consumer's project ships the `forge fix <name>` codemod
in `internal/codemod`
(or registers it from `internal/cli` with `codemod.Register` when it needs a
KCL render).
`forge project upgrade` then runs it when the range crosses the release, by
one of two declarations — the registration is incomplete without one, and
`TestEveryRegisteredCodemodIsReachableFromUpgrade` fails otherwise:

- `Upgrade: true` on the codemod, for a rewrite that keeps the program's
  meaning exactly (a rename, a moved symbol). It runs on every crossing of its
  `Version`, and decides from the tree, so it rewrites nothing where the old
  shape is absent.
- `automation: fix:<name>` in the release's playbook, for a codemod that
  replaces files wholesale or lists what it cannot decide. It runs only when
  the playbook's `detection` matches, only over a clean tree (or
  `--allow-dirty`), and a `Blocked` result lands in `needs_human`.

## Frontmatter contract

```yaml
---
name: v0.5.0
description: the deploy target moved from forge.yaml into KCL
relevance: migration
version: v0.5.0
detection: grep -q '^dev_target:' forge.yaml
---
```

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | Human-readable title. |
| `description` | yes | One line; this is what the worklist prints. |
| `relevance` | no | `migration` — defaulted from the directory, declare it anyway. |
| `version` | yes | The release that introduced the break. **Must equal the directory name** (a test pins this). |
| `automation` | no | Comma-separated mechanical steps `forge project upgrade` runs when the playbook applies. Each is `fix:<codemod>` (a registered `forge fix` name). A playbook that still matches its detection afterwards is reported as needing a person. |
| `detection` | yes | POSIX shell snippet, run in the project root by forge's in-process interpreter (identical on every OS, no `sh` needed). Exit 0 means the project still has the old shape. |

A migration applies when **both** hold: the project's pinned
`forge_version` is BELOW `version`, and `detection` exits 0.

## Writing detection: state, never version

Detection must test what the tree CONTAINS, never what version it claims
to be. The version half of the decision is already made by the `version`
field, and duplicating it there breaks the two cases that matter most:

- **Unpinned or dev-built projects.** A project bridged to a local forge
  checkout pins a pseudo-version; one predating `forge_version` has no
  pin at all. Neither has a usable position on the timeline, so forge
  falls back to detection ALONE. A version-based detection returns
  nothing useful here.
- **Multi-release jumps.** A project crossing four releases at once gets
  all four migrations. Each one must independently answer "does this tree
  still have my old shape?" — including after the previous three have
  already rewritten parts of it.

Good detection is a grep or a file test. Detection runs in-process, so
stick to shell builtins (`test`, `[`, `&&`, `||`, `!`) plus `grep` / `rg`,
which forge provides as portable built-ins supporting only `-q -i -F -E -r
-e` (`rg` is recursive by default). Any other external tool will not exist
on stock Windows. Four examples of the
`detection:` frontmatter value:

```text
test -f pkg/app/wire_gen.go
rg -q 'forge:server-set' internal/
grep -q '^dev_target:' forge.yaml
forge-detect pre-zod4-forms
```

When forge itself reads the shape — `forge generate` decides from it, and a
grep would read it differently — the detection asks forge instead:
`forge-detect <name>` is a built-in that runs a Go detector registered in
`internal/cli/upgrade_migration_detectors.go` (exit 0: the old shape is
there). `pre-zod4-forms` is one: it reads each frontend's zod range with the
same semver parser generate writes pages from, so the playbook is offered to
exactly the frontends generate still writes zod 3 for. `trimpath-default` is
another: it is `forge fix trimpath-default`'s own decision, so the v1.11.0
playbook applies exactly while its codemod has something to do or say.

A migration with no detection applies to NOTHING — it cannot demonstrate
any project needs it, so it stays out of every worklist rather than
landing in all of them.

## The pruning rule

**When a release ages out of the supported window, DELETE its skill.**
Not archive, not mark retired — delete.

The window is `supportedUpgradeWindowMinors` in
`internal/cli/upgrade_migrations.go` (currently 2). A project older than
that cannot reach the migration anyway: it gets the staged-upgrade
refusal instead, which routes it through an intermediate release where
the migration was still in the window.

A skill nothing can reach is a skill nothing tests. Keeping it around
grows the registry without bound and leaves playbooks that quietly stop
being true. Deleting it is what makes the honest answer — "stage through
vX first" — the only answer that path can give.
