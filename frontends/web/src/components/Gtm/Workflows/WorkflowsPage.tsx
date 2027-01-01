// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Workflows (`/gtm/workflows`): every workflow that does GTM work for
 * the org (ListGtmWorkflows), whether it works for one campaign, several or
 * the whole organization: what it does, when it runs, its last run and whose
 * it is. Its owner opens it in the builder, changes its days or time here,
 * and turns it on from its own page in the Workflows area. A teammate's
 * private workflow is listed only when a campaign links it, and then without
 * its description.
 *
 * Below, the org's workflow templates (ListWorkflowTemplates): "Set up" opens
 * a chat with a prompt waiting, unsent, and the agent builds the workflow as
 * the person's own and leaves it off. One that works for a campaign asks
 * which first; an org-wide one does not.
 */

import { CalendarClock, Pencil, Power } from "lucide-react";
import { useEffect, useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import { GtmCampaignStatus, type GtmCampaign } from "@/gen/reliant/v1/gtm_pb";
import { GtmWorkflowPurpose, GtmWorkflowTriggerKind, type GtmWorkflow, type GtmWorkflowTemplate, type GtmWorkflowTrigger } from "@/gen/reliant/v1/gtm_workflows_pb";
import { useIntegrationEventNaming } from "@/hooks/catalog-queries";
import { useListCampaignsInfinite, useListGtmWorkflows, useListWorkflowTemplates } from "@/hooks/gtm-service-hooks_gen";
import { useTrigger } from "@/hooks/trigger-queries";
import { useDescribeSchedule } from "@/hooks/useOwnerTimeZone";
import { useAuthUserId } from "@/lib/auth/use-auth";
import { describeIntegrationEvents } from "@/lib/integrationEventNames";
import { gtmCampaignPath, gtmPath, workflowBuilderPath } from "@/lib/paths";
import { isOwnerTimeZone } from "@/lib/timeZone";
import { automationHref, workflowPageHref } from "@/lib/workflowsArea";

import { ActivationSchedule } from "../../Automations/ActivationSchedule";
import { orgWideWorkflowPrompt, tailoredWorkflowPrompt } from "../shared/askAgent";
import { useAskAgent } from "../shared/AskAgentButton";
import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { useReviewerName } from "../shared/Reviewer";
import { purposeKey, purposeLabel } from "../shared/ui";
import { LastRun, templateHint, WORKFLOW_CHAT_OPENED, WorkflowSetupNotes, workflowState } from "../shared/workflows";

/** ListCampaigns' per-page limit; the picker reads every page. */
const CAMPAIGNS_PAGE = 200;

/** A `timezone: owner` schedule of someone else's: "your time zone" would name the wrong person's. */
const THEIR_ZONE = "in the owner's time zone";

export function WorkflowsPage() {
  return (
    <GtmShell page="workflows">
      <WorkflowsView />
    </GtmShell>
  );
}

export function WorkflowsView() {
  const orgId = useGtmOrgId();
  const me = useAuthUserId();
  const q = useListGtmWorkflows({ orgId }, { enabled: !!orgId });
  const [scheduling, setScheduling] = useState<{ workflow: GtmWorkflow; triggerId: string } | null>(null);
  const workflows = q.data?.workflows ?? [];

  return (
    <>
      <PageHeader title="Workflows" meta={<span>The agents that do your GTM work on their own: what each one does, when it runs, and how its last run went.</span>} className="" />
      {q.isPending ? (
        <SkeletonLoader variant="card" count={3} />
      ) : q.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-muted" role="alert">
          Your workflows could not be read.
          <Button variant="ghost" size="xs" onClick={() => void q.refetch()}>
            Try again
          </Button>
        </div>
      ) : workflows.length === 0 ? (
        <EmptyState icon={<WorkflowsIcon />} title="No workflows yet" description="Set one up from a template below. It stays off until you turn it on." />
      ) : (
        <ul className="divide-y divide-border-subtle rounded-xl border border-border bg-surface" aria-label="GTM workflows">
          {workflows.map((w) => (
            <WorkflowRow key={w.workflowId} workflow={w} mine={!!me && w.workflowOwnerId === me} onSchedule={(triggerId) => setScheduling({ workflow: w, triggerId })} />
          ))}
        </ul>
      )}
      {q.data?.truncated && <p className="text-xs text-ink-muted">There are more workflows than fit here. The Workflows area lists all of yours.</p>}
      <TemplatesSection />
      {scheduling && (
        <ScheduleDialog
          name={scheduling.workflow.workflowName}
          triggerId={scheduling.triggerId}
          onClose={(saved) => {
            setScheduling(null);
            if (saved) void q.refetch();
          }}
        />
      )}
    </>
  );
}

