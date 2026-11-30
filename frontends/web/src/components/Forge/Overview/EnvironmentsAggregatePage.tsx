// Copyright (c) 2026 Reliant Labs

/**
 * Environments across several projects: the console's aggregate page for
 * `environments` (Console/aggregate/registry.ts). A projects × environments
 * grid from ONE ListEnvironments read (hooks/release-queries.ts
 * useEnvironmentsAcross; ListEnvironments.projects, control-plane#4015, or
 * the org's for every project), held to the projects in scope
 * (environmentsGridModel.ts).
 *
 * A row is a project, the whole row opening its Environments page; a column
 * is an environment name (dev, staging, prod… in lifecycle order); a cell is
 * what that project's environment of that name records — deployed, not
 * deployed yet, or on hold. Previews share one column, a count per project.
 * The pinned "All projects" row counts, per column, the projects deployed
 * there; a project with no environment folds into one row.
 *
 * The grid shows what the control plane RECORDS, not what it observes: each
 * environment's health, its last deploy and its release check are read per
 * environment on the one-project page, which the subtitle names.
 */

import { createContext, useContext, useMemo } from "react";
import { Layers, Lock } from "lucide-react";

import Status, { type StatusTone } from "@/components/forge-ui/status";
import { useEnvironmentsAcross } from "@/hooks/release-queries";

import { AggregatePage, ProjectBreakdown, type BreakdownColumn, type ProjectAccess } from "../Console/aggregate/AggregatePage";
import { Cell, DASH, projectsWord } from "../Console/aggregate/AggregateTable";
import { ListNote, MergedLoading, MergedReadFailed } from "../Console/aggregate/MergedList";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { StateFrame } from "../Observability/ObsStates";
import { ENV_CELL_MEANS, ENV_CELL_WORDS, environmentsGrid, type EnvCell, type EnvCellState, type EnvironmentsGrid } from "./environmentsGridModel";

const TONE: Record<EnvCellState, StatusTone> = {
  deployed: "neutral",
  "not-deployed": "neutral",
  "on-hold": "warning",
};

const GridContext = createContext<EnvironmentsGrid | null>(null);

/** The aggregate Environments: every project in scope against every environment name any of them has. */
export function EnvironmentsAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const names = useMemo(() => apps.map((app) => app.app), [apps]);
  const envs = useEnvironmentsAcross(names, mode);
  const grid = useMemo(() => (envs.data ? environmentsGrid(envs.data, apps) : null), [envs.data, apps]);
  return (
    <AggregatePage
      title="Environments"
      mode={mode}
      count={apps.length}
      coverage="as the control plane records them"
      more="One project's page shows each environment's health, its last deploy and whether its release proved good."
      testId="environments-aggregate"
    >
      {envs.tooMany ? (
        <ListNote testId="aggregate-too-many">One grid covers at most 50 projects. Choose 50 or fewer to see their environments together.</ListNote>
      ) : envs.error && !envs.data ? (
        <MergedReadFailed error={envs.error} subject="these projects' environments" onRetry={() => void envs.refetch()} retrying={envs.isFetching} testId="environments-aggregate-failed" />
      ) : !grid ? (
        <MergedLoading />
      ) : grid.columns.length === 0 && !grid.previews ? (
        <StateFrame testId="environments-aggregate-empty" icon={<Layers className="h-4 w-4" />} title="No environments recorded yet">
          <p>None of these projects has an environment the control plane records. Select one project to see how to deploy its first.</p>
        </StateFrame>
      ) : (
        <EnvironmentsTable grid={grid} apps={apps} page={page} />
      )}
    </AggregatePage>
  );
}

/** A project with no environment of its own: its row folds. */
function hasNone(grid: EnvironmentsGrid, project: SeveralApp): boolean {
  return !grid.cells.get(project.app) && (grid.previewsOf.get(project.app) ?? []).length === 0;
}

