// Copyright (c) 2026 Reliant Labs

/**
 * A campaign's linked workflows (ListCampaignWorkflows): each with its
 * purpose, owner, whether it is enabled or paused, and how its latest run
 * went. The run and the builder are linked for the workflow's owner only
 * (the server names the run for the owner alone); a teammate sees the state.
 * Unlinking is a person's act and leaves the workflow and its activations as
 * they are.
 *
 * "Create a tailored workflow" lists the org's workflow templates by purpose
 * (ListWorkflowTemplates). One whose tools are not all here yet
 * (available=false) is shown, disabled, with what it is missing. Picking one
 * opens a chat with tailoredWorkflowPrompt waiting, unsent: the agent tailors
 * the template, creates the workflow as the person's own, links it, and never
 * enables it. A user workflow needs no checkout, so no workspace is made.
 *
 * Preflight: a template that needs MCP (or a machine) while the person has no
 * machine or pool says so up front; and in a team org an unattended run
 * spends only org model keys granted to its owner, or credits.
 */

import { ChevronDown, Unlink } from "lucide-react";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import { useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import type { GtmCampaign } from "@/gen/reliant/v1/gtm_pb";
import type { GtmCampaignWorkflow, GtmWorkflowTemplate } from "@/gen/reliant/v1/gtm_workflows_pb";
import { useListCampaignWorkflows, useListWorkflowTemplates, useUnlinkCampaignWorkflow } from "@/hooks/gtm-service-hooks_gen";
import { useAuthUserId } from "@/lib/auth/use-auth";
import { workflowBuilderPath } from "@/lib/paths";

import { tailoredWorkflowPrompt } from "../shared/askAgent";
import { useAskAgent } from "../shared/AskAgentButton";
import { useGtmOrgId } from "../shared/GtmShell";
import { purposeKey, purposeLabel } from "../shared/ui";
import { LastRun, templateHint, WORKFLOW_CHAT_OPENED, WorkflowSetupNotes, workflowState } from "../shared/workflows";
import { useGtmWriteError } from "../shared/writes";

export function WorkflowsPanel({ campaign }: { campaign: GtmCampaign }) {
  const orgId = useGtmOrgId();
  const me = useAuthUserId();
  const q = useListCampaignWorkflows({ orgId, campaignId: campaign.id }, { enabled: !!orgId });
  const templatesQ = useListWorkflowTemplates({ orgId }, { enabled: !!orgId });
  const templates = templatesQ.data?.templates ?? [];
  const [unlinking, setUnlinking] = useState<GtmCampaignWorkflow | null>(null);
  const { ask, starting, dialog } = useAskAgent({ slug: "workflow", title: "Create a tailored workflow", startedToast: WORKFLOW_CHAT_OPENED, preferWorkspace: false });
  const workflows = q.data?.workflows ?? [];

  const create = (t: GtmWorkflowTemplate) =>
    void ask(
      tailoredWorkflowPrompt({
        campaignId: campaign.id,
        campaignName: campaign.name,
        purpose: purposeLabel(t.purpose),
        purposeKey: purposeKey(t.purpose),
        templateKey: t.key,
        templateName: t.name,
        needsMcp: t.needsMcp,
        needsMachine: t.needsMachine,
        defaultPoolName: t.defaultMachinePoolName || undefined,
      }),
    );

  return (
    <div className="space-y-4" data-testid="gtm-campaign-workflows">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="max-w-prose text-sm text-ink-muted">Workflows that work for this campaign. Each reads the campaign's direction and steps on every run, so a change here changes the next run.</p>
        <DropdownMenu
          align="right"
          label="Create a tailored workflow"
          menuClassName="w-96 max-w-[calc(100vw-2rem)]"
          trigger={(props) => (
            <Button {...props} variant="primary" size="sm" leftIcon={<WorkflowsIcon />} rightIcon={<ChevronDown />} loading={starting} disabled={templatesQ.isPending || templates.length === 0}>
              Create a tailored workflow
            </Button>
          )}
          groups={[
            { label: "From a template", items: templates.filter((t) => t.available) },
            { label: "Coming soon", items: templates.filter((t) => !t.available) },
          ]
            .filter((g) => g.items.length > 0)
            .map((g) => ({
              label: g.label,
              items: g.items.map((t) => ({
                label: t.name,
                hint: templateHint(t),
                disabled: !t.available,
                onClick: () => create(t),
                testId: `gtm-workflow-template-${t.key}`,
              })),
            }))}
        />
      </div>
      <WorkflowSetupNotes templates={templates} />
      {q.isPending ? (
        <SkeletonLoader variant="card" count={2} />
      ) : q.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-muted" role="alert">
          The linked workflows could not be read.
          <Button variant="ghost" size="xs" onClick={() => void q.refetch()}>
            Try again
          </Button>
        </div>
      ) : workflows.length === 0 ? (
        <p className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-sm text-ink-muted" data-testid="gtm-workflows-empty">
          No workflows yet. Create a tailored one from a template: the agent drafts it as yours, linked here, and leaves it for you to enable.
        </p>
      ) : (
        <ul className="divide-y divide-border rounded-lg border border-border bg-surface">
          {workflows.map((w) => (
            <WorkflowRow key={w.id} workflow={w} mine={!!me && w.workflowOwnerId === me} onUnlink={() => setUnlinking(w)} />
          ))}
        </ul>
      )}
      {unlinking && <UnlinkDialog campaignId={campaign.id} workflow={unlinking} onClose={() => setUnlinking(null)} />}
      {dialog}
    </div>
  );
}

