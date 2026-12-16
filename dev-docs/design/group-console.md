# The group console: every page shows every app, blended

Owner decision, 2026-12-14. When the shell's scope is a project group (lens
`?group=<id>`), a tag lens, a chosen several (`?projects=a,b`) or every project
(`?projects=all`), **every console page shows all the apps in scope at once,
in the rich one-app layout, blended**:

- items from every app sit in one list, each tagged with its app (`AppTag`);
- one shared time range (`?range=`) and one environment switch (`?env=`, the
  top bar's) govern every app on the page;
- the in-page app filter (`?only=<app>`) narrows to one app without leaving the
  group;
- never "select one project", never a thin one-row-per-project summary table,
  never the whole page stacked N times where one blended view is possible;
- a page about one object (a release, a test run, a workload, a dashboard, an
  environment, a change, an advisory, a runbook) stays about that object.

The owner's screenshots: the hated page was `ProjectsOverview` (KPI tiles, a
row per project, "Select one project to see its workloads…"); the wanted page
is one app's Overview (running deploy strip, env health, requests chart with
error rate / p95 / alerts, Needs attention with rollback buttons, Recent
releases, Tests, Services), for every app of the group at once.

## Vocabulary

- **App**: a forge app (`SeveralApp.app`), the console segment every read
  takes. A Reliant project in scope maps to its app (`sectionsAppOf`).
- **In scope**: the apps the shell shows (`useSeveralApps`).
- **Shown**: in scope, kept by `?only=`, deployed, in the chosen environment,
  and within the fan-out cap (below). Everything else is named in one muted
  line (`BlendNotes`): "Not deployed: a, b · No staging: c · 4 more apps:
  narrow with the filter", never silently dropped.

## Architecture

### Modes (`severalModeOf`)

| mode | meaning |
| --- | --- |
| `blended` | a blended page registered for the page kind (`Console/aggregate/registry.ts`) stands in for the route's page. Replaces the old `aggregate` mode: the registry and `AggregateHost` are the same mechanism; what they host changed from summary tables to blended pages. |
| `self` | the route's page blends itself (Services, Storage, Dashboards list, Observability views via the org console). |
| `sections` | fallback only: the page once per app (`severalProjectSections.tsx`), for a page with no blended version yet (extension pages). |
| `one` | a page about one object. |

### Shared primitives (`Console/blend/`, owned by the lead)

- **`AppTag`**: the app's mark and name as a small chip; optional `href` (the
  same page for that app alone). The one way an item says which app it is from.
- **`useBlendScope(props)`**: the page's blended scope from `BlendedPageProps`
  (`page`, `apps`, `mode`): `shown`, `only`/`setOnly`, the shared `env` and
  `range`/`setRange`, and the apps left out with why (`undeployed`,
  `notInEnv`, `beyondCap`). Deployed-ness and each app's environments come
  from ONE org-wide read (`useApps`: ListEnvironments + GetStatus), so the
  scope costs no request per app.
- **Strict environment**: an app without the chosen environment is not shown
  in another one (no per-app fallback to prod); it is named in `notInEnv`.
  `all` shows every environment of every app.
- **`useFanOut(shown, useOne, { page })`**: per-app reads for pages whose data
  has no multi-project backend query. Each app gets a headless probe mounted
  inside that app's own console context (`AppConsoleScope`: the same context
  `ProjectConsoleScope` builds, so the one-app hooks run unchanged: roster,
  rollback targets, promote flow). A probe publishes its memoised result into
  a map keyed by app; the page merges. Rules: `useOne` returns memoised
  values (results are compared field by field); probes mount only for
  `shown` apps, so the cap bounds the fan-out; a probe may render UI that must
  live in its app's context (a promote dialog) through `probe.node`.
- **`mergeTagged(results, pick, compare)`**: one list of `{ app, item }`,
  sorted by the page's own order (severity, time).
