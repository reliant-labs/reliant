// Copyright (c) 2026 Reliant Labs

/**
 * The ML "Recommendations" view: an INBOX (02-views §9), not a wall of
 * cards. Header numbers (open, money and GPU-hours a day, runs at risk,
 * telemetry coverage), a filter bar whose state is in the URL (`?filter`,
 * `?group`, `?q`), then one dense table grouped under category headers with
 * counts and impact, sorted by money. Coverage findings fold into one
 * "Telemetry coverage" row so they do not drown incidents. A row opens its
 * finding in a side panel (`?sel=<finding>`), where a stored answer
 * (`stored`, the findings evaluator's) can be triaged and its history read.
 */

import { Fragment, useMemo, useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import { FilterBar, FilterMenu, FilterSearch } from "@/components/forge-ui/filter_bar";
import { MlFindingCategory, type ListMlFindingsResponse, type MlFinding } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { useOrgEnvironments } from "@/hooks/apps-queries";
import { useCurrentIssueUser } from "@/hooks/observability-queries";
import { cn } from "@/lib/utils";

import { MlFrame, MlRead } from "../MlParts";
import { Chip, EmptyNote, findingStateOf, fmtAgo, fmtTime, fmtGpuHours, fmtPct, fmtUsd, KpiStrip, severityOf, StatusDot, SubjectLink, tsMs, useMl, useMlSearch, findingCategoryOf, tail } from "../kit";
import Card from "@/components/forge-ui/card";
import { NO_PRICE_SHEET } from "../Fleet/parts";
import { FindingPanel } from "./FindingPanel";
import { usePersonName } from "./FindingTriage";
import {
  activeFilterCount,
  ageMs,
  CATEGORY_SLUG_OF,
  envLabel,
  filterFindings,
  findingEnvs,
  fixKindLabel,
  groupFindings,
  impactText,
  inboxKpis,
  needsClosed,
  parseFilter,
  parseGroup,
  serializeFilter,
  sortFindings,
  type FindingGroup,
  type RecFilters,
} from "./recsModel";

export function MlRecommendationsView({ sub: _sub }: { sub: readonly string[] }) {
  const [search, setSearch] = useMlSearch();
  const filters = parseFilter(search.filter);
  const q = useMl("listMlFindings", { includeClosed: needsClosed(filters) });
  return (
    <MlFrame view="recommendations">
      <MlRead query={q} what="recommendations">
        {(data) => <Inbox data={data} filters={filters} search={search} setSearch={setSearch} />}
      </MlRead>
    </MlFrame>
  );
}

function Inbox({ data, filters, search, setSearch }: { data: ListMlFindingsResponse; filters: RecFilters; search: ReturnType<typeof useMlSearch>[0]; setSearch: ReturnType<typeof useMlSearch>[1] }) {
  const group = parseGroup(search.groupBy);
  const kpis = inboxKpis(data.findings, data.coverageRatio);
  const meId = useCurrentIssueUser().data?.id;
  const name = usePersonName();
  const shown = useMemo(() => sortFindings(filterFindings(data.findings, filters, search.q, meId), filters.sort), [data.findings, filters, search.q, meId]);
  const groups = useMemo(() => groupFindings(shown, group), [shown, group]);
  const selected = data.findings.find((f) => f.id === search.sel);
  const setFilter = (patch: Partial<RecFilters>) => setSearch({ filter: serializeFilter({ ...filters, ...patch }) });
  const assignees = [...new Set(data.findings.map((f) => f.assignee).filter(Boolean))].sort();
  const clusters = [...new Set(data.findings.flatMap((f) => f.clusterIds))].sort();
  const envNames = useEnvNames();
  const envs = findingEnvs(data.findings);
  const showEnv = envs.length > 0;
  const count = (pred: (f: MlFinding) => boolean) => filterFindings(data.findings, { ...filters, severity: undefined, category: undefined }, search.q, meId).filter(pred).length;
  return (
    <div className="space-y-4">
      <p className="text-meta text-ink-muted" data-testid="ml-recs-evaluated">
        {data.stored ? (data.evaluatedAt ? `Evaluated ${fmtAgo(tsMs(data.evaluatedAt), Date.now())} · ${fmtTime(tsMs(data.evaluatedAt))}` : "Evaluated") : "Computed on read: the findings evaluator has not recorded this organization yet, so triage is off."}
      </p>
      <KpiStrip
        testId="ml-recs-kpis"
        items={[
          { label: "Open findings", value: kpis.open, sub: `${kpis.critical} critical`, tone: kpis.critical ? "danger" : undefined },
          kpis.priced
            ? { label: "Impact", value: `${fmtUsd(kpis.usdPerDay)}/day`, sub: "money at stake, where it is known", hero: true }
            : { label: "Impact", value: "unpriced", sub: <span title={NO_PRICE_SHEET}>no price sheet: GPU time below</span> },
          { label: "GPU time", value: `${fmtGpuHours(kpis.gpuHoursPerDay)}/day`, sub: "idle, lost or slowed", hero: !kpis.priced },
          { label: "Runs at risk", value: kpis.runsAtRisk, tone: kpis.runsAtRisk ? "warning" : undefined, sub: "named by a health or training finding" },
          { label: "Telemetry coverage", value: fmtPct(kpis.coverageRatio), sub: `${kpis.coverageGaps} gaps`, href: undefined },
        ]}
      />
      <FilterBar
        label="Filter recommendations"
        active={activeFilterCount(filters, search.q)}
        onClear={() => setSearch({ filter: serializeFilter({ state: "active", sort: filters.sort }), q: undefined })}
        testId="ml-recs-filters"
        trailing={
          <>
            <FilterMenu
              label="Group"
              value={group}
              options={[
                { value: "category", label: "Category" },
                { value: "severity", label: "Severity" },
                { value: "none", label: "None" },
              ]}
              onChange={(v) => setSearch({ groupBy: v && v !== "category" ? v : undefined })}
              testId="ml-recs-group"
            />
            <FilterMenu
              label="Sort"
              value={filters.sort}
              options={[
                { value: "impact", label: "Impact" },
                { value: "severity", label: "Severity" },
                { value: "age", label: "Newest" },
              ]}
              onChange={(v) => setFilter({ sort: (v as RecFilters["sort"]) ?? "impact" })}
              testId="ml-recs-sort"
            />
          </>
        }
      >
        <FilterSearch value={search.q ?? ""} onChange={(v) => setSearch({ q: v || undefined })} placeholder="Search findings, subjects" testId="ml-recs-search" />
        <FilterMenu
          label="Severity"
          value={filters.severity}
          options={(["critical", "warning", "info"] as const).map((s) => ({ value: s, label: s[0].toUpperCase() + s.slice(1), count: count((f) => severityOf(f.severity).label.toLowerCase() === s) }))}
          onChange={(v) => setFilter({ severity: v })}
          testId="ml-recs-severity"
        />
        <FilterMenu
          label="Category"
          value={filters.category}
          options={Object.entries(CATEGORY_SLUG_OF).map(([cat, slug]) => ({ value: slug, label: findingCategoryOf(Number(cat) as MlFindingCategory).label, count: count((f) => f.category === Number(cat)) }))}
          onChange={(v) => setFilter({ category: v })}
          testId="ml-recs-category"
        />
        <FilterMenu label="Cluster" value={filters.cluster} options={clusters.map((c) => ({ value: c, label: c, count: count((f) => f.clusterIds.includes(c)) }))} onChange={(v) => setFilter({ cluster: v })} testId="ml-recs-cluster" />
        {showEnv && (
          <FilterMenu
            label="Env"
            value={filters.env}
            options={[
              ...envs.map((e) => ({ value: e, label: envLabel(e, envNames), count: count((f) => f.env === e) })),
              ...(data.findings.some((f) => !f.env) ? [{ value: "none", label: "No single env", count: count((f) => !f.env) }] : []),
            ]}
            onChange={(v) => setFilter({ env: v })}
            testId="ml-recs-env-filter"
          />
        )}
        <FilterMenu
          label="State"
          value={filters.state === "active" ? undefined : filters.state}
          options={[
            { value: "snoozed", label: "Snoozed" },
            { value: "resolved", label: "Resolved" },
            { value: "fixed", label: "Fixed" },
            { value: "dismissed", label: "Dismissed" },
            { value: "all", label: "All, closed included" },
          ]}
          onChange={(v) => setFilter({ state: (v as RecFilters["state"]) ?? "active" })}
          testId="ml-recs-state"
        />
        <FilterMenu
          label="Assignee"
          value={filters.assignee}
          options={[
            { value: "me", label: "Me", count: count((f) => !!meId && f.assignee === meId) },
            { value: "none", label: "Unassigned", count: count((f) => !f.assignee) },
            ...assignees.map((a) => ({ value: a, label: name(a), count: count((f) => f.assignee === a) })),
          ]}
          onChange={(v) => setFilter({ assignee: v })}
          testId="ml-recs-assignee"
        />
      </FilterBar>
      <Card padding="none" className="overflow-hidden" data-testid="ml-recs-inbox">
        {data.findings.length === 0 ? (
          <div className="px-4" data-testid="ml-recs-none">
            <EmptyNote>No findings: nothing to fix in the connected clusters.</EmptyNote>
          </div>
        ) : groups.length === 0 ? (
          <div className="px-4">
            <EmptyNote>Nothing matches these filters.</EmptyNote>
          </div>
        ) : (
          <InboxTable groups={groups} selected={search.sel} coverageRatio={data.coverageRatio} onOpen={(id) => setSearch({ sel: id })} showGroups={group !== "none"} env={showEnv ? (e) => envLabel(e, envNames) : undefined} />
        )}
      </Card>
      {selected && <FindingPanel finding={selected} stored={data.stored} envName={selected.env ? envLabel(selected.env, envNames) : undefined} onClose={() => setSearch({ sel: undefined })} />}
    </div>
  );
}

/** Env id → "<project>/<name>", from the org's hosted environments (empty until they answer, or with no control plane). */
function useEnvNames(): Map<string, string> {
  const envs = useOrgEnvironments().data?.envs;
  return useMemo(() => new Map((envs ?? []).map((e) => [e.id, e.project ? `${e.project}/${e.name}` : e.name])), [envs]);
}

/** `env` names a finding's env; unset when no finding carries one (an older server), so rows name none. */
function InboxTable({ groups, selected, coverageRatio, onOpen, showGroups, env }: { groups: FindingGroup[]; selected?: string; coverageRatio: number; onOpen: (id: string) => void; showGroups: boolean; env?: (env: string) => string }) {
  const [coverageOpen, setCoverageOpen] = useState(false);
  const cols = 9;
  const nowMs = Date.now();
  return (
    <div className="min-w-0 overflow-x-auto">
      <table className="w-full border-collapse text-ui" data-testid="ml-recs-table">
        <thead>
          <tr className="border-b border-border text-left text-meta text-ink-muted">
            <th className="h-8 w-8 pl-4 font-medium" aria-label="Severity" />
            <th className="h-8 w-full px-3 font-medium">Finding</th>
            <th className="h-8 px-3 text-right font-medium">Impact</th>
            <th className="h-8 px-3 font-medium">Subjects</th>
            <th className="h-8 px-3 font-medium">Fix</th>
            <th className="h-8 px-3 font-medium">State</th>
            <th className="h-8 px-3 font-medium">First seen</th>
            <th className="h-8 px-3 text-right font-medium">Age</th>
            <th className="h-8 pr-4" aria-label="Open" />
          </tr>
        </thead>
        <tbody>
          {groups.map((g) => {
            if (g.coverage) {
              return (
                <Fragment key={g.key}>
                  <tr className="h-9 cursor-pointer border-b border-border-subtle bg-surface-sunken hover:bg-ink/5" onClick={() => setCoverageOpen((v) => !v)} data-testid="ml-recs-coverage-row">
                    <td className="pl-4">{coverageOpen ? <ChevronDown className="h-3.5 w-3.5 text-ink-muted" /> : <ChevronRight className="h-3.5 w-3.5 text-ink-muted" />}</td>
                    <td colSpan={cols - 1} className="px-3 text-ui">
                      <span className="font-medium text-ink">Telemetry coverage</span>
                      <span className="text-ink-muted">
                        {" "}
                        · {g.findings.length} gap{g.findings.length === 1 ? "" : "s"} · {fmtPct(coverageRatio)} covered
                      </span>
                      {/* Folded, a critical gap (two exporters breaking each other's counters) still shows. */}
                      {g.critical > 0 && <StatusDot tone="danger" label={`${g.critical} critical`} className="ml-2 text-meta" />}
                    </td>
                  </tr>
                  {coverageOpen && g.findings.map((f) => <FindingRow key={f.id} f={f} selected={selected === f.id} onOpen={onOpen} nowMs={nowMs} env={env} />)}
                </Fragment>
              );
            }
            return (
              <Fragment key={g.key}>
                {showGroups && (
                  <tr className="h-8 border-b border-border-subtle bg-surface-sunken" data-testid={`ml-recs-group-${g.key}`}>
                    <td />
                    <td colSpan={1} className="px-3 text-meta font-medium text-ink">
                      {g.label} <span className="font-normal tabular-nums text-ink-muted">· {g.findings.length}</span>
                    </td>
                    <td className="px-3 text-right text-meta tabular-nums text-ink-muted">{g.usdPerDay > 0 ? `${fmtUsd(g.usdPerDay)}/day` : ""}</td>
                    <td colSpan={cols - 3} />
                  </tr>
                )}
                {g.findings.map((f) => (
                  <FindingRow key={f.id} f={f} selected={selected === f.id} onOpen={onOpen} nowMs={nowMs} env={env} />
                ))}
              </Fragment>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function FindingRow({ f, selected, onOpen, nowMs, env }: { f: MlFinding; selected: boolean; onOpen: (id: string) => void; nowMs: number; env?: (env: string) => string }) {
  const sev = severityOf(f.severity);
  const state = findingStateOf(f.state);
  const name = usePersonName();
  const first = f.subjects[0];
  return (
    <tr
      className={cn("h-11 cursor-pointer border-b border-border-subtle last:border-0 hover:bg-ink/5", selected && "bg-ink/5")}
      aria-selected={selected || undefined}
      onClick={(e) => {
        if ((e.target as HTMLElement).closest("a,button")) return;
        onOpen(f.id);
      }}
      data-testid={`ml-recs-row-${f.id}`}
    >
      <td className="pl-4 align-middle">
        <StatusDot tone={sev.tone} label={sev.label} hideLabel />
      </td>
      <td className="max-w-0 px-3 py-1 align-middle">
        <div className="truncate text-ui text-ink" title={f.title || f.ruleId}>
          {f.title || f.ruleId}
        </div>
        <div className="truncate text-meta text-ink-muted" title={f.summary}>
          {/* The env leads the line, so truncation never hides it. */}
          {env && f.env && (
            <span className="font-medium" title={`reliant.env.id ${f.env}`} data-testid="ml-recs-env">
              {env(f.env)}
              {" · "}
            </span>
          )}
          {f.summary}
        </div>
      </td>
      <td className="whitespace-nowrap px-3 text-right align-middle tabular-nums text-ink">{impactText(f)}</td>
      <td className="whitespace-nowrap px-3 align-middle text-meta">
        {first ? <SubjectLink subject={first} className="inline-block max-w-40 truncate align-bottom">{first.label || tail(first.id)}</SubjectLink> : "—"}
        {f.subjects.length > 1 && <span className="text-ink-muted"> +{f.subjects.length - 1}</span>}
      </td>
      <td className="whitespace-nowrap px-3 align-middle">
        <Chip>{fixKindLabel(f.fix?.kind)}</Chip>
      </td>
      <td className="whitespace-nowrap px-3 align-middle text-meta">
        <StatusDot tone={state.tone} label={`${state.label}${f.assignee ? ` · ${name(f.assignee)}` : ""}`} />
      </td>
      <td className="whitespace-nowrap px-3 align-middle text-meta tabular-nums text-ink-muted" data-testid="ml-recs-first-seen">
        {fmtTime(tsMs(f.firstSeenAt))}
      </td>
      <td className="whitespace-nowrap px-3 text-right align-middle text-meta tabular-nums text-ink-muted" data-testid="ml-recs-age">
        {fmtAge(ageMs(f, nowMs), nowMs)}
      </td>
      <td className="whitespace-nowrap pr-4 text-right align-middle">
        <button type="button" className="rounded-md px-2 py-1 text-meta text-primary-ink hover:bg-ink/5" onClick={() => onOpen(f.id)}>
          Open ›
        </button>
      </td>
    </tr>
  );
}

/** An age as "3d", "5h", "12m" (no "ago": the column says Age). */
function fmtAge(ms: number | null, nowMs: number): string {
  if (ms === null) return "—";
  return fmtAgo(nowMs - ms, nowMs).replace(" ago", "");
}
