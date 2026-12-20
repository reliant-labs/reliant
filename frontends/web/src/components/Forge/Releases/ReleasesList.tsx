// Copyright (c) 2025 Reliant Labs

/**
 * RELEASES — the project's one list of releases, with what is
 * where across environments at a glance.
 *
 *   header      the page title and the led console's one sentence.
 *   delivery    the DORA figures for the scoped environment as one StatStrip
 *               (each with the server's own definition on hover).
 *   pipeline    what is live where (liveMatrix.tsx, one row): a cell per
 *               long-lived environment, the release live there and its age,
 *               the newer releases waiting for it and Promote; the previews
 *               share one cell.
 *   table       one line per release, the same columns as across several
 *               apps (releaseListColumns): version, commit subject, Tests,
 *               Checks, where it is live, author, age, and a row menu whose
 *               actions name their environment.
 *
 * The top-bar scope (default prod) tints its column and, by default,
 * narrows the list to the releases that ran there; a segmented control
 * (or the footer's one click) shows the rest.
 */

import { lazy, Suspense, useMemo, useState, type ReactNode } from "react";
import { ArrowRight, Tag as TagIcon } from "lucide-react";

import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterMenu, FilterSearch } from "@/components/forge-ui/filter_bar";
import Link from "@/components/forge-ui/link";
import type { StatusTone } from "@/components/forge-ui/status";
import Tabs from "@/components/forge-ui/tabs";
import { DOCS, GettingStarted } from "@/components/Forge/GettingStarted";
import { ConsolePageHeader } from "../Console/severalSectionContext";
import { useDoraMetrics, useObservabilityOrg } from "@/hooks/observability-queries";
import { isChunkLoadError, staleChunkModule } from "@/lib/lazyRoute";
import { cn } from "@/lib/utils";
import type { DeliveryScope } from "@/services/controlPlane/observability/deliveryTypes";

import { formatPerDay, formatSpan } from "../Observability/deliveryScope";
import { ENV_ALL } from "../Console/envScope";
import { useConsoleNavExtras } from "../Console/consoleNavExtras";
import StatStrip, { type StatCell } from "../Console/parts/StatStrip";
import { SummaryLine } from "../Observability/Leads/leadParts";
import { DeployWithAgentButton } from "../Observability/AskReliant/AskReliant";
import { LiveCell, LiveMatrix, newerThan, type LiveMatrixColumn } from "./liveMatrix";
import {
  Note,
  PromoteTargetDialog,
  RanInToggle,
  INK_BUTTON,
  RowMenu,
  livePlacesOf,
  releaseListColumns,
  scopedLabel,
  type MenuItem,
  type ReleaseListRow,
} from "./releaseParts";
import {
  STATUS_FILTER_LABELS,
  authorsOf,
  filterRows,
  referenceEnv,
  shortVersion,
  type ChecksSummary,
  type PipelineCell,
  type ReleaseEnv,
  type ReleaseModel,
  type ReleaseRow,
  type StatusFilter,
} from "./releaseModel";
import { releasesSummary } from "./releasesSummary";
import { useReleaseData } from "./useReleaseData";
import { useReleaseTestsColumn } from "../Tests/surfaces/ReleaseTestsColumn";
import { RELEASES_TAB_LABELS, RELEASES_TABS, type DeliverySearch, type ReleasesTab } from "./deliveryModel";

// Its own chunk: uPlot and the Delivery tab load only when the tab is opened.
const DeliveryTab = lazy(() =>
  import("./DeliveryTab")
    .then((module) => ({ default: module.DeliveryTab }))
    .catch((error: unknown) => {
      if (!isChunkLoadError(error)) throw error;
      return staleChunkModule(error, "default") as unknown as { default: typeof import("./DeliveryTab").DeliveryTab };
    })
);

export interface ReleasesSearch extends DeliverySearch {
  q?: string;
  author?: string;
  status?: StatusFilter;
  /** Show every release, not only those that ran in the scoped environment. */
  every?: boolean;
  /** The deploy whose output is open in the Deploys section. */
  deploy?: string;
}

