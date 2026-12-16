# The group console: a group of apps is one app

## Owner's correction, 2026-12-16 (supersedes the 2026-12-14 "blended" design)

> "I literally want it to be the exact same view as if it was a single project
> or a single app. Remember, a single app can have multiple services in it.
> Merge those together into the same exact view as the single project view."

When the shell's scope is a project group (`?group=<id>`), a tag lens
(`?tag=`), a chosen several (`?projects=a,b`) or every project
(`?projects=all`), the console is **one app whose services, workers,
databases, releases, environments, secrets, domains, tests, costs… are the
union of its members'**. That is what a single app with many services already
is, so it is shown the same way:

- **The same page components.** Every console page is the one-app page,
  rendered unchanged. There are no group pages, no "blended" or "aggregate"
  components, no per-app sections.
- **The same chrome.** Same nav, tabs, headers, charts, tables and columns.
  The environment switch offers the union of the members' environment names.
- **No group-only UI.** No app chips or app columns, no "5 apps in prod" line,
  no "Not deployed: a, b" line, no in-page app filter, no "select one
  project". A member that is not deployed, or has no such environment,
  contributes nothing — exactly like a service that does not exist.
- **Name collisions are the one visible difference.** Where a one-app page
  shows a service, workload, job, release version or secret name, the group
  shows that name; only when two members use the same name is it qualified
  (`blog/api`, `billing/v1.8.3`, `shop/DATABASE_URL`) in that same cell.
- **Actions act on the owning member, invisibly.** Promote, roll back, set or
  delete a secret, open a service, a workload or a release: the row's own app,
  through that app's existing flow. A whole-page action with no single owner
  (Delete app, Add secret, Add domain, New change) asks which app with one
  added field (`AppPickerField`) in the dialog the one-app page already opens.
- **A page about one object** (a workload, a service, a release, an
  environment, a change, a test run, a runbook, a member's own dashboard) is
  one app's page, exactly as in one-app mode; a merged list links each row to
  its own app's object page. A built-in dashboard and an advisory are the
  set's: a built-in is listed once and opens over every member, and an
  advisory lists its occurrences in every member.
- **Per-instance pages switch, never repeat** (owner, 2026-12-16, round 3).
  Data, Auth, Storage and ML show one instance at a time (a database, an
  auth instance, a bucket, an inference service). The group uses exactly the
  switcher the one-app page uses when one app has several instances; it just
  has more entries, qualified `app/name` only on a collision. Where the
  one-app page had no switcher, one was added that serves both a single app
  with several instances and a group. No panel repeats once per app.

## Architecture: the data layer is app-set-aware, the pages are not

The rejected 2026-12-14 design (reliant#4553) rendered separate "blended"
pages through an aggregate registry with `AppTag`, `BlendHeader`,
`BlendNotes`, `?only=` and per-app `useFanOut` probes. All of it is deleted.
What was kept is the data plumbing underneath: the plural backend reads and
the per-app reads, now behind the one-app hooks.

Alternatives weighed:

1. **Fan-out the page** (render each one-app page per app and stitch the DOM):
   rejected, it is the stacked sections the owner rejected twice.
2. **A parallel set of group pages fed by merged data**: rejected, it is the
   blended design under another name; two pages per kind drift.
3. **Make the console context a set and the hooks set-aware** (chosen): the
   pages already read everything through a handful of hooks keyed by the
   console's app and its environment ids. If those hooks answer for the set in
   the one-app shapes, every page shows the union with no page change, and a
   new page is right over a group by construction.

### The set (`src/hooks/appSet.tsx`)

`ConsoleAppSetScope` (`Console/consoleAppSet.tsx`), mounted by
`ConsoleLayout`, publishes an `AppSetContext` while the shell shows several
apps and the page is a list page. One app is no set (`useAppSet()` is null),
and every helper below is then the identity: one-app behaviour is unchanged.

- **The focus stands for the set.** The URL's app (`/forge/p/<focus>/…`) is
  kept; any read naming the focus covers every member (`useAppsOf(focus)`).
- **Members**: the shell's apps, each once, at most `APP_SET_MAX = 12` (the
  most recently deployed first). The cap is an internal performance bound and
  is never mentioned on a page.
- **Environments merge by name.** The set's roster (`useLiveView(focus)`) has
  one environment per name with the synthetic id `appset:<name>`, reading as
  the member that moved last, with the worst rollout phase of any member.
  A synthetic id never reaches the wire: `expandEnvIds` turns it into the
  members' ids; `canonicalEnvId` maps a member id in an answer back;
  `appOfEnvId` says whose it is.
- **Names**: `naming` records which members use each workload name and each
  release version (from the set's ListWorkloads and each member's releases).
  `qualify` shows a colliding name as `app/name`; `ownerOf` reads it back to
  the member and the name that member knows.

### The hooks

| Read | Over a set |
| --- | --- |
| Live view / roster (`useLiveView`, `useForgeRoster`) | each member's GetLiveView, merged by env name |
| Observability (`useWorkloads`, `useServiceOverview`, logs, traces, metrics, panels, signals, issues, delivery, release health…) | one read with `QueryScope.project_ids` (≤ 50) and the members' env ids (`useSetScope`); answers mapped to the merged env ids and qualified names (`appSetTransforms.ts`); the service overview is split by `reliant.env.id` so each row has one owner |
| Alerts | the org read, alert env ids mapped to the merged ones; each alert carries its member (`AlertInstance.app`) for its rollback and runbook |
| Logs, traces, profiles, sessions by service | a picked name reads its owning member alone (`useOwnedScope`); on a collision the picker and rows show `app/name` |
| Data, Auth, Storage, ML instances | the one-app switcher, with every member's instances (`app/name` on a collision) |
| Deploy status / shapes / promotions (`useCloudEnvStatuses`, `useEnvironmentShape(s)`, `useEnvPromotions`) | per member env, merged into the one env's shape |
| Releases, deploy runs (`useProjectReleases`, `useDeployRuns`) | per member (`useOneOrSet`), merged newest first, versions qualified on collision |
| Tests (`useTestSummary`, `useTestRuns`, `useFlakyTests`) | summary per member merged; runs and flaky one read with `projects` |
| Managed secrets | per member env, names qualified on collision; writes resolve the member env from the shown name |
| Activity, changes, vulnerabilities, domains, identities, databases, buckets, cost, dashboards, runbooks | see each hook: plural read where the API has one, else `useOneOrSet` fan-out into the same shape |

`useOneOrSet(apps, optionsFor, merge)` (`appSetQueries.ts`) is the general
form: for one app it is the one-app query; over a set it runs that same query
per member (the one-app cache entries) and merges into the same shape.

### Actions

- `href(page, search, app?)` in the console context resolves a link to one
  object to its owning member (`resolveTarget`): `blog/api`'s service opens
  `/forge/p/blog/services/api`.
- Promote and roll back carry the release's member (`PromoteRequest.app`, or
  from the qualified version); the plan dialog runs against that member's
  checkout. Each member's environment rolls back on its own
  (`OverviewRollback.targetOf`).
