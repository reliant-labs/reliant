---
name: ci/gate/shared
description: Gate verdicts shared across machines by git tree, in git notes — `forge ci gate --shared-verdicts` / `--publish-verdicts` and forge.yaml ci.gate.shared_verdicts (`PASS (shared <sha> @<host>)`), and `forge ci verdict show|record` for a gate script's whole-gate pass or fail (--tree, --gate, --def, --exclude, exit codes 0/1/2). The portable key, the note format, and the trust model (whoever can push the ref can assert a pass). Use when a main or release gate re-judges a tree another machine already judged, or a CI script should skip a tree it has seen.
---

# Shared verdicts: reuse a gate's verdict on another machine

A verdict depends on the tree judged and on the gate's definition. When both
match, the verdict does too, wherever it was earned. Shared verdicts live in git
notes **on the tree object** (`refs/notes/forge-ci-verdicts` at a remote), one
JSON line per verdict (`forge.ci.verdict/v1`), so any clone that fetches the ref
can reuse them: the same commit, an empty or merge commit with the same tree, the
same tree on another runner. Lines are kept sorted and unique, so concurrent
writers merge by union (`git notes merge -s cat_sort_uniq`); a push that loses a
race fetches, merges and retries.

## Trust model

Whoever can push that notes ref can assert a PASS for any tree. Let only a
trusted gate (main's, a release's, on your own runners) publish; PR gates and
laptops only read. A reader trusts every publisher of the ref. Both are off by
default.

## Per check: `forge ci gate --shared-verdicts`

`--shared-verdicts[=<remote>]` (bare: the configured remote, else `origin`;
`=off` turns a configured block off) also reuses a check's PASS another machine
published for this exact tree: its row reads `PASS (shared <sha> @<host>)`.
`--publish-verdicts` (implies reading) pushes this run's PASSes after the run,
and those this machine's own cache answered. Or in forge.yaml:

```yaml
ci:
  gate:
    shared_verdicts:        # present = on
      remote: origin        # default origin
      ref: refs/notes/forge-ci-verdicts
      publish: false        # true only on the trusted gate
```

- The shared key is the local cache key with nothing machine-local: forge is
  named by its clean source revision (or exact module version), never its
  executable's path, size or mtime; outside inputs (a `replace`d sibling) by
  project-relative path; the project root and forge's own path in a command as
  placeholders. Pins, the Go toolchain, node and the Go build env still key it.
- A forge built from a modified tree, or with no vcs revision, does not share;
  the gate says why in one line, and the local cache still works.
- Only PASS is shared per check, only on a clean tree, never with excludes.
- `--json` rows it answered carry `cached_from: "shared"` and `cached_host`
  (`cached_from: "local"` for this machine's cache).

## Whole gates from a script: `forge ci verdict`

For a gate that is a script (a main gate, a release lane, your own CI):

```bash
defs=(--gate main --def @scripts/gate.sh --def "go1.27.4")
if v=$(forge ci verdict show --tree "$sha" "${defs[@]}"); then
  echo "already judged: $v"; [ "${v%% *}" = pass ]; exit   # "<pass|fail> <commit> @<host> <at>"
fi
scripts/gate.sh; rc=$?
forge ci verdict record --tree "$sha" "${defs[@]}" --result "$([ $rc = 0 ] && echo pass || echo fail)" \
  --detail @note.json --push
```

- `show` exits **0** found (pass or fail: read the first word, or `--json`'s
  `verdict.result`), **1** none, **2** error. `record` exits 0 recorded, 2 error.
  Both take `--remote` (default origin; `""` local notes only), `--ref`, `--json`.
- The key is the tree plus `--gate` and every `--def` (a literal, or `@file`'s
  content; order-free). `--tree` must be the judged commit's tree (give the
  commit; `--commit` with another tree is refused), and `--def` must name
  everything outside the tree the verdict depends on (scripts kept elsewhere,
  tool pins, the runner image). What the tree holds, its hash already covers.
- Both pass and fail are recorded: a deterministic gate's red is as reusable as
  its green. `--detail` attaches your own JSON (steps, failures).

### `--exclude`: a release commit reuses its source's verdict

`--exclude <pathspec>` (repeatable, default none: pure tree identity) keys the
verdict on the tree with those paths removed, so a release commit that only
touched `CHANGELOG.md` and version files reuses the verdict of the commit it was
cut from. An exclude is a **claim that the gate never reads those paths**: forge
cannot check it, and the caller owns it. The exclude set joins the key (a verdict
under one set never answers for another), and the record keeps `full_tree` and
`excluded` for audit. `forge ci gate`'s per-check sharing never excludes.

## The local verdict cache, which shared verdicts extend

On a **committed** tree, a check that already PASSED on this exact tree is not
run again; its row reads `PASS (cached 1a2b3c4)`. The key is the tree hash
(`HEAD^{tree}`), the check's command, dir, env and pinned tools, the forge
binary, forge's tool pins, the Go toolchain (and node, with frontends) and the
Go build env (`GOFLAGS`, `GOOS`…). Inputs outside the tree that the build reads
anyway — a `go.mod` `replace` or `go.work` `use` of a sibling checkout, a
frontend's `file:` dependency — must themselves be clean git trees, whose hash
joins the key; otherwise the cache is off for the run.

- Shared across every worktree of the repository (keyed by its git dir), under
  the user cache dir (`FORGE_CI_CACHE_DIR` moves it). Only PASS is stored, and
  only when the run ends on the tree it started on.
- A **dirty tree turns it off**, and the gate says so in one line.
- `CI_NO_CACHE=1` or `--no-cache` runs everything.
- Never cached: `vuln-go` / `vuln-npm` (advisories change daily), `deps-<fe>`,
  and any extra with `cache: false` (network, sibling checkouts, clocks).