export interface PromoteRequest {
  version: string;
  env: string;
  intent: "promote" | "rollback";
}

/** What the page lets a reader do: promote (through the plan), or why not. */
export interface PromoteControl {
  onPromote: (request: PromoteRequest) => void;
  /** Set when promoting is impossible from here, with the reason; the buttons are then disabled and say so. */
  blockedReason: string | null;
}

export interface ReleasesListProps {
  project: string;
  /** The top-bar scope: an environment name or "all". */
  env: string;
  envs: ReleaseEnv[];
  envsLoading: boolean;
  search: ReleasesSearch;
  onSearch: (next: Partial<ReleasesSearch>) => void;
  releaseHref: (version: string, search?: Record<string, unknown>) => string;
  promote: PromoteControl;
  /** The scope names a local environment, which runs the working tree and has no releases by design. */
  scopeIsLocal?: boolean;
  /** This page's Delivery tab, for the DORA strip's link to it. */
  deliveryHref?: string;
}

/** The environment a mutating action targets when the scope is not one long-lived environment. */
function actionEnvOf(env: string, model: ReleaseModel): string | null {
  if (model.longEnvs.some((candidate) => candidate.name === env)) return env;
  return referenceEnv(model.longEnvs)?.name ?? null;
}

export function ReleasesList({ project, env, envs, envsLoading, search, onSearch, releaseHref, promote, scopeIsLocal = false, deliveryHref }: ReleasesListProps) {
  const data = useReleaseData(project, envs);
  const [promoting, setPromoting] = useState<string | null>(null);
  const model = data.model;

  const scopedEnv = envs.find((candidate) => candidate.name === env) ?? null;
  const everyRelease = env === ENV_ALL || !!search.every;
  const rows = useMemo(
    () =>
      model
        ? filterRows(model.rows, { env, everyRelease, query: search.q ?? "", author: search.author, status: search.status })
        : [],
    [model, env, everyRelease, search.q, search.author, search.status]
  );
  const hiddenByScope = useMemo(
    () => (model && !everyRelease ? filterRows(model.rows, { env, everyRelease: true, query: search.q ?? "", author: search.author, status: search.status }).length - rows.length : 0),
    [model, everyRelease, env, search.q, search.author, search.status, rows.length]
  );
  const bases = useMemo(() => new Map(model?.pipeline.map((cell) => [cell.env.name, cell.base]) ?? []), [model]);
  // The Tests column (Tests/surfaces): shown once the newest release's tests answer; never on a control plane without them.
  const testsColumn = useReleaseTestsColumn<ReleaseListRow>(project, model?.rows[0]?.release.version);

  const loading = envsLoading || data.releases.isLoading;
  // No "Cut release" action, though the mockup draws one: a release is cut by
  // `forge env deploy` / `forge release cut` from the checkout, and there is no
  // console flow that cuts without deploying (the mockup's button only says so
  // in a toast). Deploying lives on each environment's page.
  const { subtitle, intro, led, releasesExplainer } = useConsoleNavExtras();
  const tab: ReleasesTab = search.tab === "delivery" ? "delivery" : "releases";
  // The led console's one sentence: what the scope runs, who promoted it, and what its checks said.
  const summary = led && model ? releasesSummary(model, env === ENV_ALL ? null : env) : null;
  const header = (
    <>
      <ConsolePageHeader
        density={led ? "compact" : undefined}
        title="Releases"
        // The one sentence under the title row: the led summary once it is known, the page's subtitle until then.
        subtitle={summary ? undefined : (subtitle?.("releases") ?? undefined)}
        controls={
          led && releasesExplainer ? (
            <Link
              href={releasesExplainer.href}
              className="group inline-flex min-h-8 shrink-0 items-center gap-1 text-sm font-medium text-primary-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              data-testid="releases-explainer"
            >
              {releasesExplainer.label}
              <ArrowRight className="h-3.5 w-3.5 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
            </Link>
          ) : undefined
        }
        below={summary ? <SummaryLine tone={summary.tone}>{summary.text}</SummaryLine> : undefined}
        className="mb-0"
      />
      {intro?.("releases")}
      <Tabs
        tabs={RELEASES_TABS.map((id) => ({ id, label: RELEASES_TAB_LABELS[id] }))}
        activeTab={tab}
        onChange={(id) => onSearch({ tab: id === "delivery" ? "delivery" : undefined })}
        ariaLabel="Releases"
      />
    </>
  );

  if (tab === "delivery") {
    return (
      <div className="space-y-4" data-testid="releases" data-state="delivery">
        {header}
        <Suspense fallback={<p className="text-meta text-ink-muted" data-testid="delivery-loading">Loading delivery figures…</p>}>
          <DeliveryTab project={project} env={env} envs={envs} search={search} onSearch={onSearch} releaseHref={releaseHref} />
        </Suspense>
      </div>
    );
  }

  if (data.releases.error) {
    return (
      <div className="space-y-6" data-testid="releases" data-state="error">
        {header}
        <Card className="space-y-3" data-testid="releases-error">
          <p className="text-sm font-medium text-ink">The release ledger could not be read</p>
          <p className="text-sm text-ink-muted">
            {(data.releases.error as Error).message || "The control plane did not answer."} Nothing is wrong with the releases themselves; this
            page could not ask for them.
          </p>
          <button
            type="button"
            onClick={() => void data.releases.refetch()}
            className="inline-flex h-8 items-center rounded-md border border-border bg-surface px-3 text-sm font-medium text-ink hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {data.releases.isFetching ? "Retrying…" : "Try again"}
          </button>
        </Card>
      </div>
    );
  }

  if (!loading && model && model.rows.length === 0) {
    return (
      <div className="space-y-6" data-testid="releases" data-state="empty">
        {header}
        <GettingStarted
          testId="releases-getting-started"
          icon={<TagIcon className="h-4 w-4" />}
          title="No releases yet"
          about={`Releases lists every build of ${project} Reliant has recorded: the commit it came from, what it changed, which environments run it, and how each promotion went.`}
          agent={<DeployWithAgentButton env={env === ENV_ALL || !scopedEnv ? null : env} forgeProject={project} />}
          steps={[
            {
              text: "Deploy from your checkout. It builds, cuts a release, deploys it, and the release appears here.",
              command: `reliant forge env deploy ${env === ENV_ALL || !scopedEnv ? "<env>" : env}`,
            },
            {
              text: "Promote that release to the next environment: exactly what staging runs, with nothing rebuilt.",
              command: "reliant forge env deploy prod --from staging",
            },
          ]}
          docs={{ href: DOCS.deploys, label: "How environments and deploys work" }}
        >
          <p>
            A release is cut the first time {project} is deployed through Reliant. A local environment (reliant forge env up) runs your working tree
            and never has releases.
          </p>
        </GettingStarted>
      </div>
    );
  }

  const authors = model ? authorsOf(model.rows) : [];
  const filtered = !!(search.q || search.author || search.status);
  /** How many rows a menu option keeps: the other filters as they are, this one set to the option. */
  const countWith = (change: { author?: string; status?: StatusFilter }) =>
    model
      ? filterRows(model.rows, { env, everyRelease, query: search.q ?? "", author: search.author, status: search.status, ...change }).length
      : 0;

  return (
    <div className="space-y-4" data-testid="releases" data-state={loading ? "loading" : "ready"}>
      {header}

      <DeliveryFacts project={project} env={env} scopedEnv={scopedEnv} trendHref={deliveryHref} />

      {loading || !model ? <PipelineSkeleton /> : <Pipeline model={model} env={env} releaseHref={releaseHref} promote={promote} />}

      {data.ledgerFailed.length > 0 && (
        <Note tone="warning" testId="releases-ledger-failed">
          The promotion history of {data.ledgerFailed.join(", ")} could not be read, so the list shows only what is live there now, not what
          ran before.
        </Note>
      )}

      <div className="space-y-3">
        <FilterBar
          label="Filter releases"
          active={[search.q, search.author, search.status].filter(Boolean).length}
          onClear={() => onSearch({ q: undefined, author: undefined, status: undefined })}
          testId="releases-toolbar"
        >
          <FilterSearch
            value={search.q ?? ""}
            onChange={(q) => onSearch({ q: q || undefined })}
            placeholder="Filter releases"
            label="Filter releases by version, sha or subject"
            className="sm:min-w-64"
            testId="releases-filter"
          />
          {env !== ENV_ALL && <RanInToggle env={env} every={everyRelease} onChange={(every) => onSearch({ every: every || undefined })} testId="releases-chip-env" />}
          {!led && <FilterMenu
            label="Author"
            value={search.author}
            options={authors.map((author) => ({ value: author, label: author, count: countWith({ author }) }))}
            onChange={(author) => onSearch({ author })}
            testId="releases-chip-author"
          />}
          {!led && <FilterMenu
            label="Status"
            value={search.status}
            options={(Object.keys(STATUS_FILTER_LABELS) as StatusFilter[]).map((status) => ({ value: status, label: STATUS_FILTER_LABELS[status], count: countWith({ status }) }))}
            onChange={(status) => onSearch({ status: status as StatusFilter | undefined })}
            testId="releases-chip-status"
          />}
        </FilterBar>

        <ReleaseTable
          model={model}
          rows={rows}
          loading={loading}
          env={env}
          releaseHref={releaseHref}
          testsColumn={testsColumn}
          menuFor={(row) => (model ? rowMenu(row, model, env, bases, promote, setPromoting, releaseHref) : [])}
          empty={
            filtered ? (
              <>
                No release matches these filters.{" "}
                <button type="button" className={INK_BUTTON} onClick={() => onSearch({ q: undefined, author: undefined, status: undefined })}>
                  Clear them
                </button>
              </>
            ) : scopeIsLocal ? (
              <span data-testid="releases-local-env">
                {env} runs locally from your working tree (forge env up), so it never has releases.{" "}
                <button type="button" className={INK_BUTTON} onClick={() => onSearch({ every: true })}>
                  Show every release
                </button>
              </span>
            ) : (
              <>
                No release has run in {env} yet.{" "}
                <button type="button" className={INK_BUTTON} onClick={() => onSearch({ every: true })}>
                  Show every release
                </button>
              </>
            )
          }
          footer={
            !everyRelease && hiddenByScope > 0 ? (
              <>
                Showing the releases that ran in {env}.{" "}
                <button type="button" className={INK_BUTTON} onClick={() => onSearch({ every: true })} data-testid="releases-show-hidden">
                  Show {hiddenByScope} more that never did
                </button>
              </>
            ) : null
          }
        />
      </div>

      {promoting && model && (
        <PromoteTargetDialog
          version={promoting}
          envs={model.longEnvs}
          bases={bases}
          initialEnv={env}
          onCancel={() => setPromoting(null)}
          onConfirm={(target) => {
            setPromoting(null);
            promote.onPromote({ version: promoting, env: target, intent: "promote" });
          }}
        />
      )}
    </div>
  );
}

