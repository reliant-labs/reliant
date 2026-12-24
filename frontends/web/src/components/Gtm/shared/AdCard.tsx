// Copyright (c) 2026 Reliant Labs

/**
 * An ad (gtm_ads.proto): an AD item's platform spec and where its platform
 * campaign stands, with the press it waits for. The press shows exactly the
 * calls it makes (each Cogny tool and its arguments, as sent) and sends the
 * hash it was shown: a spec that changed since is Aborted, and the card says
 * so and reads the ad again. Create paused and Pause are anyone's press;
 * Activate is an org owner or admin's (the server decides, the card says so)
 * and asks first, because it starts spending. Agents never press.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { Megaphone } from "lucide-react";
import { useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { GtmAdPlatform, GtmAdPressKind, GtmAdStatus, type GtmAd } from "@/gen/reliant/v1/gtm_ads_pb";
import { gtmServiceKeys, useActivateAd, useCreateAdPaused, useListAds, usePauseAd } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "./GtmShell";
import { formatMinor } from "./money";
import { PersonOnlyTag } from "./PersonAction";
import { Fields, formatDay, OutboundLink } from "./ui";

export const STALE_AD_MESSAGE = "This ad changed since you opened it. The current version is shown now.";

const PLATFORM: Record<GtmAdPlatform, string> = {
  [GtmAdPlatform.UNSPECIFIED]: "Unknown platform",
  [GtmAdPlatform.GOOGLE_ADS]: "Google Ads",
  [GtmAdPlatform.META_ADS]: "Meta Ads",
  [GtmAdPlatform.OPENAI_ADS]: "OpenAI Ads",
  [GtmAdPlatform.X_ADS]: "X Ads",
  [GtmAdPlatform.LINKEDIN_ADS]: "LinkedIn Ads",
  [GtmAdPlatform.REDDIT_ADS]: "Reddit Ads",
};

export function platformLabel(p: GtmAdPlatform): string {
  return PLATFORM[p] ?? PLATFORM[GtmAdPlatform.UNSPECIFIED];
}

const STATUS: Record<GtmAdStatus, { label: string; variant: "neutral" | "info" | "warning" | "success" | "error" }> = {
  [GtmAdStatus.UNSPECIFIED]: { label: "Unknown", variant: "neutral" },
  [GtmAdStatus.DRAFT]: { label: "Draft", variant: "neutral" },
  [GtmAdStatus.CREATING]: { label: "Creating", variant: "info" },
  [GtmAdStatus.PAUSED]: { label: "Paused", variant: "warning" },
  [GtmAdStatus.UPDATING]: { label: "Updating", variant: "info" },
  [GtmAdStatus.ACTIVE]: { label: "Active", variant: "info" },
  [GtmAdStatus.ENDED]: { label: "Ended", variant: "neutral" },
  [GtmAdStatus.FAILED]: { label: "Failed", variant: "error" },
};

export function AdStatusBadge({ status }: { status: GtmAdStatus }) {
  const s = STATUS[status] ?? STATUS[GtmAdStatus.UNSPECIFIED];
  return <Badge label={s.label} variant={s.variant} size="sm" dot />;
}

const PRESS_TITLE: Record<GtmAdPressKind, string> = {
  [GtmAdPressKind.UNSPECIFIED]: "Press",
  [GtmAdPressKind.CREATE_PAUSED]: "Create paused",
  [GtmAdPressKind.ACTIVATE]: "Activate",
  [GtmAdPressKind.PAUSE]: "Pause",
};

export function pressTitle(kind: GtmAdPressKind): string {
  return PRESS_TITLE[kind] ?? PRESS_TITLE[GtmAdPressKind.UNSPECIFIED];
}

const busy = (s: GtmAdStatus) => s === GtmAdStatus.CREATING || s === GtmAdStatus.UPDATING;

/** The ads of an item or a campaign, newest first. */
export function useAds(filter: { itemId?: string; campaignId?: string }) {
  const orgId = useGtmOrgId();
  return useListAds({ orgId, ...filter }, { enabled: !!orgId && !!(filter.itemId || filter.campaignId) });
}

