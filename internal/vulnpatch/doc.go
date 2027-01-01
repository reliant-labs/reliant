// Package vulnpatch is the deterministic half of `forge vuln patch`: it bumps
// a vulnerable dependency to the lowest version that fixes it, with the
// ecosystem's own tool, verifies the result, and says per finding what
// happened.
//
// # The four steps
//
//  1. Resolve each finding to the manifests in the tree it comes from
//     ([Plan]). A Go module goes to every go.mod (go.work aware) that
//     requires it; an npm package to every package-lock.json,
//     pnpm-lock.yaml or yarn.lock that pins it at the version the finding
//     names, and only one package manager's; a PyPI package likewise to
//     every requirements file, poetry.lock or uv.lock that pins it at that
//     version, and only one tool's; an OS package (deb, apk, rpm) to the one
//     Dockerfile whose final stage could have built the image for the
//     scanned platform, with no build argument in the image of any FROM on
//     its way to the base (ospkg.go); the Go standard library to every
//     go.mod's toolchain directive and golang builder image (gostdlib.go); a
//     GitHub Action to every workflow or action.yml whose `uses:` names it at
//     the version the finding names (actions.go); a Swift package to every
//     Package.resolved that pins it at that version (swift.go); an npm
//     package a deno.lock pins to the deno.json beside it that imports it
//     (deno.go). A
//     finding is bumped everywhere it is needed or nowhere: one the tree
//     cannot be tied to (no exact copy, manifests of several package
//     managers, a package.json or requirements file forge could not write
//     back faithfully, a Dockerfile or builder image it cannot move) is
//     skipped, with the reason, for the agent.
//  2. Choose the target ([ChooseTarget]): the lowest fixed version at or
//     above the installed one, in the installed major unless AllowMajor. A
//     major-only fix is skipped as "needs a major bump".
//  3. Apply it ([Apply]) with the ecosystem's own tool, so lockfiles stay
//     consistent: `go get mod@vX && go mod tidy`; `npm install pkg@X` or an
//     npm `overrides` entry; `pnpm update` or `pnpm.overrides`; `yarn up`
//     (`yarn upgrade` on yarn 1) or `resolutions`; a requirements pin
//     rewritten, or its pip-compile (or `uv pip compile`) command rerun with
//     --upgrade-package; `poetry update` or `poetry add pkg@^X`; `uv lock
//     --upgrade-package pkg==X` (Python versions are PEP 440, not semver);
//     `go mod edit -toolchain=`; a Dockerfile's FROM is rewritten in place,
//     to a tag and digest read from the image's registry ([Registry]); a
//     GitHub Action's `uses:` ref is rewritten in place and nothing else of
//     the file is, to the fixed release's tag, or for a commit SHA with a
//     `# vX.Y.Z` comment to that tag's commit, read with `git ls-remote`
//     ([ActionTags]). The style of the original is kept: pinning a tag to a
//     SHA is a policy, not a fix. A floating tag (v35) reads as 35.0.0, so a
//     fix in 35.x is taken and one in 46.x is a major bump; the floating tag
//     becomes the exact fixed tag (v35.3.1), because the major tag may not
//     have been moved to the fix. A Swift package's pin is moved by `swift
//     package update <pkg>` beside a Package.swift (a requirement that does
//     not admit the fix fails the bump, as does an unauthorized major), and
//     for an Xcode project's Package.resolved rewritten in place to the fixed
//     version and the commit of its tag ([SwiftTags]), only after validating
//     the owning project's requirement with plutil. A Deno project's direct
//     npm import is moved by `deno add npm:<pkg>@<fix>`, keeping its range
//     operator; a transitive one is skipped, since Deno honours no override.
//  4. Verify ([Verify]): run the project's gate, then rescan each changed
//     manifest's directory, and rebuild each changed Dockerfile and rescan
//     its image; a targeted finding that the rescan of one of its own
//     directories, or of one of its own rebuilt images, still reports, on
//     the same package, is still_present.
//
// Every command runs through a [vulnscan.Runner], so the tests drive the
// whole flow against fixture trees with a fake go, npm, pnpm, yarn,
// pip-compile, poetry, uv, swift, deno, plutil, docker, git and gh, and the registry and tag reads. The result is a [Document] (schema
// forge.dev/vuln-patch/v1), which the `vuln-patch` Reliant workflow reads to
// decide whether an agent takes over.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: every outbound effect (go, npm, pnpm, yarn, pip-compile, poetry, uv, swift, deno, plutil, docker, git, gh, the verify command) goes through the injectable vulnscan.Runner field the tests fake, and every registry read through the Registry option and every GitHub tag read through the Actions option and every Swift tag read through the Swift option; a contract.go Service would be one implementation with no substitution point
//forge:exclude-contract: a CLI-driven dependency patcher, not an injected application component
package vulnpatch