function rowMenu(
  row: ReleaseRow,
  model: ReleaseModel,
  env: string,
  bases: ReadonlyMap<string, string | null>,
  promote: PromoteControl,
  openPromote: (version: string) => void,
  releaseHref: ReleasesListProps["releaseHref"]
): MenuItem[] {
  const version = row.release.version;
  const target = actionEnvOf(env, model);
  const base = target ? (bases.get(target) ?? null) : null;
  const rank = (v: string | null) => (v ? model.rows.findIndex((candidate) => candidate.release.version === v) : -1);
  const blocked = promote.blockedReason ?? undefined;
  const items: MenuItem[] = [
    { label: "Promote to…", disabled: !!blocked, hint: blocked, testId: "release-menu-promote", onSelect: () => openPromote(version) },
  ];
  // Rolling back is promoting an OLDER release than the one live there. When
  // the live release is outside the loaded list (rank -1) nothing here is
  // known to be older than it, so no rollback is offered.
  if (target && base && rank(base) >= 0 && rank(version) > rank(base)) {
    items.push({
      label: `Roll back ${target} to this`,
      detail: `now ${shortVersion(base)}`,
      disabled: !!blocked,
      hint: blocked,
      testId: "release-menu-rollback",
      onSelect: () => promote.onPromote({ version, env: target, intent: "rollback" }),
    });
  }
  if (target && base && base !== version) {
    items.push({
      label: `Compare with ${target}`,
      detail: shortVersion(base),
      testId: "release-menu-compare",
      href: releaseHref(version, { tab: "changes", base }),
    });
  }
  return items;
}

