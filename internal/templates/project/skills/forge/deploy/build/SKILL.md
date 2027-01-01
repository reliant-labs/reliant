---
name: deploy/build
description: Before and during the build of an env's artifacts — the pre-flight checks (lint, tests, validate-kcl, doctor), `forge env build <env> --push` and `forge build <env>` with their flags, the one project image and how `args` pick its subcommand, the hosted registry login, the boot config check before a push, Docker build contexts, and declared file `outputs` (a CLI archive, installer or desktop bundle recorded in the release with no image).
---

# Pre-flight and build

## Pre-flight checks

```
forge lint              # Go + proto + frontend linters; fixes formatting in place locally
forge lint --check      # report only: print the diffs, write nothing (what CI does, by itself)
task test               # full suite
forge ci validate-kcl   # every env renders to something applyable
forge doctor --signal deploy   # probes, resources, Secrets, migrations
```

Capacity: `deploy/hosted-capacity`.

## Build

```
forge build <env>                 # what <env> declares (host workloads need no image)
forge env build <env> --push          # and push each image to the reference its workload declares
forge registry login <env>        # hosted: nothing to pass; -u/--password-stdin for your own
forge registry ref <env>          # <image>@<digest> per image the last build pushed
forge build <env> --plan          # resolve + preflight the build set; build nothing
forge build --tag=<tag>           # override image tag (default: commit SHA)
forge build --debug               # with debug symbols for Delve
```

One project image carries every binary. Its ENTRYPOINT is the binary and
its CMD the default subcommand (`server`), so a workload's `args` select
what the pod runs, the same subcommand the host runtime runs.

What runs at once. A build runs in parallel unless you pass `--no-parallel` or
the memory budget serializes it. In parallel, the DockerBuilds run a few at a
time after the Go builds. All ShellBuilds wait for the Go, DockerBuild and
variant stages: arbitrary commands can read local artifacts even when they
push an `image` and declare no `outputs`. A ShellBuild still waits for each
image its `built_images` names. Each build's output while builds overlap is
prefixed `[build] <workload>: `.

## Profile-guided builds

An env opts in to building Go binaries with their committed `cmd/<bin>/default.pgo` on its Bundle, `pgo = forge.PGO {enabled = True}` (a scaffolded prod does). Opting in on prod also covers a release built for staging, since prod runs those bytes; dev, tests, lint and previews never use a profile. A deploy to an env that opts in warns when the release was built without one. `forge pgo pull --env prod` writes the file from production's CPU profiles and `forge env build` prints a `pgo:` line per binary; `pgo = forge.PGO {...}` on a `GoBuild` (or `DockerBuild.pgo`, keyed by binary) sets the source env and window, and `enabled` there overrides the env. Load `observability/profiles`.

A `ShellBuild` is opaque to forge, so it pulls a profile only for the binaries the build's `pgo` names, each a `forge.ShellPGO` keyed by its package path relative to `cwd`. That is how a deploy repo refreshes the profile of a binary it builds from a sibling checkout:

```
build = forge.ShellBuild {
    cwd = "../reliant"
    cmd = "./scripts/build-reliant-image.sh"
    pgo = {"./cmd/reliant" = forge.ShellPGO {from_env = "prod"}}
}
```