- **`BlendHeader`**: title, the facts line ("5 apps in prod · last 24
  hours"), the app filter and the page's controls (the range).
- **`BlendNotes`**: the left-out apps, as above.
- **Frame**: in blended/self mode the top bar's environment switch offers the
  union of the shown apps' environment names (prod first), and the console no
  longer rewrites `?env=` to the focused app's fallback.

### Fan-out discipline

- **Prefer one backend read over several projects** where the API takes
  them: `QueryScope.project_ids` (observability, delivery insights, issues,
  RUM, scores: ≤ 50), `GetTestPortfolio.projects`, `ListTestRuns.projects`,
  `ListFlakyTests.projects`, `ListDeployReleases.projects` (+
  `before_release_id` keyset), `ListDeployEnvironments.projects`,
  `ListChanges.projects`, `GetVulnerabilityPortfolio` (all vendored already:
  cp#3956, #3957, #4013, #4015, #4024). An older control plane that ignores a
  plural field is held to the named apps in the browser.
- **Fan out per app** only where no such read exists (deploy runs, rollback
  ledgers, per-app RED breakdown, secrets, users, databases, cost, runbooks).
- **Cap**: `BLEND_MAX_APPS = 12` deployed apps per page, newest deploy first;
  `?only=` always fits. A group is a handful of repos, so the cap bites only
  on "All projects".
- Reads of an app that is not deployed are never made (`useApps` says which).

### "All projects"

Uses the same blended pages (one design, not two). Its fan-out is bounded by
the cap and by deployed-ness: undeployed projects are one line, not probes.
The org-wide reads (observability with no `project_ids`, `useApps`) cover
every app regardless of the cap; per-app sections show the 12 most recently
deployed and say how many more there are.

## Per-page audit and design

"Before" is what group scope showed on 2026-12-14 (main `bdd644959f`).

| Page (kind) | Before (mode: what group scope showed) | After (blended design) | Reads |
| --- | --- | --- | --- |
| Overview (`overview`) | aggregate: KPI tiles, a row per project, "Select one project…" (`ProjectsOverview`) | **Blended Overview** (below) | org envs (`useApps`); obs `project_ids`; alerts (org); portfolio; releases `projects`; per-app probes for deploy runs, workloads (attention) and rollback targets |
| Obs Overview (`obs-overview`) | self: hands over to the org console's Overview, narrowed to the group's apps | unchanged (already one read over the group, app filter in the panel); verify `?env`/`?range` carry | org obs |
| Obs views (`obs-view`: errors, logs, traces, sessions, metrics, profiles, alerts) | self: org console view narrowed to the group | unchanged; verify | org obs |
| Dashboards (`obs-view` dashboards) | self: org list narrowed to the shell's apps | unchanged; rows tagged with `AppTag` | org dashboards |
| Runbooks (`runbooks`) | sections: the page per project | blended: one list of every app's runbook pages, tagged, by kind | per-app fan-out |
| Releases (`releases`) | sections | blended: a pipeline row per app (its env cells: release live, how far from prod), DORA strip over the group (`project_ids`), then ONE newest-first release list tagged by app with each row's live-in envs and its own actions (promote opens in its app) | `ListDeployReleases.projects`; org envs; delivery `project_ids` |
| Activity (`activity`) | sections | blended: one feed, newest first, every item tagged | `DeliveryScope` gains `projectIds` (client type only; the wire `QueryScope.project_ids` exists) else per-app fan-out merged by time |
| Services (`services`) | self: one table, a Project text column | self, polished: `AppTag` column, shared range, strict env, attention first | per-app live state (existing) |
| Storage (`storage`) | self | self; `AppTag` on buckets; strict env | existing |
| Data (`data`) | sections | blended: every app's databases in the env, tagged; opening one is that app's Data page (`?only` + `db`) | per-app fan-out |
| Auth/Users (`users`, `auth`) | sections | blended: one users list tagged by app (who can sign in to each); sign-in tab: one row per app's configuration (an object per app is the right grain here) | per-app fan-out |
| Environments (`environments`) | sections | blended: apps × environments grid, each cell the env's health, release and age, opening that env in its app; declared-not-recorded below, tagged | org envs (`useApps`) or `ListDeployEnvironments.projects` |
| Secrets (`secrets`) | sections | blended: one table of secrets in the env, tagged; "Add secret" asks which app | per-app fan-out |
| Domains (`domains`) | sections | blended: one domains table tagged by the app each serves | org domains (one read) |
| Usage (`usage`) | sections | blended: month to date and forecast over the group (sum of each app's GetProjectCost, basis kept, unpriced said), one by-category chart, a by-app split | per-app fan-out |
| Analytics / Events / Site insights | sections | blended: panels over `project_ids` (one read), with a by-app breakdown where the panel groups; Site insights pages tagged by app | obs `project_ids` |
| Experiments (`experiments`) | sections | blended: one changes list tagged by app and env; "New change" asks which app | `ListChanges.projects` |
| Vulnerabilities (`vulnerabilities`) | sections | blended: group summary (`GetVulnerabilityPortfolio`), then one findings list tagged by app | portfolio + per-app list |
| SBOMs (`sboms`) | sections | blended: one artifacts list tagged by app | per-app fan-out |
| Tests (`tests`) | aggregate: a row per project (portfolio table) | blended: the group's headline (pass rate, coverage per language: the server's totals), a Tests card per app (coverage figure and trend, as the one-app Overview's card), then latest runs and flaky tests merged and tagged | portfolio; `ListTestRuns.projects`; `ListFlakyTests.projects` |
| Tests › Coverage (`tests-coverage`) | aggregate: a row per project with a column per language | blended: totals per language, then the lowest-covered packages across apps, tagged; a package opens that app's coverage tree | portfolio + per-app coverage summary |
| Tests › Runs (`tests-runs`) | sections | blended: one runs list, newest first, tagged | `ListTestRuns.projects` |
| Tests › Flaky (`tests-flaky`) | sections | blended: one list by flake rate, tagged, state tabs kept | `ListFlakyTests.projects` |
| Extension pages (`extension`) | sections | sections (unknown shape) | n/a |
| One object: `workload`, `service`, `release`, `environment`, `dashboard`, `experiment`, `vulnerability`, `tests-run`, `tests-flaky-test`, `runbook` | one | one (unchanged) | n/a |

### The blended Overview

Top to bottom, the one-app layout with every shown app in it:

1. **Header**: "Overview", "5 apps · 81 services in prod", "2 need
   attention", the range control; the app filter.
2. **Running deploys**: every app's in-flight or failed deploys
   (`DeployRunsBanner` per app), each tagged; Watch opens it in its app.
3. **Environment health**: one cell per app for the chosen environment
   (verdict dot, release, age), like the one-app env strip with apps for
   cells; `all` shows each app's long-lived envs in its cell. From `useApps`.
4. **Requests**: the one-app `HealthStrip` over the group (`project_ids` +
   the chosen env's ids across apps): requests with its chart, error rate,
   p95, alerts firing; below it a per-app breakdown (requests, error rate,
   p95, alerts per app, sorted by requests, each a link to that app).
5. **Needs attention**: ONE list across apps, worst first, each row tagged,
   each with its own actions (Ask Reliant, Roll back `<env>` of that app to
   its previous release: the probe runs that app's rollback targets and
   promote flow), plus each app's Tests attention rows.
6. **Rail**: Recent releases across apps (newest first, tagged, "live in"),
   Tests per app (coverage and pass rate per app, one compact row each with
   its sparkline, linking to that app's Tests).
7. **Services**: the group's services strip (`OverviewServicesStrip` per app,
   tagged), linking to the blended Services page.

## What shipped (2026-12-15)

Every row of the table above is built as designed, with these differences:

- **Mode name**: `severalModeOf` answers `blended` for every registered page
  (`aggregate/registry.ts`); `sections` remains only for extension pages,
  whose shape the console does not know. The old summary frame
  (`AggregatePage`, `ProjectBreakdown`, `DrillDownHint`) is deleted.
- **Tests pages ignore deployment** (`useBlendScope(props, { needsDeploy:
  false })`): CI records runs before any release, so every app in scope is on
  them, and an app with no runs is one muted line with the command to record
  them.
- **Activity** fans out per app and merges by time: the activity read's scope
  names one project (only the delivery-insights scope takes `project_ids`).
- **Environments and Domains** ignore the top bar's environment, as their
  one-app pages do.
- **Data** leaves out key-value stores and saved views (their components read
  one app's console) and says so, pointing at each app's Data page.
- **Secrets**: "Add secret" opens the chosen app's Secrets page in the
  environment; the add dialog itself is local state of
  `EnvPage/LiveSecretsSection.tsx` (a `?add=1` would open it directly).
- **Observability** hands over to the org console carrying `?env=` (turned
  into that environment across the group's apps) and `?only=` (the org
  page's app filter); org Dashboards defaults to the group's apps. An
  environment none of those apps has is not widened to every environment:
  the page reads nothing and says so, with "Show every environment".
- **Leaving the group for one app** (`Console/blend/oneApp.tsx`): the root
  route keeps the shell's scope (`projects`, `group`, `tag`, `focus`) on
  every navigation that does not name it, so a plain link from a blended
  page to `/forge/p/<app>/…` would land on the blended page again. Every
  blended page renders inside `OneAppLinks` (`AggregateHost`, the Projects
  page's Overview, Services and Storage across apps): its links (app tags,
  rows, shared tables, create menus) drop the scope and keep their own
  search (env, the object); `useOpenOneApp` does the same imperatively. A
  link that means "this page across the group" (a tab, "All releases",
  "See runs") is a `GroupLink` (or inside `GroupLinks`).
- **Preview**: `/forge-group-console-preview?case=<page>` (dev builds) renders
  the real console for a fixture group of four apps (`fixtures/shop/
  groupWorld.ts`, `multiApp.ts`); `e2e/group-console-shots.spec.ts` captures
  every page (`GROUP_SHOTS=1`).

### Merged with main's aggregate pages (#4036, 2026-12-15)

main landed the summary pages of #3972/#3976 and the Overview scorecard
(#4057) while this work was in review. The blended pages replace them in
`aggregate/registry.ts`, and their page files are deleted (`Scorecard`,
`AggregateTable`, `MergedList`, the `*AggregatePage(s)` of Tests, Releases,
Experiments, Environments, Vulnerabilities, Usage and Analytics). What they
added underneath is kept and used:

- `useReleasesAcross` (`hooks/release-queries.ts`): the cursor guard and
  bounded skipping of unrelated pages; a full page with no cursor (a server
  that does not page) is `incomplete`, and the blended Releases page says the
  list may miss releases.
- `useChangesAcross` (`hooks/changes-queries.ts`): `"all"`, the
  TransportScope client, and `incomplete` when a server ignored `projects`;
  the blended Experiments page says so instead of "No changes yet".
- `useVulnerabilityPortfolio` and its mapping
  (`services/controlPlane/vulnerabilities/wire.ts`): the one portfolio read;
  `Security/vulnPortfolioModel.ts` keeps only the page's words.
- `Change.project` (always set), the plural reads in the shop demo, and the
  `overview-portfolio` fixture overlay.

## Backend changes

None was made: every multi-project read used is already on the wire. Additive
asks recorded for later (v1: add beside, never break):

- Observability: a `reliant.project` group-by key, so the Overview's per-app
  requests breakdown is one read instead of one per app.
- `ListDeployRuns` with `projects`, so running deploys are one read.
- `GetProjectCost` with `projects` (or an org cost by project), so Usage is
  one read.
- The activity feed's scope (`ActivityScope`) with `project_ids`, so Activity
  is one read.
- A coverage summary across projects (lowest-covered packages), so Tests ›
  Coverage needs no per-app read.
- `GetTestPortfolio` rows with a coverage trend, so the Overview's Tests card
  can draw each app's sparkline.
