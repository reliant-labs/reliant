// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Uptime & Status page for ONE environment (forge
 * docs/proposals/status-page.md §1 "What a person does", §4, §8 "Console"):
 *
 *   - the page the environment's release declares (forge.StatusPage): each
 *     component's measured and shown state, labelled "Overridden" while a
 *     person's override from an incident is in force;
 *   - its incidents (drafts included; resolved ones on request), and one
 *     incident with every update (IncidentDetail);
 *   - "Open incident", which drafts one.
 *
 * Opt-in: an environment whose current release declares no page answers
 * NotFound "status_page_not_declared", and this says how to declare one.
 *
 * It knows nothing about routing: the environment, the open incident and
 * every href come in as props (StatusPagePage adapts the console), which is
 * what lets the tests mount it on a mock StatusService.
 */

import { useEffect, useState, type ReactNode } from "react";
import { Activity, Plus } from "lucide-react";

import Card from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { StatusComponentState, type StatusIncident, type StatusPageComponent } from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusIncidents, useStatusPage } from "@/hooks/status-queries";

import { Header } from "../../Console/consolePageFrame";
import { PAGE_SUBTITLES } from "../../Console/consoleCrumbs";
import { useObsReadOnly } from "../obsReadOnly";
import { IncidentDetail } from "./IncidentDetail";
import { NotDeclaredState } from "./NotDeclaredState";
import { ComponentStateLabel, IncidentStep, When } from "./StatusBits";
import { OpenIncidentDialog } from "./StatusDialogs";
import { componentNames, describeStatusError, draftsOf, IMPACT_LABELS, statusErrorKind, tsMs } from "./statusModel";

export const STATUS_PAGE_TITLE = "Uptime & Status page";

export interface StatusPageHrefs {
  /** The page with one incident open. */
  incident: (incidentId: string) => string;
  /** The page with no incident open (the list). */
  list: string;
  /** Observability › Dashboards, where the Uptime dashboard is. */
  dashboards: string;
}

export interface StatusPageViewProps {
  environmentId: string;
  envName: string;
  /** The incident open in the detail, if any. */
  incidentId?: string;
  includeResolved: boolean;
  onIncludeResolved: (include: boolean) => void;
  /** After "Open incident" drafted one: open it. */
  onOpened: (incident: StatusIncident) => void;
  hrefs: StatusPageHrefs;
}

