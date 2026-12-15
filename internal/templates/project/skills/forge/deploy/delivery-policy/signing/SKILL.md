---
name: deploy/delivery-policy/signing
description: delivery_policy.signing in depth — the key models (org_kms, customer, keyless) and where each works; forge signing and attesting (SLSA provenance) the images a release cut pushes with your own KMS key or keyless Sigstore on an env with no control plane, and verifying them and their provenance at promote (`signature_missing`, `signature_invalid`, `provenance_missing`, `provenance_invalid`); KMS credentials, OIDC tokens in CI, what is recorded on the release, public Rekor, failure semantics under audit and enforce; and what a control plane's bundle signature proves.
---

# Signing

`delivery_policy.signing` says whose signature an env's releases carry. Its
key model decides who signs, and what:

```kcl
signing = forge.Signing {}                                    # org_kms: the control plane signs bundles
signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"}
signing = forge.Signing {mode = "enforce", key = "keyless",
    oidc_issuer = "https://token.actions.githubusercontent.com",
    oidc_subject = "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main"}
```

| `key` | env WITH a control plane | env with NO control plane |
|---|---|---|
| `org_kms` (default) | the platform signs every recorded bundle and verifies it (below) | nothing holds the key: `enforce` is refused at render; `audit` records "unverifiable" |
| `customer` | recorded; neither forge nor the control plane signs or verifies with it yet | **forge signs and attests the images the cut pushed, and verifies them at promote** |
| `keyless` | recorded; not used yet | **as `customer`**, with a Sigstore certificate for an OIDC identity |

## Images, on an env with no control plane

With `key = "customer"` or `"keyless"` and `mode` `audit` or `enforce`, every
release cut (`forge env build <env> --release <v>`, and the cut `forge env deploy`
makes) does this for each image **this project pushed**, by digest:

1. `cosign sign` it, with the pinned cosign (v2.6.6, fetched sha256-verified on
   first use; `forge tools install cosign` ahead of time);
2. `cosign attest` a SLSA v1 provenance predicate beside it (`--type
   slsaprovenance1`): the source repo, commit, tree and dirty flag, the checkout
   and declared inputs the image's own build used, the forge version, and the CI
   run. Its `buildType` is forge's `docs/slsa/release-cut-v1.md`;
3. `cosign verify` the signature under the env's own policy, so a cut never
   records a signature its promote would refuse;
4. record what it did on the artifact, as evidence beside its SBOM (never its
   identity: a re-cut of the same digests is the same release):

```json
"signature": {"status": "signed", "key": "keyless",
  "issuer": "https://token.actions.githubusercontent.com",
  "identity": "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main",
  "signatures": ["ghcr.io/acme/api:sha256-<hex>.sig"], "attestations": ["ghcr.io/acme/api:sha256-<hex>.att"],
  "provenance": "sha256:<digest of the predicate>", "signer": "cosign@v2.6.6"}
```

"Pushed by this project" is the SBOM referrer's rule: an image this cut's build
recorded, or the declared image of a workload the env builds. A third-party image
the env pins (postgres, a vendor image) is not signed, and not required to be.

**Credentials.** forge never holds a key or a token for cosign:

- **`customer`**: cosign signs with `key_ref` through this machine's credentials
  for that KMS (`gcpkms://`: gcloud application-default credentials; `awskms://`:
  `AWS_*`; `azurekms://`: `AZURE_*`; `hashivault://`: `VAULT_ADDR` and
  `VAULT_TOKEN`), and verifies with the same reference's public key. It pushes the
  signature beside the image with the docker credentials the image was pushed with.
- **`keyless`**: an OIDC identity token, from `SIGSTORE_ID_TOKEN`, or minted in
  GitHub Actions for a job with `permissions: id-token: write`. With neither, the
  cut says so; it never opens a browser. `oidc_subject` is a regular expression
  matched against the **whole** certificate identity (forge anchors it). For
  GitHub Actions that identity is the workflow:
  `https://github.com/<org>/<repo>/.github/workflows/<file>@<ref>`.

**Privacy.** A `customer` signature is **not** uploaded to the public Rekor log,
and is verified with the key alone: your digests and repository names stay
private. **Keyless cannot work without public Rekor**: it records your image
digests, repository names and signer identities. Choose it knowing that.

### `audit` and `enforce`

| | the cut | the promote |
|---|---|---|
| `audit` | an image it cannot sign is recorded `"status": "unsigned"` with the reason; one warning; the release is cut | each image is verified; a failure is recorded on the promotion's `signing` gate (`AUDIT (would refuse)`) and printed; admitted |
| `enforce` | an image it cannot sign **refuses the cut**: the release is not recorded | refused `signature_missing` (exit 4: an image carries no signature), `signature_invalid` (exit 1: its signatures are not the env's key's or identity's), `provenance_missing` (exit 4: signed, but no SLSA provenance the env's signer attested) or `provenance_invalid` (exit 1: the provenance names another release, project, source commit or builder); a verification that could not run (registry or Sigstore unreachable) exits 2: could not determine is never a pass |

The promote verifies in the **registry**, never from the record, before forge's
promotion write and before `vuln_gate` and the approval hook (which sees the
verdict among the gates it is sent). It records a `signing` gate: the key, the
identities that signed, and which images verified. `--plan` runs it too (it
only reads). There is no override flag: `audit` is the opt-out. A signature your
own CI made beside the image (the scaffolded `build-images.yml` signs keyless)
counts when it is the identity the policy names.

**Provenance.** Where the cut attested SLSA provenance beside the signature (the
release records `attestations` on the artifact), the promote verifies it too
(`cosign verify-attestation --type slsaprovenance1`, same key or identity) and
checks the statement describes THIS release: builder forge, build type
`release-cut-v1`, the version, the project and the source commit the release
records. A signature proves who signed a digest; the provenance ties the digest
to the release, so an image re-tagged into another release is refused. An image
only your own CI signed has no forge provenance: its signature counts, and the
`signing` gate names it under `provenance_not_attested`.

`enforce` refuses a rollback to a release cut before signing was on. Turn it on
with `audit`, read the verdicts, then enforce.

**Not yet:** a self-hosted env's bundles are not signed (`flux_verify = enforce`
is refused there); `trusted_builder` does not read the provenance; a composition (snapshot)
cut does not sign its images; and an env with a control plane does not use
`customer` or `keyless`.

## Bundles, on an env with a control plane (`org_kms`)

`key = "org_kms"`: a per-org key the control plane holds: an OpenBao transit
key (`delivery-org-<org>`, ECDSA P-256), created on the org's first recorded
bundle. Only the platform's delivery signer can use it, and only to sign;
nothing ever exports it. Rotation adds a key version, and every version's public
key stays in the verify set, so older signatures keep verifying. The control
plane and the OpenBao operators are in your trust base.

**What a bundle signature proves:** the platform signs a bundle's digest after
RecordBundle admitted it into your ledger, so with `flux_verify = enforce` the
hub applies only what the control plane recorded for your org, even if a hub
object, a registry tag or a ledger row is written by something else. It does
**not** prove where the bundle was built (a stolen `deploy:write` token can still
record one); that is `trusted_builder`.

The signature is cosign's: the `sha256-<hex>.sig` tag beside the bundle in the
platform registry, verified offline against the org's public keys. Flux's
key-based check does not bind the signed payload to the digest it is attached to,
so the platform also verifies that binding itself (the publisher, and Promote in
enforce). A bundle pushed to a registry other than the platform's is not signed.
