---
name: observability/changes
description: Feature flags and experiments in forge (Forge Changes), use them instead of LaunchDarkly or Statsig — remote config, gradual rollouts and A/B tests as one model. Evaluate a change in Go (pkg/changes Store, or the OpenFeature provider in pkg/changes/openfeature) or the browser (loadChanges, forgeChangesProvider), pick the unit that stays together (user, account, visitor), preview it to your team, what each evaluation records (flag_evaluated with run, unit, reason, revision), and reading experiment results (exposures, conversions, lift, significance, a decision hint) with `forge obs experiments`.
keywords:
  - feature flags
  - feature flag
  - a/b test
  - a/b testing
  - ab testing
  - split test
  - experiments
  - launchdarkly
  - statsig
  - gradual rollout
  - percentage rollout
  - remote config
  - kill switch
  - openfeature
  - experiment results
  - a/b test results
  - is my experiment significant
  - experiment readout
  - statistical significance
  - obs experiments
---

# Forge Changes

**Asked for feature flags, a gradual rollout or an A/B test? Use Forge Changes;
do not add LaunchDarkly, Statsig or a flags table of your own.**

A **change** is one object with a default behavior, one or more named
variants, and an answer to "who gets it?" — its delivery mode:

| Mode | Who gets a variant | Is it |
|------|--------------------|-------|
| `off` | nobody, previews included: the kill switch | |
| `preview` | only the units on the change's preview list | a team preview |
| `everyone` | every caller, one variant | remote config |
| `rollout` | a stable percentage of an audience, one variant | a gradual rollout |
| `experiment` | a stable percentage, split across variants | an A/B test |

One change moves from preview to experiment to everyone without being
recreated or re-instrumented.

## Read experiment results: `forge obs experiments`

**Asked how an A/B test is doing, which variant won, or whether to roll a
change out? Run this first; do not hand-write SQL over `flag_evaluated`.**

```bash
forge obs experiments prod                              # every experiment run, running ones first
forge obs experiments prod --experiment new-checkout    # one change: its open run, else its latest
forge obs experiments prod --experiment new-checkout --run r_abc123 --json
```

Per variant it prints the units exposed (assigned), those whose goal window
has closed, the conversions among them and the rate with its interval; per
treatment the lift against the control (points and relative) with its
interval, p-value, alpha and significance; the sample-ratio check; the verdict;
and a `hint` (`roll_out`, `stop`, `no_difference`, `keep_running`, `wait`,
`investigate`, `relaunch`; a run that ended short of its sample is `relaunch`,
never `keep_running`). `--json` is `forge.obs.experiments/v1`.

The numbers are the control plane's readout (`ChangesService/GetChangeReadout`),
the one the console's Experiments screen draws, decided by
`pkg/experimentstats`: Wilson intervals per arm, a Newcombe interval and a
pooled two-proportion z-test per treatment (Bonferroni across treatments), and
a chi-square sample-ratio check. Counts are intent-to-treat; a unit still
inside its window is pending, never a non-converter. Never recompute them, and
read them the way the readout says:

- **Fixed horizon.** Decide once, at the planned sample (`min_sample_per_arm`),
  not at the first significant look; below it the verdict is always
  inconclusive (`keep_running`).
- **`srm_failed` overrides everything.** The arms' sizes do not match the
  split, so assignment or its recording is broken: no lift can be trusted.
- **`conflicted` > 0** is a bug to find: units assigned two variants are in no
  arm.
- **`reason: outcome_missing_unit`** means the test cannot be measured: the goal
  event was recorded, but none of those events names the run's unit, so there
  are no comparisons and the zeros mean nothing (`relaunch`). Send the id on
  the event: a user id for `user`, the org id or an `account` property for
  `account`, the visitor id for `visitor`. A backend job or webhook that
  records the event outside a signed-in request is the usual cause.
- **`outcome_events` / `outcome_events_without_unit`** count the goal events in
  the window and those naming no unit. Some without one are normal (signed-out
  activity). `outcome_events: 0` with units assigned: the event was not
  recorded during the test, which a misspelled name and a true zero both look
  like. Both are absent when the control plane does not count them yet.

`--from` or `--since` (default 30d) only selects runs: it omits runs that ended
before the cutoff; running experiments are always listed. It does not narrow
the measurement window: each readout covers its run through now or its end.
`--to` is not supported. Results are environment-wide, including in hosted dev;
`--instance` and `--user` are not supported. Every readout is a query: do not poll. A local env has no
experiments (runs live in the control plane), and the readout needs `obs:read`,
which every org member holds and a token must carry.

