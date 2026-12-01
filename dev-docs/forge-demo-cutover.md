# demo.reliantlabs.io: served by prod's `forge-demo`

> **Since 2026-11-10 the demo ships with prod.** Owner decision: "put the demo into the prod
> env, so it releases with prod". control-plane's prod env declares `forge-demo`
> (`control-plane/deploy/kcl/lib/reliant_web.k`): the demo build of `frontends/web`
> (`WEB_BUILD_TARGET=demo`, `public_dir = "dist-demo"`), from the same pinned reliant commit
> as reliant-web, so every rc-train promotion ships it by digest.
>
> **reliant's own `demo` env is retired (2026-11-30).** It was the demo's first home
> (honest-hornbill.sites.reliantlabs.dev, declared in `deploy/kcl/demo/`, deployed by hand with
> `forge env build/deploy demo`). The owner approved consolidating the demos, so
> `deploy/kcl/demo/` and its render test are gone. Its hosted site is deleted separately, by
> the owner, with `reliant forge env delete demo` (below). No command on this page names
> `--env demo` any more, and the demo has no rollback target outside prod.

## What serves the demo

| | prod |
|---|---|
| Declared in | control-plane `deploy/kcl/lib/reliant_web.k` `forge_demo`, listed in `deploy/kcl/prod/main.k` `frontends` |
| Built from | reliant-web's `GitSource`: one literal, so `task pin:reliant` and the train's pins move both builds together |
| Shipped by | the rc-train: `forge env build prod` at the cut, `forge env deploy prod` at the promote |
| Activation | `release_dependencies = {}`. The demo calls no API, so it does not wait for the server rollout (reliant-web does) |
| Runtime config | `DEMO_DATA_SOURCE=fixtures`, `DEMO_DATA_URL=""`, `DEMO_TELEMETRY=replay`, `OTEL_ENDPOINT=/_otel`, `OTEL_REPLAY=true`, plus `AUTH_MODE = "self-hosted"`. forge requires a cross-repo document to state its mode selector, and `self-hosted` is the same app as unset. The platform's `ENVIRONMENT` reads `prod`. |
| Backend calls | none: every RPC is answered in the browser |

A demo fix lands on reliant `main`, and the next release ships it. Label the PR
`release:asap` to ship sooner.

**DNS: no change.** Verification and the edge certificate belong to the domain, not to the
binding. These records stay as they are:

- CNAME `demo` → `sites-edge.reliantlabs.dev`;
- TXT `_reliant-challenge.demo`;
- CNAME `_acme-challenge_c7n7ibvdftkcgcub.demo` → `9b8d63ea-….authorize.certificatemanager.goog`.

## Current entry experience

