// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Overview's first-run guide: the four steps that make GTM useful to an
 * org that has just turned it on, none of which needs a repository, a machine
 * or Slack (research/gtm/phase4/design-repo-free-gtm.md §2.2):
 *
 *   1. Positioning        what the org sells and to whom (GetPositioning has a
 *                         revision);
 *   2. Your own sources   the domains, repos and product names facts are
 *                         sourced on (GetFirstPartySources has a revision);
 *   3. A campaign         (ListCampaigns has one);
 *   4. Two workflows      the drafter and founder reminders, tailored by the
 *                         agent from their seed templates and left as drafts
 *                         for the person to turn on ("Ask the agent": in the
 *                         person's GTM project, made for them when they have
 *                         no project: gtmProject.ts).
 *
 * Steps 1–3 tick themselves from the reads; step 4 cannot be read back, so it
 * stays an action. The guide shows until 1–3 are done and the person hides
 * it; hidden is remembered per org in this browser.
 */

import { Check, ClipboardList } from "lucide-react";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import { useState, type ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import { useGetFirstPartySources, useGetPositioning, useListCampaigns } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { AskAgentButton } from "../shared/AskAgentButton";

/** The agent's ask for step 4: both templates, tailored, saved as drafts only. */
export const FIRST_WORKFLOWS_PROMPT = [
  "Set up two GTM workflows for me from their seed templates, as my own user workflows: the drafter and founder reminders.",
  "Read each with get_gtm_workflow_template (keys drafter and founder-reminders), answer every TAILOR line from our positioning (get_gtm_positioning) and campaigns (list_gtm_campaigns), and save each with create_workflow.",
  "Leave them drafts: never enable them, give them a live trigger or run them. I will review them and turn them on myself.",
  "They need no repository or machine. If something they need is not connected (Slack for the reminders' digest, an integration, a credential), say what and leave that step for me; do not ask me for a secret in this chat.",
].join(" ");

const HIDDEN_KEY = (orgId: string) => `gtm-first-run-hidden:${orgId}`;

function readHidden(orgId: string): boolean {
  try {
    return window.localStorage.getItem(HIDDEN_KEY(orgId)) === "1";
  } catch {
    return false;
  }
}

export interface FirstRunSteps {
  positioning: boolean;
  sources: boolean;
  campaign: boolean;
}

/** Whether the guide shows: until steps 1–3 are done and the person hides it. */
export function showFirstRunGuide(steps: FirstRunSteps, hidden: boolean): boolean {
  return !(steps.positioning && steps.sources && steps.campaign && hidden);
}

export function FirstRunGuide({ orgId }: { orgId: string }) {
  const positioningQ = useGetPositioning({ orgId }, { enabled: !!orgId });
  const sourcesQ = useGetFirstPartySources({ orgId }, { enabled: !!orgId });
  const campaignsQ = useListCampaigns({ orgId, pageSize: 1 }, { enabled: !!orgId });
  const [hidden, setHidden] = useState(() => readHidden(orgId));

  // Nothing until every read answers: a guide that ticks itself a moment
  // after it shows reads as broken. A failed read hides the guide rather than
  // claiming a step is still to do.
  if (!positioningQ.isSuccess || !sourcesQ.isSuccess || !campaignsQ.isSuccess) return null;
  const steps: FirstRunSteps = {
    positioning: (positioningQ.data.positioning?.revision ?? 0) > 0,
    sources: (sourcesQ.data.sources?.revision ?? 0) > 0,
    campaign: (campaignsQ.data.campaigns?.length ?? 0) > 0,
  };
  if (!showFirstRunGuide(steps, hidden)) return null;
  const allDone = steps.positioning && steps.sources && steps.campaign;

  const hide = () => {
    try {
      window.localStorage.setItem(HIDDEN_KEY(orgId), "1");
    } catch {
      // Private mode: hidden for this visit only.
    }
    setHidden(true);
  };

  return (
    <section aria-labelledby="gtm-first-run-title" className="rounded-lg border border-border bg-surface" data-testid="gtm-first-run">
      <div className="flex flex-wrap items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0">
          <h2 id="gtm-first-run-title" className="text-sm font-semibold text-ink">
            Get started with GTM
          </h2>
          <p className="mt-0.5 text-sm text-ink-muted">Four steps, all in Reliant: no repository, machine or Slack needed.</p>
        </div>
        {allDone && (
          <Button variant="ghost" size="sm" onClick={hide} data-testid="gtm-first-run-hide">
            Hide guide
          </Button>
        )}
      </div>
      <ol className="divide-y divide-border">
        <Step n={1} done={steps.positioning} title="Say what you sell, and to whom" detail="Your positioning is what every draft starts from.">
          <StepLink href={gtmPath("positioning")}>Positioning</StepLink>
        </Step>
        <Step n={2} done={steps.sources} title="Name your own sites, repos and product names" detail="Facts sourced on them can be claimed in copy; everything else waits for a person to verify.">
          <StepLink href={gtmPath("positioning")}>Positioning &amp; facts</StepLink>
        </Step>
        <Step n={3} done={steps.campaign} title="Start a campaign" detail="A goal, its channels and dates: what the agent drafts for.">
          <StepLink href={gtmPath("campaigns")}>Campaigns</StepLink>
        </Step>
        <Step
          n={4}
          done={false}
          title="Turn on the drafter and founder reminders"
          detail="The agent tailors both from their templates and leaves them as drafts. You review them and turn them on."
        >
          <AskAgentButton slug="first-workflows" label="Set up these workflows" icon={<WorkflowsIcon />} variant="outline" size="xs" prompt={FIRST_WORKFLOWS_PROMPT} preferWorkspace={false} />
        </Step>
      </ol>
    </section>
  );
}

function Step({ n, done, title, detail, children }: { n: number; done: boolean; title: string; detail: string; children: ReactNode }) {
  return (
    <li className="flex flex-wrap items-center gap-3 px-4 py-3" data-testid={`gtm-first-run-step-${n}`} data-done={done || undefined}>
      <span
        className={cn(
          "flex size-6 shrink-0 items-center justify-center rounded-full border text-xs tabular-nums",
          done ? "border-border text-ink-muted" : "border-border-strong text-ink",
        )}
        aria-hidden="true"
      >
        {done ? <Check className="size-3.5" /> : n}
      </span>
      <div className="min-w-0 flex-1">
        <p className={cn("text-sm font-medium", done ? "text-ink-muted line-through" : "text-ink")}>
          {title}
          {done && <span className="sr-only"> (done)</span>}
        </p>
        <p className="text-xs text-ink-muted">{detail}</p>
      </div>
      {!done && children}
    </li>
  );
}

function StepLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <Link
      href={href}
      className="inline-flex items-center gap-1.5 rounded-sm text-sm font-medium text-ink underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <ClipboardList className="size-3.5" aria-hidden="true" />
      {children}
    </Link>
  );
}
