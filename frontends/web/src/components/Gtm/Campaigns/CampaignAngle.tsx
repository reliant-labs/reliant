// Copyright (c) 2026 Reliant Labs

/**
 * The messaging angle a campaign's drafts are written under when a draft
 * names none (GetCampaignDefaultAngle / SetCampaignDefaultAngle). The pick
 * has its own revision, apart from the campaign's. Only ACTIVE angles are
 * offered; one picked earlier that is a draft or archived stays shown, with
 * what that means for the next draft (internal/gtm/brief.go: past the
 * campaign's DRAFT, only an ACTIVE angle is used).
 */

import { useState } from "react";

import Button from "@/components/forge-ui/button";
import Card, { CardBody } from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import { GtmCampaignStatus, type GtmCampaign } from "@/gen/reliant/v1/gtm_pb";
import { GtmAngleStatus, type GtmAngle } from "@/gen/reliant/v1/gtm_voice_pb";
import { useGetCampaignDefaultAngle, useListAngles, useSetCampaignDefaultAngle } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { useGtmOrgId } from "../shared/GtmShell";
import { useGtmEditError } from "../shared/writes";

/** Why a picked angle is not simply in use, or null when it is. */
export function anglePickNote(angle: GtmAngle | undefined, campaign: GtmCampaignStatus): string | null {
  if (angle?.status === GtmAngleStatus.ARCHIVED) return `“${angle.name}” is archived, so drafts are written without an angle. Pick another, or make it active again on Voice.`;
  if (angle?.status !== GtmAngleStatus.DRAFT) return null;
  return campaign === GtmCampaignStatus.DRAFT
    ? `“${angle.name}” is a draft. It is used while this campaign is a draft too; make it active on Voice before the campaign goes live.`
    : `“${angle.name}” is a draft, so drafts are written without an angle. Make it active on Voice, or pick another.`;
}

export function CampaignAngle({ campaign }: { campaign: GtmCampaign }) {
  const orgId = useGtmOrgId();
  const pickQ = useGetCampaignDefaultAngle({ orgId, campaignId: campaign.id }, { enabled: !!orgId });
  const anglesQ = useListAngles({ orgId }, { enabled: !!orgId });
  // null: nothing chosen. Otherwise the person's choice, and the pick's revision it was made on.
  const [choice, setChoice] = useState<{ angleId: string; from: number } | null>(null);
  const onError = useGtmEditError();
  const update = useSetCampaignDefaultAngle({ onSuccess: () => setChoice(null), onError });
  // What was just saved shows at once, before the re-read brings it.
  const saved = update.data;
  const pick = saved && pickQ.data && saved.revision > pickQ.data.revision ? saved : pickQ.data;
  const angles = anglesQ.data?.angles;
  const current = pick?.angle && (angles?.find((a) => a.id === pick.angle?.id) ?? pick.angle);
  const options = (angles ?? []).filter((a) => a.status === GtmAngleStatus.ACTIVE);
  if (current && !options.some((a) => a.id === current.id)) options.unshift(current);
  const chosen = choice?.angleId ?? current?.id ?? "";
  const note = chosen === (current?.id ?? "") ? anglePickNote(current, campaign.status) : null;
  const link = "font-medium text-ink underline underline-offset-2";

  return (
    <Card data-testid="gtm-campaign-angle">
      <CardBody>
        <h2 className="text-sm font-semibold text-ink">Messaging angle</h2>
        <p className="text-xs text-ink-muted">
          What this campaign&apos;s drafts lead with. Angles are written on{" "}
          <Link href={gtmPath("voice")} className={link}>
            Voice
          </Link>
          .
        </p>
        {!pick || !angles ? (
          pickQ.isError || anglesQ.isError ? (
            <div className="mt-3 flex flex-wrap items-center gap-2 text-sm text-ink-muted">
              Couldn&apos;t load the angle.
              <Button
                variant="ghost"
                size="xs"
                onClick={() => {
                  void pickQ.refetch();
                  void anglesQ.refetch();
                }}
              >
                Try again
              </Button>
            </div>
          ) : (
            <p className="mt-3 text-sm text-ink-muted">Loading…</p>
          )
        ) : (
          <div className="mt-3 space-y-2">
            {choice && choice.from !== pick.revision && !update.isPending && (
              <p className="rounded-md bg-warning-surface px-2.5 py-1.5 text-xs text-warning-ink" role="status" data-testid="gtm-campaign-angle-moved">
                Someone else changed the angle while you were choosing. It is now {current ? `“${current.name}”` : "none"}; saving replaces it with yours.
              </p>
            )}
            <select
              className="h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              value={chosen}
              onChange={(e) => setChoice({ angleId: e.target.value, from: choice?.from ?? pick.revision })}
              disabled={update.isPending}
              aria-label="Messaging angle"
            >
              <option value="">None</option>
              {options.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                  {a.status === GtmAngleStatus.DRAFT ? " (draft)" : a.status === GtmAngleStatus.ARCHIVED ? " (archived)" : ""}
                </option>
              ))}
            </select>
            {note && (
              <p className="rounded-md bg-warning-surface px-2.5 py-1.5 text-xs text-warning-ink" data-testid="gtm-campaign-angle-note">
                {note}
              </p>
            )}
            {options.length === 0 && <p className="text-xs text-ink-muted">No active angles yet. Make one active on Voice to pick it here.</p>}
            {choice && chosen !== (current?.id ?? "") && (
              <div className="flex justify-end gap-2">
                <Button variant="ghost" size="sm" onClick={() => setChoice(null)} disabled={update.isPending}>
                  Cancel
                </Button>
                <Button variant="primary" size="sm" loading={update.isPending} onClick={() => update.mutate({ orgId, campaignId: campaign.id, angleId: chosen, expectedRevision: pick.revision })}>
                  Save angle
                </Button>
              </div>
            )}
          </div>
        )}
      </CardBody>
    </Card>
  );
}