function WorkflowRow({ workflow: w, mine, onUnlink }: { workflow: GtmCampaignWorkflow; mine: boolean; onUnlink: () => void }) {
  const state = workflowState(w);
  const name = w.workflowName || "A workflow that is no longer here";
  return (
    <li className="flex flex-wrap items-start gap-x-4 gap-y-2 px-4 py-3" data-testid="gtm-workflow-row" aria-label={name}>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          {mine && !w.workflowMissing && w.workflowSlug ? (
            <Link href={workflowBuilderPath(w.workflowSlug)} className="text-sm font-medium text-ink underline-offset-2 hover:underline">
              {name}
            </Link>
          ) : (
            <span className="text-sm font-medium text-ink">{name}</span>
          )}
          <Badge label={state.label} variant={state.variant} size="sm" />
          <span className="text-xs text-ink-muted">{purposeLabel(w.purpose)}</span>
        </div>
        <p className="mt-0.5 text-xs text-ink-muted">
          {mine ? "Yours" : "A teammate's"}
          {w.label ? ` · ${w.label}` : ""}
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-xs text-ink-muted" data-testid="gtm-workflow-last-run">
        <LastRun workflow={w} />
        <Button variant="ghost" size="xs" className="max-sm:h-8" leftIcon={<Unlink />} onClick={onUnlink} aria-haspopup="dialog" aria-label={`Unlink: ${name}`}>
          Unlink
        </Button>
      </div>
    </li>
  );
}

function UnlinkDialog({ campaignId, workflow, onClose }: { campaignId: string; workflow: GtmCampaignWorkflow; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const unlink = useUnlinkCampaignWorkflow({ onSuccess: onClose, onError });
  return (
    <Modal
      open
      onClose={onClose}
      size="sm"
      sheetOnMobile
      title="Unlink this workflow?"
      description={workflow.workflowName || workflow.workflowId}
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={unlink.isPending}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" loading={unlink.isPending} onClick={() => unlink.mutate({ orgId, campaignId, workflowId: workflow.workflowId })}>
            Unlink
          </Button>
        </div>
      }
    >
      <p className="text-sm text-ink-muted">It stops showing on this campaign. The workflow itself, and whether it is enabled, stay as they are.</p>
    </Modal>
  );
}
