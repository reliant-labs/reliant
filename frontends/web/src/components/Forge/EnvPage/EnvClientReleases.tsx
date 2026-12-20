// Copyright (c) 2026 Reliant Labs

/**
 * The environment Overview's Live client releases card: which releases the
 * browsers on this environment still run, over the last hour. One row per
 * release the pages were loaded from — its sessions, its share of the
 * requests, how many of those reached a service on another release (skewed)
 * or were turned away by the services' floor (`skew.min_client_release`),
 * when it was last seen, and how far behind the environment's current
 * release it is — under one bar of the mix.
 *
 * The read is control-plane's GetReleaseSkew (releaseSkewApi.ts), never the
 * daemon: it renders with every machine asleep. The figures come from the
 * release handshake forge's web runtime and servers exchange; an app whose
 * runtime predates it sends no release, and the card says so instead of
 * claiming nobody is behind.
 */

import Link from "@/components/forge-ui/link";
import { useObservabilityOrg, useReleaseSkew } from "@/hooks/observability-queries";
import { releaseHealthErrorKind } from "@/services/controlPlane/observability/errors";
import type { ClientRelease, ReleaseSkew } from "@/services/controlPlane/observability/releaseSkewApi";

import ConsoleSection from "../Console/parts/ConsoleSection";
import { ObsError } from "../Observability/ObsStates";
import { Ago, INK_LINK } from "../Releases/releaseParts";
import { shortVersion } from "../Releases/releaseModel";
import {
  backendRelease,
  CLIENT_RELEASES_WINDOW_MS,
  ClientReleaseMix,
  pct,
  servicesOffRelease,
  standingLabel,
  standingOf,
  StandingSwatch,
} from "./clientReleases";

const TH = "h-[var(--table-head-h,2.25rem)] px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-[var(--table-row-h)] px-3 align-middle text-ui whitespace-nowrap";

export interface EnvClientReleasesProps {
  env: { id: string; name: string };
  releaseHref: (version: string) => string;
}

export function EnvClientReleases({ env, releaseHref }: EnvClientReleasesProps) {
  const { orgId } = useObservabilityOrg();
  const skew = useReleaseSkew(orgId, undefined, env.id, CLIENT_RELEASES_WINDOW_MS);
  const data = skew.data;
  const listed = !!data && data.clients.length > 0;

  let body;
  if (skew.error && !data) {
    body =
      releaseHealthErrorKind(skew.error) === "not-available" ? (
        <p className="text-ui text-ink-muted" data-testid="env-client-releases-not-available">
          This control plane does not report client releases yet.
        </p>
      ) : (
        <ObsError error={skew.error} subject={env.name} onRetry={() => void skew.refetch()} retrying={skew.isFetching} />
      );
  } else if (!data) {
    body = (
      <div aria-busy="true" data-testid="env-client-releases-loading" className="space-y-2">
        <span className="sr-only">Loading the releases {env.name}&apos;s browsers run…</span>
        <div aria-hidden="true" className="h-2.5 w-full animate-pulse rounded-full bg-ink/5 motion-reduce:animate-none" />
        <div aria-hidden="true" className="h-4 w-72 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
      </div>
    );
  } else if (!listed) {
    body = (
      <p className="text-ui text-ink-muted" data-testid="env-client-releases-empty">
        {data.unattributedRequests > 0
          ? `No page told ${env.name}'s services which release it was loaded from in the last hour. Pages built with a forge web runtime that sends its release (x-forge-release) show up here.`
          : `No browser called ${env.name}'s services in the last hour.`}
      </p>
    );
  } else {
    body = <ClientReleasesBody skew={data} releaseHref={releaseHref} />;
  }

  return (
    <ConsoleSection
      title="Live client releases"
      meta={listed ? "last hour · estimated from sampled traces" : undefined}
      flush={listed}
      testId="env-client-releases"
    >
      {body}
    </ConsoleSection>
  );
}

