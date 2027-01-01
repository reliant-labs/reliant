// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Campaigns › one campaign (`/gtm/campaigns/$campaignId`): its header
 * (name, status, strategy, a person's moves and Edit) and its tabs on the URL
 * (`?tab=`):
 *
 *   Overview   the goal, the agent direction (direction_md, who last changed
 *              it and when; a person edits it, and once the campaign is live
 *              an agent can only propose a change), the messaging angle its
 *              drafts are written under, and the Steps checklist.
 *   Prospects  the campaign's contacts with their status, picked in bulk to
 *              set a status, add to another campaign or research; CSV import.
 *   Workflows  the linked workflows, and "Create a tailored workflow".
 *
 * Items and Activity (U2) join as more tabs.
 */

import { Code } from "@connectrpc/connect";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { Pencil } from "lucide-react";
import { useState } from "react";

import Button from "@/components/forge-ui/button";
import Card, { CardBody } from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tabs from "@/components/forge-ui/tabs";
import Textarea from "@/components/forge-ui/textarea";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmCampaignStatus, type GtmCampaign } from "@/gen/reliant/v1/gtm_pb";
import { useGetCampaign, useListStrategies, useUpdateCampaign } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath, withSearch } from "@/lib/paths";

import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { useGtmChannels } from "../shared/ItemDialog";
import { PersonOnlyTag } from "../shared/PersonAction";
import { CampaignStatusBadge, CategoryIcon, formatDay, formatWhen } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";
import { CampaignAngle } from "./CampaignAngle";
import { CampaignForm } from "./CampaignForm";
import { ProspectsPanel } from "./Prospects";
import { StepsPanel } from "./Steps";
import { WorkflowsPanel } from "./Workflows";

export type CampaignTab = "overview" | "prospects" | "workflows";

const TABS: { id: CampaignTab; label: string }[] = [
  { id: "overview", label: "Overview" },
  { id: "prospects", label: "Prospects" },
  { id: "workflows", label: "Workflows" },
];

/** The longest direction the service takes (direction_md). */
export const DIRECTION_MAX = 20000;

export function campaignTabOf(param: unknown): CampaignTab {
  return param === "workflows" || param === "prospects" ? param : "overview";
}

/** "Last changed by Ada (a person), Nov 20" / "by an agent"; empty when it was never set. */
export function directionChangedLabel(c: Pick<GtmCampaign, "directionUpdatedBy" | "directionUpdatedByKind" | "directionUpdatedAt">): string {
  if (!c.directionUpdatedAt && !c.directionUpdatedBy) return "";
  const who =
    c.directionUpdatedByKind === GtmActorKind.AGENT
      ? `an agent${c.directionUpdatedBy ? ` (${c.directionUpdatedBy})` : ""}`
      : c.directionUpdatedBy || "a person";
  return `Last changed by ${who}${c.directionUpdatedAt ? `, ${formatWhen(c.directionUpdatedAt)}` : ""}`;
}

export function CampaignDetailPage() {
  return (
    <GtmShell page="campaigns">
      <CampaignDetailView />
    </GtmShell>
  );
}

export function CampaignDetailView() {
  const orgId = useGtmOrgId();
  const { campaignId = "" } = useParams({ strict: false }) as { campaignId?: string };
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const tab = campaignTabOf(search.tab);
  const q = useGetCampaign({ orgId, id: campaignId }, { enabled: !!orgId && !!campaignId });
  const strategiesQ = useListStrategies({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const channels = useGtmChannels();
  const [editing, setEditing] = useState(false);
  const onError = useGtmWriteError();
  const update = useUpdateCampaign({ onError });
  const back = [{ label: "Campaigns", href: gtmPath("campaigns") }];

  if (q.isPending) return <SkeletonLoader variant="card" count={2} />;
  const campaign = q.data?.campaign;
  if (q.isError && q.error.code !== Code.NotFound) {
    return (
      <>
        <PageHeader breadcrumbs={back} title="Campaign" className="" />
        <EmptyState title="Couldn't load this campaign" description="Something went wrong reading it." actionLabel="Try again" onAction={() => void q.refetch()} />
      </>
    );
  }
  if (!campaign) {
    return (
      <>
        <PageHeader breadcrumbs={back} title="Campaign" className="" />
        <EmptyState title="Campaign not found" description="It may have been removed, or it belongs to another org." />
      </>
    );
  }
  const strategy = strategiesQ.data?.strategies.find((s) => s.id === campaign.strategyId);
  const setStatus = (status: GtmCampaignStatus) => update.mutate({ orgId, id: campaign.id, expectedRevision: campaign.revision, status });
  const pending = update.isPending ? update.variables?.status : undefined;

  return (
    <div className="space-y-5" data-testid="gtm-campaign-detail">
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <PageHeader
          breadcrumbs={[...back, { label: campaign.name }]}
          title={campaign.name}
          titleAccessory={<CampaignStatusBadge status={campaign.status} />}
          meta={
            <>
              {strategy ? (
                <Link
                  href={withSearch(gtmPath("strategy"), { strategy: strategy.id })}
                  className="inline-flex items-center gap-1.5 rounded-md border border-border bg-surface-sunken px-1.5 py-0.5 text-xs text-ink hover:border-border-strong"
                  data-testid="gtm-campaign-strategy"
                >
                  <CategoryIcon category={strategy.category} size="sm" />
                  {strategy.name}
                </Link>
              ) : (
                <span>No strategy</span>
              )}
              {(campaign.periodStart || campaign.periodEnd) && (
                <span>
                  {formatDay(campaign.periodStart)} – {formatDay(campaign.periodEnd)}
                </span>
              )}
            </>
          }
          className=""
        />
        <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Campaign actions">
          {campaign.status === GtmCampaignStatus.DRAFT && (
            <Button variant="primary" size="sm" loading={pending === GtmCampaignStatus.ACTIVE} disabled={update.isPending} onClick={() => setStatus(GtmCampaignStatus.ACTIVE)}>
              Activate
            </Button>
          )}
          {campaign.status === GtmCampaignStatus.ACTIVE && (
            <Button variant="outline" size="sm" loading={pending === GtmCampaignStatus.DONE} disabled={update.isPending} onClick={() => setStatus(GtmCampaignStatus.DONE)}>
              Mark done
            </Button>
          )}
          <Button variant="secondary" size="sm" leftIcon={<Pencil />} onClick={() => setEditing(true)} aria-haspopup="dialog">
            Edit
          </Button>
        </div>
      </div>
      <Tabs
        tabs={TABS}
        activeTab={tab}
        onChange={(id) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, tab: id === "overview" ? undefined : id }), replace: true } as never)}
        ariaLabel="Campaign"
      />
      {tab === "overview" ? (
        <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)]">
          <div className="space-y-5">
            <Card>
              <CardBody>
                <h2 className="text-sm font-semibold text-ink">Goal</h2>
                <p className="mt-1 whitespace-pre-wrap text-sm text-ink" data-testid="gtm-campaign-goal">
                  {campaign.goal || <span className="text-ink-muted">No goal yet. Edit the campaign to set one.</span>}
                </p>
              </CardBody>
            </Card>
            <DirectionCard key={campaign.id} campaign={campaign} />
            <CampaignAngle key={`angle-${campaign.id}`} campaign={campaign} />
          </div>
          <StepsPanel campaignId={campaign.id} />
        </div>
      ) : tab === "prospects" ? (
        <ProspectsPanel campaign={campaign} />
      ) : (
        <WorkflowsPanel campaign={campaign} />
      )}
      {editing && <CampaignForm key={`${campaign.id}@${campaign.revision}`} campaign={campaign} channels={channels} onClose={() => setEditing(false)} />}
    </div>
  );
}