/** The ad of an AD item, in the item dialog; nothing when the item has none yet. */
export function ItemAd({ itemId }: { itemId: string }) {
  const q = useAds({ itemId });
  const ad = q.data?.ads[0];
  if (!ad) return null;
  return <AdCard ad={ad} />;
}

/** A campaign's ads, one compact card each. Nothing when it has none. */
export function CampaignAds({ campaignId }: { campaignId: string }) {
  const q = useAds({ campaignId });
  const ads = [...(q.data?.ads ?? [])].sort((a, b) => Number(b.createdAt?.seconds ?? 0n) - Number(a.createdAt?.seconds ?? 0n));
  if (ads.length === 0) return null;
  return (
    <section aria-labelledby="gtm-campaign-ads" className="space-y-3" data-testid="gtm-campaign-ads">
      <h2 id="gtm-campaign-ads" className="text-sm font-semibold text-ink">
        Ads
      </h2>
      {ads.map((ad) => (
        <AdCard key={ad.id} ad={ad} compact />
      ))}
    </section>
  );
}

export function AdCard({ ad, compact = false }: { ad: GtmAd; compact?: boolean }) {
  const cur = ad.currency;
  const spend = ad.spend;
  return (
    <section aria-label={`${platformLabel(ad.platform)} ad`} className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-ad-card">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Megaphone className="size-4 text-ink-muted" aria-hidden="true" />
        <h3 className="text-sm font-medium text-ink">{platformLabel(ad.platform)}</h3>
        <span className="text-xs text-ink-muted">{ad.accountId}</span>
        <AdStatusBadge status={ad.status} />
      </div>
      <Fields
        columns={compact ? 2 : 1}
        fields={[
          { label: "Daily cap", value: formatMinor(ad.dailyCapMinor, cur) },
          { label: "Lifetime cap", value: formatMinor(ad.lifetimeCapMinor, cur) },
          { label: "Dates", value: `${ad.startsOn || "Open"} to ${ad.endsOn || "open"}` },
          ...(ad.platformCampaignId ? [{ label: "Platform campaign", value: ad.platformCampaignId, mono: true }] : []),
          ...(spend
            ? [
                {
                  label: "Spend",
                  value: `${formatMinor(spend.spendMinor, cur)}, ${spend.impressions.toLocaleString()} impressions, ${spend.clicks.toLocaleString()} clicks${spend.firstDay ? ` (${spend.firstDay} to ${spend.lastDay})` : ""}`,
                },
              ]
            : []),
          ...(!compact && ad.finalUrl
            ? [
                {
                  label: "Final URL",
                  value: (
                    <OutboundLink url={ad.finalUrl} className="break-all underline underline-offset-2">
                      {ad.finalUrl}
                    </OutboundLink>
                  ),
                },
              ]
            : []),
          ...(!compact && ad.activatedBy ? [{ label: "Activated", value: `${ad.activatedBy}, ${formatDay(ad.activatedAt)}` }] : []),
        ]}
      />
      {ad.autoPauseArmed && <p className="mt-2 text-xs text-ink-muted">Pauses itself when its spend reaches the lifetime cap.</p>}
      {ad.lastError && (
        <p role="alert" className="mt-2 rounded-md border border-danger-border bg-danger-surface px-3 py-2 text-sm text-danger-ink" data-testid="gtm-ad-error">
          {ad.lastError}
        </p>
      )}
      {busy(ad.status) ? (
        <p className="mt-3 text-sm text-ink-muted" role="status" data-testid="gtm-ad-busy">
          {ad.status === GtmAdStatus.CREATING ? "Creating the campaign on the platform…" : "Updating the campaign on the platform…"}
        </p>
      ) : (
        ad.nextPress && <AdPress ad={ad} />
      )}
    </section>
  );
}