The public demo leads bare `/` visits to the Home, `/forge/demo?section=home`: a
hero with "Open the console", "Take the tour" and "How this shop was built", four
numbered stories, and the agent workflows. The build story, with the real recorded
Forge run, is `/forge/demo?section=built`. `/forge/p/shop` opens the running sample
console directly; individual-page deep links remain direct. Every page, the Home
included, renders inside the signed-in app's own shell (`AppShellFrame`, since #3519)
with the demo's nav (`Forge/Demo/demoNavConfig.ts`): the app's own rows in the app's order,
less the account-only items it names (Usage & billing, Help, Settings), plus Home and
"How it was built". Inbox and Agents are in it: the demo mounts the app's own chat pages,
Inbox, Workflows, Connectors and Sandboxes (`demoAgentsRoutes.tsx`) over the shop's sample
chats, runs and machines, as a fixed signed-in visitor (Alex Demo, in "Acme · Starter")
with no token. Nothing writes: the demo transport refuses every write with a read-only
toast. The bundle still holds no sign-in or account code (`dev-docs/demo-inventory.md`,
"The bundle guard"); that, not "no app code", is what separates it from the hosted
preview (`preview-env.md`). There is one shell and one nav (after #3574, which deletes
the console's second frame, `ConsoleShell`, and its grouped nav). The smoke script checks
the Home, then enters the console through "Open the console" and clicks every row of the
shell's nav, Observability's drill-in included, then walks the Inbox and the Agents pages
and opens a chat transcript.

## Checks

```bash
# control-plane checkout at the promoted release: /version.json's commit = the pinned
# reliant ref, served through the edge (via: 1.1 google), config.js uncached. Exit 0.
scripts/check-web-version.sh --url https://demo.reliantlabs.io
curl -s https://demo.reliantlabs.io/config.js | grep -o '"ENVIRONMENT":"[^"]*"'   # "ENVIRONMENT":"prod"
curl -s https://demo.reliantlabs.io/ | grep -o '<title>[^<]*'                     # forge demo · Reliant
node ../reliant/frontends/web/scripts/demo/smoke-demo-site.mjs https://demo.reliantlabs.io
```

The smoke script loads `/`, the build story, 19 console pages, the Inbox and the Agents pages in headless Chrome,
then walks the shell's nav at desktop and phone widths (on a phone, the shell's drawer,
opened by the page header's toggle; Observability is a drill-in, left by its "‹ Back").
It exits 1 on any of these:

- a request to another origin, or a 4xx/5xx response;
- a page error, or a CORS console error;
- `/` not landing on the Home (`/forge/demo?section=home`), or the Home missing its
  hero heading, its three actions, its four numbered stories or its agent workflows;
- the nav missing a group (the signed-in app's Observability, Analytics, Deployments,
  Tests, Security, Configure) or row, a dead nav item, or an item leading to a page
  the demo does not serve (Usage, Speed insights);
- the Inbox or the Agents pages (a project's chats, a chat transcript) not rendering the
  shop's sample data, or any of them reaching a request off the page's origin;
- a page without `data-shell="demo"`, or outside the app's shell (no `[data-testid=shell-nav]`);
- Data or Storage on prod (the demo's audited environment) not asking for a
  reason, reading before it is given, or not reading after it.

It answers that dialog as a visitor would, with the reason `demo smoke <run id>`
(`DEMO_SMOKE_RUN_ID`, default the start time). The demo records nothing: its
reads go over the mock transport. It also counts "Sample data isn't available" per tab.

`forge obs check prod` does not judge the demo: it judges server spans. The
`check-web-version.sh` line above is the demo's own check.

## Rollback

With reliant's `demo` env retired, no rollback target remains outside prod. The demo is
part of the release, so it is never deployed by hand: a bad demo build in an otherwise
good release is fixed forward (the fix on reliant `main`, the control-plane pin bump
labelled `release:asap`). The domain could be bound to prod's reliant-web, but that serves
the app, not the demo. A prod rollback below the first release that carries `forge-demo`
would leave the domain bound to a site that is gone; do not raise prod's rollback floor for
it (floors gate migration compatibility, not a static site). control-plane
`docs/runbook.md`, "demo.reliantlabs.io (forge-demo)", is the operator's copy.

## Domain bind contract

These facts are read from forge `internal/cli/domain_cmd.go`. The server side is
control-plane `internal/domainregistry/service.go` (`bindSQL`, `Bind`).

- **A domain has at most ONE binding, and `bind` replaces it** (org-scoped, "moved
  between environments freely"; one `CreateDomainBinding` call). On the server, the
  binding is one row per domain: `ON CONFLICT (domain_id) DO UPDATE SET environment_id = …`.
  Its environment may belong to any project of the org, and only the org is checked.
  There is no unbind step, no DNS change and no new certificate.
- **A binding is not a deployment** (a domain is not spec, and nothing is dropped or
  redeployed with it).
- **`--env` resolves inside the project of the checkout you run in**
  (`domainEnvironmentID` → `LookupHostedEnvironment(…, hostedProjectName(), env)`;
  `hostedProjectName` is that checkout's forge.yaml `name`). So `--env prod` runs from a
  **control-plane** checkout (project `control-plane`). From the wrong checkout, the env is
  not found. forge's global `-C <dir>` resolves from another directory, the same as `cd`.
- **A rebind also replaces the HSTS policy** ("A rebind replaces the whole binding, so
  leaving the flag off turns includeSubDomains off"). Before each bind, record the `hsts:`
  line of `domain show` (`host only`, `includeSubDomains` or `-`). Pass
  `--hsts-include-subdomains` on the new bind exactly when it read `includeSubDomains`.
  Check it again afterwards.
- `domain show` prints `serving: <target> in <environment id>`. That is an id, not a name,
  so record the id before a move and compare it after. `config.js`'s platform-written
  `ENVIRONMENT` names the env that serves.
- **The control plane refuses to delete an env while a custom domain is bound to it**
  (`forge env delete --help`), so check what serves the domain before deleting any env.

`TestForgeDemoCutoverDomainCommandsParse` (`cmd/reliant/cmd`) parses every `forge cloud domain` and
`forge env status` command on this page against the forge command tree reliant embeds.
It checks the subcommand, its flags, and bind's one-of `--target`/`--redirect-to`, so a
renamed command or flag fails before it is pasted into prod. It also fails a command that
names the retired `demo` env.

## The domain on prod

The one-time move into prod (2026-11) bound the domain to prod's `forge-demo`. To check it,
or to bind it again (from a **control-plane** checkout):

```bash
reliant forge cloud domain show demo.reliantlabs.io --env prod      # serving: forge-demo in <ID>; record hsts:
reliant forge env status prod                                 # forge-demo: its *.sites.reliantlabs.dev URL
reliant forge cloud domain bind demo.reliantlabs.io --env prod --target forge-demo
# ...or, only if hsts: read includeSubDomains:
reliant forge cloud domain bind demo.reliantlabs.io --env prod --target forge-demo --hsts-include-subdomains
reliant forge cloud domain show demo.reliantlabs.io --env prod      # serving: forge-demo in <ID>; same hsts:; records "ok"
```

The gates and the four proofs are in control-plane `docs/runbook.md`,
"demo.reliantlabs.io (forge-demo)".

## Retiring reliant's `demo` env

Done in the PR that rewrote this page:

- `deploy/kcl/demo/` and `.github/scripts/forge-demo-env.test.mjs` are deleted, and the
  `deploy/kcl/testdata` fixtures no longer render a `demo` env;
- forge.yaml's `lint-web` row replaces forge's `lint-web` (it was `lint-forge-demo`, named for
  the first frontend declared at `frontends/web`).

Left to the owner, once that PR has merged: delete the hosted env and its site
(honest-hornbill.sites.reliantlabs.dev) on the control plane. It is no longer declared, so
forge looks it up by name; the command prints what it will delete (id, deployments, bound
domains) and asks for the env name before deleting anything:

```bash
# From a reliant checkout. Read-only first: the env is listed as orphaned, and serves no domain.
reliant forge env list --orphaned
reliant forge env delete demo --endpoint https://admin.reliantapi.com
```

The release images stay in the registry (they belong to the project, not the env).

## Follow-ups

- **control-plane** `deploy/kcl/prod/main.k`: `_demo_url` is in `_cors_origins` "for the
  phase-2 demo-data gateway and for the previous build's calls". The demo calls no API, so it
  can go (owner's call: a prod config change).
- **Phase 2**, a live demo-data gateway: set `DEMO_DATA_SOURCE=remote` and
  `DEMO_DATA_URL=<gateway>` on control-plane's `forge_demo` (`deploy/kcl/lib/reliant_web.k`).
  A CORS entry would then be needed on the gateway, not on prod.
- **One demo** (owner, 2026-11-30): the demo moves to the production build in fixture mode
  (the preview approach, `dev-docs/preview-env.md`) and the separate demo bundle is deleted.
  Until then `forge-demo` keeps building `WEB_BUILD_TARGET=demo`.