function WorkflowRow({ workflow: w, mine, onSchedule }: { workflow: GtmWorkflow; mine: boolean; onSchedule: (triggerId: string) => void }) {
  const state = workflowState({ ...w, workflowMissing: false });
  const nameOf = useReviewerName();
  const purposes = [...new Set(w.campaigns.map((c) => c.purpose).filter((p) => p !== GtmWorkflowPurpose.UNSPECIFIED && p !== GtmWorkflowPurpose.OTHER))];
  const schedules = w.triggers.filter((t) => t.kind === GtmWorkflowTriggerKind.SCHEDULE && t.triggerId);
  return (
    <li className="space-y-2 px-4 py-3" data-testid="gtm-org-workflow-row" aria-label={w.workflowName}>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="break-words text-sm font-medium text-ink">{w.workflowName}</span>
        <Badge label={state.label} variant={state.variant} size="sm" />
        {purposes.length > 0 && <span className="text-xs text-ink-muted">{purposes.map(purposeLabel).join(", ")}</span>}
      </div>
      {w.description && (
        <p className="line-clamp-2 max-w-prose text-sm text-ink-muted" title={w.description}>
          {w.description}
        </p>
      )}
      <dl className="grid gap-x-6 gap-y-1 text-xs text-ink-muted sm:grid-cols-2">
        <Fact label="Works for">
          <WorksFor workflow={w} />
        </Fact>
        <Fact label="Runs">
          <When workflow={w} mine={mine} />
        </Fact>
        <Fact label="Last run">
          <LastRun workflow={w} labelled />
        </Fact>
        <Fact label="Owner">{mine ? "You" : nameOf(w.workflowOwnerId)}</Fact>
      </dl>
      {mine && (
        <div className="-ml-2 flex flex-wrap items-center gap-1">
          <Button href={workflowBuilderPath(w.workflowSlug)} variant="ghost" size="xs" className="max-sm:h-8" leftIcon={<Pencil />} aria-label={`Open in builder: ${w.workflowName}`}>
            Open in builder
          </Button>
          {schedules.map((t, i) => (
            <Button
              key={t.triggerId}
              variant="ghost"
              size="xs"
              className="max-sm:h-8"
              leftIcon={<CalendarClock />}
              onClick={() => onSchedule(t.triggerId)}
              aria-haspopup="dialog"
              aria-label={`Change days or time: ${w.workflowName}${schedules.length > 1 ? `, schedule ${i + 1}` : ""}`}
            >
              Change days or time{schedules.length > 1 ? ` (${i + 1})` : ""}
            </Button>
          ))}
          {w.complete && !w.enabled && (
            <Button href={workflowPageHref(w.workflowSlug)} variant="ghost" size="xs" className="max-sm:h-8" leftIcon={<Power />} aria-label={`Turn on: ${w.workflowName}`}>
              Turn on
            </Button>
          )}
        </div>
      )}
    </li>
  );
}

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 gap-2">
      <dt className="w-16 shrink-0">{label}</dt>
      <dd className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 text-ink">{children}</dd>
    </div>
  );
}

function WorksFor({ workflow: w }: { workflow: GtmWorkflow }) {
  if (w.campaignUnset) return <>No campaign set</>;
  if (w.campaigns.length === 0) return <>Whole organization</>;
  return (
    <>
      {w.campaigns.map((c) => (
        <Link key={c.campaignId} href={gtmCampaignPath(c.campaignId, "workflows")} className="break-words underline underline-offset-2">
          {c.campaignName}
        </Link>
      ))}
    </>
  );
}