- `MemberConsole app=…` renders a region as one member's own console (its
  context, no set) where a one-app flow reads the console context.
- `AppPickerField` is the one field a whole-page action adds.

### Old URLs

`?only=<app>` (a link from the blended design) narrows the set to that app,
which is that app's own console: the console moves there. `?group=`,
`?projects=`, `?tag=` keep working as the shell's scope. The Dashboards list's
own group filter moved from `?group=` (which collided with the shell's group)
to `?section=`.

### Preview

`/forge-group-console-preview?case=<page>` (dev builds) renders the real
console for the fixture group Storefront (`fixtures/shop/groupWorld.ts`:
shop, billing, search deployed; ledger not). `&world=split` tells shop's three
services one per app (`multiApp.ts SPLIT_KEEP`), so the group is directly
comparable with one app (`&scope=shop`).

## Where the group still differs from one app (2026-12-16, round 3)

Every console page was rendered for one app with several services and for
the fixture group, side by side (`groupIsOneApp*.test.tsx` holds one test per
page). What is left is the honest shape of data that belongs to one app; none
adds group UI.

- **Coverage** shows the console's (URL) app's report, and the Tests
  overview's coverage figure is that same app's. A report is one commit of
  one repository; the page's commit, base and lane pickers choose that
  repository's commits, and trees of different repositories do not merge.
  Runs and flaky counts are the set's.
- **A patch over findings of several apps** is refused with one sentence: a
  patch is one run opening one pull request in one repository. The findings
  list and an advisory's page are the set's (one row per advisory and
  package, every member's artifacts and occurrences).
- **ML's fleet, queues, recommendations and setup** are the org's GPUs, the
  same page for one app and for a group; the project reads (runs,
  experiments, eval suites, models, inference services) are the set's.
- **The 12-app cap** (`APP_SET_MAX`) is silent: beyond it, the least
  recently deployed apps are not read.

## Backend asks (additive, v1: add beside, never break)

- `ListDeployRuns.projects`, `GetProjectCost.projects`, `ActivityScope.project_ids`,
  `GetLiveView.projects`: each would turn a per-member fan-out into one read.
- `GetTestSummary.projects`: one summary over several projects.