function AdPress({ ad }: { ad: GtmAd }) {
  const press = ad.nextPress!;
  const orgId = useGtmOrgId();
  const client = useQueryClient();
  const [message, setMessage] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);
  const onError = (error: unknown) => {
    setConfirming(false);
    const e = ConnectError.from(error);
    if (e.code === Code.Aborted) {
      setMessage(STALE_AD_MESSAGE);
      void client.invalidateQueries({ queryKey: gtmServiceKeys.all });
      return;
    }
    setMessage(e.rawMessage || e.message);
  };
  const onSuccess = () => {
    setConfirming(false);
    setMessage(null);
  };
  const create = useCreateAdPaused({ onSuccess, onError });
  const activate = useActivateAd({ onSuccess, onError });
  const pause = usePauseAd({ onSuccess, onError });
  const mutation = press.kind === GtmAdPressKind.ACTIVATE ? activate : press.kind === GtmAdPressKind.PAUSE ? pause : create;
  const send = () => mutation.mutate({ orgId, id: ad.id, expectedHash: press.hash });
  const blocked = press.kind !== GtmAdPressKind.PAUSE && !!press.blockedReason;
  const title = pressTitle(press.kind);
  const headingId = `gtm-ad-press-${ad.id}`;

  return (
    <section aria-labelledby={headingId} className="mt-3 space-y-2 border-t border-border-subtle pt-3" data-testid="gtm-ad-press">
      <div className="flex flex-wrap items-center gap-2">
        <h4 id={headingId} className="text-sm font-medium text-ink">
          {title}
        </h4>
        <PersonOnlyTag />
      </div>
      <p className="text-xs text-ink-muted">{press.calls.length === 1 ? "This press makes this call:" : `This press makes these ${press.calls.length} calls, in order:`}</p>
      <ol className="space-y-2">
        {press.calls.map((c, i) => (
          <li key={i} data-testid="gtm-ad-call">
            <p className="font-mono text-xs text-ink">{c.tool || c.action}</p>
            <pre className="mt-1 max-h-64 overflow-auto whitespace-pre rounded-md border border-border/60 bg-background p-2 font-mono text-xs text-ink">{c.argumentsJson}</pre>
          </li>
        ))}
      </ol>
      {press.note && <p className="text-sm text-ink">{press.note}</p>}
      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant={press.kind === GtmAdPressKind.PAUSE ? "outline" : "primary"}
          size="sm"
          disabled={blocked}
          loading={mutation.isPending}
          onClick={() => (press.kind === GtmAdPressKind.ACTIVATE ? setConfirming(true) : send())}
        >
          {title}
        </Button>
      </div>
      {blocked && (
        <p className="text-sm text-ink-muted" data-testid="gtm-ad-blocked">
          {press.blockedReason}
        </p>
      )}
      {press.needsAdmin && <p className="text-xs text-ink-muted">Only an organization owner or admin can activate.</p>}
      {message && (
        <p role="alert" className="text-sm text-ink" data-testid="gtm-ad-press-message">
          {message}
        </p>
      )}
      <Modal
        open={confirming}
        onClose={() => setConfirming(false)}
        size="md"
        sheetOnMobile
        title="Activate this ad"
        description={platformLabel(ad.platform)}
        footer={
          <div className="flex w-full justify-end gap-2">
            <Button variant="secondary" size="sm" onClick={() => setConfirming(false)} disabled={mutation.isPending}>
              Cancel
            </Button>
            <Button variant="primary" size="sm" onClick={send} loading={mutation.isPending}>
              Activate
            </Button>
          </div>
        }
      >
        <div className="space-y-2 text-sm text-ink" data-testid="gtm-ad-activate-confirm">
          <p>
            This starts spending up to {formatMinor(ad.dailyCapMinor, ad.currency)} a day, and at most {formatMinor(ad.lifetimeCapMinor, ad.currency)} in all.
          </p>
          {press.note && <p className="text-ink-muted">{press.note}</p>}
        </div>
      </Modal>
    </section>
  );
}
