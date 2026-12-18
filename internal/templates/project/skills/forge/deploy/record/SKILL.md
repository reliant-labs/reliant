---
name: deploy/record
description: Record deploys your OWN CI does — one `forge release record` step after the existing deploy job, in any repo and any language, no deploy/kcl, forge builds and applies nothing. Monitoring then gets deploy markers (`forge obs changes`), per-release verdicts (`forge obs check --wait`) and a Releases page labelled "recorded by CI". Copy-paste recipes for GitHub Actions (step and vendored composite action), GitLab CI and Buildkite. Use when a team keeps its pipeline and wants forge's release tracking or monitoring, or asks "can forge see my deploys?".
applies: any
---

# Record deploys from your existing CI

Your pipeline keeps deploying exactly as it does today. After its deploy step
succeeds, one more step tells forge what went out:

```bash
forge release record --env prod --version "$VERSION" \
  --workload api --image "ghcr.io/acme/api@$DIGEST"
forge obs check prod --release "$VERSION" --wait
```

That is the whole integration. forge builds nothing and applies nothing.

**What you get.**

- A **deploy marker** per deploy: `forge obs changes prod` lists it ("promoted
  v1.4.0 (recorded by CI)"), and dashboards and issues line up against it.
- A **verdict per release**: `forge obs check prod --release v1.4.0 --wait`
  compares the window after the deploy with the one before (exit 0 good, 1
  regressed, 2 not proven, 8 not enough data yet). Recorded releases are judged
  like forge-built ones: from telemetry, by `service.version`.
- An **SBOM per workload**, generated from each `--image` digest with no
  extra flag, so vulnerability findings cover what your pipeline shipped
  (below).
- A **Releases page** in the console —
  `https://app.reliantlabs.io/forge/p/<project>/releases/<version>` — showing
  the commit, the run and each workload's digest, labelled "recorded by CI".
  The command prints the link.

**How easy.** Easy: ~15 minutes the first time, then nothing per deploy.

| Step | Time |
|---|---|
| Name the project and the workloads your pipeline deploys in the env's document, `deploy/envs/prod.yaml` (below; `forge obs init prod` writes its first lines). No forge.yaml needed; one with `name:` works too | 2 min |
| A token with `deploy:write`, minted by a person in the web app (Settings → API tokens, https://app.reliantlabs.io/settings/tokens; no deploy/kcl needed), stored as the CI secret `FORGE_CONTROL_PLANE_TOKEN` | 5 min |
| Paste the recipe below after the deploy job | 5 min |
| Run the pipeline once; `forge obs changes prod` shows the marker | 4 min |

## Which project it is filed under

The project comes from the repo's forge files, by the same precedence `forge
obs init` uses:

1. `forge.yaml`'s `name:`, when there is one. An env document that names
   another project is refused: the env's telemetry carries the document's
   project, so a marker filed elsewhere would line up with no dashboard.
2. Else the `project:` of the env's own document, `deploy/envs/<env>.yaml`.
3. Else the one project every env document names.

A repo with none of these is refused with what to add. The command finds the
files by walking up from where it runs, as it finds forge.yaml, so a CI step
in a subdirectory works.

An env document that records deploys is the monitoring one plus the workloads
your pipeline deploys, each bound to the external runtime:

```yaml
# deploy/envs/prod.yaml
apiVersion: forge.dev/env/v1
project: shop
env: prod
control_plane: {}            # Reliant cloud; or {endpoint: "https://cp.example.com"}
observability:
  enabled: true
  destination: {token_from_control_plane: true}
workloads:
  - name: api
    runtime: {type: external}
  - name: worker
    kind: worker
    runtime: {type: external}
```

`forge obs init` writes everything above `workloads:`. Without the workloads,
the document says where telemetry goes but not who deploys the env, so a
record into it is refused (`record_only_release`) with a message naming the
file and the lines to add.

## What a record is

- **A record-only release.** `--version` labels it; `--commit` (default: the
  CI commit — `GITHUB_SHA`, `CI_COMMIT_SHA`, `BUILDKITE_COMMIT` — or git HEAD)
  says what it was built from. `--workload <name> --image <ref>@sha256:<hex>`
  pairs, in order, record the digest each workload runs; with none it is
  **version-only**, which is valid only because it is record-only. Images must
  be pinned by digest: a tag names whatever was pushed last, not what was
  deployed.
- **A promotion into the env**, with actor `ci` inside CI, and the CI run (id
  and URL detected for GitHub Actions, GitLab CI and Buildkite; `--url` for
  anything else). It records no plan, because nothing forge planned was
  applied.
- **Idempotent.** A retried step records once (`release_created` and
  `promoted` are false in `--json`). The same version with other digests — or,
  version-only, at another commit — is refused as a conflict, never an
  overwrite: a version names one release.
- **Never posing as forge's own deploy.** The control plane refuses to bind a record-only
  release to an env forge itself deploys (a hosted env, or one bound to a
  cluster forge reconciles): reason `record_only_release`. The command refuses
  an env that `deploy/kcl/<env>/main.k` or an env document declares the same
  way, before it cuts anything, on every ledger — unless every workload in it
  is bound to `forge.OnExternal` (in a document, `runtime: {type: external}`;
  `deploy/external`): your own tooling deploys that env, so recording what it
  shipped is the point. When forge takes
  over deploying an env, its own `forge env deploy` releases follow the
  recorded ones in the same history.

## SBOMs

The zero-flag path records one: forge's pinned syft reads each `--image` from
its registry by digest (`source: registry`) and the record carries the SBOM's
digest on that workload. It reads with the registry credentials the CI already
has: the docker credential store your `docker login` step wrote, or syft's
`SYFT_REGISTRY_AUTH_*` variables. An env whose document or deploy/kcl declares
a control plane reads its platform registry with that control plane's
credential (`FORGE_CONTROL_PLANE_TOKEN`), as `forge env build` does. The bytes go to the machine ledger's SBOM
store. An SBOM that cannot be produced (no syft for the platform, a registry
401) warns, is recorded as unavailable with the reason, and the record still
succeeds.

Each workload's SBOM, generated or supplied with `--sbom`, is also attached
beside its image as an OCI referrer, with the same credentials: the image is
one your pipeline pushed. Nothing is written beside an image until the record
is accepted: a record refused as a conflict runs no syft and attaches nothing,
and one whose promotion fails attaches nothing until its retry. The release
records the referrer's address (a control plane does not store it yet; the
`--json` result lists it). A registry that refuses the write warns and keeps
the ledger copy; `vuln: {attach_sbom: false}` in forge.yaml stops trying.

| Flag | What it records |
|---|---|
| `--sbom <workload>=<path>` (repeatable) | the SBOM your pipeline already produced, CycloneDX or SPDX 2.x JSON, verbatim (`source: ci-provided`, the format the document states, the digest of the bytes as given). A workload the record does not name, or a file that is not an SBOM, refuses the record before anything is cut |
| `--no-sbom` | no SBOMs: each workload shows as not scanned (`skipped: --no-sbom`) |
| `--sbom-source <dir>` | version-only records: syft scans that source tree's lockfiles (dev dependencies excluded, `source: lockfile`) and the SBOM is recorded on the release itself (`source_sbom`), not on an artifact. It adds nothing to the release's identity, so the same version recorded with or without the flag is the same release, and a later record with it fills in an SBOM an earlier one lacked (never replacing one). Deno source importing `npm:`/`jsr:`/https specifiers with no `deno.lock` in its directory or above is in no SBOM: the record warns, the entry's `notes` names the files, and the note is stored on the release (`source_sbom.coverage`), so `forge vuln list` says the scan is incomplete (commit a `deno.lock` to cover them) |

**An env that declares `provenance_sbom` off** (`forge.Control {mode =
"off"}`) turns off the default only: no SBOM is generated from `--image`,
and those workloads get no `sboms` entry. Evidence you supply is never
discarded: an `--sbom` file, and an `--sbom-source` scan you asked for, are
recorded under any policy, and listed in `sboms` as usual. `--no-sbom` with
`--sbom` or `--sbom-source` is refused as contradictory, whatever the policy.

## Where it records

| Situation | Ledger |
|---|---|
| `deploy/kcl/<env>/main.k` or `deploy/envs/<env>.yaml` declares the env, and it has no workloads or some workload is not external (or it does not render) | none: refused (`record_only_release`), forge deploys that env or nothing shows who does |
| `deploy/kcl/<env>/main.k` or `deploy/envs/<env>.yaml` binds every workload to the external runtime | the control plane the env declares (`forge.ControlPlane`, a document's `control_plane:`), where it is **self-managed**; Reliant cloud when it declares none. Not signed in, or `FORGE_LEDGER=machine`: this machine, as below |
| signed in (`FORGE_CONTROL_PLANE_TOKEN`, `forge login`, a credential helper; or `--token`) | Reliant cloud. The env is created there as **self-managed** on first use |
| `FORGE_LEDGER=machine`, or not signed in | this machine's ledger. It works, but monitoring cannot see it; a note says so. `forge ledger import --from-file-ledger` moves it later |

Monitoring needs sign-in: a record on this machine is history, not a marker.

A control plane that predates record-only releases refuses a **version-only**
record with an upgrade hint, and accepts one with image digests as an ordinary
release, without the "recorded by CI" label. The machine ledger takes both.
Record digests whenever you have them: they are what ran.

## Recipes

Each one installs an exact version of forge from npm (no Go toolchain; the
package checks the binary against the release's signed checksums), records,
then judges. Set `FORGE_VERSION` to the release you run locally (`forge
version`, without the `v`): the `<version>` placeholder makes npm refuse
rather than install whatever is newest, so a new version of forge never changes a
pipeline you did not touch. Put them AFTER the step that deploys, so a failed
deploy records nothing.

### GitHub Actions — a step

```yaml
  record:
    needs: deploy                     # your existing deploy job
    runs-on: ubuntu-latest
    env:
      FORGE_CONTROL_PLANE_TOKEN: ${{ secrets.FORGE_CONTROL_PLANE_TOKEN }}
      FORGE_VERSION: "<version>"      # the exact version of forge, e.g. 1.10.0
    steps:
      - uses: actions/checkout@v4     # for deploy/envs/prod.yaml (or forge.yaml's name)
      - name: Install forge
        run: npm install -g "@reliantlabs/forge@${FORGE_VERSION}"
      - name: Record the deploy
        run: |
          forge release record --env prod --version "${{ github.ref_name }}" \
            --workload api --image "ghcr.io/${{ github.repository }}/api@${{ needs.deploy.outputs.digest }}"
      - name: Judge it
        run: forge obs check prod --release "${{ github.ref_name }}" --wait
```

### GitHub Actions — a vendored composite action

forge's convention is a composite action VENDORED into your repository
(versioned with your repo, so a forge flag change cannot break a pipeline
pinned to a separately published action). Save as
`.github/actions/forge-record/action.yml`:

```yaml
name: forge release record + check
description: Record a deploy this pipeline did, then judge it with forge obs check.
inputs:
  env:       {description: Environment deployed to., required: true}
  version:   {description: Version label deployed., required: true}
  workloads: {description: "Space-separated name=ref@sha256:… pairs; empty for version-only.", required: false, default: ""}
  check:     {description: Run forge obs check --wait after recording., required: false, default: "true"}
  forge-version: {description: "Exact version of the forge CLI, e.g. 1.10.0.", required: true}
runs:
  using: composite
  steps:
    - shell: bash
      env: {FORGE_VERSION: "${{ inputs.forge-version }}"}
      run: npm install -g "@reliantlabs/forge@${FORGE_VERSION:?set the forge-version input}"
    - shell: bash
      env: {ENV: "${{ inputs.env }}", VERSION: "${{ inputs.version }}", WORKLOADS: "${{ inputs.workloads }}"}
      run: |
        set -euo pipefail
        args=()
        for pair in $WORKLOADS; do args+=(--workload "${pair%%=*}" --image "${pair#*=}"); done
        forge release record --env "$ENV" --version "$VERSION" "${args[@]}" --json > forge-record.json
        jq -r '"recorded \(.version) to \(.env): \(.console_url // .location)"' forge-record.json >> "$GITHUB_STEP_SUMMARY"
    - if: inputs.check == 'true'
      shell: bash
      run: forge obs check "${{ inputs.env }}" --release "${{ inputs.version }}" --wait
```

and use it:

```yaml
      - uses: ./.github/actions/forge-record
        env: {FORGE_CONTROL_PLANE_TOKEN: "${{ secrets.FORGE_CONTROL_PLANE_TOKEN }}"}
        with:
          env: prod
          version: ${{ github.ref_name }}
          workloads: api=ghcr.io/acme/api@${{ needs.deploy.outputs.digest }}
          forge-version: "<version>"  # the exact version of forge, e.g. 1.10.0
```

### GitLab CI

```yaml
record:
  stage: .post                        # after your deploy stage
  needs: [deploy]
  image: node:22-bookworm-slim
  variables:
    FORGE_CONTROL_PLANE_TOKEN: $FORGE_CONTROL_PLANE_TOKEN   # masked CI/CD variable
    FORGE_VERSION: "<version>"                              # the exact version of forge, e.g. 1.10.0
  script:
    - apt-get update -qq && apt-get install -y -qq git >/dev/null
    - npm install -g "@reliantlabs/forge@${FORGE_VERSION}"
    - forge release record --env prod --version "$CI_COMMIT_TAG" --workload api --image "$CI_REGISTRY_IMAGE/api@$API_DIGEST"
    - forge obs check prod --release "$CI_COMMIT_TAG" --wait
  rules:
    - if: $CI_COMMIT_TAG
```

The commit (`CI_COMMIT_SHA`) and the pipeline (`CI_PIPELINE_ID`,
`CI_PIPELINE_URL`) are detected.

### Buildkite

```yaml
steps:
  - label: ":rocket: deploy"
    key: deploy
    command: ./scripts/deploy.sh
  - label: ":memo: record"
    depends_on: deploy
    env:
      FORGE_VERSION: "<version>"      # the exact version of forge, e.g. 1.10.0
    command: |
      npm install -g "@reliantlabs/forge@$$FORGE_VERSION"   # the agent needs Node
      forge release record --env prod --version "$$BUILDKITE_TAG" \
        --workload api --image "$$(buildkite-agent meta-data get api-image)"
      forge obs check prod --release "$$BUILDKITE_TAG" --wait
```

Store the token as a pipeline secret named `FORGE_CONTROL_PLANE_TOKEN`. The
commit (`BUILDKITE_COMMIT`) and the build (`BUILDKITE_PIPELINE_SLUG`,
`BUILDKITE_BUILD_NUMBER`, `BUILDKITE_BUILD_URL`) are detected.

### Anything else

Run the two commands after the deploy. Pass `--commit` and `--url` when the CI
is not one of the three above; the `--url` then also identifies the run, so a
retry of the same run records once.

## Reading `obs check` in CI

Branch on its exit code, never on its text: **0** done; **1** the release
regressed — run the document's `suggested[]` commands and fix forward; **2** it
could not be proved good — report "not proven good", never "passed"; **8** not
enough data yet, or the control plane's query quota was spent
(`reason_code: quota_exhausted`) — check again later, after `retry_at` when the
document has one. Load `observability/check` for the document.

Make the judgement meaningful: set `service.version` in your telemetry to the
same value you pass as `--version` (the tag or the git SHA). Without it, the
verdict cannot tell the new release's traffic from the old.

## JSON

`--json` prints one object: `project`, `env`, `version`, `commit`, `workloads`
(name → ref@digest), `ledger` (`hosted` | `machine`), `location`,
`release_created`, `promoted`, `promotion_id`, `run_url`, `console_url`, and
`sboms`: one `{workload, digest, status, source, format, referrer, reason, notes}` per recorded
artifact (`status` `ok`, or `unavailable` with the `reason`). The release's
source SBOM (`--sbom-source`) is the entry whose `workload` is `""`.

## Next

- An SBOM per workload is recorded too (generated from each `--image`, or your own with `--sbom`; `--sbom-source`, `--no-sbom`); `vuln` has the flags and what reads them.
- Monitoring first, if it is not set up yet: `observability`.
- Hand the deploy to forge when you are ready: `deploy` (`forge env deploy`); the
  recorded history stays in the same ledger, and forge's own releases follow it.
