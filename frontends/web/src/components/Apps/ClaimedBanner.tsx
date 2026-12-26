// Copyright (c) 2025 Reliant Labs

/**
 * What a finished claim did, said where its result is: the app is yours now,
 * what to do with it next, and, when the claimer chose between two free static
 * sites, which one is paused and that billing undoes it. An app whose deploy
 * is held for billing and has no address is not called live: the card says it
 * waits, and offers billing (WaitingOnBillingCard stands down for it). Set by
 * components/Claim/useClaimFlow.ts
 * (`?claimed=<project>[&pausedSite=<name>&kept=claimed|existing]`), read by
 * the page the claim lands on: Projects (`?show=apps`), the apps list, and,
 * in the forge shell a claim link opens in, the app's own Overview.
 */

import { useEffect, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { CircleCheck, ExternalLink, Hourglass } from "lucide-react";

import { launchCreditLine } from "@/components/Billing/priceFormat";
import Button from "@/components/forge-ui/button";
import { useApps, useOrgEnvironments } from "@/hooks/apps-queries";
import { useGetCurrentUserUsageBilling } from "@/hooks/controlplane/billing-service-hooks_gen";
import { useGoToBilling } from "@/hooks/useGoToBilling";
import { trackEvent } from "@/lib/analytics";
import { useOrgScope } from "@/lib/orgScope";
import { appPath } from "@/lib/paths";
import { isForgeShell } from "@/lib/shell";
import { isAppEnv } from "@/services/forge/apps";
import { openAddProject } from "@/store/addProjectDialogStore";

import { useStartAppChat } from "../Forge/Console/AppCodeCard";
import { analyticsPath, consolePath, obsViewPath } from "../Forge/Console/paths";
import { WaitingOnBillingCard } from "./WaitingOnBillingCard";

export interface PausedSite {
  /** The site that is paused. */
  name: string;
  /** Which one the person kept live. */
  kept: "claimed" | "existing";
}

type NextStep = "open" | "billing" | "deploy" | "domain" | "visitors" | "errors" | "change";

const chose = (step: NextStep) => () => trackEvent("claim_next_step_chosen", { step });

/** What can be said of the claimed app right now: its address, or what keeps it from having one. */
function useClaimedSite(name: string, paused: PausedSite | null) {
  const apps = useApps();
  const envs = useOrgEnvironments().data?.envs ?? [];
  const app = apps.apps.find((candidate) => candidate.name === name);
  // They kept the site they had: the claimed one is theirs, but it is the paused one.
  const live = paused?.kept !== "existing";
  // Environments come prod first; a custom domain already wins in each link.
  const url = live ? app?.envs.flatMap((env) => env.links)[0]?.url : undefined;
  // Still reading its address: the primary waits for it rather than pointing at the console, then moving.
  const reading = live && !url && (apps.loading || !!app?.envs.some((env) => env.loading));
  const waiting = envs.filter((env) => isAppEnv(env) && env.waitingOnBilling);
  // An older version may still be serving while a newer deploy waits: with an address, it is live.
  const held = live && !url ? waiting.filter((env) => env.project === name) : [];
  return { app, live, url, reading, held, saysEveryHold: held.length > 0 && held.length === waiting.length };
}

/** The billing card this one stands in for names the launch credit; so does this. Asked only while a deploy is held. */
function LaunchCredit({ orgId }: { orgId: string | null }) {
  const billing = useGetCurrentUserUsageBilling({ orgId: orgId ?? undefined }, { enabled: !!orgId, staleTime: 60_000 });
  const line = launchCreditLine(billing.data?.launchCredit, false);
  return line ? ` ${line}` : null;
}

/** The billing card on the page a claim landed on: left out while the claim card says all that is held. */
export function WaitingOnBillingBesideClaim({ name, paused }: { name: string; paused: PausedSite | null }) {
  return useClaimedSite(name, paused).saysEveryHold ? null : <WaitingOnBillingCard />;
}

/**
 * The site is already in the user's own org by the time this shows; the list
 * below may still be catching up, which the card says rather than leaving
 * the user to wonder.
 */
export function ClaimedBanner({
  name,
  listed,
  loading,
  paused,
  computerHref,
  inConsole = false,
}: {
  name: string;
  listed: boolean;
  loading: boolean;
  paused: PausedSite | null;
  /** Chats cannot run yet: where connecting a computer is, which changing the app needs first. */
  computerHref?: string;
  /** On the app's own console page: no way "to its console" from here. */
  inConsole?: boolean;
}) {
  const goToBilling = useGoToBilling("upgrade");
  const navigate = useNavigate();
  const { orgId } = useOrgScope();
  const turnOnBilling = useGoToBilling("forge", { orgId });
  const { app, live, url, reading, held } = useClaimedSite(name, paused);
  const { start, starting } = useStartAppChat(name);
  const projectId = app?.projectId;
  const waiting = !reading && held.length > 0;
  // The forge shell has no chats or Reliant projects to change it from.
  const agents = !isForgeShell();
  const canResolve = held.some((env) => env.waitingOnBilling?.callerCanResolve);
  const title = !live
    ? "Your app is yours, but paused"
    : waiting
      ? "Your app is yours, and waiting for billing"
      : // Not "live" until its address, or the lack of a hold, is known.
        reading
        ? "Your app is yours"
        : "Your app is live and yours";

  const change = () => {
    chose("change")();
    // No computer first (a project added without one can never hold the code), then the code itself.
    if (computerHref) void navigate({ href: computerHref });
    else if (projectId) void start(projectId);
    else openAddProject();
  };

  return (
    <section aria-labelledby="apps-claimed-title" className="flex flex-col gap-3 rounded-2xl border border-border bg-card p-5" data-testid="apps-claimed">
      <div className="flex items-start gap-3">
        {waiting ? (
          <Hourglass className="mt-0.5 h-5 w-5 shrink-0 text-warning-ink" aria-hidden="true" />
        ) : (
          <CircleCheck className="mt-0.5 h-5 w-5 shrink-0 text-success-ink" aria-hidden="true" />
        )}
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <h2 id="apps-claimed-title" className="text-section text-foreground">
            {title}
          </h2>
          <p className="text-ui text-foreground" role="status">
            <strong className="font-semibold">{name}</strong> is yours now.
            {!loading && !listed && " It can take a moment to appear in this list."}
            {paused && (
              <span data-testid="apps-claimed-paused">
                {" "}
                {paused.kept === "claimed" ? "You chose free hosting for the site you claimed. " : "You kept free hosting where it was. "}
                <strong className="font-semibold">{paused.name}</strong> is paused.{" "}
                <button type="button" onClick={goToBilling} className="font-medium underline underline-offset-2">
                  Review billing
                </button>
              </span>
            )}
          </p>
          {waiting ? (
            <p className="text-ui text-muted-foreground" data-testid="claimed-waiting">
              Your deploy is saved. It goes online by itself once Reliant Cloud billing is on, with nothing to run again.
              {!canResolve && " Only an organization owner or admin can turn billing on, so ask one of them."}
              {canResolve && <LaunchCredit orgId={orgId} />}
            </p>
          ) : (
            <p className="text-ui text-muted-foreground">
              {agents ? "Next, you can put it on your own domain, see how it is doing, or ask an agent to change it" : "Next, you can put it on your own domain and see how it is doing"}
              {!agents ? "." : computerHref ? ". An agent needs a computer, so connect one first." : app && !projectId ? ": open its code here first." : "."}
            </p>
          )}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {reading ? (
          <Button variant="primary" loading data-testid="claimed-open">
            Open your app
          </Button>
        ) : waiting && canResolve ? (
          <Button
            variant="primary"
            onClick={() => {
              chose("billing")();
              turnOnBilling();
            }}
            data-testid="claimed-billing"
          >
            Turn on billing
          </Button>
        ) : url ? (
          <Button
            variant="primary"
            href={url}
            target="_blank"
            rel="noreferrer"
            rightIcon={<ExternalLink className="h-4 w-4" aria-hidden="true" />}
            onClick={chose("open")}
            data-testid="claimed-open"
          >
            Open your app
          </Button>
        ) : waiting || inConsole ? null : (
          <Button variant="primary" href={appPath(name)} onClick={chose("open")} data-testid="claimed-open">
            Open its console
          </Button>
        )}
        {waiting && (
          <Button variant="outline" href={consolePath(name, { kind: "environment", env: held[0]!.name })} onClick={chose("deploy")} data-testid="claimed-deploy">
            See the deploy
          </Button>
        )}
        <Button variant="outline" href={consolePath(name, { kind: "domains" })} onClick={chose("domain")} data-testid="claimed-domain">
          Add a custom domain
        </Button>
        {/* Nothing has visited, or failed, an app that is not online. */}
        {!waiting && (
          <>
            <Button variant="ghost" href={analyticsPath(name)} onClick={chose("visitors")} data-testid="claimed-visitors">
              See visitors
            </Button>
            <Button variant="ghost" href={obsViewPath(name, "errors")} onClick={chose("errors")} data-testid="claimed-errors">
              See errors
            </Button>
          </>
        )}
        {agents && (
          <Button variant="ghost" onClick={change} loading={starting !== null} data-testid="claimed-change">
            Change it with an agent
          </Button>
        )}
      </div>
    </section>
  );
}

/**
 * The app a finished claim just made the user's own. Remembered, then
 * dropped from the URL (the page's other search, its filter, stays), so a
 * reload or a shared link does not highlight it again. `found` holds off
 * until the list has loaded: the claim moved the site into the user's org,
 * and the list is what shows it.
 */
export function useClaimedApp(names: string[], loading: boolean): { name: string | null; found: boolean; paused: PausedSite | null } {
  const navigate = useNavigate();
  const { claimed, pausedSite, kept } = useSearch({ strict: false }) as {
    claimed?: string;
    pausedSite?: string;
    kept?: "claimed" | "existing";
  };
  // Read on the first render too, so the page never draws a frame as if there were no claim.
  const [name, setName] = useState<string | null>(claimed ?? null);
  const [paused, setPaused] = useState<PausedSite | null>(pausedSite && kept ? { name: pausedSite, kept } : null);

  useEffect(() => {
    if (!claimed) return;
    setName(claimed);
    setPaused(pausedSite && kept ? { name: pausedSite, kept } : null);
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, claimed: undefined, pausedSite: undefined, kept: undefined }),
      replace: true,
    } as never);
  }, [claimed, pausedSite, kept, navigate]);

  return { name, found: !loading && name !== null && names.includes(name), paused };
}