// ── Delivery facts (DORA) ───────────────────────────────────────────────────

const DORA_DAYS = 30;

function DeliveryFacts({ project, env, scopedEnv, trendHref }: { project: string; env: string; scopedEnv: ReleaseEnv | null; trendHref?: string }) {
  const org = useObservabilityOrg();
  const scope = useMemo(
    () => (org.orgId ? { orgId: org.orgId, projectId: project, envIds: env === ENV_ALL || !scopedEnv ? [] : [scopedEnv.id] } : null),
    [org.orgId, project, env, scopedEnv]
  );
  return <DeliveryStrip scope={scope} where={env === ENV_ALL ? "all environments" : env} loading={org.isLoading} trendHref={trendHref} />;
}

const percent = (rate: number) => `${rate < 0.1 && rate > 0 ? (rate * 100).toFixed(1) : Math.round(rate * 100)}%`;

/**
 * The DORA figures of a delivery scope as one StatStrip: one project's
 * (above), or several apps' at once (DeliveryScope.projectIds: the blended
 * Releases page). Each label carries the server's own definition on hover.
 */
export function DeliveryStrip({
  scope,
  where,
  loading = false,
  trendHref,
}: {
  scope: DeliveryScope | null;
  where: string;
  loading?: boolean;
  /** The Delivery tab, where these figures are drawn over time: the strip links there when set. */
  trendHref?: string;
}) {
  // 0: each environment's own failure window (its DORA policy's; 24 hours without one). A number would override them all.
  const dora = useDoraMetrics(scope, DORA_DAYS, 0);
  const pending = loading || dora.isLoading;
  if (!pending && !dora.data) {
    return (
      <p className="text-meta text-ink-muted" data-testid="releases-dora-unavailable" title={(dora.error as Error | null)?.message}>
        Delivery figures for {where} are unavailable right now.
      </p>
    );
  }
  const data = pending ? null : dora.data!;
  const df = data?.deploymentFrequency;
  const lt = data?.leadTime;
  const cfr = data?.changeFailureRate;
  const ttr = data?.timeToRestore;
  const alerts = data?.alertTimeToRestore ?? null;
  // What the deployment count leaves out, said where the count is.
  const notCounted = df ? [df.rollbacks && `${df.rollbacks} rollback${df.rollbacks === 1 ? "" : "s"}`, df.reapplies && `${df.reapplies} re-apply`].filter(Boolean) : [];
  const restored = !!ttr && (ttr.failures > 0 || ttr.ongoing > 0 || (!!alerts && alerts.failures > 0));
  // A failed change nothing has replaced yet (a policy counting regressions or alerts) is ongoing, kept out of the median.
  const ongoing = [ttr?.ongoing && `${ttr.ongoing} failed change${ttr.ongoing === 1 ? "" : "s"} still running`, alerts?.ongoing && `${alerts.ongoing} alert${alerts.ongoing === 1 ? "" : "s"} ongoing`].filter(Boolean);
  const cells: StatCell[] = [
    {
      id: "deployments",
      label: <span title={df ? `${df.definition} ${formatPerDay(df.perDay)}.` : undefined}>Deployments</span>,
      hint: `to ${where}, ${DORA_DAYS} days`,
      figure: df ? df.deployments : null,
      detail: df ? `${formatPerDay(df.perDay)}${notCounted.length ? `; not counted: ${notCounted.join(", ")}` : ""}` : undefined,
      link: trendHref ? { label: "Trend and value stream", href: trendHref } : undefined,
    },
    {
      id: "lead-time",
      label: <span title={lt?.definition}>Lead time</span>,
      hint: "median",
      figure: lt ? (lt.medianMs == null ? "—" : formatSpan(lt.medianMs)) : null,
      detail: lt?.unknownChanges ? `${lt.unknownChanges} deployments recorded no commit time` : undefined,
    },
    {
      id: "change-failure",
      label: <span title={cfr?.definition}>Change failure</span>,
      figure: cfr ? (cfr.rate == null || !cfr.changes ? "—" : percent(cfr.rate)) : null,
      detail: cfr?.changes ? `${cfr.failedChanges} of ${cfr.changes} deployments` : undefined,
    },
  ];
  if (restored) {
    cells.push({
      id: "restore",
      label: <span title={[ttr!.definition, alerts && `From alerts: ${alerts.failures ? formatSpan(alerts.medianMs) : "nothing resolved"}${alerts.ongoing ? `, ${alerts.ongoing} ongoing` : ""}.`].filter(Boolean).join(" ")}>Time to restore</span>,
      hint: "median",
      figure: formatSpan(ttr!.failures > 0 ? ttr!.medianMs : (alerts?.medianMs ?? null)),
      detail: ongoing.length ? ongoing.join(", ") : undefined,
    });
  }
  return <StatStrip cells={cells} label={`Delivery to ${where}, last ${DORA_DAYS} days`} testId="releases-dora" />;
}

