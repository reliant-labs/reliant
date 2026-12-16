// Copyright (c) 2026 Reliant Labs

/**
 * A campaign's results (GetCampaignAttribution): what its tagged links
 * brought over the last 30 days, by channel and by item: visitor-days,
 * sign-ups and conversion. Aggregates only. A count of 1 or 2 is withheld
 * and shown as "fewer than 3", never as a number; a group with both under 3
 * is hidden and only counted. The caveat line says the numbers are a floor.
 *
 * States: a campaign none of whose links was tagged says how tagging starts
 * (GTM settings, Links); product analytics not configured (Unavailable) says
 * so; a read that found nothing says so.
 *
 * Ads: the campaign's synced ad spend over the window, the cost per sign-up
 * when the server could work it out, each ad's spend, and a Spend column on
 * the rows and channels that spent.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import Link from "@/components/forge-ui/link";
import { GtmItemFormat, type GetCampaignAttributionResponse, type GtmAttributionChannel, type GtmAttributionRow, type GtmChannel } from "@/gen/reliant/v1/gtm_pb";
import { useGetCampaignAttribution } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { platformLabel } from "../shared/AdCard";

import { useGtmOrgId } from "../shared/GtmShell";
import { formatMinor } from "../shared/money";
import { channelColor, formatLabel } from "../shared/ui";

/** A count, or "<3" when it was withheld. */
export function countText(value: bigint, hidden: boolean): string {
  return hidden ? "<3" : value.toLocaleString();
}

/** Sign-ups over visitor-days, as a percentage; "" when either is withheld or there were no visitors. */
export function conversionText(visitors: bigint, visitorsHidden: boolean, signups: bigint, signupsHidden: boolean): string {
  if (visitorsHidden || signupsHidden || visitors === 0n) return "";
  return `${((Number(signups) / Number(visitors)) * 100).toFixed(1)}%`;
}

/** What a row's utm_content is, in words: the item's title, an email's step, or a link GTM did not tag. */
export function rowLabel(row: GtmAttributionRow): string {
  if (row.itemId) return row.itemTitle || "Untitled item";
  if (row.emailStep > 0) return row.emailStep === 1 ? "Email, first send" : `Email, follow-up ${row.emailStep - 1}`;
  if (row.utmContent === "(other)") return "Links GTM did not tag";
  return "No content";
}

function channelName(channelId: string, source: string, channels: readonly GtmChannel[]): string {
  return channels.find((c) => c.id === channelId)?.name ?? source ?? "Unknown";
}

export function ResultsPanel({ campaignId, name, channels }: { campaignId: string; name: string; channels: GtmChannel[] }) {
  const orgId = useGtmOrgId();
  const q = useGetCampaignAttribution({ orgId, campaignId }, { enabled: !!orgId && !!campaignId, retry: false });
  const unavailable = q.isError && ConnectError.from(q.error).code === Code.Unavailable;
  return (
    <section aria-labelledby="gtm-results" className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-campaign-results">
      <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="gtm-results" className="text-sm font-semibold text-ink">
          Results: {name}
        </h2>
        <span className="text-xs text-ink-muted">Last 30 days</span>
      </div>
      {q.isPending ? (
        <p className="text-sm text-ink-muted">Loading…</p>
      ) : unavailable ? (
        <p className="text-sm text-ink-muted" data-testid="gtm-results-unavailable">
          Connect product analytics to see what this campaign&apos;s links brought.
        </p>
      ) : q.isError ? (
        <p className="text-sm text-ink-muted">The results could not be read.</p>
      ) : (
        <ResultsBody res={q.data} channels={channels} />
      )}
    </section>
  );
}

function ResultsBody({ res, channels }: { res: GetCampaignAttributionResponse; channels: GtmChannel[] }) {
  if (res.notTagged) {
    // An ad's synced spend is the platform's, tagged links or not.
    return (
      <div className="space-y-3">
        <AdSpend res={res} />
        <p className="text-sm text-ink-muted" data-testid="gtm-results-not-tagged">
          None of this campaign&apos;s links has been tagged yet. Turn on link tagging in{" "}
          <Link href={gtmPath("settings")} className="font-medium text-ink underline underline-offset-2">
            GTM settings
          </Link>
          : links to your sites in its drafts are then tagged when they are saved.
        </p>
      </div>
    );
  }
  const cur = res.spendCurrency;
  const hidden = res.hiddenGroups > 0 ? ` ${res.hiddenGroups} small ${res.hiddenGroups === 1 ? "group is" : "groups are"} hidden or withheld (fewer than 3).` : "";
  return (
    <div className="space-y-3">
      <AdSpend res={res} />
      {res.rows.length === 0 ? (
        <p className="text-sm text-ink-muted" data-testid="gtm-results-empty">
          No visits or sign-ups came through this campaign&apos;s tagged links in the window.
        </p>
      ) : (
        <>
          <ResultsTable
            label="By channel"
            rows={res.channels.map((c: GtmAttributionChannel) => ({
              key: c.utmSource,
              name: channelName(c.channelId, c.utmSource, channels),
              channel: channels.find((ch) => ch.id === c.channelId),
              visitors: countText(c.visitorDays, false) + (c.partial ? "+" : ""),
              signups: countText(c.signups, false) + (c.partial ? "+" : ""),
              conversion: c.partial ? "" : conversionText(c.visitorDays, false, c.signups, false),
              spend: c.spendMinor > 0n && cur ? formatMinor(c.spendMinor, cur) : "",
            }))}
            channels={channels}
          />
          <ResultsTable
            label="By item"
            rows={res.rows.map((r) => ({
              key: `${r.utmCampaign}|${r.utmContent}|${r.utmSource}`,
              name: `${rowLabel(r)}${r.itemFormat !== GtmItemFormat.UNSPECIFIED ? ` (${formatLabel(r.itemFormat)})` : ""}`,
              detail: channelName(r.channelId, r.utmSource, channels),
              channel: channels.find((ch) => ch.id === r.channelId),
              visitors: countText(r.visitorDays, r.visitorDaysHidden),
              signups: countText(r.signups, r.signupsHidden),
              conversion: conversionText(r.visitorDays, r.visitorDaysHidden, r.signups, r.signupsHidden),
              spend: r.spendMinor > 0n && r.currency ? formatMinor(r.spendMinor, r.currency) : "",
            }))}
            channels={channels}
          />
        </>
      )}
      <p className="text-xs text-ink-muted" data-testid="gtm-results-caveat">
        {res.caveat}
        {hidden}
        {res.truncated ? " Only the largest groups are shown." : ""}
      </p>
    </div>
  );
}

