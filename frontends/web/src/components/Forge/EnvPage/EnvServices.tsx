// Copyright (c) 2026 Reliant Labs

/**
 * The environment Overview's Services section: what runs in this one
 * environment, as the Services page's own table (ServicesHead and ServiceRow)
 * over the same read (useAppLiveState), scoped to it. Its sites are the
 * Frontends section's, with their addresses, so they are not listed twice.
 *
 * The read is the control plane's observability, never the daemon: an
 * environment the control plane records keeps rendering with every machine
 * asleep (ForgeEnvPage.liveNoDaemon.test.tsx).
 */

import Link from "@/components/forge-ui/link";

import type { ForgeConsole } from "../Console/consoleContext";
import ConsoleSection from "../Console/parts/ConsoleSection";
import { useAppLiveState } from "../LiveState/useAppLiveState";
import { ObsError } from "../Observability/ObsStates";
import { INK_LINK } from "../Releases/releaseParts";
import { ServiceRow, ServicesHead } from "../Services/ServicesPages";
import { OVERVIEW_RANGE } from "../Workloads/workloadModel";

export function EnvServices({ project, envName, href }: { project: string; envName: string; href: ForgeConsole["href"] }) {
  const live = useAppLiveState(project, envName, OVERVIEW_RANGE);
  const rows = live.rows.filter((row) => row.envName === envName && row.type !== "site");
  const loading = live.envsLoading || (live.listed.isLoading && !live.listed.data);
  const unavailable = live.listed.error && !live.listed.data;
  return (
    <ConsoleSection
      title="Services"
      meta={unavailable || loading || rows.length === 0 ? undefined : `${rows.length} · last ${OVERVIEW_RANGE}`}
      actions={
        <Link href={href({ kind: "services" }, { env: envName })} className={`${INK_LINK} text-ui`} data-testid="env-workloads-link">
          All services
        </Link>
      }
      flush={!unavailable && rows.length > 0}
      testId="section-workloads"
    >
      {unavailable ? (
        <ObsError error={live.listed.error} subject={project} onRetry={() => void live.listed.refetch()} retrying={live.listed.isFetching} />
      ) : loading && rows.length === 0 ? (
        <div aria-busy="true" data-testid="env-services-loading" className="space-y-2">
          <span className="sr-only">Loading {envName}&apos;s services…</span>
          <div aria-hidden="true" className="h-4 w-48 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
          <div aria-hidden="true" className="h-4 w-72 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
        </div>
      ) : rows.length === 0 ? (
        <p className="text-ui text-ink-muted" data-testid="env-services-empty">
          No service, worker or job has reported from {envName} yet. They appear here once Reliant sees their pods.
        </p>
      ) : (
        <div className="overflow-x-auto" data-testid="env-services-table">
          <table className="w-full min-w-[60rem] border-collapse">
            <ServicesHead />
            <tbody>
              {rows.map((row) => (
                <ServiceRow
                  key={row.key}
                  row={row}
                  redLoading={live.red.isLoading}
                  showEnv={false}
                  // A database's page is Data, as on the Services page.
                  href={row.type === "database" ? href({ kind: "data" }, { env: envName }) : href({ kind: "service", name: row.name }, { env: envName })}
                  releaseHref={(version) => href({ kind: "release", version }, { env: envName })}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </ConsoleSection>
  );
}
