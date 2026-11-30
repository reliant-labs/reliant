// Copyright (c) 2026 Reliant Labs

/**
 * Experiments across several projects: the console's aggregate page for
 * `experiments` (Console/aggregate/registry.ts). ONE ListChanges listing over
 * every project in scope (hooks/changes-queries.ts useChangesAcross;
 * ListChanges.projects, control-plane#4015), in the server's (environment,
 * key) order, each row naming its project (Change.project) and opening the
 * change in that project alone (MergedList). The environment column names
 * each change's environment from the same ListEnvironments read the
 * Environments grid makes.
 *
 * A change is made in one project's environment, and the one-project page is
 * where "New change" lives and where the top bar narrows the list to one
 * environment: a hint says so.
 */

import { useMemo } from "react";
import { FlaskConical } from "lucide-react";

import Tag from "@/components/forge-ui/tag";
import { CHANGES_MAX_PROJECTS, useChangesAcross, useChangesOrg } from "@/hooks/changes-queries";
import { useEnvironmentsAcross } from "@/hooks/release-queries";
import type { Change } from "@/services/controlPlane/changes/changesTypes";
import { changeErrorKind } from "@/services/controlPlane/changes/errors";

import { AggregatePage } from "../Console/aggregate/AggregatePage";
import { DrillDownHint } from "../Console/aggregate/DrillDownHint";
import { ListNote, MergedList, MergedLoading, MergedReadFailed, type MergedColumn } from "../Console/aggregate/MergedList";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import { StateFrame } from "../Observability/ObsStates";
import { ageOf, deliveryPhrase, MODE_LABELS } from "./changeModel";

function columns(envNameById: ReadonlyMap<string, string>): MergedColumn<Change>[] {
  return [
    {
      header: "Change",
      track: "minmax(0,2fr)",
      cell: (change) => (
        <span className="block min-w-0">
          <span className="block truncate font-mono text-code">{change.key}</span>
          {change.description && <span className="block truncate text-meta text-ink-muted">{change.description}</span>}
        </span>
      ),
    },
    { header: "Environment", cell: (change) => <span className="block truncate text-ink-muted">{envNameById.get(change.environmentId) ?? change.environmentId}</span> },
    { header: "Mode", cell: (change) => <Tag>{MODE_LABELS[change.mode]}</Tag> },
    { header: "Who gets it", track: "minmax(0,1.4fr)", cell: (change) => <span className="block truncate">{deliveryPhrase(change)}</span> },
    { header: "Running for", align: "end", cell: (change) => <span className="text-ink-muted">{change.currentRun ? ageOf(change.currentRun.startedAt) : "—"}</span> },
  ];
}

/** The aggregate Experiments: every project's changes in one list. */
export function ExperimentsAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const org = useChangesOrg();
  const names = useMemo(() => apps.map((app) => app.app), [apps]);
  const list = useChangesAcross(org.orgId, mode === "all" ? "all" : names);
  const envs = useEnvironmentsAcross(names, mode);
  const envNameById = useMemo(() => new Map((envs.data ?? []).map((env) => [env.id, env.name])), [envs.data]);
  const cols = useMemo(() => columns(envNameById), [envNameById]);
  const changes = list.data?.changes ?? [];
  const unavailable = !!list.error && changeErrorKind(list.error) === "not-available";
  return (
    <AggregatePage
      title="Experiments"
      mode={mode}
      count={apps.length}
      coverage="in every environment"
      hint={<DrillDownHint purpose="start a new change, or narrow its changes to one environment" projects={apps} page={page} />}
      testId="experiments-aggregate"
    >
      {list.tooMany ? (
        <ListNote testId="aggregate-too-many">{`One list covers at most ${CHANGES_MAX_PROJECTS} projects. Choose ${CHANGES_MAX_PROJECTS} or fewer to see their changes together.`}</ListNote>
      ) : unavailable ? (
        <StateFrame testId="experiments-aggregate-unavailable" icon={<FlaskConical className="h-4 w-4" />} title="Experiments aren't available here yet">
          <p>This control plane doesn&apos;t run Forge Changes yet. Once it does, every project&apos;s changes appear here.</p>
        </StateFrame>
      ) : list.error && !list.data ? (
        <MergedReadFailed error={list.error} subject="these projects' changes" onRetry={() => void list.refetch()} retrying={list.isFetching} testId="experiments-aggregate-failed" />
      ) : !org.isLoading && !org.orgId ? (
        <p className="text-ui text-ink-muted" data-testid="experiments-aggregate-no-org">
          Experiments need an organization. Yours is still being set up; try again in a moment.
        </p>
      ) : !list.data ? (
        <MergedLoading />
      ) : list.data.incomplete ? (
        <StateFrame testId="experiments-aggregate-incomplete" icon={<FlaskConical className="h-4 w-4" />} title="The changes list may be incomplete">
          <p>This control plane returned changes without project labels or outside the selected projects. It may not support listing changes across projects yet. Select one project to see its changes.</p>
        </StateFrame>
      ) : changes.length === 0 ? (
        <StateFrame testId="experiments-aggregate-empty" icon={<FlaskConical className="h-4 w-4" />} title="No changes yet">
          <p>None of these projects has a change. Select one project to start one.</p>
        </StateFrame>
      ) : (
        <>
          <MergedList
            rows={changes}
            rowKey={(change) => change.id}
            projectOf={(change) => change.project}
            pageOf={(change) => ({ kind: "experiment", changeId: change.id })}
            apps={apps}
            columns={cols}
            label="Changes across projects"
            rowLabel={(change) => `${change.project}: ${change.key} in ${envNameById.get(change.environmentId) ?? change.environmentId}`}
            rowTestId={(change) => `experiments-aggregate-row-${change.id}`}
            testId="experiments-aggregate-list"
          />
          {list.data.truncated && (
            <ListNote testId="experiments-aggregate-truncated">{`Showing the first ${changes.length} changes. Select one project to narrow the list.`}</ListNote>
          )}
        </>
      )}
    </AggregatePage>
  );
}