// ── Pipeline strip ──────────────────────────────────────────────────────────

function relationText(cell: PipelineCell): string {
  const r = cell.relation;
  switch (r.kind) {
    case "current":
      return "the newest release";
    case "newer":
      return `${r.count} newer ${r.count === 1 ? "release" : "releases"} not here`;
    case "behind":
      return `${r.count} behind ${r.of}`;
    case "ahead":
      return `${r.count} ahead of ${r.of}`;
    case "unknown":
      return cell.base ? "older than the releases listed" : "nothing deployed yet";
  }
}

/** What an environment's dot says: the checks of the release live there. */
function checksTone(checks: ChecksSummary | null | undefined): { tone: StatusTone; label: string } {
  if (!checks || !checks.total) return { tone: "neutral", label: "No checks recorded" };
  if (checks.failed > 0) return { tone: "danger", label: `Checks: ${checks.failed} of ${checks.total} failed` };
  return checks.passed === checks.total ? { tone: "success", label: `Checks: ${checks.total} passed` } : { tone: "neutral", label: `Checks: ${checks.passed} of ${checks.total} passed` };
}

const PREVIEWS = "previews";

/**
 * What is live where, for one app: a column per long-lived environment (the
 * console's What's live where matrix, liveMatrix.tsx, one row), each cell the
 * release live there and its age, the newer releases waiting for it and
 * Promote; the previews share one column. Without `promote` (a page with no
 * promote flow), Promote opens the release's page, which promotes.
 */
