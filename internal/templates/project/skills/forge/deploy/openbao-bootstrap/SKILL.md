---
name: deploy/openbao-bootstrap
description: How forge.OpenBao gets the values it needs before it can serve a read — the seal key and the database password delivered from Google Secret Manager, and the `operator init` output escrowed back to it. Covers `Bundle.bootstrap_source`, `BootstrapSecret.generate`, the two Google service accounts and what each may do, the recovery escrow sink, the escrow warning, and the exact Google-side setup. Use when you declare a self-run OpenBao outside a local env, when a deploy stops at the escrow, or when you provision the Google side.
---

# OpenBao bootstrap and escrow

This is the bootstrap half. For the component, its client auth and the order to
adopt a live store in, load `deploy/openbao`.

A secret store cannot hold the values it needs to start. Three things must
exist before OpenBao can serve a read, and none can live inside it:

| | Value | Why it is outside |
|---|---|---|
| B1 | the static **seal key** | circular otherwise; it is also what makes the store's backups readable |
| B2 | the **Postgres password** (Postgres storage only) | storage dials it at boot |
| B4 | the **`operator init` output** (recovery keys, initial root token) | break-glass; must survive the loss of the namespace |

`Bundle.bootstrap_source` says where they live.

```python
bootstrap_source = forge.GCPSecretManager {project = "acme-prod"}   # deliver B1/B2, escrow B4
bootstrap_source = forge.OutOfBand {}                               # you provision them, and the render only checks them (the default)
```

## `forge.GCPSecretManager`

forge renders, in the store's namespace:

- a SecretStore (`<name>-bootstrap`) over Secret Manager, logging in with
  **Workload Identity** as the service account `<name>-bootstrap-reader`; no key
  is stored anywhere;
- one ExternalSecret per value: `<name>-unseal` (the seal key, read at **version
  1, forever**, so an extra version can never change what the store opens with)
  and, for Postgres, `<name>-storage` (the DSN, composed around the password with
  `urlquery`). Both are `creationPolicy: Orphan`, `deletionPolicy: Retain`: a
  Secret Manager outage, or a Flux prune of these objects, never removes the
  Secret a running store reads;
- a Role letting ESO mint a token for **that service account and no other**;
- the converge Job's escrow hook (below).

No prerequisite Secret is declared: the deploy preflight does not block on
`<name>-unseal` / `<name>-storage`, because the operator creates them.

### The two Google identities

Each is federated to ONE Kubernetes service account in the store's namespace and
holds one narrow role. They are different accounts on purpose.

