# Published workflow catalog (#1829 stage 3a, Engine slice 1)

Design: [reliant-engine.md](reliant-engine.md) §3.6 (D6) and §8.2. This page
records what was built and the choices the design left open.

## Shape

- Tables (`db/migrations/*_published_workflow_catalog.up.sql`):
  `published_workflows` (one row per org and name, with the newest version
  number), `published_workflow_versions` (immutable bundles), and
  `published_workflow_labels` (promote labels, one version each).
- `internal/workflowcatalog`: the publish gate (`Prepare`), refs
  (`ParseRef`), and the service (`Publish`, `Validate`, `List`, `Get`,
  `Deprecate`, `Promote`, `Resolve`). `Resolver` is the seam an engine
  `StartRun` calls.
- `reliant.engine.v1.EngineWorkflowService` (`proto/reliant/engine/v1/workflow.proto`,
  `internal/handlers/engine_workflow`) and `reliant workflow publish <dir>`.

## How a run uses a version

`Resolve` returns a catalog pin, `published:<version id>`
(`db.PublishedCatalogPin`). A run starts with `launch.Spec.CatalogPin` set to
it and `Spec.Workflow` set to `Resolved.RootRef`. Every reader of a pin goes
through `GetPinnedProjectCatalog` (`internal/workflow/catalogpin`, which
caches it; `*db.Repo` served it when this was written), which reads a published pin from
the version row instead of `workflow_catalog_snapshots`. So launch admission,
the runtime's loads (root, children, presets, loop bodies, restarts from a
checkpoint) and the run's recorded source all read that version's bundle. No
machine's synced files and no snapshot are involved. The root load records
`workflows.workflow_source_json` with kind `published`
(`db.RunSourcePublished`), the org, the name, the version, the version id and
the bundle hash.

A published pin differs from a snapshot pin in three places:

- **No account workflows or presets.** The bundle is closed. A ref resolves
  to the bundle or a builtin, never the owner's own workflow, and a preset
  resolves to the bundle's or a builtin, never the owner's (launch's
  `loadPresetFromDB`).
- **A late wake keeps it.** A fresh run for a late message normally pins
  anew; a published run keeps its version (`lateWakeSuccessorInput`).
- **CLI and manual starts keep it.** `pinAttendedDefinition` does not repin
  a launch that already carries a published pin.

Versions are never pruned, so a pinned run can always reload its version.

## The publish gate

Every publish and `ValidateWorkflow` runs, in order:

1. Limits: up to 64 workflow and 64 preset files, 256 KiB per file, 2 MiB
   per bundle, 500 names per org, 1000 versions per name, 20 labels per name.
2. Indexing by `definitionindex.Read`, the rule a project checkout is
   indexed by. A workflow file sits directly in the workflows directory.
   Anything the index does not read as a workflow (a scenario, a nested
   file) is refused, not dropped silently.
3. A strict parse of every workflow (unknown keys are errors) and every
   preset.
4. The untrusted-definition rules (§8.2): at most 200 nodes per definition,
   inline bodies counted; no `hosted_use`; no `uses: reliant/...` server
   action; no static sub-workflow tree deeper than 8; and no cycle.
5. `launch.ResolveValidatedRunWorkflowOn`, the gate automation enable uses,
   against the bundle alone.
6. `runtime.MachineRequirements`. It is recorded, not refused, so BYOC runs
   stay possible. Engine's `StartRun` with `no_machine` should refuse a
   version that lists any requirements.

## Decisions the design left open

- **A bare name resolves to the newest version that is not deprecated.** The
  3-minute DX says "newest published version", while §3.6 says "newest
  promoted". A team that gates its rollout runs `name@prod`.
- **Re-publishing identical content** to the newest version returns that
  version (`created: false`) and still moves `promote` labels.
- **Immutability.** `version` on publish is optimistic concurrency: it must
  be the next version, or an existing one with the identical bundle hash. An
  existing one with another hash is refused with `ALREADY_EXISTS`
  (`workflow_version_exists`).
- **Idempotency.** An idempotency key is unique per org for 24 hours across
  every name. A retry with the same name and bundle returns the original
  version and changes nothing, labels included. Another bundle under the
  same key is refused with `ALREADY_EXISTS` (`idempotency_key_reused`).
  Publishes are serialized per org by a transaction-scoped advisory lock, so
  the key and the org count limit hold under concurrency.
- **Deprecation** removes a version from bare-name resolution and from
  promotion. Explicit refs (`@v3`), labels already pointing at it, and runs
  pinned to it keep working.
- **Org scope.** Every method acts in the org that `orgs.Resolver.ActingOrg`
  returns: an app key's own org, or a person's named or default org. Another
  org's names, versions and labels are `NOT_FOUND`.

## Access

Every rpc goes through the per-org Engine gate (`featuregate.Engine`, as
EngineRunService does), so it is refused with `engine_not_enabled` for an org
without Engine. Its requests are validated with buf.validate. App keys
(service accounts) may call all six rpcs. Their scopes are:

- `runs:read`: List, Get, Validate.
- `triggers:manage`: Publish, Deprecate, Promote. Each changes what the
  org's runs execute, and there is no narrower workflow scope yet.

## Not in this slice

- Run-time limits: loop iterations, fan-out width and run duration are
  enforced by the runtime, not checked statically.
- Org deletion cleanup: no org purge path exists yet.
