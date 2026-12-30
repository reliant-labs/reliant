// Copyright (c) 2025 Reliant Labs

/**
 * A CLAIMED APP WITHOUT BILLING, said once at the top of the environment's page:
 * when its servers and databases pause, or that they are paused, what is kept
 * and what ends it. The owner was told the same date by email.
 *
 * The control plane sends the date only once that email went out, and drops it
 * as soon as billing is set up (DeployEnvironment.claimed_pause). The banner
 * shows what it sends and works out nothing itself.
 */

import { CirclePause } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { useCloudEnvironments } from "@/hooks/forge-queries";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import type { CloudEnv } from "@/services/forge/cloudEnvs";

import { useOrgAuthority } from "../orgAuthority";

export function ClaimedPauseBanner({
  forgeProject,
  environmentId,
  onSetUpBilling,
}: {
  forgeProject: string;
  environmentId: string;
  /** Go to billing, carrying this page as the way back. */
  onSetUpBilling: () => void;
}) {
  const { data } = useCloudEnvironments(forgeProject);
  const pause = data?.envs.find((env) => env.id === environmentId)?.claimedPause;
  const member = useOrgAuthority() === "member";
  if (!pause) return null;

  return (
    <section
      className="flex flex-col gap-3 rounded-lg border border-warning-border bg-warning-surface px-4 py-3 sm:flex-row sm:items-start sm:justify-between"
      data-testid="claimed-pause-banner"
      data-paused={pause.pausedAt !== undefined}
      aria-labelledby="claimed-pause-title"
    >
      <div className="flex min-w-0 gap-3">
        <CirclePause className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
        <div className="min-w-0 space-y-1">
          <h2 id="claimed-pause-title" className="text-sm font-medium text-ink">
            {titleOf(pause)}
          </h2>
          <p className="text-sm text-ink-muted">
            {pause.pausedAt
              ? "This organization has no Reliant Cloud billing. Set it up to run them again."
              : "This organization has no Reliant Cloud billing. Set it up to keep them running."}{" "}
            Your data is kept, and a static site stays online.
          </p>
          <p className="text-sm text-ink-muted">
            Billing belongs to one organization: if you have it in another one, it does not cover this one.
          </p>
          {member && <p className="text-sm text-ink-muted">Only an organization owner or admin can set up billing. Ask one of them.</p>}
        </div>
      </div>
      {!member && (
        <Button size="sm" variant="outline" onClick={onSetUpBilling} data-testid="claimed-pause-set-up-billing">
          Set up billing
        </Button>
      )}
    </section>
  );
}

/** The date can be past with nothing paused: the pause also waits for a database backup. */
function titleOf(pause: NonNullable<CloudEnv["claimedPause"]>): string {
  if (pause.pausedAt) return "Servers and databases are paused";
  if (Date.parse(pause.pauseAt) <= Date.now()) return "Servers and databases are about to pause";
  return `Servers and databases pause on ${formatAbsoluteTime(pause.pauseAt)}`;
}