/** What the direction note calls a campaign that is past DRAFT, when an agent can only propose a change to its direction. */
const DIRECTION_LOCKED: Partial<Record<GtmCampaignStatus, string>> = {
  [GtmCampaignStatus.ACTIVE]: "This campaign is live",
  [GtmCampaignStatus.DONE]: "This campaign is done",
  [GtmCampaignStatus.ARCHIVED]: "This campaign is archived",
};

/**
 * The agent direction: what the campaign's agents and linked workflows do
 * now. A person edits it here (UpdateCampaign direction_md, on the revision
 * on screen); past DRAFT, an agent can only propose a change. Keyed on the
 * campaign alone, so what the person typed survives a new revision (an
 * Activate, a form save, a conflict re-read) and clears only on a save or
 * Cancel, as TailorAnswers does; when the direction itself moved under the
 * draft, it says so.
 */
function DirectionCard({ campaign }: { campaign: GtmCampaign }) {
  const orgId = useGtmOrgId();
  // null: not editing. Otherwise the person's text, and the direction it started from.
  const [draft, setDraft] = useState<{ text: string; from: string } | null>(null);
  const onError = useGtmWriteError();
  const update = useUpdateCampaign({ onSuccess: () => setDraft(null), onError });
  const changed = directionChangedLabel(campaign);
  const locked = DIRECTION_LOCKED[campaign.status];
  const editing = draft !== null;
  return (
    <Card>
      <CardBody>
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-ink">Agent direction</h2>
            <p className="text-xs text-ink-muted">What this campaign's agents and workflows do now. Every run reads it.</p>
          </div>
          {!editing && (
            <div className="flex items-center gap-2">
              <PersonOnlyTag />
              <Button variant="ghost" size="xs" leftIcon={<Pencil />} onClick={() => setDraft({ text: campaign.directionMd, from: campaign.directionMd })}>
                Edit
              </Button>
            </div>
          )}
        </div>
        {draft ? (
          <div className="mt-3 space-y-2">
            {draft.from !== campaign.directionMd && (
              <p className="rounded-md bg-warning-surface px-2.5 py-1.5 text-xs text-warning-ink" role="status" data-testid="gtm-direction-moved">
                The direction changed while you were editing. Saving replaces it with your text; it now reads: “{campaign.directionMd || "(empty)"}”
              </p>
            )}
            <Textarea value={draft.text} onChange={(e) => setDraft({ ...draft, text: e.target.value })} rows={6} maxLength={DIRECTION_MAX} aria-label="Agent direction" resize="vertical" />
            <div className="flex justify-end gap-2">
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setDraft(null)}
              >
                Cancel
              </Button>
              <Button variant="primary" size="sm" loading={update.isPending} disabled={draft.text === campaign.directionMd} onClick={() => update.mutate({ orgId, id: campaign.id, expectedRevision: campaign.revision, directionMd: draft.text })}>
                Save direction
              </Button>
            </div>
          </div>
        ) : (
          <p className="mt-3 whitespace-pre-wrap text-sm text-ink" data-testid="gtm-campaign-direction">
            {campaign.directionMd || <span className="text-ink-muted">No direction yet. Say what to focus on: the audience, the angle, what to avoid.</span>}
          </p>
        )}
        {changed && (
          <p className="mt-2 text-xs text-ink-muted" data-testid="gtm-direction-changed">
            {changed}
          </p>
        )}
        {locked && (
          <p className="mt-3 rounded-md bg-surface-sunken px-2.5 py-1.5 text-xs text-ink-muted" data-testid="gtm-direction-live-note">
            {locked}, so agents can only propose a change to its direction in a chat. You apply it here.
          </p>
        )}
      </CardBody>
    </Card>
  );
}
