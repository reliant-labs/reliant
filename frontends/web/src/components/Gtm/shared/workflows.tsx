// Copyright (c) 2026 Reliant Labs

/**
 * What a campaign's Workflows tab and GTM › Workflows share: a workflow's
 * state and last run, a template's hint, and what to know before setting one
 * up (a template that needs a machine while the person has none, and what an
 * unattended run may spend).
 */

import { useQuery } from "@tanstack/react-query";
import { ExternalLink, Info } from "lucide-react";
import type { ReactNode } from "react";

import Link from "@/components/forge-ui/link";
import type { GtmCampaignWorkflow, GtmWorkflowTemplate } from "@/gen/reliant/v1/gtm_workflows_pb";
import { daemonRegistryServiceQueries } from "@/hooks/daemon-registry-service-hooks_gen";
import { runPath } from "@/lib/paths";

import { formatWhen, RunStateBadge } from "./ui";

export const WORKFLOW_CHAT_OPENED = "Chat opened: send the prompt to create the workflow";

/** Where a linked workflow stands: missing, a draft, enabled, paused (activations, none enabled), or not enabled yet. */
export function workflowState(w: Pick<GtmCampaignWorkflow, "workflowMissing" | "complete" | "enabled" | "activationCount">): { label: string; variant: "success" | "warning" | "error" | "neutral" } {
  if (w.workflowMissing) return { label: "Missing", variant: "error" };
  if (w.enabled) return { label: "Enabled", variant: "success" };
  if (w.activationCount > 0) return { label: "Paused", variant: "warning" };
  if (!w.complete) return { label: "Draft", variant: "neutral" };
  return { label: "Not enabled", variant: "neutral" };
}

/** What a missing agent tool brings, in a person's words (templateHint); a tool not listed reads as plain "Coming soon". */
const TOOL_FEATURE: Record<string, string> = {
  get_gtm_thread: "reply tracking",
  record_gtm_reply: "reply tracking",
  list_gtm_replies: "reply tracking",
  list_gtm_follow_ups: "follow-ups",
  save_gtm_follow_up: "follow-ups",
  list_gtm_crm_outbox: "CRM sync",
  ack_gtm_crm_sync: "CRM sync",
  send_gtm_email: "email sending",
  list_gtm_prospects: "prospects",
  save_gtm_prospect: "prospects",
  set_gtm_prospect_status: "prospects",
  get_gtm_campaign_brief: "campaign briefs",
  get_gtm_drafting_brief: "campaign briefs",
  list_gtm_campaign_steps: "campaign steps",
  update_gtm_campaign_step: "campaign steps",
  list_gtm_angles: "messaging angles",
  save_gtm_angle: "messaging angles",
  read_product_analytics: "product analytics",
};

/** The menu's short trailing line for a template: where it runs, or (under "Coming soon") what it waits for. */
export function templateHint(t: Pick<GtmWorkflowTemplate, "available" | "missingTools" | "needsMcp" | "needsMachine">): string {
  if (!t.available) {
    // What the missing tools bring, never their names; at most two, so the template's name keeps room on a phone.
    const features = [...new Set(t.missingTools.map((tool) => TOOL_FEATURE[tool]).filter((f): f is string => !!f))];
    if (features.length === 0) return "Coming soon";
    return `Coming soon: needs ${features.slice(0, 2).join(" and ")}${features.length > 2 ? " and more" : ""}`;
  }
  if (t.needsMcp) return "Machine, MCP";
  if (t.needsMachine) return "Machine";
  return "No machine";
}

/** The person's machines and pools, when they can be read: either one lets a machine-bound workflow run. */
function useHasMachineOrPool(): boolean | undefined {
  const daemons = useQuery({ ...daemonRegistryServiceQueries.listDaemons({}), staleTime: 30_000 });
  const pools = useQuery({ ...daemonRegistryServiceQueries.listMachinePools({}), staleTime: 30_000, retry: false });
  if ((daemons.data?.daemons.length ?? 0) > 0 || (pools.data?.pools.length ?? 0) > 0) return true;
  if (daemons.isSuccess && (pools.isSuccess || pools.isError)) return false;
  return undefined;
}

/** When a workflow last ran and how it went; the run itself only where the server names it (its owner's). */
export function LastRun({ workflow: w, labelled = false }: { workflow: Pick<GtmCampaignWorkflow, "lastFiredAt" | "lastRunState" | "lastRunChatId">; /** Beside a "Last run" label already. */ labelled?: boolean }) {
  if (!w.lastFiredAt) return <span>{labelled ? "Never" : "Never run"}</span>;
  return (
    <>
      <span>{labelled ? formatWhen(w.lastFiredAt) : `Last run ${formatWhen(w.lastFiredAt)}`}</span>
      <RunStateBadge state={w.lastRunState} />
      {w.lastRunChatId && (
        <Link href={runPath(w.lastRunChatId)} className="inline-flex items-center gap-1 underline underline-offset-2 hover:text-ink">
          Open run
          <ExternalLink className="size-3" aria-hidden="true" />
        </Link>
      )}
    </>
  );
}

/** Before setting one up: the templates that need a machine, for someone with none, and who pays for an unattended run. */
export function WorkflowSetupNotes({ templates }: { templates: readonly GtmWorkflowTemplate[] }) {
  const hasMachine = useHasMachineOrPool();
  const machineBound = templates.filter((t) => t.available && (t.needsMcp || t.needsMachine));
  return (
    <>
      {hasMachine === false && machineBound.length > 0 && (
        <Banner tone="warning" testId="gtm-workflows-no-machine">
          {machineBound.map((t) => t.name).join(", ")} {machineBound.length === 1 ? "runs" : "run"} only on a machine or a machine pool (MCP tools, or a checkout), and you have none yet. Connect a machine before you enable{" "}
          {machineBound.length === 1 ? "it" : "them"}.
        </Banner>
      )}
      <Banner tone="info" testId="gtm-workflows-funding">
        You enable a workflow yourself, in a GTM project you own (no repository needed), and it runs as you. In an org with teammates, an unattended run spends only the org's model keys granted to you, or Reliant credits: ask an org admin if you have neither.
      </Banner>
    </>
  );
}

function Banner({ tone, testId, children }: { tone: "info" | "warning"; testId: string; children: ReactNode }) {
  return (
    <p
      className={`flex items-start gap-2 rounded-lg border px-3 py-2 text-sm ${tone === "warning" ? "border-warning-border bg-warning-surface text-warning-ink" : "border-border bg-surface-sunken text-ink-muted"}`}
      role={tone === "warning" ? "status" : undefined}
      data-testid={testId}
    >
      <Info className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
      <span>{children}</span>
    </p>
  );
}
