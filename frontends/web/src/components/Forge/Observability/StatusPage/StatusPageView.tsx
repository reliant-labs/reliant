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
 *   - its maintenance windows (in progress, scheduled, past; drafts
 *     included), and one window with every update (MaintenanceDetail); a
 *     component a published window in progress covers is labelled "Under
 *     maintenance", linking to it;
 *   - "Open incident", which drafts one, and "Schedule maintenance", which
 *     drafts a window;
 *   - who can see the page (VisibilityCard, and its one-word chip beside the
 *     title): private or public, its address, Preview, Publish and Unpublish.
 *
 * ORDER. The visibility card leads; while an incident is open, the incidents
 * come first (a person arriving during an incident needs them before
 * anything else), then the card, then the components. Nothing on the page
 * says the page is live while it is private: the components card's caption
 * and every "it shows within about a minute" follow the publication
 * (pageAudience.ts).
 *
 * Opt-in: an environment whose current release declares no page answers
 * NotFound "status_page_not_declared", and this says how to declare one.
 *
 * It knows nothing about routing: the environment, the open incident and
 * every href come in as props (StatusPagePage adapts the console), which is
 * what lets the tests mount it on a mock StatusService.
 */

import { useEffect, useState, type ReactNode } from "react";
import { Activity, CalendarClock, Plus } from "lucide-react";

import Card from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { StatusComponentState, type StatusIncident, type StatusMaintenance, type StatusPageComponent } from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusIncidents, useStatusMaintenance, useStatusPage, useVisibleNow } from "@/hooks/status-queries";

import { Header } from "../../Console/consolePageFrame";
import { PAGE_SUBTITLES } from "../../Console/consoleCrumbs";
import { useObsReadOnly } from "../obsReadOnly";
import { IncidentDetail } from "./IncidentDetail";
import { MaintenanceDetail } from "./MaintenanceDetail";
import { ScheduleMaintenanceDialog } from "./MaintenanceDialogs";
import { NotDeclaredState } from "./NotDeclaredState";
import { PageAudienceContext } from "./pageAudience";
import { isLive, mayBeSeenOutside, publicationState } from "./publication";
import { VisibilityCard, VisibilityChip } from "./VisibilityCard";
import { ComponentStateLabel, IncidentStep, MaintenanceStep, When } from "./StatusBits";
import { OpenIncidentDialog } from "./StatusDialogs";
import { componentNames, describeStatusError, draftsOf, formatWindow, groupMaintenance, IMPACT_LABELS, statusErrorKind, tsMs } from "./statusModel";

export const STATUS_PAGE_TITLE = "Uptime & Status page";

export interface StatusPageHrefs {
  /** The page with one incident open. */
  incident: (incidentId: string) => string;
  /** The page with one maintenance window open. */
  maintenance: (maintenanceId: string) => string;
  /** The page with no incident open (the list). */
  list: string;
  /** Observability › Dashboards, where the Uptime dashboard is. */
  dashboards: string;
  /** Configure › Domains, where a custom domain is pointed at the page. */
  domains: string;
}

export interface StatusPageViewProps {
  environmentId: string;
  envName: string;
  /** The incident open in the detail, if any. */
  incidentId?: string;
  /** The maintenance window open in the detail, if any (it wins over an incident). */
  maintenanceId?: string;
  includeResolved: boolean;
  onIncludeResolved: (include: boolean) => void;
  /** After "Open incident" drafted one: open it. */
  onOpened: (incident: StatusIncident) => void;
  /** After "Schedule maintenance" drafted a window: open it. */
  onScheduled: (maintenance: StatusMaintenance) => void;
  hrefs: StatusPageHrefs;
}