`forge pgo pull --env prod` then merges the CPU profiles of every workload this build serves into `../reliant/cmd/reliant/default.pgo`, which a command running `go build ./cmd/reliant` from `cwd` reads; commit it in that checkout. `out` names another path (relative to the project root, never past the directory holding it; required when the build has a `source`), and `namespace` reads profiles another `service.namespace` reported (default: this project's). forge never edits the command, so `enabled = False` only makes `pull` skip the binary. The named profiles are part of the build's `inputs` fingerprint, so a refreshed one rebuilds the image even when the globs (`**/*.go`) do not select it.

## Skip an unchanged ShellBuild with `inputs`

A `forge.ShellBuild` runs its `cmd` on every build, because forge cannot see
what a shell command reads. Declare it, and forge skips the command when
nothing it depends on moved:

```
build = forge.ShellBuild {
    cwd = "../api"
    cmd = "docker build -t ${_ref} . && docker push ${_ref}"
    inputs = ["go.mod", "go.sum", "**/*.go", "Dockerfile", "!**/*_test.go"]
}
```

Globs are relative to `cwd` (`../` reaches a sibling; `!` excludes). They
may reach only into the directory holding the project, where its sibling
checkouts live; a pattern or symlink that leads further is refused and the
build runs. It skips
only when the content fingerprint of the inputs, `cmd`, `env`, platform and
destination match the last SUCCESSFUL build in this env, and the registry
still serves that build's digest at the tag; deploy then pins that digest.
`--rebuild` (on `forge build`, `forge env build`, `forge env up`) forces a
run. An image-less build and an input glob that matches nothing always run.
Keep the command's outputs out of its inputs; forge warns when a build
rewrites its own inputs.

**Releases reuse the previous release's image.** `forge env build <env>
--release <v>` compares the same inputs, with `cmd`/`env` from a render
whose `image_tag` is a sentinel (so only the tag the KCL composed in is left
out; the cwd is keyed relative to the project), against the `inputs_digest` the image
recorded in the release the env runs now, then the project's newest release.
Equal, and the registry still serves that digest: forge points the new tag
at it and records `carried_from`, without running the command, so a build
that is not reproducible no longer rolls every workload pinned to it. The log
names the matched inputs and the reused digest, or why it ran (no inputs,
no earlier release, a release cut before forge recorded inputs, inputs
changed, digest gone). A command that bakes the tag into the image (a
version stamp) would carry the old stamp: give it no `inputs`. A
`DockerBuild` takes `inputs` too (project-root relative, or inside a GitSource
`context`): the Dockerfile's content and the whole declaration are keyed, the
tag is not (forge adds `-t`), so a build arg carrying the tag never reuses. A hosted
ledger keeps `inputs_digest` only once its control plane stores it; until
then hosted releases rebuild as before.

## Ship files, not only images: `outputs`

A CLI archive, an installer or a desktop bundle is not a container image, so
never invent an image name for one. Declare a `forge.BuildOnly` workload with
NO `image`, whose build lists the files it writes:

```
_cli = fw.Workload {
    name = "acme-cli"
    kind = "tool"
    runtime = forge.BuildOnly {}
    build = forge.ShellBuild {          # or forge.GoBuild {cmd = "./cmd/acme"}
        cmd = "./scripts/package.sh"
        outputs = [
            forge.BuildOutput {path = "dist/acme_linux_amd64.tar.gz", platform = "linux/amd64"}
            forge.BuildOutput {path = "dist/*.zip"}
        ]
    }
}
```

`path` is relative to the ShellBuild's `cwd` (else the project root), with
the `inputs` globs (`*`, `**`, a directory = every file beneath it); never
absolute or `..`. With no `image`, nothing is pushed or resolved for it.
After the build forge records every matched file in the release as a `file`
artifact keyed `<workload>/<path>`: sha256, size and the declared platform.
`forge env releases show <env> <v>` lists them under `files`, and a compare
reports a file only when its bytes change. A `--release` build refuses an
output that matched no file; a plain build warns. forge does not publish the
files (that stays the build's, or CI's, job), but the cut keeps a copy of each
by hash so a later deploy of the release (a rollback) gets the same bytes:
in the platform registry for a control-plane env, else in this machine's
ledger (`keep_copy = False` opts an output out; `deploy/external/rollback`). Any GoBuild,
DockerBuild or ShellBuild may declare outputs (an image build that also writes
an SBOM keeps its image); a RemoteBuild cannot.

### A mobile app, an edge bundle: give the file its own identity

A file's release version is its path unless the output says otherwise. An
`.ipa`, an `.aab` or a function bundle is asked for by a build number or a
store URL, which no hash carries, so declare the commands that print them:

```
build = forge.ShellBuild {
    cwd = "ios"
    cmd = "bundle exec fastlane build"
    outputs = [forge.BuildOutput {
        path = "build/Acme.ipa"
        version_cmd = ["agvtool", "what-version", "-terse"]   # -> the file's version
        uri_cmd = ["./scripts/testflight-url.sh"]             # -> the file's URI
        sbom_from = "build/sbom.cdx.json"                     # the SBOM the build wrote
    }]
}
```

Both commands are argv (no shell; use `["sh", "-c", "…"]` for one), run once
per matched file in the build's working directory, and only when a release is
cut (`--release`, also with `--no-build`), never on a plain build. They see
`FORGE_RELEASE`, `FORGE_ENV`, `FORGE_WORKLOAD`, `FORGE_OUTPUT_PATH`,
`FORGE_OUTPUT_FILE` and `FORGE_OUTPUT_INTEGRITY`. Each must exit 0 and print
one non-empty line, or the cut is refused naming the workload and the command.
The version and URI are part of the release's identity: re-cutting the same
release must print the same values, or it is a conflict.

`sbom_from` (relative to the same directory) is recorded as the file's SBOM,
source `ci-provided`, in place of syft's description of the file; it is
recorded even under `provenance_sbom = forge.Control {mode = "off"}`, which
turns off only what forge generates. An unreadable `sbom_from` records the
SBOM unavailable with the reason and warns; it does not fail the cut. Without
`sbom_from`, forge describes the file where the build wrote it.

A mobile app's DEBUG files (dSYMs, the R8 mapping, unstripped NDK libraries,
a source map) are outputs too, with a `kind` (`dsym`, `mapping`, `elf`,
`sourcemap`) and the `client_app` (a `forge.ClientApp` the env declares)
whose build they are; name the same `client_app` on the shipped output:

```
outputs = [
    forge.BuildOutput {path = "build/Acme.ipa", client_app = "acme-ios", version_cmd = ["agvtool", "what-version", "-terse"]}
    forge.BuildOutput {path = "build/Acme.xcarchive/dSYMs", kind = "dsym", client_app = "acme-ios"}
]
```

The cut files them, never records them as release artifacts, under the build
the debug output's own `version_cmd` prints, else the shipped output's version
(`forge obs client-symbols upload` files them the same way). A debug output
that cannot be filed (no file, not its kind, no build, the registry refused
it) refuses the cut.

## The hosted registry takes your control-plane credential

A hosted env's images go to the PLATFORM registry with your control-plane
`rlat_` — no registry password; `--push` / `forge env deploy` log in themselves.
A bare `image = "api"` resolves under `<registry_host>/<org>/<project>/`.
Credential sources, CI, denied pushes: load `deploy/hosted-registry`.

A non-hosted env declares no registry: each workload — and each hosted
frontend, via `forge.Frontend.image` — names its own.

Every image is built with `docker build`, so building one needs a running Docker daemon.

## The config check runs before the push

`--push` / `--release` (so `forge env deploy`) boot each workload of the
project image with its rendered env under `FORGE_CONFIG_CHECK=1`; a config
error refuses the push. Cross-field rules go in the config message's CEL, not
a constructor. Load `deploy/config-check`.

## Docker build contexts

A `forge.DockerBuild` sends the PROJECT ROOT unless it sets `context`; a
`COPY` that fails with `failed to compute cache key` usually needs it. Files
outside the tree: named `docker.build_contexts`. Load `deploy/build-contexts`.
