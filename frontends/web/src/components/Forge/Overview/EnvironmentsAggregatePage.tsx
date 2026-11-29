// Copyright (c) 2026 Reliant Labs

/**
 * Environments across several projects: the console's aggregate page for
 * `environments` (Console/aggregate/registry.ts). A projects × environments
 * grid from ONE ListEnvironments read (hooks/release-queries.ts
 * useEnvironmentsAcross; ListEnvironments.projects, control-plane#4015, or
 * the org's for every project), held to the projects in scope
 * (environmentsGridModel.ts).
 *
 * A row is a project, opening its Environments page; a column is an
 * environment name (dev, staging, prod… in lifecycle order); a cell is what
 * that project's environment of that name records — deployed, not deployed
 * yet, or on hold — and opens that environment's page in that project alone.
 * Previews share one column, a count per project.
 *
 * The grid shows what the control plane RECORDS, not what it observes: each
 * environment's health, its last deploy and its release check are read per
 * environment on the one-project page, which a hint names.
 */

import { useMemo } from "react";
import { Layers, Lock } from "lucide-react";

import Status, { type StatusTone } from "@/components/forge-ui/status";
import { useEnvironmentsAcross } from "@/hooks/release-queries";

import { ProjectMark } from "../../Layout/ProjectMark";
import { AggregatePage } from "../Console/aggregate/AggregatePage";
import { DrillDownHint } from "../Console/aggregate/DrillDownHint";
import { DrillDownLink, ListNote, MergedLoading, MergedReadFailed } from "../Console/aggregate/MergedList";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { StateFrame } from "../Observability/ObsStates";
import { ENV_CELL_MEANS, ENV_CELL_WORDS, environmentsGrid, type EnvCell, type EnvCellState, type EnvironmentsGrid } from "./environmentsGridModel";

const TONE: Record<EnvCellState, StatusTone> = {
  deployed: "neutral",
  "not-deployed": "neutral",
  "on-hold": "warning",
};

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
      hint={<DrillDownHint purpose="see each environment's health, its last deploy and whether its release proved good" projects={apps} page={page} />}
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
        <EnvironmentsTable grid={grid} apps={apps} />
      )}
    </AggregatePage>
  );
}

const HEAD = "px-4 py-2 text-left text-meta font-medium text-ink-muted";
const CELL = "px-4 py-2.5 align-middle";

function EnvironmentsTable({ grid, apps }: { grid: EnvironmentsGrid; apps: readonly SeveralApp[] }) {
  return (
    <div className="overflow-x-auto rounded-xl border border-border" data-testid="environments-grid">
      <table className="w-full text-ui text-ink" aria-label="Environments by project">
        <thead>
          <tr className="border-b border-border">
            <th scope="col" className={HEAD}>
              Project
            </th>
            {grid.columns.map((name) => (
              <th key={name} scope="col" className={HEAD} data-testid={`environments-grid-column-${name}`}>
                {name}
              </th>
            ))}
            {grid.previews && (
              <th scope="col" className={HEAD}>
                Previews
              </th>
            )}
          </tr>
        </thead>
        <tbody>
          {apps.map((project) => {
            const row = grid.cells.get(project.app);
            const previews = grid.previewsOf.get(project.app) ?? [];
            const none = !row && previews.length === 0;
            return (
              <tr key={project.key} className="border-b border-border-subtle last:border-b-0" data-testid={`environments-grid-row-${project.key}`}>
                <th scope="row" className={`${CELL} text-left font-normal`}>
                  <DrillDownLink project={project} page={{ kind: "environments" }} className="flex min-w-0 items-center gap-2 hover:underline" testId={`environments-grid-project-${project.key}`}>
                    <ProjectMark name={project.name} />
                    <span className="min-w-0 truncate font-medium">{project.name}</span>
                    {project.app !== project.name && <span className="min-w-0 truncate text-meta text-ink-muted">{project.app}</span>}
                  </DrillDownLink>
                </th>
                {none ? (
                  <td className={`${CELL} text-ink-muted`} colSpan={grid.columns.length + (grid.previews ? 1 : 0)} data-testid={`environments-grid-none-${project.key}`}>
                    No environments yet
                  </td>
                ) : (
                  <>
                    {grid.columns.map((name) => (
                      <td key={name} className={CELL}>
                        <EnvCellView project={project} cell={row?.get(name)} />
                      </td>
                    ))}
                    {grid.previews && (
                      <td className={CELL}>
                        {previews.length === 0 ? (
                          <span className="text-ink-muted">—</span>
                        ) : (
                          <DrillDownLink project={project} page={{ kind: "environments" }} className="hover:underline" testId={`environments-grid-previews-${project.key}`}>
                            {previews.length === 1 ? "1 preview" : `${previews.length} previews`}
                          </DrillDownLink>
                        )}
                      </td>
                    )}
                  </>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function EnvCellView({ project, cell }: { project: SeveralApp; cell: EnvCell | undefined }) {
  // This project has no environment of this name: nothing to open.
  if (!cell) return <span className="text-ink-muted">—</span>;
  return (
    <DrillDownLink
      project={project}
      page={{ kind: "environment", env: cell.name }}
      className="inline-flex items-center gap-1.5 hover:underline"
      label={`${project.name} ${cell.name}: ${ENV_CELL_WORDS[cell.state]}${cell.protected ? ", protected" : ""}`}
      testId={`environments-grid-cell-${project.key}-${cell.name}`}
    >
      <span title={ENV_CELL_MEANS[cell.state]}>
        <Status tone={TONE[cell.state]} label={ENV_CELL_WORDS[cell.state]} size="sm" />
      </span>
      {cell.protected && <Lock className="size-3.5 text-ink-muted" aria-hidden="true" />}
    </DrillDownLink>
  );
}