interface ResultsLine {
  key: string;
  name: string;
  detail?: string;
  channel: GtmChannel | undefined;
  visitors: string;
  signups: string;
  conversion: string;
  /** Formatted spend; "" when the line spent nothing. */
  spend?: string;
}

function ResultsTable({ label, rows, channels }: { label: string; rows: ResultsLine[]; channels: GtmChannel[] }) {
  const withSpend = rows.some((r) => r.spend);
  return (
    <table className="w-full rounded-lg border border-border bg-surface text-sm" aria-label={label}>
      <thead>
        <tr className="border-b border-border text-left text-xs text-ink-muted">
          <th className="px-3 py-2 font-medium">{label}</th>
          <th className="px-3 py-2 text-right font-medium">Visitor-days</th>
          <th className="px-3 py-2 text-right font-medium">Sign-ups</th>
          <th className="px-3 py-2 text-right font-medium">Conversion</th>
          {withSpend && <th className="px-3 py-2 text-right font-medium">Spend</th>}
        </tr>
      </thead>
      <tbody className="divide-y divide-border-subtle">
        {rows.map((r) => (
          <tr key={r.key}>
            <td className="px-3 py-2">
              <span className="flex min-w-0 items-center gap-2">
                {r.channel ? (
                  <span aria-hidden="true" className="size-2 shrink-0 rounded-full" style={{ background: channelColor(r.channel, channels) }} />
                ) : (
                  <span aria-hidden="true" className="size-2 shrink-0" />
                )}
                <span className="truncate text-ink">{r.name}</span>
                {r.detail && <span className="shrink-0 text-xs text-ink-muted">{r.detail}</span>}
              </span>
            </td>
            <td className="px-3 py-2 text-right tabular-nums text-ink">{r.visitors}</td>
            <td className="px-3 py-2 text-right tabular-nums text-ink">{r.signups}</td>
            <td className="px-3 py-2 text-right tabular-nums text-ink-muted">{r.conversion}</td>
            {withSpend && <td className="px-3 py-2 text-right tabular-nums text-ink">{r.spend}</td>}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** The campaign's ad spend: the total, the cost per sign-up when there is one, and each ad's spend. Nothing when it has no ads. */
function AdSpend({ res }: { res: GetCampaignAttributionResponse }) {
  if (res.adSpend.length === 0 && res.spendMinor === 0n) return null;
  return (
    <div className="space-y-2" data-testid="gtm-results-ad-spend">
      {res.spendCurrency && (
        <p className="text-sm text-ink">
          Ad spend: <span className="font-medium tabular-nums">{formatMinor(res.spendMinor, res.spendCurrency)}</span>
          {res.costPerSignupMinor > 0n && (
            <>
              {" "}
              · Cost per sign-up: <span className="font-medium tabular-nums">{formatMinor(res.costPerSignupMinor, res.spendCurrency)}</span>
            </>
          )}
        </p>
      )}
      {res.adSpend.length > 0 && (
        <table className="w-full rounded-lg border border-border bg-surface text-sm" aria-label="Ad spend">
          <thead>
            <tr className="border-b border-border text-left text-xs text-ink-muted">
              <th className="px-3 py-2 font-medium">Ad</th>
              <th className="px-3 py-2 text-right font-medium">Impressions</th>
              <th className="px-3 py-2 text-right font-medium">Clicks</th>
              <th className="px-3 py-2 text-right font-medium">Spend</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border-subtle">
            {res.adSpend.map((a) => (
              <tr key={a.itemId}>
                <td className="px-3 py-2">
                  <span className="text-ink">{a.itemTitle || "Untitled ad"}</span> <span className="text-xs text-ink-muted">{platformLabel(a.platform)}</span>
                </td>
                <td className="px-3 py-2 text-right tabular-nums text-ink">{a.impressions.toLocaleString()}</td>
                <td className="px-3 py-2 text-right tabular-nums text-ink">{a.clicks.toLocaleString()}</td>
                <td className="px-3 py-2 text-right tabular-nums text-ink">{formatMinor(a.spendMinor, a.currency)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