function EnvironmentsTable({ grid, apps, page }: { grid: EnvironmentsGrid; apps: readonly SeveralApp[]; page: AggregatePageProps["page"] }) {
  const columns = useMemo<BreakdownColumn[]>(
    () => [
      ...grid.columns.map((name): BreakdownColumn => ({ header: <span data-testid={`environments-grid-column-${name}`}>{name}</span> })),
      ...(grid.previews ? [{ header: "Previews", align: "end" as const }] : []),
    ],
    [grid],
  );
  const accessOf = (project: SeveralApp): ProjectAccess => (hasNone(grid, project) ? "no-data" : "ok");
  const listed = apps.filter((project) => !hasNone(grid, project));
  return (
    <GridContext.Provider value={grid}>
      <ProjectBreakdown
        projects={apps}
        page={page}
        columns={columns}
        Cells={EnvCells}
        accessOf={accessOf}
        rowTestId={(project) => `environments-grid-row-${project.key}`}
        total={<EnvTotals grid={grid} listed={listed} />}
        totalSub={`${projectsWord(listed.length)} with an environment`}
        foldLabel={(n) => `${projectsWord(n)} with no environments yet`}
        label="Environments by project"
        testId="environments-grid"
      />
    </GridContext.Provider>
  );
}

/** Per column, how many projects in scope a release was promoted to there: records counted, nothing judged. */
function EnvTotals({ grid, listed }: { grid: EnvironmentsGrid; listed: readonly SeveralApp[] }) {
  const previews = listed.reduce((sum, project) => sum + (grid.previewsOf.get(project.app) ?? []).length, 0);
  return (
    <>
      {grid.columns.map((name) => {
        const cells = listed.flatMap((project) => grid.cells.get(project.app)?.get(name) ?? []);
        const deployed = cells.filter((cell) => cell.state === "deployed").length;
        const held = cells.filter((cell) => cell.state === "on-hold").length;
        return (
          <Cell
            key={name}
            className="font-semibold tabular-nums"
            value={cells.length === 0 ? DASH : `${deployed} of ${cells.length} deployed`}
            sub={held > 0 ? `${held} on hold` : undefined}
            testId={`environments-grid-total-${name}`}
          />
        );
      })}
      {grid.previews && <Cell align="end" className="font-semibold" value={previews.toLocaleString("en-US")} sub={previews === 1 ? "preview" : "previews"} />}
    </>
  );
}

function EnvCells({ project }: { project: SeveralApp }) {
  const grid = useContext(GridContext)!;
  const row = grid.cells.get(project.app);
  const previews = grid.previewsOf.get(project.app) ?? [];
  return (
    <>
      {grid.columns.map((name) => (
        <EnvCellView key={name} project={project} cell={row?.get(name)} />
      ))}
      {grid.previews && (
        <Cell align="end" value={previews.length === 0 ? DASH : previews.length === 1 ? "1 preview" : `${previews.length} previews`} testId={`environments-grid-previews-${project.key}`} />
      )}
    </>
  );
}

function EnvCellView({ project, cell }: { project: SeveralApp; cell: EnvCell | undefined }) {
  // This project has no environment of this name.
  if (!cell) return <Cell value={DASH} />;
  return (
    <span
      role="cell"
      className="inline-flex min-w-0 items-center gap-1.5 leading-5"
      title={`${ENV_CELL_MEANS[cell.state]}${cell.protected ? " Promotions need an approval." : ""}`}
      aria-label={`${project.name} ${cell.name}: ${ENV_CELL_WORDS[cell.state]}${cell.protected ? ", protected" : ""}`}
      data-testid={`environments-grid-cell-${project.key}-${cell.name}`}
    >
      <Status tone={TONE[cell.state]} label={<span className={cell.state === "not-deployed" ? "text-ink-muted" : undefined}>{ENV_CELL_WORDS[cell.state]}</span>} />
      {cell.protected && <Lock className="size-3.5 shrink-0 text-ink-muted" aria-hidden="true" />}
    </span>
  );
}