function ClientReleasesBody({ skew, releaseHref }: { skew: ReleaseSkew; releaseHref: (version: string) => string }) {
  const sessions = skew.clients.reduce((n, c) => n + c.sessions, 0);
  const behind = skew.clients.filter((c) => !c.live && c.releasesBehind !== null && c.releasesBehind > 0).reduce((n, c) => n + c.sessions, 0);
  const unknown = skew.clients.filter((c) => !c.live && c.releasesBehind === null).reduce((n, c) => n + c.sessions, 0);
  const inForce = backendRelease(skew) || skew.liveRelease;
  const lagging = servicesOffRelease(skew);
  return (
    <div className="space-y-3">
      <div className="space-y-2 px-4">
        <p className="text-ui text-ink" data-testid="env-client-releases-summary">
          {sessions > 0 ? (
            <>
              {behind > 0 ? (
                <>
                  <span className="font-medium">{behind}</span> of {sessions} sessions still run an older release
                </>
              ) : unknown > 0 ? (
                <>{sessions - unknown} of {sessions} sessions run the live release</>
              ) : (
                <>All {sessions} sessions run the live release</>
              )}
              {unknown > 0 && <> · {unknown} sessions run releases not promoted here</>}
              {skew.truncated && <> · listed sessions only</>}
              {" · "}
            </>
          ) : null}
          {pct(skew.mismatchRate)} of requests mismatched
        </p>
        <ClientReleaseMix skew={skew} />
        <Legend clients={skew.clients} />
      </div>
      <div className="overflow-x-auto border-t border-border-subtle">
        <table className="w-full min-w-[44rem] border-collapse" aria-label="Releases browsers run">
          <thead>
            <tr className="border-b border-border">
              <th className={TH}>Release</th>
              <th className={TH}>Sessions</th>
              <th className={TH}>Share</th>
              <th className={TH}>Mismatched</th>
              <th className={TH}>Last seen</th>
              <th className={`${TH} w-full`}>Standing</th>
            </tr>
          </thead>
          <tbody>
            {skew.clients.map((c) => (
              <ClientRow key={c.release} client={c} releaseHref={releaseHref} />
            ))}
          </tbody>
        </table>
      </div>
      <div className="space-y-1 px-4 pb-4 text-meta text-ink-muted">
        {inForce && (
          <p data-testid="env-client-releases-backend">
            Services answer with <span className="font-mono text-ink">{shortVersion(inForce)}</span>
            {lagging.length > 0 && (
              <>
                {"; "}
                {lagging.map((l, i) => (
                  <span key={l.service}>
                    {i > 0 && ", "}
                    <span className="font-mono">{l.service}</span> still on <span className="font-mono">{shortVersion(l.release)}</span>
                  </span>
                ))}
              </>
            )}
            .
          </p>
        )}
        <p data-testid="env-client-releases-floor">
          Older tabs are offered a reload when the backend moves on. To turn away releases older than one you name, set{" "}
          <code className="font-mono text-ink">skew.min_client_release</code> on the workload in{" "}
          <code className="font-mono text-ink">deploy/kcl/&lt;env&gt;/main.k</code>.
        </p>
        {skew.truncated && <p>Only the most recently seen releases are listed.</p>}
      </div>
    </div>
  );
}

function ClientRow({ client: c, releaseHref }: { client: ClientRelease; releaseHref: (version: string) => string }) {
  const standing = standingOf(c);
  return (
    <tr className="border-b border-border-subtle last:border-b-0" data-testid="env-client-release-row" data-release={c.release} data-standing={standing}>
      <td className={TD}>
        {c.releasesBehind === null ? (
          <span className="font-mono text-ink">{shortVersion(c.release)}</span>
        ) : (
          <Link href={releaseHref(c.release)} className={`${INK_LINK} font-mono`}>
            {shortVersion(c.release)}
          </Link>
        )}
      </td>
      <td className={`${TD} tabular-nums`}>{c.sessions > 0 ? c.sessions.toLocaleString() : "—"}</td>
      <td className={`${TD} tabular-nums`}>{pct(c.share)}</td>
      <td className={`${TD} tabular-nums ${c.mismatchRate > 0 ? (standing === "outdated" ? "text-danger-ink" : "text-warning-ink") : "text-ink-muted"}`}>
        {pct(c.mismatchRate)}
      </td>
      <td className={`${TD} text-ink-muted`}>{c.lastSeenMs > 0 ? <Ago at={new Date(c.lastSeenMs).toISOString()} /> : "—"}</td>
      <td className={TD}>
        <span className="inline-flex items-center gap-1.5">
          <StandingSwatch standing={standing} />
          <span className={standing === "live" ? "text-ink" : "text-ink-muted"}>{standingLabel(c)}</span>
        </span>
      </td>
    </tr>
  );
}

function Legend({ clients }: { clients: ClientRelease[] }) {
  const standings = [...new Set(clients.map(standingOf))];
  if (standings.length < 2) return null;
  const label = { live: "live release", behind: "older release", outdated: "turned away by the floor", unknown: "not promoted here" } as const;
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-meta text-ink-muted" aria-hidden="true">
      {standings.map((s) => (
        <li key={s} className="inline-flex items-center gap-1.5">
          <StandingSwatch standing={s} />
          {label[s]}
        </li>
      ))}
    </ul>
  );
}
