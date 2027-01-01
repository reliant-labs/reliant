---
name: vuln/patch
description: `forge vuln patch` — bump vulnerable Go and npm/pnpm/yarn dependencies to the lowest version that fixes them (inside the major unless `--allow-major`) with the ecosystem's own tool, refresh a base image for an OS package, raise the Go toolchain for a standard-library finding, move a Swift package pin (SwiftPM or Xcode Package.resolved), bump a Deno project's npm import and bump a vulnerable GitHub Action's `uses:` ref in workflows, from an env's findings or a scanned directory; what it skips and why (ambiguous manifests or Dockerfiles, major bumps), `--verify` and `vuln.patch.verify`, `--pr`, the `forge.dev/vuln-patch/v1` JSON and its exit codes. Use when a finding has a fix and you want the bump made, or to automate patching in CI or a workflow.
---

# Fixing findings: `forge vuln patch`

`forge vuln patch` bumps each vulnerable dependency to the **lowest version that
fixes it, inside its major version**, with the ecosystem's own tool so lockfiles stay
consistent:

| Ecosystem | Direct dependency | Transitive |
|---|---|---|
| Go | `go get <module>@<fix> && go mod tidy`, in every module that requires it (`go.work` aware) | the same |
| npm | `npm install <pkg>@<fix>` | an `overrides` entry |
| pnpm | `pnpm update <pkg>@<fix>` | `pnpm.overrides` |
| yarn | `yarn up <pkg>@<fix>` (`yarn upgrade` on yarn 1) | `resolutions` |
| PyPI (pip, pip-compile, poetry, uv) | the `<pkg>==<fix>` pin rewritten in the requirements file, or the tool's own update (`pip-compile --upgrade-package`, `poetry update`, `uv lock --upgrade-package`) | the same |
| OS package (deb, apk, rpm) | the `FROM` of the Dockerfile whose final stage built the image moves to the newest tag of its minor (`alpine:3.19.1` → `alpine:3.19.4`), else to its tag's newest digest | |
| Go standard library | each `go.mod`'s `toolchain` directive (`go mod edit -toolchain=`) and the golang builder image's tag | |
| GitHub Action (`--ecosystem actions`) | the ref of its `uses: owner/repo@ref`, in every `.github/workflows/*.yml` and `action.yml` that uses the scanned version, rewritten in place | |
| Deno (`--ecosystem deno`) | an npm package `deno.json` imports and `deno.lock` pins: `deno add npm:<pkg>@<fix>`, keeping the import's `^`/`~` | skipped: Deno honours no override of a transitive npm package |
| Swift package (`--ecosystem swiftpm`) | beside a `Package.swift`: `swift package update <pkg>` (fails and restores the pin when resolution excludes the fix or crosses majors without permission); an Xcode project's `Package.resolved`: the pin's version and revision rewritten to the fix and its tag's commit only after `plutil` validates the owning project's direct version requirement; unsupported or excluding requirements fail with instructions to resolve in Xcode | SwiftPM: the same; Xcode: resolve transitive pins in Xcode |

A GitHub Action is bumped by editing the `uses:` line and nothing else of the file
(no YAML re-marshalling). The style of the original is kept: a tag becomes the fixed
release's exact tag (`v35` → `v35.3.1`: the floating tag may not have been moved to
the fix), and a commit SHA with a trailing `# vX.Y.Z` comment moves to the commit of
the fixed release's tag, read with `git ls-remote https://github.com/<owner>/<repo>`,
with the comment moved too. Pinning a tag to a SHA is a policy, not a fix, so it is
not done here. A floating tag reads as its first release (`v35` is 35.0.0): a fix in
35.x is taken, one only in 46.x is a major bump (`--allow-major`). A SHA with no
version comment, a `uses:` of a local path (`./`) or a `docker://` image, and a fix
tag the repository does not have are never guessed: skipped or failed with the reason.

```bash
forge vuln patch prod                        # the findings of the release prod runs (its ledger: this machine's, or its control plane's)
forge vuln patch . CVE-2026-1234             # scan a directory first; patch only this advisory (a CVE finds its GHSA)
forge vuln patch ./web --ecosystem npm --allow-major
forge vuln patch prod --verify --pr          # verify, then commit on forge/vuln-patch/<date>-<commit>, push, open a PR with gh
forge vuln patch prod --json                 # forge.dev/vuln-patch/v1 (forge project schema vuln-patch)
forge vuln patch . --dry-run                 # the commands and edits each bump would make; nothing is run or written
```

`--dry-run` resolves the same plan and stops before changing anything: each bump's
`commands` and `edits` (in `--json`, or printed per manifest) are what the patch would
run and write, every bump's status is `planned`, and the document carries
`"dry_run": true`. Read-only lookups still run (`git ls-remote` for an Action's tag
commit, `plutil` reading an Xcode project), so a bump that would fail is reported
`failed` with the reason. The exit code is the one the patch would choose. It does not
combine with `--verify` or `--pr`.

With no advisory ids it patches every finding that has a fix and no exemption
(it says how many exempt or unfixable ones it left out); a named id is patched
whatever its exemption. Nothing is guessed: a finding it cannot tie to one manifest,
or one Dockerfile, or a fix only in a new major (without `--allow-major`; for a base
image or the Go toolchain a new minor, alpine 3.20 or Go 1.23, already counts as one)
is reported **skipped** with the reason.

`--verify` runs the project's gate after the bump, then rescans each changed
manifest's directory, and rebuilds each changed Dockerfile (`docker build --pull
--no-cache`, the project as context) and rescans its image: a finding still reported
is `still_present`. With no docker, a Dockerfile fix is skipped. The gate is
`vuln.patch.verify` in forge.yaml when set (run with `sh -c` in the project),
else `task test:short` when the Taskfile has it, else `go build ./... && go test
-short ./...` for a Go module, else the package manager's `test` script;
`--verify=<cmd>` overrides all of them.

```yaml
vuln:
  patch:
    verify: task test:short && task lint
```

`--pr` refuses a tree with uncommitted changes; `--no-pr` (the default) leaves the
tree changed. `--branch` names the PR branch.

| Exit | Means |
|---|---|
| 0 | every requested finding bumped (and verified, with `--verify`) |
| 1 | a bump or the verification failed: hand the tree to a person or an agent |
| 2 | nothing deterministic to do for at least one requested finding (skipped), or the findings could not be read (a control plane that does not serve them yet included) |
| 4 | refused, nothing changed: a dirty tree with `--pr`, or a named advisory whose fix needs `--allow-major` |

## Next

- What the findings are and where they come from: `vuln`.
- Accepting an advisory instead of patching it: `forge vuln exempt` (`vuln`).
