---
name: vuln/security-scan
description: `forge security scan [dir]` — every supply-chain check forge pins, over any repository in any language with no forge project: syft's SBOM (Go, npm, Deno, PyPI, SwiftPM, CocoaPods, Gradle, Cargo, GitHub Actions, …), grype's vulnerabilities judged by the default vuln_gate, gitleaks secrets (files or --history), licenses against forge.yaml ci.license or go-licenses' categories, and GitHub Actions uses: not pinned to a commit; one forge.dev/security-report/v1 report with suggested[] fixes per finding (`forge vuln patch` where the patcher routes it), --skip, and exit codes 0/1/2; `--upload` records the SBOM on Reliant Cloud's vulnerability portfolio as the project's source scan (rescanned daily, no release or env). Use to scan a repo forge does not build, or as a security step in any CI.
keywords:
  - security scan
  - security audit
  - secret scanning
  - leaked secrets
  - committed secrets
  - gitleaks
  - supply chain security
  - license scan
---

# Any repository, every check: `forge security scan`

`forge security scan [dir]` needs no forge project and no release. It runs every
supply-chain check forge pins over a source tree, in any language, and prints one
report, `forge.dev/security-report/v1` with `--json`:

| Scanner | What it does | A finding |
|---|---|---|
| sbom | syft over every manifest and lockfile: Go, npm/pnpm/yarn, Deno (`deno.lock`), PyPI, SwiftPM, CocoaPods, Gradle/Maven, Cargo, gems, GitHub Actions workflows, … (`node_modules`, `.git`, `.forge` left out) | none; `coverage.sbom.ecosystems` counts packages per type |
| vulnerabilities | grype over that SBOM, judged by the **default** `vuln_gate` (block KEV and fixable critical, warn high), with `ci.vuln_scan.exemptions` from a `forge.yaml` in the tree | block / warn / info, per the gate |
| secrets | the pinned gitleaks over the files on disk (`--history`: every commit; needs a git checkout) | every one blocks |
| licenses | each package's license as the SBOM records it: `ci.license.allowed` when set (anything else blocks; `ci.license.exceptions` exempt by package name or purl prefix, until `expires`), else go-licenses' categories (forbidden blocks, restricted warns) | block / warn |
| actions | every `uses:` not pinned to a 40-hex commit SHA | warn |

```bash
forge security scan                          # this directory
forge security scan . --json | jq '.findings[] | select(.action=="block")'
forge security scan --skip licenses,actions  # leave scanners out (a skip is not "incomplete")
forge security scan --history                # secrets in every commit, not only the files
forge security scan --remote-licenses        # ask the npm, PyPI and Go registries for missing licenses
```

Every finding has a `suggested[]`: a vulnerability gets
`forge vuln patch <dir> <id> --verify` only when a read-only `vuln patch` plan of
the tree routes it, else the manual bump with the patcher's reason ("no patcher
for swift packages"); a secret gets "revoke it" and its `.gitleaksignore`
fingerprint (gitleaks runs from the tree, so fingerprints are relative and
portable); an unpinned action gets the `git ls-remote` that finds its commit.

A lockfile rarely records a license, so packages without one are counted
(`coverage.licenses.unknown`) and never judged. Exit 0: every requested scanner
ran and nothing blocks; 1: a finding blocks; 2: a scanner could not run (no
gitleaks and no Go to build it, no database offline): **never a pass**. Run it
as a step in any CI; cache the database as in "The vulnerability database".

## Upload: the portfolio for a repository forge never deployed

`--upload` records the tree's SBOM on the control plane as the project's
**source scan** (`VulnerabilityService.RecordSourceSBOM`): no release, no env. The
control plane scans it with its own grype, shows its findings as the project's
`source` row on the vulnerability portfolio (counted apart from any env's), and
rescans the project's current one daily against new advisories.

```yaml
# .github/workflows/security.yml — a native app, or a backend hosted elsewhere
on: { push: { branches: [main] } }
permissions: { contents: read, id-token: write }   # the job's identity, exchanged for sbom:write
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@<sha>
      - run: forge security scan . --upload --project ios-app
```

| What it records | From |
|---|---|
| project | `--project`, else forge.yaml `name`, else the project `deploy/envs/*.yaml` name |
| ref | `--ref`, else the job's branch (a pull request's head branch), else the checkout's |
| default branch | `--default-branch`, else ref == the GitHub Actions event's `repository.default_branch`, else `origin/HEAD` |
| commit, run URL | the checkout's `HEAD`; the Actions run |
| control plane, project binding | the scanned tree's forge project (the forge.yaml at or above `[dir]`): the control plane its envs declare, else Reliant Cloud; a tree in no forge project goes to Reliant Cloud. Never the project forge runs from |

Only a **default-branch** scan becomes the project's current source scan; a pull
request's branch is recorded and never replaces it. A tree with uncommitted
changes to tracked files is not uploaded (no commit describes it). The credential
is `forge release record`'s: `--token`, `FORGE_CONTROL_PLANE_TOKEN`, `forge login`,
or in a job granted `id-token: write` the job's own identity (`sbom:write`, minted
on a protected ref only); a token needs `sbom:write` or `deploy:write`. The
project need not be a hosted project: a token records it in its own
organization, and a person's `forge login` names the organization with
`--org <organization id>` (without it, a project that is not a hosted project in
one of your organizations is not uploaded: the control plane never picks a
default organization for a person). A hosted project is recorded in its own
organization, as always.

The outcome is the document's `upload` (`status` ok / refused / failed, `digest`,
`created`, `scan_state`, `error`) and one line on stderr; it never changes the
verdict. A scan that would exit 0 exits **4** when the upload was refused (no
sign-in or scope, or a control plane that does not take source SBOMs yet:
"RecordSourceSBOM is not served") and **2** when it failed; a scan that exits 1
or 2 keeps its code.

## Next

- The verbs, the gate's modes and exemptions: `vuln`.
- Bumping what it finds: `vuln/patch`.
- The database it reads, and caching it in CI: `vuln/database`.