/** What starts it, in words. A trigger that is off while another is on says so; the badge says it when all are. */
function When({ workflow: w, mine }: { workflow: GtmWorkflow; mine: boolean }) {
  const describeSchedule = useDescribeSchedule();
  const naming = useIntegrationEventNaming();
  const words = (t: GtmWorkflowTrigger): string => {
    switch (t.kind) {
      case GtmWorkflowTriggerKind.SCHEDULE: {
        const s = t.schedule;
        if (!s) return "On a schedule";
        return describeSchedule({ cron: s.cron, interval: s.interval || undefined, timezone: !mine && isOwnerTimeZone(s.timezone) ? THEIR_ZONE : s.timezone });
      }
      case GtmWorkflowTriggerKind.INTEGRATION:
        return describeIntegrationEvents(t, naming);
      case GtmWorkflowTriggerKind.WEBHOOK:
        return "When its webhook is called";
      case GtmWorkflowTriggerKind.WORKFLOW_EVENT:
        return "When another workflow finishes";
      default:
        return "On its own trigger";
    }
  };
  // A teammate's private one that is not set up has withheld what it declares, so this claims only that.
  if (w.triggers.length === 0) return <>{mine ? "Only when you start it" : "Not set up yet"}</>;
  const lines = [...new Set(w.triggers.map((t) => `${words(t)}${w.activationCount === 0 ? ", once it is on" : w.enabled && !t.enabled ? " (paused)" : ""}`))];
  return (
    <>
      {lines.map((line) => (
        <span key={line} className="w-full">
          {line}
        </span>
      ))}
    </>
  );
}

/** The days and time of one of the person's schedules, over the one the workflow declares (ActivationSchedule). */
function ScheduleDialog({ name, triggerId, onClose }: { name: string; triggerId: string; onClose: (saved: boolean) => void }) {
  const trigger = useTrigger(triggerId);
  return (
    <Modal open onClose={() => onClose(false)} size="md" sheetOnMobile title="Change days or time" description={name}>
      {trigger.isPending ? (
        <SkeletonLoader variant="text" count={2} />
      ) : trigger.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-muted" role="alert">
          Its schedule could not be read.
          <Button variant="ghost" size="xs" onClick={() => void trigger.refetch()}>
            Try again
          </Button>
        </div>
      ) : trigger.data.workflowTrigger ? (
        <ActivationSchedule trigger={trigger.data} onClose={onClose} />
      ) : (
        // A schedule added by hand is edited whole, on the workflow's page.
        <p className="text-sm text-ink-muted">
          This schedule was added on the workflow&apos;s own page.{" "}
          <Link href={automationHref(trigger.data)} className="text-ink underline underline-offset-2">
            Change it there
          </Link>
        </p>
      )}
    </Modal>
  );
}

