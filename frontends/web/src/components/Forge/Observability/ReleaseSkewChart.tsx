// Copyright (c) 2026 Reliant Labs

/**
 * Observability's release skew line, under the release markers when the view
 * is one environment: which releases its browsers ran in the last hour, as
 * one bar of their shares, with the mismatch rate and a way to the
 * environment page's Live client releases card, which lists them.
 *
 * Quiet by design. An environment no page reports a release for, or a control
 * plane without the read, shows nothing here: the card on the environment
 * page is where that is explained.
 */

import { Layers } from "lucide-react";

import Link from "@/components/forge-ui/link";
import { useReleaseSkew } from "@/hooks/observability-queries";
import { obsErrorMessage, releaseHealthErrorKind } from "@/services/controlPlane/observability/errors";

import { CLIENT_RELEASES_WINDOW_MS, ClientReleaseMix, pct } from "../EnvPage/clientReleases";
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
  const behind = data.clients.filter((c) => !c.live).reduce((n, c) => n + c.share, 0);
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