export function StatusPageView({ environmentId, envName, incidentId: incidentParam, maintenanceId, includeResolved, onIncludeResolved, onOpened, onScheduled, hrefs }: StatusPageViewProps) {
  const page = useStatusPage(environmentId);
  const { readOnly, reason } = useObsReadOnly();
  const [opening, setOpening] = useState(false);
  const [scheduling, setScheduling] = useState(false);
  const [showPast, setShowPast] = useState(false);
  const incidentId = maintenanceId ? undefined : incidentParam;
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

  // Whether this control plane serves maintenance windows at all: one that predates them (control-plane#5698)
  // answers Unimplemented, and the page then offers none of it. The current list is the probe.
  const current = useStatusMaintenance(environmentId, false, !!data);
  const maintenanceServed =
    (data?.maintenance.length ?? 0) > 0 || current.isSuccess || (!!current.error && statusErrorKind(current.error) !== "not-available");

  // The page holds the windows not cancelled and not over a week ago; the full list (include_past) the rest, read
  // when the person asks for the past or a link names a window the page does not hold.
  const pageWindow = data?.maintenance.find((candidate) => candidate.id === maintenanceId);
  const windows = useStatusMaintenance(environmentId, true, !!data && (showPast || (!!maintenanceId && !pageWindow)));
  const loadedWindows = windows.data?.maintenance ?? [];
  const windowListed = !!maintenanceId && loadedWindows.some((candidate) => candidate.id === maintenanceId);
  const windowsFailed = !!windows.error || windows.isFetchNextPageError;
  const { hasNextPage: moreWindows, isFetchingNextPage: fetchingWindows, fetchNextPage: fetchWindows } = windows;
  // The open window as last read in THIS environment: a write that takes it off the page (a cancel) keeps it
  // shown while the list that holds it is read, and only then; another environment never shows it.
  const foundWindow = maintenanceId ? (pageWindow ?? loadedWindows.find((candidate) => candidate.id === maintenanceId)) : undefined;
  const [lastWindow, setLastWindow] = useState<{ environmentId: string; maintenance: StatusMaintenance }>();
  useEffect(() => {
    if (foundWindow) setLastWindow({ environmentId, maintenance: foundWindow });
  }, [foundWindow, environmentId]);
  useEffect(() => {
    if (maintenanceId && !pageWindow && !windowListed && !windowsFailed && moreWindows && !fetchingWindows) void fetchWindows();
  }, [maintenanceId, pageWindow, windowListed, windowsFailed, moreWindows, fetchingWindows, fetchWindows, loadedWindows.length]);

  const now = useVisibleNow();
  const publication = data?.publication;
  const pubState = publicationState(publication, now);

  const header = (actions = false) => (
    <Header
      title={STATUS_PAGE_TITLE}
      titleAccessory={data ? <VisibilityChip publication={publication} /> : undefined}
      subtitle={PAGE_SUBTITLES["status-page"]}
      actions={
        actions && canDraft
          ? [
              { label: "Open incident", onClick: () => setOpening(true), variant: "primary", disabled: readOnly, icon: <Plus className="h-4 w-4" aria-hidden="true" /> },
              ...(maintenanceServed
                ? [{ label: "Schedule maintenance", onClick: () => setScheduling(true), variant: "secondary" as const, disabled: readOnly, icon: <CalendarClock className="h-4 w-4" aria-hidden="true" /> }]
                : []),
            ]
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
  const readingWindows = !windows.error && (windows.isPending || windows.isFetching || !!windows.hasNextPage);
  const retained = maintenanceId && lastWindow?.environmentId === environmentId && lastWindow.maintenance.id === maintenanceId ? lastWindow.maintenance : undefined;
  const selectedWindow = foundWindow ?? (readingWindows ? retained : undefined);
  const seekingWindow = !!maintenanceId && !selectedWindow && readingWindows;

  // An incident is open (drafts included): the incidents lead the page.
  const incidentsFirst = data.openIncidents.length > 0;
  const visibility = (
    <VisibilityCard
      environmentId={environmentId}
      envName={envName}
      publication={publication}
      canPublish={canPublish}
      components={data.components}
      domainsHref={hrefs.domains}
    />
  );
  const incidentsCard = (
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
  );

  return (
    <PageAudienceContext.Provider value={mayBeSeenOutside(pubState)}>
      {header(true)}
      {readOnly && canDraft && <p className="text-meta text-ink-muted">{reason}</p>}
      <AccessNote canDraft={canDraft} canPublish={canPublish} />

      {maintenanceId ? (
        selectedWindow ? (
          <MaintenanceDetail maintenance={selectedWindow} components={data.components} canDraft={canDraft} canPublish={canPublish} backHref={hrefs.list} />
        ) : seekingWindow ? (
          <Card padding="none" aria-label="Loading" aria-busy="true">
            <SkeletonLoader variant="table-row" count={3} />
          </Card>
        ) : windows.error ? (
          <EmptyState
            icon={<Activity className="h-7 w-7" aria-hidden="true" />}
            title="Couldn't load the maintenance window"
            description={describeStatusError(windows.error, "maintenance")}
            actionLabel="Retry"
            onAction={() => void (windows.isFetchNextPageError ? windows.fetchNextPage() : windows.refetch())}
          />
        ) : (
          <EmptyState
            icon={<Activity className="h-7 w-7" aria-hidden="true" />}
            title="Couldn't find that maintenance window"
            description={`It is not among ${envName}'s maintenance windows. It may belong to another environment.`}
          />
        )
      ) : incidentId ? (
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
          {incidentsFirst && incidentsCard}
          {visibility}
          <ComponentsCard title={data.title} live={isLive(pubState)} components={data.components} incidentHref={hrefs.incident} maintenanceHref={hrefs.maintenance} />
          {!incidentsFirst && incidentsCard}
          {maintenanceServed && (
            <MaintenanceCard
              windows={showPast ? loadedWindows : data.maintenance}
              components={data.components}
              showPast={showPast}
              onShowPast={setShowPast}
              loading={showPast && windows.isLoading}
              error={showPast ? windows.error : null}
              hasMore={showPast && !!windows.hasNextPage}
              loadingMore={windows.isFetchingNextPage}
              onMore={() => void windows.fetchNextPage()}
              maintenanceHref={hrefs.maintenance}
            />
          )}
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
      <ScheduleMaintenanceDialog
        open={scheduling}
        onClose={() => setScheduling(false)}
        environmentId={environmentId}
        components={data.components}
        onScheduled={(maintenance) => {
          setScheduling(false);
          onScheduled(maintenance);
        }}
      />
    </PageAudienceContext.Provider>
  );
}

/** What the reader may do here, when it is not everything. */
function AccessNote({ canDraft, canPublish }: { canDraft: boolean; canPublish: boolean }) {
  if (canDraft && canPublish) return null;
  return (
    <p className="text-meta text-ink-muted" data-testid="status-access-note">
      {canDraft
        ? "You can draft incidents, maintenance windows and their updates. A person who may publish (status:publish), signed in to the console in a browser, publishes them."
        : "You can read this page. Drafting incidents and maintenance needs status:write; publishing needs status:publish and a person signed in to the console in a browser."}
    </p>
  );
}

interface ComponentsCardProps {
  title: string;
  /** The page is public and written: its caption says the public page shows the Shown state, else "once public". */
  live: boolean;
  components: readonly StatusPageComponent[];
  incidentHref: (id: string) => string;
  maintenanceHref: (id: string) => string;
}

function ComponentsCard({ title, live, components, incidentHref, maintenanceHref }: ComponentsCardProps) {
  return (
    <Card padding="none">
      <div className="border-b border-border-subtle px-4 py-3">
        <h2 className="text-section text-ink">{title}</h2>
        <p className="text-meta text-ink-muted" data-testid="status-components-caption">
          The components your release declares, in its order. {live ? "The public page shows the Shown state." : "Once public, the page shows the Shown state."}
        </p>
      </div>
      <table className="w-full text-ui" aria-label="Components">
        <thead>
          <tr className="text-left text-meta text-ink-muted">
            <th className="px-4 py-2 font-medium">Component</th>
            {/* On a phone, Measured stacks under the component's name, so the table stays inside its card. */}
            <th className="hidden px-4 py-2 font-medium sm:table-cell">Measured</th>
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
                  <div className="flex flex-wrap items-center gap-x-1 text-meta text-ink-muted sm:hidden" data-testid="status-component-measured-stacked">
                    Measured: <ComponentStateLabel state={component.measuredState} />
                  </div>
                </td>
                <td className="hidden px-4 py-2 sm:table-cell">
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
                    {/* A person's override wins over maintenance: the page shows the override, so the window is not named. */}
                    {!overridden && component.maintenanceId && (
                      <Link href={maintenanceHref(component.maintenanceId)} className="no-underline" data-testid={`status-under-maintenance-${component.id}`}>
                        <Tag>Under maintenance</Tag>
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
            {/* On a phone, impact and start stack under the incident's name, so the table stays inside its card. */}
            <th className="hidden px-4 py-2 font-medium sm:table-cell">Impact</th>
            <th className="hidden px-4 py-2 font-medium sm:table-cell">Started</th>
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
                  <div className="text-meta text-ink-muted sm:hidden" data-testid="status-incident-stacked">
                    {IMPACT_LABELS[incident.impact]} · <When ms={tsMs(incident.startedAt)} />
                  </div>
                </td>
                <td className="px-4 py-2">
                  <IncidentStep incident={incident} />
                </td>
                <td className="hidden px-4 py-2 text-ink-muted sm:table-cell">{IMPACT_LABELS[incident.impact]}</td>
                <td className="hidden px-4 py-2 sm:table-cell">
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

interface MaintenanceCardProps {
  windows: readonly StatusMaintenance[];
  components: readonly StatusPageComponent[];
  showPast: boolean;
  onShowPast: (show: boolean) => void;
  loading: boolean;
  error: unknown;
  hasMore: boolean;
  loadingMore: boolean;
  onMore: () => void;
  maintenanceHref: (id: string) => string;
}

function MaintenanceCard({ windows, components, showPast, onShowPast, loading, error, hasMore, loadingMore, onMore, maintenanceHref }: MaintenanceCardProps) {
  const names = componentNames(components);
  const groups = groupMaintenance(windows);
  const sections = [
    { key: "in-progress", label: "In progress", rows: groups.inProgress },
    { key: "scheduled", label: "Scheduled", rows: groups.scheduled },
    { key: "past", label: showPast ? "Past and cancelled" : "Completed this week", rows: groups.past },
  ].filter((section) => section.rows.length > 0);

  let body: ReactNode;
  if (loading) body = <SkeletonLoader variant="table-row" count={3} />;
  else if (error) body = <p className="px-4 py-3 text-ui text-danger-ink">{describeStatusError(error, "maintenance")}</p>;
  else if (sections.length === 0)
    body = (
      <p className="px-4 py-6 text-center text-ui text-ink-muted" data-testid="status-no-maintenance">
        {showPast ? "No maintenance yet." : "No maintenance scheduled. Schedule a window to tell your users ahead of planned work."}
      </p>
    );
  else
    body = (
      <table className="w-full text-ui" aria-label="Maintenance">
        <thead>
          <tr className="text-left text-meta text-ink-muted">
            <th className="px-4 py-2 font-medium">Window</th>
            <th className="px-4 py-2 font-medium">Status</th>
            {/* On a phone, the window's times stack under its name, as an incident's start does. */}
            <th className="hidden px-4 py-2 font-medium sm:table-cell">When</th>
          </tr>
        </thead>
        {sections.map((section) => (
          <tbody key={section.key} data-testid={`status-maintenance-group-${section.key}`}>
            <tr className="border-t border-border-subtle">
              <th colSpan={3} scope="colgroup" className="px-4 pb-1 pt-3 text-left text-meta font-medium text-ink-muted">
                {section.label}
              </th>
            </tr>
            {section.rows.map((maintenance) => {
              const drafts = draftsOf(maintenance).length;
              return (
                <tr key={maintenance.id} className="border-t border-border-subtle" data-testid={`status-maintenance-${maintenance.id}`}>
                  <td className="px-4 py-2">
                    <Link href={maintenanceHref(maintenance.id)} className="font-medium text-ink underline-offset-2 hover:underline">
                      {maintenance.title}
                    </Link>
                    <div className="text-meta text-ink-muted">
                      {maintenance.componentIds.map((id) => names.get(id) ?? id).join(", ")}
                      {drafts > 0 && ` · ${drafts} draft${drafts === 1 ? "" : "s"} to publish`}
                    </div>
                    <div className="text-meta text-ink-muted sm:hidden" data-testid="status-maintenance-when-stacked">
                      {formatWindow(tsMs(maintenance.startsAt), tsMs(maintenance.endsAt))}
                    </div>
                  </td>
                  <td className="px-4 py-2">
                    <MaintenanceStep maintenance={maintenance} />
                  </td>
                  <td className="hidden px-4 py-2 text-meta text-ink-muted sm:table-cell">{formatWindow(tsMs(maintenance.startsAt), tsMs(maintenance.endsAt))}</td>
                </tr>
              );
            })}
          </tbody>
        ))}
      </table>
    );

  return (
    <Card padding="none" data-testid="status-maintenance-card">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
        <h2 className="text-section text-ink">Maintenance</h2>
        <label className="flex items-center gap-2 text-ui text-ink-muted">
          <input type="checkbox" checked={showPast} onChange={(event) => onShowPast(event.target.checked)} className="h-4 w-4 rounded border-border-strong" data-testid="status-include-past-maintenance" />
          Include past and cancelled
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