export function Pipeline({
  model,
  env,
  releaseHref,
  promote = null,
}: {
  model: ReleaseModel;
  env: string;
  releaseHref: ReleasesListProps["releaseHref"];
  promote?: PromoteControl | null;
}) {
  if (model.pipeline.length === 0 && model.previews.length === 0) return null;
  const versions = model.rows.map((row) => row.release.version);
  const newest = versions[0];
  const byEnv = new Map(model.pipeline.map((cell) => [`env:${cell.env.name}`, cell]));
  const columns: LiveMatrixColumn[] = [
    ...model.pipeline.map((cell) => ({ key: `env:${cell.env.name}`, label: cell.env.name, selected: cell.env.name === env })),
    ...(model.previews.length > 0 ? [{ key: PREVIEWS, label: "previews", selected: model.previews.some((candidate) => candidate.name === env) }] : []),
  ];
  return (
    <LiveMatrix
      fill
      label="What is live where"
      testId="releases-pipeline"
      columns={columns}
      rows={[{ key: "pipeline" }]}
      cellTestId={(_, column) => `pipeline-${column.key === PREVIEWS ? "preview-aggregate" : byEnv.get(column.key)!.env.name}`}
      cell={(_, column) => {
        if (column.key === PREVIEWS) {
          return (
            <span className="truncate text-ink" title={model.previews.map((preview) => preview.name).join(", ")}>
              {model.previews.length} running
            </span>
          );
        }
        const cell = byEnv.get(column.key)!;
        const row = cell.base ? model.rows.find((candidate) => candidate.release.version === cell.base) : undefined;
        const dot = checksTone(row?.checks);
        const newer = newerThan(versions, cell.base);
        const blocked = promote?.blockedReason ?? null;
        const title = [
          relationText(cell),
          cell.base && (cell.by ? `promoted by ${cell.by}` : "promoted"),
          cell.followUps[0] && `${scopedLabel(cell.followUps[0].targets)} on a scoped release (${cell.followUps.map((f) => `${shortVersion(f.version)}: ${f.targets.join(", ")}`).join("; ")})`,
        ]
          .filter(Boolean)
          .join(" · ");
        return (
          <LiveCell
            version={cell.base}
            href={cell.base ? releaseHref(cell.base) : undefined}
            at={cell.at}
            tone={cell.relation.kind === "behind" ? "warning" : dot.tone}
            statusLabel={cell.relation.kind === "behind" ? relationText(cell) : dot.label}
            newer={newer}
            title={title}
            empty="No release"
            promote={
              newest && newer
                ? {
                    title: `Promote ${shortVersion(newest)} to ${cell.env.name}`,
                    onClick: promote ? () => promote.onPromote({ version: newest, env: cell.env.name, intent: "promote" }) : undefined,
                    href: promote ? undefined : releaseHref(newest),
                    blockedReason: blocked,
                    testId: `pipeline-promote-${cell.env.name}`,
                  }
                : null
            }
          />
        );
      }}
    />
  );
}