| Google service account | Kubernetes service account | Role |
|---|---|---|
| `reader_gsa` (default `<name>-bootstrap-reader`) | `reader_service_account` (default `<name>-bootstrap-reader`) | `roles/secretmanager.secretAccessor` on **B1 and B2 only** |
| `escrow_gsa` (default `<name>-escrow-writer`) | `<name>-converge` (the converge Job's own) | `roles/secretmanager.secretVersionAdder` on **B4 only** |

`secretVersionAdder` is `secretmanager.versions.add` and nothing else: the Job
cannot read the escrow, list its versions or delete anything, even with a stolen
token. A bare account id gets `@<project>.iam.gserviceaccount.com`; a full email
is used as given.

```python
bootstrap_source = forge.GCPSecretManager {
    project = "acme-prod"
    reader_service_account = "openbao-bootstrap-reader"   # the default for a store named "openbao"
    reader_gsa = "openbao-bootstrap-reader"
    escrow_gsa = "openbao-escrow-writer"
    # cluster_project / cluster_location / cluster_name: read from a
    # `gke_<project>_<location>_<cluster>` kubectl context; set them for any other.
}
```

**The Google side is provisioned outside the Bundle**, never by a deploy: the
secret containers (with no version), the two accounts, their Workload Identity
bindings (`<namespace>/<ksa>`) and the IAM above. forge renders the Kubernetes
half and the annotations that name the Google accounts; the trust itself is
yours. The ESO policy `eso-store-pin` admits the store because the project is
in `admission.gcp_projects` (derived from the render).

### `BootstrapSecret.generate` — minted at deploy, once

```python
seal = forge.StaticSeal {key = forge.BootstrapSecret {
    name = "openbao-unseal-prod"
    generate = forge.GeneratedSecret {bytes = 32, encoding = "hex"}      # the default
}}
storage = forge.OpenBaoPostgres {password = forge.BootstrapSecret {
    name = "openbao-pg-password-prod"
    generate = forge.GeneratedSecret {kind = "password", length = 32}     # opt in
}}
```

`forge env deploy` creates a generated bootstrap value **if its container holds no
usable version**, with the deployer's own Application Default Credentials, before
ESO is asked to deliver it. It never overwrites, rotates or deletes:

- a container with a usable version is left alone, whatever it holds;
- a container with only a disabled or destroyed version is an **error**: forge
  will not mint over a value somebody took out of service;
- a container that does not exist is an **error**: the identity that reads it is
  granted on the container, so forge does not create one;
- Secret Manager has no check-and-set. Two deployers racing can both add. The one
  whose version is not 1 **disables the version it added**, so version 1 and
  "latest" stay one value. A deployer that holds `versions.add` but not
  `versions.disable` fails with the exact `gcloud secrets versions disable`
  command to run.

The recovery escrow refuses `generate`: it is written by the converge Job.
`--dry-run` reports what would be minted and writes nothing. No command prints a
value.

An external value (a password you chose) omits `generate` and is provided with
`forge secret import --env <env> --to-bootstrap <NAME> ...` (create-only).

### The recovery escrow

The converge Job runs the **escrow hook** after `operator init` and after the
in-cluster recovery Secret is written, and **before it converges anything**. (You
may delete that Secret later: see "Removing the recovery Secret" below.) If
the hook fails the run fails: a store whose recovery output is not escrowed
outside the cluster is not converged.

The identity holds `versions.add` only, so it cannot read the container to learn
whether it is empty. "Copy if empty" is decided in the cluster: a ledger
ConfigMap (`<name>-escrow-ledger`) records the UID of the recovery Secret that was
escrowed. The recovery Secret is created once and never rewritten, so its UID
names one `operator init` output.

| State | What the hook does |
|---|---|
| ledger holds this UID | nothing; no Google call |
| anything else (first run; an already-initialised store whose escrow is empty; a lost ledger) | add **one** version, then write the ledger |

A crash between the add and the ledger write adds a second, identical version on
the next run. That is the whole cost of the sink being unable to read.

`forge env deploy` of a store whose escrow refused tells you which role is
missing (`roles/secretmanager.secretVersionAdder` on that one secret) and the
next run carries on from the same initialised store: it copies the existing
recovery output rather than re-initialising.

The Job's NetworkPolicy gains egress to the GKE metadata server
(`169.254.169.252:988`, and `169.254.169.254:80` on older nodes) when a bootstrap
source is declared; without it a default-deny policy leaves the Job unable to
get a token.

### Rotating the seal key

`StaticSeal.previous` gives the store a second key it can decrypt with. A
rotation is three releases; wait for each rollout to finish before the next.

| Release | `seal.key` / `key_id` | `seal.previous` | What happens |
|---|---|---|---|
| 1 | old | **new** | every pod learns the new key; nothing is re-encrypted |
| 2 | **new** | old | the active node re-encrypts the root and recovery keys as it unseals (`upgrading stored keys` in its log) |
| 3 | new | removed | the store opens with the new key alone |

```kcl
# release 2
seal = forge.StaticSeal {
    key_id = "prod-2"
    key = forge.BootstrapSecret {name = "openbao-unseal-prod-2", generate = forge.GeneratedSecret {bytes = 32, encoding = "hex"}}
    previous = forge.StaticSealKey {key_id = "prod-1", key = forge.BootstrapSecret {name = "openbao-unseal-prod"}}
}
```

- The new key is a **second** BootstrapSecret with its own `key_id`. Before
  release 1, create its container and grant `reader_gsa` `secretAccessor` on it,
  as for the first.
- Take a backup first, and rehearse on a throwaway store.
- Roll back release 2 only to release 1, never past it: a pod without the new
  key cannot open a store already re-encrypted to it.
- With a managed bootstrap source, releases 1 and 2 read a separate
  `<name>-unseal-<pair-hash>` Secret (the same name across the swap). It holds
  `static-key` and `static-key-<key_id>` for both keys. Release 3 returns to
  `<name>-unseal` with the new key alone. ESO orphans the pair Secret when its
  ExternalSecret is pruned: do not delete it until release 3 has fully rolled
  out, no old pod template references it, and the rollback window to release 2
  has closed. Then delete the orphan Secret as a separate cleanup; the new
  pods do not reference it.
- Under `OutOfBand`, all releases read `<name>-unseal`; you provide all three
  entries while `previous` is declared. Before release 3, `static-key` must
  hold the new key. Retain **both** ID-addressed entries until release 3 has
  fully rolled out, including any restarting old containers, and the rollback
  window to release 2 has closed, then remove them in a separate cleanup.
- Keep the old key escrowed while a backup taken under it must stay readable.

### Removing the recovery Secret

Once the recovery output is kept outside the cluster (the escrow, or your own
copy under `OutOfBand`), `<name>-recovery` may be deleted. An initialised store
converges without it: the Job logs in as its own service account, and the
escrow step logs that the ledger records the copy (or warns that nothing does).

Two things to know before you delete it:

- It holds the initial root token too (in `init.json` as well as `root-token`).
  The converge Job revokes that token after first use; confirm it is revoked if
  the Secret may have been copied or exposed.
- It is one of the two signs that stop a wiped or mispointed store from being
  initialised afresh. The other is the `<name>-access-applied` ConfigMap, which
  stays: a store that reports itself uninitialised while either exists is
  refused. To really start over, delete both.

Recreating access to a store whose own login is broken needs the recovery keys
from your copy (`OPENBAO_BREAK_GLASS_TOKEN`, see the Job's refusal).

## A Postgres you run: verify its certificate

`OpenBaoPostgres {host = ...}` dials with `sslmode=require`: encrypted, not
authenticated. Name the CA that signed the server certificate, in a ConfigMap
or a Secret in the store's namespace (at `ca_key`, default `ca.crt`), and the
connection is `sslmode=verify-full`:

```python
storage = forge.OpenBaoPostgres {
    host = "openbao-pg-rw.db.svc"      # must be a SAN of the server certificate
    ca_configmap = "openbao-pg-ca"     # or ca_secret; only ca_key is mounted
    password = forge.BootstrapSecret {name = "openbao-pg-password-prod"}
}
```

forge mounts that one key, sets `PGSSLMODE` / `PGSSLROOTCERT`, and writes both
into the DSN it composes. A DSN you provide yourself (`OutOfBand`) should say
`sslmode=verify-full`; one that still says `require` checks the certificate
chain but not the host name. The pod that rolls out with the CA can read the
previous DSN if it starts before the operator rewrites it: restart the store
once after that deploy.

## `forge.OutOfBand` and the escrow warning

Under `OutOfBand` (the default), `<name>-unseal` and, for Postgres,
`<name>-storage` are **prerequisite Secrets** the deploy preflight blocks on, and
nothing escrows the recovery output. A real env (no `lifecycle`) in that state
keeps the seal key and recovery output inside the cluster they protect, and every
render says so (`openbao.warnings`; `forge lint --secrets` reports the same with a
file position). It is a **warning**, not a refusal: an escrow you run yourself is
legitimate. Silence it by declaring `GCPSecretManager`; a local or ephemeral env
never warns.

## Prod: what to set

For a hub on `gke_<project>_<location>_<cluster>` running OpenBao on Cloud SQL, the
whole declaration:

```python
openbao = forge.OpenBao {
    namespace = "control-plane-prod"
    storage = forge.OpenBaoPostgres {
        cloudsql_instance = "<project>:<region>:<instance>"
        gcp_service_account = "<openbao GSA email>"
        password = forge.BootstrapSecret {name = "openbao-pg-password-prod"}
    }
    seal = forge.StaticSeal {key_id = "prod-1", key = forge.BootstrapSecret {name = "openbao-unseal-prod"}}
    recovery = forge.OpenBaoRecovery {escrow = forge.BootstrapSecret {name = "openbao-recovery-prod"}}
}
bootstrap_source = forge.GCPSecretManager {
    project = "<project>"
    reader_service_account = "openbao-bootstrap-reader"
}
```

The Kubernetes service accounts the Google side must trust are therefore
`<openbao namespace>/openbao-bootstrap-reader` and
`<openbao namespace>/openbao-converge`. If the store is not named `openbao`, the
defaults follow the name; set the fields explicitly to keep an existing binding.

## Failure modes

| Symptom | Cause | Fix |
|---|---|---|
| `escrow hook failed ... Secret Manager refused` | `escrow_gsa` lacks `secretVersionAdder` on the escrow container | grant exactly that role on that one secret; rerun |
| `cannot get a Google access token ... metadata server` | the converge service account is not bound to `escrow_gsa`, or the node pool has no GKE metadata server | add the Workload Identity binding for `<ns>/<name>-converge` |
| `projects/.../secrets/... does not exist: create the container first` | the escrow container was never created | create it empty |
| `<name>-unseal` never appears | the reader is not bound, or `reader_gsa` lacks `secretAccessor` on the seal key | check the binding for `<ns>/<reader_service_account>` and the grant |
| `bootstrap secret ... disabled or destroyed` | the container's only version was taken out of service | enable it, or import a replacement |
| a deploy fails with `no Google Application Default Credentials` | the deployer cannot mint | `gcloud auth application-default login`, or provide the values with `forge secret import --to-bootstrap` and drop `generate` |