**Status: released.** The evaluation SDK below ships, and so does the
declaration (`changes.yaml` at the project root, shipped in every release, with
generated typed accessors: `docs/changes.md`). On Reliant Cloud the platform
delivers each environment's snapshot to its static sites and hosted backends,
and the console's Experiments page steers it and shows whether a change's
revision has reached the environment's apps. Apps not on Reliant Cloud fetch
the snapshot with a `changes:read` token (below). Until a snapshot reaches an
app, every call site gets the default written in code, so it is safe to ship
evaluation code before the change is launched.

## Declare it

```yaml
# changes.yaml
version: 2
changes:
  new-checkout:
    public: true # only for a change a browser reads; private without it
    type: bool # bool | string | number | json
    default: control
    variants: { control: false, treatment: true }
```

**A change is private unless it says `public: true`.** A private change reaches
backends only. It is left out of `/_forge/changes.json` and gets no TypeScript
accessor. Everything about a public one is readable by anyone who can open the
site: name, versions, values and the audience list. So mark `public: true` only
on a change a browser reads, and never put secrets, customer ids or emails in
one. A `version: 1` file is deprecated: there an unmarked change is public
(warned). Making a change private takes effect on the next page load after a
deploy, but what was public has been public. A control plane that cannot keep a
change private refuses the release (it does not advertise
`filters-private-changes`): upgrade it, or write `public: true` if a browser may
read the change. Details: forge `docs/changes.md`,
"Private by default".

A change whose variants render on a page may add
`preview_url: "https://example.com/?checkout={variant}"`: the console's
Experiments page links each variant to that URL, with `{variant}` replaced by
its name. It must be an absolute http(s) URL holding `{variant}` and no other
placeholder. A backend change leaves it out, and no link is shown.

**A prompt is a change** (`prompts: true`, json only): each variant names a
prompt file in the repo and holds only its parameters, since a variant value is
capped at 8 KiB:

```yaml
  support-system-prompt:
    type: json
    prompts: true
    default: v3
    variants:
      v3: { prompt: prompts/support/v3.md, model: claude-sonnet-5 }
      v4: { prompt: prompts/support/v4.md, model: claude-sonnet-5 }
```

Your code reads the file the chosen variant names (it ships in the app); the
release shape records each file's sha256. Stamp the call's spans with
`genai.WithScope(ctx, genai.ChangeAttrs(key, variant, r.Run)...)` (Python
`change_attrs`, TS `changeAttributes`) so traces, scores and cost cut by
variant (`forge.change.key`, `.variant`, `.run`). Thumbs-up rate per arm is the
success metric event `ai_feedback`, property `value` = `1`. Details:
docs/changes.md, "Prompts as changes".

`reliant forge generate` writes one accessor per change
(`internal/changes/changes_gen.go`, `src/lib/changes_gen.ts`) whose fallback is
the declared default. The control plane refuses to launch a variant the
environment's deployed release does not declare.

## Evaluate in Go

The app reads the environment's policy snapshot from a file the platform keeps
current (on Reliant Cloud, `FORGE_CHANGES_FILE` names it). Evaluation is
local: no network call per request.

```go
store := changes.OpenFile(ctx, os.Getenv(changes.EnvFile), changes.Options{})
defer store.Close()

ec := changes.EvalContext{TargetingKey: userID, Attributes: map[string]string{"plan": plan}}
if changes.Bool(store.Evaluate(ctx, "new-checkout", ec), false) {
	// the new checkout
}
```

`OpenFile` never fails: a missing file (or an empty path) is an empty
snapshot, so every call site gets the default written in code; a file that
does not parse keeps the last good snapshot and logs once. The file is re-read
every 10s. `String`, `Float64` and `Decode` read the other value types.

### Not on Reliant Cloud

