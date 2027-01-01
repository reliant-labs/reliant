---
name: deploy/delivery-policy/signing
description: delivery_policy.signing in depth — the key models (org_kms, customer, keyless) and where each works; forge signing and attesting (SLSA provenance) the images a release cut pushes with your own KMS key or keyless Sigstore, and verifying them and their provenance at promote — by forge without a control plane, and, with one, by a control plane that advertises enforces-image-signing once the env opts in with control_plane_verifies (`signature_missing`, `signature_invalid`, `provenance_missing`, `provenance_invalid`, `signature_unverified`); declaring a customer key's public_key; how a control plane's verifier reads private images (the platform registry, Google Artifact Registry, registry_credentials for any other, anonymous); the deprecated control-plane declaration without the opt-in; KMS credentials, OIDC tokens in CI, what is recorded on the release, public Rekor, failure semantics under audit and enforce; and what a control plane's bundle signature proves.
---

# Signing

`delivery_policy.signing` says whose signature an env's releases carry. Its
key model decides who signs, and what.

**On Reliant Cloud today** bundle signing with the org's key, and `flux_verify`,
are enforced. Image verification for a `customer` or `keyless` key is **not**: it
does not advertise `enforces-image-signing`, nor
`reads-verifier-registry-credentials`.

```kcl
signing = forge.Signing {}                                    # org_kms: the control plane signs bundles
signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"}
signing = forge.Signing {mode = "enforce", key = "keyless",
    oidc_issuer = "https://token.actions.githubusercontent.com",
    oidc_subject = "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main"}
# With a control plane, opt in to its verification (a customer key also declares public_key):
signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k",
    public_key = "-----BEGIN PUBLIC KEY-----\nMFkw…\n-----END PUBLIC KEY-----\n", control_plane_verifies = True}
```

| `key` | env WITH a control plane | env with NO control plane |
|---|---|---|
| `org_kms` (default) | the platform signs every recorded bundle and verifies it (below) | nothing holds the key: `enforce` is refused at render; `audit` records "unverifiable" |
| `customer` | with `control_plane_verifies = True`: **forge signs and attests the images the cut pushed; the control plane verifies them at its promote** (below). Without it: recorded only, nothing signs or verifies (deprecated) | **forge signs and attests the images the cut pushed, and verifies them at promote** |
| `keyless` | **as `customer`**, with a Sigstore certificate for an OIDC identity | **as `customer`**, with a Sigstore certificate for an OIDC identity |

## Images, at the cut

With `key = "customer"` or `"keyless"` and `mode` `audit` or `enforce` (and,
on an env with a control plane, `control_plane_verifies = True`), every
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
  `VAULT_TOKEN`), and verifies with the same reference's public key — or, when
  the env declares `public_key` (the PEM `cosign public-key --key <key_ref>`
  prints), with that, so a promote needs no KMS access. It pushes the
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

**Bundles, self-hosted:** an `applier = "flux"` env that declares `flux_verify`
has each bundle signed with the same key by the deploy that publishes it, and
with `flux_verify = enforce` its Flux verifies it (`deploy/flux/self-hosted`).
An env that `forge env deploy` applies directly has no bundle source to verify.

**Not yet:** `trusted_builder` does not read the provenance; and a composition
(snapshot) cut does not sign its images.

## Images, on an env with a control plane

`control_plane_verifies = True` opts the env in. The cut then signs and attests
exactly as above, and records it on the release it sends. The **control plane**
judges the promotion, in its promotion transaction, so no client and no skipped
flag can bypass it. forge does not verify such an env's images itself.
Reliant Cloud does not do this yet (`enforces-image-signing` is not advertised):
this section describes a control plane that does.

**Without the opt-in** (the form declared before it existed), a `customer` or
`keyless` control on a control-plane env is recorded in the shape and nothing
else: the cut signs nothing, no `public_key` is required, and forge declares it
to every control plane as before, whatever its mode. That form is
**deprecated**: `forge env render` and the cut print a warning that names the
opt-in (and, for a customer key with none, `public_key`). Set
`control_plane_verifies = True` to have the images signed and verified.

