# Declaring changes

A **change** is one piece of app behavior that can differ between users without a
deploy: remote config, a gradual rollout, or an A/B test. Every change has a default
and one or more named variants. The control plane decides who gets which variant
(Everyone, a stable percentage, or a split between variants). This repo decides what
a change _can_ be: its key, its value type, its variants, its default, and whether a
browser may read it. A change is [private unless it says `public: true`](#public).

The platform delivers each environment's policy as a versioned snapshot: a static
site serves it at `/_forge/changes.json`, a hosted backend reads it from a mounted
file, and an app outside Reliant Cloud fetches it with a `changes:read` token
([below](#apps-not-on-reliant-hosting)). The console's Experiments page launches,
ramps and stops a change and shows an experiment's readout. Until a snapshot
reaches an app, every accessor returns the declared default.

You write that once, in `changes.yaml` at the project root. forge ships it in every
environment's release and generates typed accessors for your code. The design is in
[proposals/changes.md](proposals/changes.md), and the evaluation model is in
`pkg/changes`.

## The file

```yaml
version: 2
changes:
  new-checkout:
    description: Shorter checkout flow
    public: true # the browser reads it; leave the line out for a backend change
    type: bool # bool | string | number | json
    default: control # a variant name
    variants:
      control: false
      treatment: true
  search.ranker: # no `public`: private, so only backends can read it
    type: string
    default: bm25
    variants:
      bm25: bm25
      learned: learned
  hero.copy:
    public: true
    type: string
    default: a
    preview_url: "https://example.com/?hero={variant}" # optional
    variants:
      a: Ship faster
      b: Deploy in one command
```

| Field         | Rule                                                                                                                   |
| ------------- | ---------------------------------------------------------------------------------------------------------------------- |
| change key    | `^[a-z][a-z0-9_.-]{0,63}$`, unique. It is the key the platform and the snapshot use.                                   |
| `type`        | `bool`, `string`, `number` (a finite float64) or `json` (any value but `null`). Every variant's value has this type.   |
| `variants`    | 1 to 32 entries, each named `^[a-z][a-z0-9_-]{0,31}$`. A value is at most 8 KiB of JSON.                               |
| `default`     | One of the variants. It applies when the change is off, and to every caller its delivery does not select.              |
| `public`      | Optional, `true` or `false`; `false` when left out. `true` puts the change in the browser snapshot ([below](#public)). |
| `description` | Optional, at most 500 bytes. It is shown in the console and becomes the accessor's doc comment.                        |
| `preview_url` | Optional. Where the variants render, with `{variant}` where each variant's name goes ([below](#preview-url)).          |
| `prompts`     | Optional, `true` for a prompt change: each json variant names a prompt file the release carries ([below](#prompts)).   |

A project can declare at most 200 changes. The file is optional. Without it, forge
generates nothing and the release carries no `changes` key, so the release is exactly
what it was before.

When the file is invalid, `forge generate` and every release build (`forge env build`,
`forge env shape`) refuse it. The refusal lists every problem with its line number:

```
changes.yaml is invalid:
  changes.yaml:5: change "k": default "on" is not one of its variants (control, treatment)
```

Two keys whose accessor names would collide (`new-checkout` and `new_checkout` both
become `NewCheckout`) are refused too.

<a id="public"></a>

### Private by default: `public`

A change is **private** unless it says `public: true`.

|                                              | Private (default)   | `public: true` |
| -------------------------------------------- | ------------------- | -------------- |
| Backend snapshot (mounted file, token fetch) | included            | included       |
| `/_forge/changes.json` on a static site      | left out completely | included       |
| Go accessor                                  | generated           | generated      |
| TypeScript accessor                          | none                | generated      |

**Everything about a public change is readable by anyone who can open your site:** its
name, its versions and their values, and the audience list it targets, exactly as
typed. Don't put secrets, customer ids or email addresses in a public change. Mark a
change public only when code in a browser reads it. A private change has no
TypeScript accessor, so frontend code that names one stops type-checking instead of
silently getting the default.

**Version 1 files (deprecated).** `version: 1` keeps what it always meant: a change
that does not say `public` **is public**, and `forge generate` and every release
build warn, naming it. `public: false` makes one private there. To move a file to
`version: 2`, first add `public: true` to each change a browser reads; every change
left unmarked then becomes private.

A release recorded before this field existed publishes every change, so changing
nothing changes nothing for your users, and rolling back to such a release publishes
its changes again.

**Making a public change private.** Deploy a release that declares it private. The
platform rewrites a static site's snapshot without it, normally within seconds of the
deploy and at the latest at the next five-minute resync. The file is served
`no-cache`, so neither the CDN nor a browser serves an older copy without checking
with the origin: the next page load gets the new one. A page already open keeps what
it loaded until it is reloaded. **What was public has been public:** anyone may have
kept a copy, so treat any value or audience list that was published as disclosed,
and rotate or remove what must not be.

**Making a private change public** publishes everything it holds at that moment: its
audience and a running experiment's values, which may date from when it was private.
Check them in the console before you deploy.

**A backend's snapshot holds every change.** The mounted file (`FORGE_CHANGES_FILE`)
and a token fetch without `publicOnly` include private ones, because the backend
evaluates them. Never serve either to a browser. A server that hands its pages a
snapshot fetches one with [`publicOnly`](#apps-not-on-reliant-hosting).

**Who does the filtering.** The control plane. One that cannot would publish a
private change, so forge refuses the release: a publishing build, a cut, a deploy, a
promotion or a ledger import of a shape with a private change stops unless the
control plane advertises both `shape-change-public` and `filters-private-changes`,
and the error names the environment and the keys. Nothing is recorded or deployed.
Either use a control plane that supports private changes, or write `public: true` on
those changes if a browser may read them. A `version: 1` change that does not say,
and a `public: true` one, deploy to an older control plane as before. Printing and
dry runs (`env shape`, `env build --plan`, `env deploy --dry-run`) are not refused,
with two exceptions that answer as the real run would: a composition's `--plan`
rehearses the bundle, and `env deploy <env> <version> --plan` records it. Promoting
a release that is already recorded is refused if its recorded declaration, or the
checkout you deploy it from, has a private change.

<a id="preview-url"></a>

### Where the variants render: `preview_url`

The console's Experiments page shows a **View** link for each variant of a change
that declares `preview_url`, so a person comparing the variants can open each one.
forge replaces every `{variant}` with the variant's name, escaped as one URL
component (Go's `release.ChangePreviewURLFor`, JavaScript's `encodeURIComponent`).
Variant names are already URL-safe, so the name appears as written:
`https://example.com/?hero={variant}` links variant `b` to
`https://example.com/?hero=b`. Your app reads the parameter and shows that variant.

`forge generate` and every release build refuse a `preview_url` that is not:

- a string of at most 2048 bytes, holding `{variant}` at least once;
- free of every other brace: `{variant}` is the only placeholder, so `{name}` or a
  stray `{` is refused (write a literal brace as `%7B` or `%7D`);
- with a variant's name in place, an absolute `http` or `https` URL with a host;
- free of user info (`user:password@`): every member of the organization sees it.

A change with no page to show, such as a backend change, leaves `preview_url` out,
and the console shows no View link for it. The URL is presentation, not the
change: two declarations of one key that differ only in it are the same change.

<a id="prompts"></a>

### Prompts as changes: `prompts: true`

A prompt is a value, and deciding which users get which version, sticky, with a
ramp, a readout and a kill switch, is what a change does. So a prompt ships as a
change ([proposals/llm-agent-observability.md](proposals/llm-agent-observability.md)
§7). A variant value is capped at 8 KiB and a real system prompt is larger, so a
**prompt change**'s variants _name_ a prompt file the release carries, and hold
only the parameters:

```yaml
changes:
  support-system-prompt:
    type: json
    prompts: true
    default: v3
    variants:
      v3:
        {
          prompt: prompts/support/v3.md,
          model: claude-sonnet-5,
          temperature: 0.2,
        }
      v4:
        {
          prompt: prompts/support/v4.md,
          model: claude-sonnet-5,
          temperature: 0.2,
        }
```

- `prompts: true` needs `type: json`, and every variant's value must be an object
  whose `prompt` member is a path relative to the repository root: forward
  slashes, no `..`, no absolute path. `forge generate` and every release build
  read each file (at most 1 MiB, a regular file inside the repository) and refuse
  a missing one with its line number.
- The release shape content-addresses each file under the change's `prompts`, keyed
  by variant: `{"path": "prompts/support/v4.md", "sha256": "…", "bytes": 13042}`.
  The text itself is never in the shape or the snapshot: it ships in your app's
  code, which reads the file the chosen variant names. Editing a prompt is a commit
  and a deploy, and the digest says which text an arm served. It is the
  `shape-change-prompts` bundle feature: a control plane that predates it is sent
  the change without `prompts` (the variants, which name the files, still ship).
- A frontend's source repository may declare prompt changes too: forge reads its
  files from that repository at the commit the release pins. The same key declared
  by two repositories is the same change only when its prompt files' bytes match.

**Linking traces to the variant.** Stamp the change on the scope of the call, so
the chat span and everything under it carry `forge.change.key`,
`forge.change.variant` and `forge.change.run`, and every trace, score and cost can
be cut by prompt variant:

```go
r := store.Evaluate(ctx, appchanges.KeySupportSystemPrompt, changes.EvalContext{TargetingKey: userID})
ctx = genai.WithScope(ctx, genai.ChangeAttrs(appchanges.KeySupportSystemPrompt, cmp.Or(r.Variant, "v3"), r.Run)...)
```

Python: `genai.scoped(genai.change_attrs(key, variant, run))`; TypeScript:
`withScope(changeAttributes(key, variant, run))`.

**The readout on feedback.** End-user feedback is the product event `ai_feedback`
(`value` 1 for thumbs-up, 0 for thumbs-down), so it is a success metric as the
readout ships today: event `ai_feedback`, property `value` = `1` reads the share of
enrolled users who gave at least one thumbs-up within the window, per arm. Mean
judge score, cost per run and latency per arm are continuous metrics the readout
does not compute yet.

## What forge does with it

**The release.** Every env's release shape carries the declaration under `changes`,
keyed by change key:

```json
"changes": {
  "new-checkout": {
    "type": "bool",
    "default": "control",
    "variants": { "control": false, "treatment": true },
    "description": "Shorter checkout flow",
    "public": true
  },
  "search.ranker": {
    "type": "string",
    "default": "bm25",
    "variants": { "bm25": "bm25", "learned": "learned" },
    "public": false
  }
}
```

The control plane uses this to refuse launching or ramping a variant that the env's
current release does not declare. The field is the `shape-changes` bundle feature, so
forge sends it only to a control plane that decodes it. A change's `preview_url` is
written only when the change declares one, and is the `shape-change-preview-url`
feature: a control plane that predates it is sent the changes without it, so the View
links are missing until it updates, and the deploy goes ahead. `public` is written as
you declared it (absent only for an unmarked change of a `version: 1` file, which is
public) and is the `shape-change-public` feature. `forge env shape <env>`
lists the declared changes and says which are public. A deploy whose release no longer declares a variant a running
change uses stops that change; `forge env deploy`'s plan says so first.

**Frontends built from another repository.** A frontend declared with
`source = forge.GitSource {...}` runs that repository's code, and its accessors come
from that repository's own `changes.yaml`. So the env's release carries that file
too: forge reads `changes.yaml` at the root of the source repository (not at
`subdir`), at the commit the release pins for that frontend, and merges it with this
project's. It uses the same cache and `.forge/source-overrides.yaml` as the build.
Each file is validated on its own, and its errors name where it came from
(`github.com/acme/web@3f9c2a1b7d0e:changes.yaml:5: …`). The merged set is limited
to 200 changes. `forge env shape <env>` names the source of each change that came
from one. This project generates no accessors for those changes: they belong to the
source repository's code.

The same key declared twice is kept once when both declarations are the same change
(type, default and variants; the description and `preview_url` are not compared).

**Public in one and private in the other is always refused**, from the first release
that has [`public`](#public): shipping either would publish what one repository keeps
private, or take a change from a browser that reads it. An unmarked change of a
`version: 1` file is public, so it conflicts with a private one. Make both say the
same.
Two different declarations are the rule `changes-source-conflict`. It warns first: in forge
v1.12.0 the first declaration ships (this project's, else the first source by
frontend name) and the conflict is printed. From v1.13.0 the shape and the build are
refused (opt in early with `lint.rules: {changes-source-conflict: error}`). To fix
it, rename one of the keys, or make the two declarations equal.

To keep a source's changes out of the env, set `changes_from_source = False` on that
frontend. The design is in
[proposals/changes-from-sources.md](proposals/changes-from-sources.md).

**Go** (projects with a `go.mod`): `internal/changes/changes_gen.go` has one constant
and one accessor per change:

```go
const KeyNewCheckout = "new-checkout"

func NewCheckout(ctx context.Context, s *changes.Store, ec changes.EvalContext) bool {
	return changes.Bool(s.Evaluate(ctx, KeyNewCheckout, ec), false)
}
```

The literal default is the value of the declared default variant. A `string` change
returns a `string`, and a `number` change returns a `float64`. A `json` change takes a
pointer, `func Theme(ctx, s, ec, v any) bool`. It decodes the chosen value into `v`
and returns true. If the snapshot does not decide, it decodes the declared default
into `v` and returns false.

Open one store per process and pass it to the accessors. A hosted workload's snapshot
path is in `FORGE_CHANGES_FILE`, which `changes.EnvFile` names:

```go
store := changes.OpenFile(ctx, os.Getenv(changes.EnvFile), changes.Options{})
defer store.Close()
if appchanges.NewCheckout(ctx, store, changes.EvalContext{TargetingKey: userID}) {
	// the new checkout
}
```

**TypeScript**: every Next.js or Vite frontend that depends on
`@reliantlabs/forge-web-runtime` gets `src/lib/changes_gen.ts`, with one key constant
and one accessor per [public](#public) change:

```ts
export const newCheckoutKey = "new-checkout";

export function newCheckout(
  store: forge.ChangesStore,
  ctx?: forge.ChangeEvalContext,
): boolean {
  const r = store.evaluate(newCheckoutKey, ctx);
  return forge.changeBool(r, false);
}
```

```ts
const store = await loadChanges();
if (newCheckout(store, { targetingKey: userId })) {
  /* ... */
}
```

A frontend that does not depend on the runtime gets no file, and `forge generate`
says so. React Native frontends get none.

Accessors never throw or fail. If the snapshot does not carry a change, or the store
could not load, you get the declared default. Each change is its own `forge:section`
in both files, so two branches that edit different changes merge cleanly.

Edit `changes.yaml` and run `forge generate`, and the accessors follow. Delete the file
and the next run removes them, unless you edited a generated file or took it over with
`forge project disown`.

<a id="apps-not-on-reliant-hosting"></a>

## When results can't be measured

An experiment converts a unit only when the success event names that unit: the
user id for `user`, the org id (else an `account` property) for `account`, the
visitor id for `visitor`. An event without it converts nobody. A backend job or a
payment webhook that records the event outside a signed-in request is the usual
way to lose the id.

The readout counts the success events recorded in its window
(`outcome_events`) and how many of them carry no unit id
(`outcome_events_without_unit`), after the metric's property filter:

| What was recorded                  | What the readout says                                                                                                                                                        |
| ---------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Events, and none names a unit      | `inconclusive`, reason `outcome_missing_unit`: the test can't be measured. No lift, interval or p-value is reported, and the zero conversions mean nothing.                  |
| Events, and only some name no unit | The verdict as usual. Signed-out activity makes this normal; the count says how much was left out.                                                                           |
| No matching event                  | The verdict as usual, with `outcome_events: 0`: the event was not recorded during the test. Nothing tells a misspelled or never-sent name from an event that did not happen. |

A sample-ratio mismatch still overrides everything. To fix an unmeasurable test,
send the id on the event and launch a new run: events recorded before the fix
stay without it.

The readout does not detect an id that is present but differs from the one the
unit was assigned by (an `account` attribute that is not the org id the events
carry): it reads as no conversions.

The counts and the reason come from `pkg/obsquery` and `pkg/experimentstats`. A
control plane that does not report them yet shows neither.

## Apps not on Reliant Cloud

On Reliant Cloud the platform mounts each workload's snapshot as a file
(`FORGE_CHANGES_FILE`) and writes a static site's `/_forge/changes.json` for you. An
app that runs anywhere else (your own cluster, a VM, another host) fetches the same
snapshot from the control plane instead, with an access token that may read it.

**1. Mint a token with the `changes:read` scope.** It reads one environment's Changes
snapshot (`ChangesService/GetChangesSnapshot`) and nothing else. It acts as no
person, and `changes:write` and `changes:launch` also allow it.

Reliant cloud admits `changes:read` (control-plane#3713, in control-plane v1.36.0).
Another control plane needs that release first; until it runs it, wait: do not put a
broader token (`changes:write`, `obs:read`) in an app to read the snapshot, because it
can do far more than read it.

- **On Reliant cloud**, create the token in the web app, under Settings → API tokens.
  Reliant cloud refuses token administration to a CLI login, so
  `forge cloud token create` exits 9 there and points you to that page.
- **On a control plane that admits CLI token administration**, mint it from the
  CLI. `--env` picks the control plane that env declares:

  ```bash
  reliant forge cloud token create --env prod --name checkout-changes \
      --scopes changes:read --bind-env <environment-id>
  ```

**Bind the token to one environment** where you can, so a leaked token reads that
environment's snapshot and no other's. Binding needs a control plane whose
`CreateToken` accepts a resource binding (control-plane#3713); `--bind-env` sends
it, and an older control plane rejects the request. A token minted without a
binding is org-wide: it reads the snapshot of every environment in the organization.

**2. Give the backend three environment variables.** Keep the token in your secret
store, never in the repository:

| Variable                       | Value                                                                                                                             |
| ------------------------------ | --------------------------------------------------------------------------------------------------------------------------------- |
| `FORGE_CHANGES_URL`            | the control plane's base URL: `endpoint` in `forge env status <env> --json`                                                       |
| `FORGE_CHANGES_ENVIRONMENT_ID` | the control plane's id for the environment: `environment_id` in the same document, set once the control plane has the environment |
| `FORGE_CHANGES_TOKEN`          | the token from step 1                                                                                                             |

**3. Open the store from the environment.** `changes.OpenFromEnv` reads the file when
`FORGE_CHANGES_FILE` is set, and otherwise fetches with the three variables, so the
same line works on Reliant Cloud and off it:

```go
store := changes.OpenFromEnv(ctx, os.Getenv, changes.Options{})
defer store.Close()
```

The store fetches before `OpenFromEnv` returns (at most 10s), then every 15 seconds.
Evaluation never waits on the network. A failed fetch (unreachable, a refused token,
a server error) keeps the last good snapshot, logs one warning per distinct error and
backs off, up to about five minutes between attempts. An unchanged etag is not parsed
again. A snapshot of an unknown schema, or one older than the last good snapshot, is
refused and the last good one kept. An old snapshot is never dropped for being old,
because falling back to defaults would flip every user mid-run. To configure it in
code instead, call `changes.OpenControlPlane` with a `changes.ControlPlaneSource`.

**4. Allow egress to the control plane on 443** where your network restricts it. If a
forge env declares `network_policy`, its default `egress_ports` already include 443;
keep it if you narrow that list.

**The browser never holds the token.** A frontend still calls `loadChanges()`, which
reads `/_forge/changes.json` from its own origin. Serve that path from your server,
which fetches the snapshot with `fetchChangesSnapshot` from
`@reliantlabs/forge-web-runtime/changes-server`. The snapshot a browser reads is
public; the token is not. Cache it for a few seconds rather than fetching per request.

**Pass `publicOnly: true` for anything a browser gets.** Without it the token fetch
returns **every** change, private ones included, with their values and audiences,
because that is what your server evaluates. `publicOnly` asks the control plane for
the [public](#public) changes only, and the call rejects if the control plane does
not confirm it (one that predates the field returns everything). The same holds for
calling `ChangesService/GetChangesSnapshot` yourself: set `public_only` and check the
response echoes it. A proxy written before this option forwards every change until
you add it:

```ts
import { fetchChangesSnapshot } from "@reliantlabs/forge-web-runtime/changes-server";

app.get("/_forge/changes.json", async (_req, res) => {
  const snap = await fetchChangesSnapshot({
    baseUrl: process.env.FORGE_CHANGES_URL!,
    environmentId: process.env.FORGE_CHANGES_ENVIRONMENT_ID!,
    token: process.env.FORGE_CHANGES_TOKEN!,
    publicOnly: true, // this response goes to a browser
  });
  res
    .set("Cache-Control", "no-cache")
    .type("application/json")
    .send(snap.snapshotJson);
});
```

Server rendering can evaluate from the same fetch, without `publicOnly`:
`loadChanges({ source: async () => (await fetchChangesSnapshot(cfg)).snapshotJson })`.
Don't send that store's snapshot, or a private change's value, to the page.