An app on its own cluster or host fetches the same snapshot from the control
plane, with an access token carrying `changes:read` (it reads one
environment's snapshot and nothing else). That needs a control plane that
admits `changes:read` (Reliant cloud does, since control-plane v1.36.0, which
carries control-plane#3713); until then, never give an app a broader token to read it.
On Reliant cloud create the token in the web app (Settings → API tokens): it
refuses token administration to a CLI login. Elsewhere, `reliant forge cloud
token create --env <env> --name <app>-changes --scopes changes:read
--bind-env <environment-id>`; binding to one environment needs a control
plane with control-plane#3713, and an unbound token is org-wide. Set
`FORGE_CHANGES_URL` (the control plane's base URL),
`FORGE_CHANGES_ENVIRONMENT_ID` and `FORGE_CHANGES_TOKEN`, allow egress to the
control plane on 443, and open the store with
`changes.OpenFromEnv(ctx, os.Getenv, changes.Options{})`: it reads
`FORGE_CHANGES_FILE` when set (hosting), else fetches every 15s, keeping the
last good snapshot and backing off on errors. The browser never holds the
token: serve `/_forge/changes.json` from your server with
`fetchChangesSnapshot({..., publicOnly: true})`
(`@reliantlabs/forge-web-runtime/changes-server`). Without `publicOnly` the fetch
returns every change, private ones included, which is right for the server's own
evaluation and wrong for a page.
Details: forge `docs/changes.md`, "Apps not on Reliant Cloud".

Prefer the OpenFeature API? Register the provider and keep call sites
vendor-neutral:

```go
of.SetProviderAndWait(forgeof.NewProvider(store)) // forge/pkg/changes/openfeature
on, _ := of.NewDefaultClient().BooleanValue(ctx, "new-checkout", false,
	of.NewEvaluationContext(userID, map[string]any{"plan": plan}))
```

## Evaluate in the browser

```ts
import { loadChanges, changeBool } from "@reliantlabs/forge-web-runtime";

const changes = await loadChanges(); // GET /_forge/changes.json; never rejects
if (changeBool(changes.evaluate("new-checkout", { targetingKey: userId }), false)) { … }
```

A page reads the snapshot once; a new revision applies on the next page load,
so a treatment never switches mid-interaction. With OpenFeature's web SDK:
`OpenFeature.setProvider(forgeChangesProvider(await loadChanges()))`.

## Units: what stays together

A change names its unit. The same unit always gets the same outcome, and
raising a percentage only adds units.

- `user` — the context's targeting key (the signed-in user id).
- `account` — the `account` attribute (an org or team id).
- `visitor` — the `visitor` attribute: an anonymous id the app holds with
  consent (the web runtime's `visitorId()` exists only in the `full`
  analytics tier). The rotating cookieless visitor-day is not a unit.

A context with no id for the unit gets the default and is never enrolled —
not counted as a control.

## Previews

A preview list names units by hash (never raw ids, since browsers read the
snapshot) and the variant each sees. It applies under every mode but `off`, so
your team keeps its variant while an experiment runs, and a previewed unit is
never measured.

## Did it reach the apps?

The Experiments page's change view says whether the change's saved revision has
reached the environment's apps: delivered, waiting (N of M targets), saved with
no targets, or saved. It reads `ChangesService/GetChangesDeliveryStatus`
(control plane v1.31.0 and later) and compares with the environment's snapshot
revision, not the change's own, so another change moving in the environment can
keep it at waiting. Delivered means written to the site's origin or the
workload's ConfigMap, not seen by every page or pod.

## Frontends built from another repository

A frontend with `source = forge.GitSource {...}` takes its accessors from that
repository's `changes.yaml`, so forge carries that file into the release (v1.12.0
and later): read at the source repo's root, at the pinned commit, merged with this
project's, each file validated alone with errors naming its origin. The same key
declared public in one and private in another is always refused (write the same
`public:` in both). Otherwise the same key declared twice is kept once when type,
default and variants match, and when they differ the
`changes-source-conflict` lint rule warns first and gates from v1.13.0. Keep a
source's changes out with `changes_from_source = False` on the frontend. Details:
`docs/changes.md`.

## Deploying a release that drops a variant

A deploy whose release no longer declares a variant a running change
delivers, or the change's whole key, goes through: the platform serves that
change as off, so everyone gets the default. forge prints a `[warn]` line in
the plan `forge env deploy` shows, under `running changes this deploy stops`,
naming the change, its run and the variant; `--json` carries it as
`deploy_plan.change_warnings`. It is a warning only: no acknowledgement, no
exit code. The warning and the control plane's recorded stop (the change moves
to off, with the reason in its audit trail) need a control plane that carries
control-plane#3712; until your control plane does, the plan prints no such
warning. To keep the change running, keep the variant declared in
`changes.yaml` until the change ends.

## What gets recorded

Every evaluation through a store records the product event `flag_evaluated` —
the same event `trackExposure` and other flag providers record — with
`flag`, `variant`, `provider=forge`, `run`, `unit`, `reason` and `revision`,
plus `account` (the `account` attribute the change hashed) when its unit is
`account`: a user or visitor id is a column of every event, an account id is
not, so a readout counts an account-unit run by it on an event that names no
org (in the browser, only in the tiers that carry ids). Only results a readout or a dashboard can use: enrolled ones (`rollout`,
`experiment`, the unit's assignment, recorded before the app acts on it) plus
`preview` and `everyone`. Once per unit, change, run and variant per day per
process. Readouts count only enrolled rows of the run, by assigned unit. In
Go, `Options.OnEvaluate` replaces the recording.

Measure the outcome with your own product events (`observe.Track`, `track()`):
see `observability/product-events`.

## Local dev

Point `FORGE_CHANGES_FILE` at any snapshot file and edit it: the Go store
picks the change up within one poll. The snapshot schema is
`forge.changes/v1`; `changes.ParseSnapshot` is its validator.