export function StatusPageView({ environmentId, envName, incidentId, includeResolved, onIncludeResolved, onOpened, hrefs }: StatusPageViewProps) {
  const page = useStatusPage(environmentId);
  const { readOnly, reason } = useObsReadOnly();
  const [opening, setOpening] = useState(false);
  const data = page.data;
  const canDraft = !!data?.canDraft;
  const canPublish = !!data?.canPublish;
  // The list holds what the open incident is not among the page's open ones (a resolved one).
  const openIncident = data?.openIncidents.find((incident) => incident.id === incidentId);
  const list = useStatusIncidents(environmentId, includeResolved || (!!incidentId && !openIncident), !!data);
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = list;
  const loaded = list.data?.incidents ?? [];
  const listed = !!incidentId && loaded.some((incident) => incident.id === incidentId);
  // A failed page stops the seeking: hasNextPage stays true after it, so
  // without this guard the effect would ask again at once, forever, around
  // statusRetry. The person retries from the error instead.
  const listFailed = !!list.error || list.isFetchNextPageError;
  // Keyed on how many are loaded: a page can land without a render that saw it fetching.
  useEffect(() => {
    if (incidentId && !openIncident && !listed && !listFailed && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [incidentId, openIncident, listed, listFailed, hasNextPage, isFetchingNextPage, fetchNextPage, loaded.length]);

  const header = (actions = false) => (
    <Header
      title={STATUS_PAGE_TITLE}
      subtitle={PAGE_SUBTITLES["status-page"]}
      actions={
        actions && canDraft
          ? [{ label: "Open incident", onClick: () => setOpening(true), variant: "primary", disabled: readOnly, icon: <Plus className="h-4 w-4" aria-hidden="true" /> }]
          : undefined
      }
    />
  );

  if (page.isLoading) {
    return (
      <>
        {header()}
        <Card padding="none" aria-label="Loading" aria-busy="true">
          <SkeletonLoader variant="table-row" count={4} />
        </Card>
      </>
    );
  }
  if (page.error || !data) {
    const kind = statusErrorKind(page.error);
    return (
      <>
        {header()}
        {kind === "not-declared" ? (
          <NotDeclaredState envName={envName} dashboardsHref={hrefs.dashboards} />
        ) : (
          <EmptyState
            icon={<Activity className="h-7 w-7" aria-hidden="true" />}
            title={kind === "not-available" ? "Status pages aren't available here yet" : "Couldn't load the status page"}
            description={kind === "not-available" ? "This control plane doesn't run status pages yet. Once it does, your page and its incidents appear here." : describeStatusError(page.error)}
          />
        )}
      </>
    );
  }

  const incidents = list.data?.incidents ?? [];
  const selected = incidentId ? (openIncident ?? incidents.find((incident) => incident.id === incidentId)) : undefined;
  // A link to an older incident: read on through the history until it is found or there is no more.
  const seeking = !!incidentId && !selected && !list.error && (list.isLoading || !!list.hasNextPage || list.isFetchingNextPage);

  return (
    <>
      {header(true)}
      {readOnly && canDraft && <p className="text-meta text-ink-muted">{reason}</p>}
      <AccessNote canDraft={canDraft} canPublish={canPublish} />

      {incidentId ? (
        selected ? (
          <IncidentDetail incident={selected} components={data.components} canDraft={canDraft} canPublish={canPublish} backHref={hrefs.list} />
        ) : seeking ? (
          <Card padding="none" aria-label="Loading" aria-busy="true">
            <SkeletonLoader variant="table-row" count={3} />
          </Card>
        ) : list.error ? (
          <EmptyState
            icon={<Activity className="h-7 w-7" aria-hidden="true" />}
            title="Couldn't load the incident"
            description={describeStatusError(list.error)}
            actionLabel="Retry"
            onAction={() => void (list.isFetchNextPageError ? list.fetchNextPage() : list.refetch())}
          />
        ) : (
          <EmptyState
            icon={<Activity className="h-7 w-7" aria-hidden="true" />}
            title="Couldn't find that incident"
            description={`It is not among ${envName}'s recent incidents. It may belong to another environment.`}
          />
        )
      ) : (
        <>
          <ComponentsCard title={data.title} components={data.components} incidentHref={hrefs.incident} />
          <IncidentsCard
            incidents={incidents}
            components={data.components}
            loading={list.isLoading}
            error={list.error}
            includeResolved={includeResolved}
            onIncludeResolved={onIncludeResolved}
            hasMore={!!list.hasNextPage}
            loadingMore={list.isFetchingNextPage}
            onMore={() => void list.fetchNextPage()}
            incidentHref={hrefs.incident}
          />
        </>
      )}

      <OpenIncidentDialog
        open={opening}
        onClose={() => setOpening(false)}
        environmentId={environmentId}
        components={data.components}
        onOpened={(incident) => {
          setOpening(false);
          onOpened(incident);
        }}
      />
    </>
  );
}

/** What the reader may do here, when it is not everything. */
function AccessNote({ canDraft, canPublish }: { canDraft: boolean; canPublish: boolean }) {
  if (canDraft && canPublish) return null;
  return (
    <p className="text-meta text-ink-muted" data-testid="status-access-note">
      {canDraft
        ? "You can draft incidents and updates. A person who may publish (status:publish), signed in to the console in a browser, publishes them."
        : "You can read this page. Drafting incidents needs status:write; publishing needs status:publish and a person signed in to the console in a browser."}
    </p>
  );
}

function ComponentsCard({ title, components, incidentHref }: { title: string; components: readonly StatusPageComponent[]; incidentHref: (id: string) => string }) {
  return (
    <Card padding="none">
      <div className="border-b border-border-subtle px-4 py-3">
        <h2 className="text-section text-ink">{title}</h2>
        <p className="text-meta text-ink-muted">The components your release declares, in its order. The public page shows the Shown state.</p>
      </div>
      <table className="w-full text-ui" aria-label="Components">
        <thead>
          <tr className="text-left text-meta text-ink-muted">
            <th className="px-4 py-2 font-medium">Component</th>
            <th className="px-4 py-2 font-medium">Measured</th>
            <th className="px-4 py-2 font-medium">Shown</th>
          </tr>
        </thead>
        <tbody>
          {components.map((component) => {
            const overridden = component.overrideState !== StatusComponentState.UNSPECIFIED;
            return (
              <tr key={component.id} className="border-t border-border-subtle" data-testid={`status-component-${component.id}`}>
                <td className="px-4 py-2">
                  <div className="text-ink">{component.name}</div>
                  {component.description && <div className="text-meta text-ink-muted">{component.description}</div>}
                </td>
                <td className="px-4 py-2">
                  <ComponentStateLabel state={component.measuredState} />
                </td>
                <td className="px-4 py-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <ComponentStateLabel state={component.state} />
                    {overridden && (
                      <Link href={incidentHref(component.overrideIncidentId)} className="no-underline" data-testid={`status-overridden-${component.id}`}>
                        <Tag>Overridden</Tag>
                      </Link>
                    )}
                  </div>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </Card>
  );
}

interface IncidentsCardProps {
  incidents: readonly StatusIncident[];
  components: readonly StatusPageComponent[];
  loading: boolean;
  error: unknown;
  includeResolved: boolean;
  onIncludeResolved: (include: boolean) => void;
  hasMore: boolean;
  loadingMore: boolean;
  onMore: () => void;
  incidentHref: (id: string) => string;
}

function IncidentsCard({ incidents, components, loading, error, includeResolved, onIncludeResolved, hasMore, loadingMore, onMore, incidentHref }: IncidentsCardProps) {
  const names = componentNames(components);
  let body: ReactNode;
  if (loading) body = <SkeletonLoader variant="table-row" count={3} />;
  else if (error) body = <p className="px-4 py-3 text-ui text-danger-ink">{describeStatusError(error)}</p>;
  else if (incidents.length === 0)
    body = (
      <p className="px-4 py-6 text-center text-ui text-ink-muted" data-testid="status-no-incidents">
        {includeResolved ? "No incidents yet." : "No open incidents. When something breaks, open one to tell your users what is happening."}
      </p>
    );
  else
    body = (
      <table className="w-full text-ui" aria-label="Incidents">
        <thead>
          <tr className="text-left text-meta text-ink-muted">
            <th className="px-4 py-2 font-medium">Incident</th>
            <th className="px-4 py-2 font-medium">Status</th>
            <th className="px-4 py-2 font-medium">Impact</th>
            <th className="px-4 py-2 font-medium">Started</th>
          </tr>
        </thead>
        <tbody>
          {incidents.map((incident) => {
            const drafts = draftsOf(incident).length;
            return (
              <tr key={incident.id} className="border-t border-border-subtle" data-testid={`status-incident-${incident.id}`}>
                <td className="px-4 py-2">
                  <Link href={incidentHref(incident.id)} className="font-medium text-ink underline-offset-2 hover:underline">
                    {incident.title}
                  </Link>
                  <div className="text-meta text-ink-muted">
                    {incident.components.map((component) => names.get(component.componentId) ?? component.componentId).join(", ")}
                    {drafts > 0 && ` · ${drafts} draft${drafts === 1 ? "" : "s"} to publish`}
                    {!incident.public && incident.publishedAt && " · hidden from the page"}
                  </div>
                </td>
                <td className="px-4 py-2">
                  <IncidentStep incident={incident} />
                </td>
                <td className="px-4 py-2 text-ink-muted">{IMPACT_LABELS[incident.impact]}</td>
                <td className="px-4 py-2">
                  <When ms={tsMs(incident.startedAt)} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    );

  return (
    <Card padding="none">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
        <h2 className="text-section text-ink">Incidents</h2>
        <label className="flex items-center gap-2 text-ui text-ink-muted">
          <input type="checkbox" checked={includeResolved} onChange={(event) => onIncludeResolved(event.target.checked)} className="h-4 w-4 rounded border-border-strong" data-testid="status-include-resolved" />
          Include resolved
        </label>
      </div>
      {body}
      {hasMore && (
        <div className="border-t border-border-subtle px-4 py-2">
          <button type="button" onClick={onMore} disabled={loadingMore} className="text-ui text-primary-ink hover:underline disabled:opacity-60">
            {loadingMore ? "Loading…" : "Load more"}
          </button>
        </div>
      )}
    </Card>
  );
}
