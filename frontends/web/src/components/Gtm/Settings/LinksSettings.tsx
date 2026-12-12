// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings › Links: automatic UTM tagging of the links in GTM items
 * (research/gtm/phase4/design-utm-attribution.md). Off until a person turns
 * it on, and it needs the org's first-party domains, the links it tags.
 *
 * When on, a save of a draft or an item in review appends utm_source,
 * utm_medium, utm_campaign and utm_content to every https link to those
 * domains, so a person approves the tags with the rest of the text. The
 * section shows what each channel's links get (its source and medium, or why
 * it is skipped); a channel's own overrides are on Channels.
 */

import Link from "@/components/forge-ui/link";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { GtmUtmEmailContent } from "@/gen/reliant/v1/gtm_crm_pb";
import { GtmChannelLinkTagging, GtmChannelStatus, type GtmChannel } from "@/gen/reliant/v1/gtm_pb";
import { useGetFirstPartySources, useGetGtmSettings, useListChannels, useUpdateGtmSettings } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { useGtmOrgId } from "../shared/GtmShell";
import { useGtmWriteError } from "../shared/writes";

const OWN_SITE_TYPES = ["blog", "website"];

/** The medium the server derives for a post on a channel of these types (links.go deriveMedium, for a non-ad post). */
export function derivedMedium(types: readonly string[]): string {
  if (types.some((t) => t === "email" || t === "newsletter")) return "email";
  if (types.some((t) => ["social", "video", "forum", "community"].includes(t))) return "social";
  return "referral";
}

/** What a channel's items' links get: their source and medium, or why they are left alone. */
export function channelTagging(ch: GtmChannel, skipTypes: readonly string[]): string {
  if (ch.channelTypes.some((t) => OWN_SITE_TYPES.includes(t))) return "Not tagged: it is your own site";
  const skipped =
    ch.linkTagging === GtmChannelLinkTagging.SKIP ||
    (ch.linkTagging !== GtmChannelLinkTagging.TAG && ch.channelTypes.some((t) => skipTypes.includes(t)));
  if (skipped) return "Not tagged";
  return `utm_source=${ch.utmSource || ch.key}, utm_medium=${ch.utmMedium || derivedMedium(ch.channelTypes)}`;
}

export function LinksSettings() {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const settingsQ = useGetGtmSettings({ orgId }, { enabled: !!orgId });
  const sourcesQ = useGetFirstPartySources({ orgId }, { enabled: !!orgId });
  const channelsQ = useListChannels({ orgId }, { enabled: !!orgId });
  const update = useUpdateGtmSettings({ onError });

  const settings = settingsQ.data?.settings;
  const links = settings?.links;
  const enabled = links?.taggingEnabled ?? false;
  const domains = sourcesQ.data?.sources?.domains ?? [];
  const skipTypes = links?.skipChannelTypes ?? [];
  const emailsTagged = links?.emailContent !== GtmUtmEmailContent.OFF;
  const busy = settingsQ.isPending || update.isPending;
  const write = (change: { taggingEnabled?: boolean; emailContent?: GtmUtmEmailContent }) =>
    update.mutate({ orgId, expectedRevision: settings?.revision ?? 0, crmIncludeBodies: settings?.crmIncludeBodies ?? false, links: change });

  if (settingsQ.isError) return <p className="text-sm text-ink-muted">The link settings could not be read.</p>;
  const channels = (channelsQ.data?.channels ?? []).filter((c) => c.status !== GtmChannelStatus.ARCHIVED);
  const linkClass = "font-medium text-ink underline underline-offset-2";

  return (
    <div className="space-y-4" data-testid="gtm-settings-links-body">
      <ToggleSwitch
        checked={enabled}
        disabled={busy || (!enabled && domains.length === 0)}
        onChange={(next) => write({ taggingEnabled: next })}
        label="Tag links to our sites"
        description={
          enabled
            ? "Saving a draft adds utm_* to its links to your domains. A link that already has utm_* is left as written. You approve the tags with the rest of the text."
            : "Off: links are saved as written. Items already approved are never changed."
        }
      />
      {domains.length === 0 ? (
        <p className="text-sm text-ink-muted" data-testid="gtm-links-no-domains">
          No first-party domain is set, so there is nothing to tag. Add your domains on{" "}
          <Link href={gtmPath("positioning")} className={linkClass}>
            Positioning &amp; facts
          </Link>
          .
        </p>
      ) : (
        <p className="text-sm text-ink-muted">Your domains: {domains.join(", ")}, and their subdomains.</p>
      )}
      <ToggleSwitch
        checked={emailsTagged}
        disabled={busy || !enabled}
        onChange={(next) => write({ emailContent: next ? GtmUtmEmailContent.CAMPAIGN : GtmUtmEmailContent.OFF })}
        label="Tag links in emails"
        description="An email's utm_content is its step in the sequence (step-1, step-2…), never who it went to."
      />
      {channels.length > 0 && (
        <div>
          <h3 className="text-sm font-medium text-ink">By channel</h3>
          <p className="mt-0.5 text-sm text-ink-muted">
            {skipTypes.length > 0 ? `Channels of type ${skipTypes.join(", ")} are not tagged unless the channel says so. ` : ""}
            Change a channel&apos;s source, medium or tagging on{" "}
            <Link href={gtmPath("channels")} className={linkClass}>
              Channels
            </Link>
            .
          </p>
          <ul className="mt-2 divide-y divide-border-subtle" data-testid="gtm-links-channels">
            {channels.map((c) => (
              <li key={c.id} className="flex flex-wrap items-baseline justify-between gap-x-4 py-1.5 text-sm">
                <span className="text-ink">{c.name}</span>
                <span className="font-mono text-xs text-ink-muted">{channelTagging(c, skipTypes)}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