function TemplatesSection() {
  const orgId = useGtmOrgId();
  const q = useListWorkflowTemplates({ orgId }, { enabled: !!orgId });
  const [choosing, setChoosing] = useState<GtmWorkflowTemplate | null>(null);
  const { ask, starting, dialog } = useAskAgent({ slug: "workflow", title: "Set up a workflow", startedToast: WORKFLOW_CHAT_OPENED, preferWorkspace: false });
  const templates = q.data?.templates ?? [];
  const groups = [
    { title: "For a campaign", templates: templates.filter((t) => t.available && !t.orgWide) },
    { title: "For the whole organization", templates: templates.filter((t) => t.available && t.orgWide) },
    { title: "Coming soon", templates: templates.filter((t) => !t.available) },
  ].filter((g) => g.templates.length > 0);

  const machine = (t: GtmWorkflowTemplate) => ({ templateKey: t.key, templateName: t.name, needsMcp: t.needsMcp, needsMachine: t.needsMachine, defaultPoolName: t.defaultMachinePoolName || undefined });
  const setUp = (t: GtmWorkflowTemplate) => (t.orgWide ? void ask(orgWideWorkflowPrompt(machine(t))) : setChoosing(t));

  return (
    <section aria-labelledby="gtm-workflow-templates" className="space-y-4" data-testid="gtm-workflow-templates">
      <div>
        <h2 id="gtm-workflow-templates" className="text-base font-semibold text-ink">
          Set up a workflow
        </h2>
        <p className="mt-1 max-w-prose text-sm text-ink-muted">Pick a template. A chat opens with the request written for you; the agent builds the workflow as yours and leaves it off until you turn it on.</p>
      </div>
      {q.isPending ? (
        <SkeletonLoader variant="card" count={2} />
      ) : q.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-muted" role="alert">
          The templates could not be read.
          <Button variant="ghost" size="xs" onClick={() => void q.refetch()}>
            Try again
          </Button>
        </div>
      ) : (
        <>
          <WorkflowSetupNotes templates={templates} />
          {groups.map((g) => (
            <div key={g.title} className="space-y-2">
              <h3 className="text-sm font-medium text-ink-muted">{g.title}</h3>
              <ul className="divide-y divide-border-subtle rounded-xl border border-border bg-surface" aria-label={g.title}>
                {g.templates.map((t) => (
                  <li key={t.key} className="flex items-start justify-between gap-4 px-4 py-3" aria-label={t.name}>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                        <span className="text-sm font-medium text-ink">{t.name}</span>
                        <span className="text-xs text-ink-muted">{templateHint(t)}</span>
                      </div>
                      <p className="mt-0.5 line-clamp-2 max-w-prose text-sm text-ink-muted">{t.descriptionMd}</p>
                    </div>
                    {t.available && (
                      <Button variant="outline" size="xs" className="shrink-0 max-sm:h-8" disabled={starting} onClick={() => setUp(t)} aria-haspopup={t.orgWide ? undefined : "dialog"} aria-label={`Set up: ${t.name}`}>
                        Set up
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </>
      )}
      {choosing && (
        <CampaignDialog
          template={choosing}
          onClose={() => setChoosing(null)}
          onPick={(c) => {
            setChoosing(null);
            void ask(tailoredWorkflowPrompt({ campaignId: c.id, campaignName: c.name, purpose: purposeLabel(choosing.purpose), purposeKey: purposeKey(choosing.purpose), ...machine(choosing) }));
          }}
        />
      )}
      {dialog}
    </section>
  );
}

/** Which campaign a template's workflow works for. */
function CampaignDialog({ template, onClose, onPick }: { template: GtmWorkflowTemplate; onClose: () => void; onPick: (campaign: GtmCampaign) => void }) {
  const orgId = useGtmOrgId();
  const q = useListCampaignsInfinite({ orgId, pageSize: CAMPAIGNS_PAGE }, { enabled: !!orgId });
  const { hasNextPage, isFetching, isError, fetchNextPage } = q;
  useEffect(() => {
    if (hasNextPage && !isFetching && !isError) void fetchNextPage();
  }, [hasNextPage, isFetching, isError, fetchNextPage]);
  const loading = !isError && (q.isPending || hasNextPage);
  const [picked, setPicked] = useState("");
  const campaigns = (q.data?.pages.flatMap((p) => p.campaigns) ?? []).filter((c) => c.status !== GtmCampaignStatus.DONE && c.status !== GtmCampaignStatus.ARCHIVED);
  const campaign = loading || isError ? undefined : campaigns.find((c) => c.id === picked) ?? (campaigns.length === 1 ? campaigns[0] : undefined);
  return (
    <Modal
      open
      onClose={onClose}
      size="sm"
      sheetOnMobile
      title={`Set up ${template.name}`}
      description="It works for one campaign and follows that campaign's direction."
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" disabled={!campaign} onClick={() => campaign && onPick(campaign)}>
            Open the chat
          </Button>
        </div>
      }
    >
      {loading ? (
        <SkeletonLoader variant="text" count={1} />
      ) : q.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-muted" role="alert">
          Your campaigns could not be read.
          <Button variant="ghost" size="xs" onClick={() => void q.refetch()}>
            Try again
          </Button>
        </div>
      ) : campaigns.length === 0 ? (
        <p className="text-sm text-ink-muted">
          There is no campaign in progress.{" "}
          <Link href={gtmPath("campaigns")} className="text-ink underline underline-offset-2">
            Create a campaign first
          </Link>
        </p>
      ) : (
        <label className="block text-sm font-medium text-ink">
          Campaign
          <select
            className="mt-1.5 h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm font-normal text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            value={campaign?.id ?? ""}
            onChange={(e) => setPicked(e.target.value)}
          >
            <option value="" disabled>
              Choose a campaign
            </option>
            {campaigns.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
      )}
    </Modal>
  );
}