export function PipelineSkeleton() {
  return (
    <div className="grid grid-cols-3 overflow-hidden rounded-xl border border-border bg-surface" aria-hidden="true" data-testid="releases-pipeline-loading">
      {[0, 1, 2].map((i) => (
        <div key={i} className={cn("space-y-2 px-4 py-2.5", i > 0 && "border-l border-border-subtle")}>
          <div className="h-3 w-10 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
          <div className="h-4 w-40 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
        </div>
      ))}
    </div>
  );
}

// ── Table ───────────────────────────────────────────────────────────────────

function ReleaseTable({
  model,
  rows,
  loading,
  env,
  releaseHref,
  menuFor,
  empty,
  footer,
  testsColumn = null,
}: {
  model: ReleaseModel | null;
  rows: ReleaseRow[];
  loading: boolean;
  env: string;
  releaseHref: ReleasesListProps["releaseHref"];
  menuFor: (row: ReleaseRow) => MenuItem[];
  empty: ReactNode;
  footer: ReactNode;
  /** The Tests column, after the subject; null while it does not show. */
  testsColumn?: DataTableColumn<ReleaseListRow> | null;
}) {
  const longEnvs = model?.longEnvs ?? [];
  const data = rows.map((row): ReleaseListRow => ({ key: row.release.version, version: row.release.version, release: row.release, row, live: livePlacesOf(row, longEnvs) }));
  const columns = releaseListColumns<ReleaseListRow>({
    env,
    tests: testsColumn,
    menu: (r) => <RowMenu label={`Actions for ${r.version}`} items={menuFor(r.row!)} testId={`release-menu-${r.version}`} />,
  });
  return (
    <Card padding="none" className="overflow-hidden">
      <div data-testid="releases-table">
        <DataTable<ReleaseListRow>
          flush
          stacked
          ariaLabel="Releases"
          columns={columns}
          data={data}
          loading={loading}
          pageSize={6}
          emptyMessage={<span data-testid="releases-empty-filtered">{empty}</span>}
          getRowKey={(r) => r.version}
          getRowHref={(r) => releaseHref(r.version)}
          getRowLabel={(r) => `${r.release.subject || "No commit subject recorded"} · ${r.version}`}
          getRowProps={(r) => ({ "data-testid": `release-row-${r.version}` })}
        />
      </div>
      {footer && (
        <div className="border-t border-border-subtle px-4 py-2.5 text-meta text-ink-muted" data-testid="releases-footer">
          {footer}
        </div>
      )}
    </Card>
  );
}
