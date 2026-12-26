// Copyright (c) 2026 Reliant Labs

/**
 * "Your deploy is waiting for billing", at the top of Projects. A deploy that
 * needs Reliant Cloud billing is accepted and held, and until this card only
 * its own environment page said so (Forge/EnvPage/QueuedDeployBanner.tsx): a
 * person who deployed from a terminal, or claimed an app, saw an app that was
 * simply not online.
 *
 * It costs no request while nothing waits: the holds come with the org's
 * environment list, which the page already reads. Who may turn billing on is
 * the control plane's answer, and so is the launch credit it names.
 */

import { Hourglass } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { launchCreditLine } from "@/components/Billing/priceFormat";
import { useOrgEnvironments } from "@/hooks/apps-queries";
import { useGetCurrentUserUsageBilling } from "@/hooks/controlplane/billing-service-hooks_gen";
import { useGoToBilling } from "@/hooks/useGoToBilling";
import { useOrgScope } from "@/lib/orgScope";
import { isAppEnv } from "@/services/forge/apps";

import { consolePath } from "../Forge/Console/paths";

export function WaitingOnBillingCard() {
  const { orgId } = useOrgScope();
  const goToBilling = useGoToBilling("forge", { orgId });
  const { data } = useOrgEnvironments();
  const waiting = (data?.envs ?? []).filter((env) => isAppEnv(env) && env.waitingOnBilling);
  const canResolve = waiting.some((env) => env.waitingOnBilling?.callerCanResolve);
  const billing = useGetCurrentUserUsageBilling({ orgId: orgId ?? undefined }, { enabled: canResolve && !!orgId, staleTime: 60_000 });
  if (waiting.length === 0) return null;

  const [first] = waiting;
  const one = waiting.length === 1;
  const credit = canResolve ? launchCreditLine(billing.data?.launchCredit, false) : null;

  return (
    <section
      aria-labelledby="waiting-on-billing-title"
      className="flex flex-col gap-3 rounded-xl border border-warning-border bg-warning-surface px-4 py-3 sm:flex-row sm:items-start sm:justify-between"
      data-testid="waiting-on-billing"
    >
      <div className="flex min-w-0 gap-3">
        <Hourglass className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
        <div className="min-w-0 space-y-1">
          <h2 id="waiting-on-billing-title" className="text-ui font-medium text-foreground">
            {one ? `${first.project} is waiting for billing` : `${waiting.length} deploys are waiting for billing`}
          </h2>
          <p className="text-ui text-muted-foreground">
            {one ? "Your deploy is saved. It goes" : "Your deploys are saved. They go"} online by {one ? "itself" : "themselves"} once Reliant Cloud billing is on, with nothing to run again.
          </p>
          {!one && (
            <ul className="list-inside list-disc text-ui text-foreground">
              {waiting.map((env) => (
                <li key={env.id}>
                  {env.project} · {env.name}
                </li>
              ))}
            </ul>
          )}
          {credit && (
            <p className="text-ui text-foreground" data-testid="waiting-on-billing-credit">
              {credit}
            </p>
          )}
          {!canResolve && <p className="text-ui text-muted-foreground">Only an organization owner or admin can turn billing on. Ask one of them to open this page.</p>}
        </div>
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        {canResolve && (
          <Button size="sm" variant="outline" onClick={goToBilling} data-testid="waiting-on-billing-turn-on">
            Turn on billing
          </Button>
        )}
        {one && (
          <Button size="sm" variant="ghost" href={consolePath(first.project, { kind: "environment", env: first.name })}>
            See the deploy
          </Button>
        )}
      </div>
    </section>
  );
}