- **Off the promotion path.** The control plane's verifier runs the same
  verification (forge's own, with a pinned cosign) against the registry
  for each release the env's project records, and again when the env's signing
  policy changes, and stores a verdict per image digest and policy. The
  promote reads the verdict; nothing reaches the network inside the
  transaction.
- **Which images.** Every image under the org's platform registry namespace,
  and every image the release records a signature on (the cut records one for
  each image it pushed, signed or not). A third-party image the env pins is
  not judged.
- **Private images.** The verifier (which runs only for an env that opts in
  with `control_plane_verifies = True`) reads an image's signatures in one of
  four ways, chosen by the image's registry:
  - **The platform registry**: with your org's **own verifier credential**,
    never your workloads' pull secret: `platform:image-signature-verifier` in
    the org's tokens, read-only (`deploy:read`, which the registry turns into
    pull on your org's repositories and never push). It is minted on first
    need, rotated weekly, expires after 14 days, revoked when the org is
    deleted, and every mint, use and revocation is in the org's audit log.
    Revoking it yourself is safe: the next verification mints a replacement.
  - **Google Artifact Registry** (`<location>-docker.pkg.dev`, `gcr.io`):
    grant **your org's own** Google principal read on **your** repository.
    The control plane reads your images as that principal and no other org's
    (Workload Identity Federation: the control plane is the OIDC issuer, and
    the principal's subject is `org-<your org id>`). On Reliant Cloud it is

    ```
    principal://iam.googleapis.com/projects/365497043421/locations/global/workloadIdentityPools/image-signature-verifier/subject/org-<your org id>
    ```

    (a self-run control plane's operator publishes its own pool); a refused
    verdict also names your principal and the exact command for the
    repository:

    ```bash
    gcloud artifacts repositories add-iam-policy-binding <repository> \
      --location <location> --project <your-project> \
      --member principal://iam.googleapis.com/projects/365497043421/locations/global/workloadIdentityPools/image-signature-verifier/subject/org-<your org id> \
      --role roles/artifactregistry.reader
    ```

    The principal is your org's alone: another org cannot have the verifier
    read what you granted, and it reads nothing you have not granted.
  - **Any other private registry** (GitHub Container Registry, Docker Hub, your
    own): declare a `registry_credentials` entry for its host, naming an env
    secret that holds a **read-only** token, and set the secret's value:

    ```kcl
    signing = forge.Signing {
        mode = "enforce", key = "keyless"
        oidc_issuer = "https://token.actions.githubusercontent.com"
        oidc_subject = "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main"
        control_plane_verifies = True
        registry_credentials = [
            forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}
        ]
    }
    ```

    ```bash
    printf '%s' "$TOKEN" | forge env secret set --env prod GHCR_VERIFY_TOKEN
    ```

    `registry` is the host as the image reference names it, with an optional
    `:port` (no `https://`, no path); one entry per host. The verifier logs in
    with it only to pull the image's manifest and its `.sig` and `.att` tags,
    and only the verifier reads the secret's value. Still, give it the least
    a pull needs: on GitHub, a fine-grained or classic token with
    `read:packages` only, never one that can push. A secret with no value
    is "could not verify", naming the secret and the `forge env secret set`
    command: `signature_unverified` under `enforce`.
  - **Anonymous read**: with none of the above, the registry is read
    anonymously. Grant an anonymous read of the image's signature and
    attestation tags (`<repo>:sha256-<hex>.sig` and `.att`), or use one of the
    three above. Until then the verdict is "could not verify", naming the
    registry's refusal: `signature_unverified` under `enforce`.

  forge declares `registry_credentials` only to a control plane that
  advertises `reads-verifier-registry-credentials`; to one that does not,
  `forge env deploy` refuses, naming the capability: remove
  `registry_credentials` and make the signatures readable another way until
  the control plane is upgraded. The control plane side ships with its
  `anystack3/verifier-gar` and `anystack3/verifier-gar-per-org` (Artifact
  Registry, per-org principals) and `anystack3/verifier-external-registries`
  (`registry_credentials`) changes.
  On an env with **no** control plane, `registry_credentials` is accepted and
  ignored: forge's own promote reads the registry with this machine's docker
  credentials (`docker login`).
- **Provenance is required.** Unlike forge's own promote, which accepts an
  image signed only by your CI, the control plane requires the SLSA provenance
  the cut attests, naming this release's version, project and commit, built by
  forge: the release's record is a client's claim, so it is never what decides
  whether provenance is checked.
- **`customer` keys verify with `public_key`.** The control plane holds no KMS
  credentials. Declare the key's public half, the PEM `cosign public-key --key
  <key_ref>` prints; `control_plane_verifies` with a customer key and no
  `public_key` is refused at render, in either mode.
- **Refusals** under `enforce`: as above, plus `signature_unverified` (exit 4)
  when the control plane has no verdict yet (a release cut a moment ago) or
  could not reach the registry or Sigstore: retry. `audit` records a `signing`
  gate and admits.
- **Capability.** forge declares an `enforce` control that opts in only to a
  control plane that advertises `enforces-image-signing` (and decodes the
  opt-in); to one that does not, `forge env deploy` refuses with what to do (use
  `audit` until it is upgraded). An `audit` opt-in is declared anywhere (a
  control plane that cannot read the opt-in is sent the control without it);
  the cut signs either way, so the releases you cut now verify once the control
  plane judges them.
- **Render refusals.** `control_plane_verifies` on an env with no control
  plane (forge itself signs and verifies there), or with `key = "org_kms"`.
- **Keyless trust root.** The control plane verifies Fulcio certificates and
  Rekor inclusion against Sigstore's TUF root, which its operators keep
  current. A root it cannot refresh is "could not verify": refused under
  `enforce`, never passed.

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
record one); that is `trusted_builder` (recorded only, not enforced yet).

The signature is cosign's: the `sha256-<hex>.sig` tag beside the bundle in the
platform registry, verified offline against the org's public keys. Flux's
key-based check does not bind the signed payload to the digest it is attached to,
so the platform also verifies that binding itself (the publisher, and Promote in
enforce). A bundle pushed to a registry other than the platform's is not signed.
