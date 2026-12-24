// Copyright (c) 2026 Reliant Labs

/**
 * The pieces the "which releases do the browsers run" views share: the env
 * page's Live client releases card (EnvClientReleases) and Observability's
 * release skew chart (Observability/ReleaseSkewChart). The numbers are the
 * server's (GetReleaseSkew, releaseSkewApi.ts); these only say them.
 */

import { cn } from "@/lib/utils";
import type { ClientRelease, ReleaseSkew } from "@/services/controlPlane/observability/releaseSkewApi";

import { shortVersion } from "../Releases/releaseModel";

/** The window the card and the chart read: the last hour, as of the server's clock. */
export const CLIENT_RELEASES_WINDOW_MS = 60 * 60_000;

/** A release's standing against the environment's current one. */
export type ClientStanding = "live" | "behind" | "outdated" | "unknown";

/** Outdated: the floor refuses its requests. Behind: an older release still answered. Unknown: one the ledger never promoted here. */
export function standingOf(c: ClientRelease): ClientStanding {
  if (c.live) return "live";
  if (c.requests > 0 && c.outdatedRequests >= c.requests / 2) return "outdated";
  return c.releasesBehind === null ? "unknown" : "behind";
}

const SEGMENT: Record<ClientStanding, string> = {
  live: "bg-success",
  behind: "bg-warning",
  outdated: "bg-danger",
  unknown: "bg-ink/30",
};

/** "1 release behind", "live", "turned away", "not promoted here". */
export function standingLabel(c: ClientRelease): string {
  switch (standingOf(c)) {
    case "live":
      return "live";
    case "outdated":
      return "turned away (older than the floor)";
    case "unknown":
      return "not promoted here";
    case "behind":
      return c.releasesBehind === 1 ? "1 release behind" : `${c.releasesBehind} releases behind`;
  }
}

/** A share or rate as a percent a person reads: "0.4%", "12%", "<0.1%". */
export function pct(v: number): string {
  if (v <= 0) return "0%";
  if (v < 0.001) return "<0.1%";
  if (v < 0.1) return `${(v * 100).toFixed(1)}%`;
  return `${Math.round(v * 100)}%`;
}

/** The release in force: the release most services answered with (each service's first row is its current one). */
export function backendRelease(skew: ReleaseSkew): string {
  const seen = new Set<string>();
  const count = new Map<string, number>();
  for (const b of skew.backends) {
    if (seen.has(b.service)) continue;
    seen.add(b.service);
    count.set(b.release, (count.get(b.release) ?? 0) + 1);
  }
  let best = "";
  for (const [release, n] of count) if (n > (count.get(best) ?? 0)) best = release;
  return best;
}

/** The services answering with a release other than the one in force: a rollout still in flight, or a pod left behind. */
export function servicesOffRelease(skew: ReleaseSkew): { service: string; release: string }[] {
  const inForce = backendRelease(skew);
  const seen = new Set<string>();
  const out: { service: string; release: string }[] = [];
  for (const b of skew.backends) {
    if (seen.has(b.service)) continue;
    seen.add(b.service);
    if (inForce && b.release !== inForce) out.push({ service: b.service, release: b.release });
  }
  return out;
}

/**
 * One bar, one segment per release, as wide as its share of the requests:
 * green on the live release, amber behind, red turned away by the floor.
 */
export function ClientReleaseMix({ skew, className }: { skew: ReleaseSkew; className?: string }) {
  const shown = skew.clients.filter((c) => c.share > 0);
  if (!shown.length) return null;
  return (
    <div
      className={cn("flex h-2.5 w-full overflow-hidden rounded-full bg-ink/5", className)}
      role="img"
      aria-label={shown.map((c) => `${shortVersion(c.release)} ${pct(c.share)} (${standingLabel(c)})`).join(", ")}
      data-testid="client-release-mix"
    >
      {shown.map((c) => (
        <div
          key={c.release}
          className={cn("h-full border-r border-surface last:border-r-0", SEGMENT[standingOf(c)])}
          style={{ width: `${Math.max(c.share * 100, 0.75)}%` }}
          title={`${c.release}: ${pct(c.share)} of requests, ${standingLabel(c)}`}
          data-standing={standingOf(c)}
        />
      ))}
    </div>
  );
}

/** The legend's swatch for a standing. */
export function StandingSwatch({ standing }: { standing: ClientStanding }) {
  return <span aria-hidden="true" className={cn("inline-block h-2 w-2 shrink-0 rounded-full", SEGMENT[standing])} />;
}
