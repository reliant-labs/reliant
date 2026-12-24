// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Uptime & Status page as a console route:
 *
 *   /forge/p/:project/observability/status-page?env=<env>          the page and its incidents
 *   /forge/p/:project/observability/status-page?env=<env>&incident=<id>   one incident
 *   /forge/p/:project/observability/status-page?env=<env>&maintenance=<id>   one maintenance window
 *
 * A status page is ONE environment's (its release declares it), so the page
 * follows the top bar's environment scope: "All" asks for one, and a scope
 * that names an environment the control plane does not run says so. This
 * file only adapts the console to StatusPageView: the scope, the hrefs and
 * the URL's search state.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import type { StatusIncident, StatusMaintenance } from "@/gen/controlplane/services/status/v1/status_pb";

import { useForgeConsole } from "../../Console/consoleContext";
import { PAGE_SUBTITLES } from "../../Console/consoleCrumbs";
import { Header, Page, RosterLoading, useDeployedInScope } from "../../Console/consolePageFrame";
import { ENV_ALL } from "../../Console/envScope";
import { STATUS_PAGE_TITLE, StatusPageView, type StatusPageHrefs } from "./StatusPageView";

export function StatusPagePage() {
  const { env, setEnv, roster, href } = useForgeConsole();
  const { envs } = useDeployedInScope();
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const incidentId = typeof raw.incident === "string" && raw.incident ? raw.incident : undefined;
  const maintenanceId = typeof raw.maintenance === "string" && raw.maintenance ? raw.maintenance : undefined;
  const includeResolved = raw.resolved === true;
  const navigate = useNavigate();

  const hrefs = useMemo<StatusPageHrefs>(
    () => ({
      incident: (id: string) => href({ kind: "status-page" }, { incident: id }),
      maintenance: (id: string) => href({ kind: "status-page" }, { maintenance: id }),
      list: href({ kind: "status-page" }),
      dashboards: href({ kind: "obs-view", view: "dashboards" }),
      domains: href({ kind: "domains" }),
    }),
    [href]
  );
  const onIncludeResolved = useCallback(
    (include: boolean) =>
      void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, resolved: include || undefined }), replace: true } as never),
    [navigate]
  );
  const onOpened = useCallback((incident: StatusIncident) => void navigate({ href: hrefs.incident(incident.id) }), [navigate, hrefs]);
  const onScheduled = useCallback((maintenance: StatusMaintenance) => void navigate({ href: hrefs.maintenance(maintenance.id) }), [navigate, hrefs]);

  const scoped = env === ENV_ALL ? null : roster.envs.find((candidate) => candidate.name === env);
  const environmentId = scoped?.live && scoped.live.kind !== "local" ? scoped.live.id : null;

  const frame = (body: ReactNode) => (
    <Page testId="console-status-page">
      <Header title={STATUS_PAGE_TITLE} subtitle={PAGE_SUBTITLES["status-page"]} />
      {body}
    </Page>
  );

  if (roster.isLoading) return frame(<RosterLoading />);
  if (env === ENV_ALL) {
    return frame(
      <Card padding="md" data-testid="status-pick-env">
        <p className="text-ui text-ink">A status page belongs to one environment. Pick one:</p>
        <div className="mt-3 flex flex-wrap gap-2">
          {envs.length === 0 ? (
            <p className="text-ui text-ink-muted">Nothing is deployed yet: a status page appears once an environment's release declares one.</p>
          ) : (
            envs.map((candidate) => (
              <Button key={candidate.name} variant="secondary" size="sm" onClick={() => setEnv(candidate.name)}>
                {candidate.name}
              </Button>
            ))
          )}
        </div>
      </Card>
    );
  }
  if (!environmentId) {
    return frame(<p className="text-ui text-ink-muted">{`There is no deployed environment named ${env} in this project, so it has no status page.`}</p>);
  }
  return (
    <Page testId="console-status-page">
      {/* Keyed by environment: nothing one environment's page holds (an open window, a dialog) carries into another's. */}
      <StatusPageView
        key={environmentId}
        environmentId={environmentId}
        envName={env}
        incidentId={incidentId}
        maintenanceId={maintenanceId}
        includeResolved={includeResolved}
        onIncludeResolved={onIncludeResolved}
        onOpened={onOpened}
        onScheduled={onScheduled}
        hrefs={hrefs}
      />
    </Page>
  );
}
