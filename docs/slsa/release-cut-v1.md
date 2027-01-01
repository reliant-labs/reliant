# SLSA build type: forge env build --release, v1

`buildType`: `https://github.com/reliant-labs/forge/blob/main/docs/slsa/release-cut-v1.md`

This is the SLSA v1 provenance (`predicateType: https://slsa.dev/provenance/v1`)
`forge env build <env> --release vX` attests beside each image it signs, when an env with no
control plane declares `delivery_policy.signing` with a `customer` key or
`keyless` Sigstore (`forge skill load deploy/delivery-policy/signing`). It is
written with `cosign attest --type slsaprovenance1`, so it is stored as cosign's
`sha256-<hex>.att` tag beside the image, and the statement's `subject` is the
image digest.

Every value comes from what the release already records (its provenance, its
run, and the artifact's `built_from` and `inputs_digest`). A field forge does
not know is left out, never guessed. The release's own record of the
attestation is `artifacts.<name>.signature.provenance`, the sha256 of the
predicate.

## `buildDefinition`

| Field                                 | Value                                                                                                                        |
| ------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `buildType`                           | this document's URL                                                                                                          |
| `externalParameters.project`          | the forge project (`forge.yaml` `name`)                                                                                      |
| `externalParameters.env`              | the env the release was cut for                                                                                              |
| `externalParameters.release`          | the release version                                                                                                          |
| `externalParameters.source`           | the checkout the release was cut from: `{"uri": "git+https://<repo>", "digest": {"gitCommit": "<sha>"}}`; absent outside git |
| `internalParameters.dirty`            | the checkout had uncommitted changes (a claim of the building machine)                                                       |
| `internalParameters.tree`             | the git tree hash of what was built, dirty changes included                                                                  |
| `internalParameters.built_from_dirty` | the image's own build checkout (a ShellBuild's) had uncommitted changes                                                      |
| `internalParameters.inputs_digest`    | the content address of the build's declared `inputs`                                                                         |
| `internalParameters.ci`               | `{"provider", "subject"}`: the CI identity forge read from its environment, a claim it does not verify                       |
| `resolvedDependencies`                | the source commit, and the image's own build checkout when that is another commit                                            |

## `runDetails`

| Field                   | Value                                                                                                                                             |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| `builder.id`            | `https://github.com/reliant-labs/forge`: forge cut it. The platform it ran on is `internalParameters.ci`, when known; forge does not vouch for it |
| `builder.version.forge` | the forge release that cut it                                                                                                                     |
| `metadata.invocationId` | the run id (`--run-id`, or the CI's, e.g. `github:acme/api/12345/1`)                                                                              |
| `metadata.startedOn`    | the release's cut time                                                                                                                            |
| `byproducts`            | `[{"name": "run", "uri": "<the run's URL>"}]`, when known                                                                                         |

## Verifying it

```bash
cosign verify-attestation --type slsaprovenance1 --key <key_ref> --insecure-ignore-tlog=true <image>@<digest>     # customer key
cosign verify-attestation --type slsaprovenance1 \
  --certificate-identity-regexp '^(?:<oidc_subject>)$' --certificate-oidc-issuer <oidc_issuer> <image>@<digest>   # keyless
```

forge runs the same verification at a promote of an env with no control plane,
for every image whose cut attested provenance, after the image signature
(`signature_missing`, `signature_invalid`). It then checks the statement against
the release being promoted: `runDetails.builder.id` is forge, `buildType` is this
document, and `externalParameters.release`, `.project` and `.source`'s
`gitCommit` are the release's version, project and commit. A statement that
verifies but names anything else is refused `provenance_invalid`; none that
verifies is `provenance_missing`.
