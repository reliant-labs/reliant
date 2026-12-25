// Copyright (c) 2026 Reliant Labs

/**
 * Observability's release skew line, under the release markers when the view
 * is one environment: which releases its browsers ran in the last hour, as
 * one bar of their shares, with the mismatch rate and a way to the
 * environment page's Live client releases card, which lists them.
 *
 * ClientReleasesLine is the same read, compact, for the Releases dashboard's
 * release-health card of each environment (Dashboards/DeliveryPanels.tsx).
 *
 * Quiet by design. An environment no page reports a release for, or a control
 * plane without the read, shows nothing here: the card on the environment
 * page is where that is explained.
 */

import { Layers } from "lucide-react";

import Link from "@/components/forge-ui/link";
import { useReleaseSkew } from "@/hooks/observability-queries";
import { obsErrorMessage, releaseHealthErrorKind } from "@/services/controlPlane/observability/errors";

import { CLIENT_RELEASES_WINDOW_MS, ClientReleaseMix, pct, standingOf } from "../EnvPage/clientReleases";
import { shortVersion } from "../Releases/releaseModel";
import { INK_LINK } from "../Releases/releaseParts";

export interface ReleaseSkewChartProps {
  orgId: string;
  projectId?: string;
  envId: string;
  /** The environment page, where the card lists every release. Omitted: no link. */
  envHref?: string;
}

export function ReleaseSkewChart({ orgId, projectId, envId, envHref }: ReleaseSkewChartProps) {
  const skew = useReleaseSkew(orgId, projectId, envId, CLIENT_RELEASES_WINDOW_MS);
  const line = "space-y-2 rounded-lg border border-border/60 bg-surface-sunken px-3 py-2 text-xs text-ink-muted";

  if (skew.error && !skew.data) {
    if (releaseHealthErrorKind(skew.error) === "not-available") return null;
    const why = obsErrorMessage(skew.error);
    return (
      <p className={line} data-testid="obs-release-skew" data-status="error" role="status">
        Client releases aren&apos;t shown: they couldn&apos;t be read{why ? ` (${why})` : ""}.
      </p>
    );
  }
  const data = skew.data;
  if (!data || data.clients.length === 0) return null;

  const releases = data.clients.length;
  const behind = data.clients.filter((c) => !c.live && c.releasesBehind !== null && c.releasesBehind > 0).reduce((n, c) => n + c.share, 0);
  return (
    <div className={line} data-testid="obs-release-skew" data-status="ok">
      <p className="flex flex-wrap items-center gap-2">
        <Layers className="h-3.5 w-3.5" aria-hidden="true" />
        <span>
          Browsers ran {releases === 1 ? "1 release" : `${releases} releases`} in the last hour
          {data.liveRelease && (
            <>
              {" "}
              · <span className="font-mono text-ink">{shortVersion(data.liveRelease)}</span> is live
            </>
          )}
          {behind > 0 && <> · {pct(behind)} of requests from older pages</>} · {pct(data.mismatchRate)} mismatched
          {data.truncated && <> · release mix incomplete</>}
        </span>
        {envHref && (
          <Link href={envHref} className={`${INK_LINK} ml-auto`} data-testid="obs-release-skew-env">
            Live client releases
          </Link>
        )}
      </p>
      <ClientReleaseMix skew={data} />
    </div>
  );
}

/**
 * One environment's client releases in two lines, for its release-health
 * card: the mix bar, and how much of the traffic comes from pages on the live
 * release, older ones and ones the floor turns away. Nothing while loading,
 * on an error or when no page sent a release.
 */
export function ClientReleasesLine({ orgId, projectId, envId }: Omit<ReleaseSkewChartProps, "envHref">) {
  const skew = useReleaseSkew(orgId, projectId, envId, CLIENT_RELEASES_WINDOW_MS);
  const data = skew.data;
  if (!data || data.clients.length === 0) return null;
  const clients = data.clients;
  const share = (pick: (c: (typeof clients)[number]) => boolean) => clients.filter(pick).reduce((n, c) => n + c.share, 0);
  const live = share((c) => c.live);
  const outdated = share((c) => standingOf(c) === "outdated");
  const older = share((c) => standingOf(c) === "behind" && c.releasesBehind !== null && c.releasesBehind > 0);
  const unknown = share((c) => standingOf(c) === "unknown");
  const parts = [`${pct(live)} on the live release`];
  if (older > 0.0005) parts.push(`${pct(older)} on older pages`);
  if (outdated > 0.0005) parts.push(`${pct(outdated)} turned away`);
  if (unknown > 0.0005) parts.push(`${pct(unknown)} not promoted here`);
  if (data.truncated) parts.push("release mix incomplete");
  return (
    <div className="mt-3 space-y-1.5" data-testid="release-health-clients">
      <p className="text-xs text-ink-muted">
        <span className="font-medium text-ink">Browsers</span> · {parts.join(" · ")}
      </p>
      <ClientReleaseMix skew={data} className="h-1.5" />
    </div>
  );
}
