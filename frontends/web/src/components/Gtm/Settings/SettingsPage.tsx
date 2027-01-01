// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings (`/gtm/settings`): GTM's own settings, one section each.
 * A section is a row of GTM_SETTINGS_SECTIONS: a title, a line saying what it
 * is for, and its body. Approvals (auto-approve rules, components/Gtm/
 * Approvals) is a row with a summary; its own page (`/gtm/settings/approvals`,
 * gtmApprovalsPath) draws ApprovalsView.
 */

import type { ReactNode } from "react";

import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import { useGetApprovalSettings } from "@/hooks/gtm-service-hooks_gen";
import { gtmApprovalsPath, gtmPath } from "@/lib/paths";

import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { AdCapsSettings } from "./AdCapsSettings";
import { BlogSettings } from "./BlogSettings";
import { EventSettingsBody } from "./EventSettings";
import { LinksSettings } from "./LinksSettings";

export interface GtmSettingsSection {
  id: string;
  title: string;
  description: string;
  body: () => ReactNode;
}

/** Where the rest of GTM's setup lives today: a pointer, until a section of its own takes its place. */
function ElsewhereBody() {
  const link = "font-medium text-ink underline underline-offset-2";
  return (
    <p className="text-sm text-ink-muted">
      Channels are set up on{" "}
      <Link href={gtmPath("channels")} className={link}>
        Channels
      </Link>
      , and what copy may claim on{" "}
      <Link href={gtmPath("positioning")} className={link}>
        Positioning & facts
      </Link>
      . How drafts sound is set on{" "}
      <Link href={gtmPath("voice")} className={link}>
        Voice
      </Link>
      .
    </p>
  );
}

/** Approvals at a glance: the kill switch, how many rules are on, the caps, and the way to the page (ApprovalsView). */
export function ApprovalsSummary() {
  const orgId = useGtmOrgId();
  const q = useGetApprovalSettings({ orgId }, { enabled: !!orgId });
  const rules = q.data?.rules ?? [];
  const on = rules.filter((r) => r.enabled).length;
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <p className="text-sm text-ink-muted" data-testid="gtm-settings-approvals-summary">
        {q.isPending
          ? "Loading…"
          : q.isError
            ? "The rules could not be read."
            : `${on} of ${rules.length} ${rules.length === 1 ? "rule" : "rules"} on${q.data?.paused ? ", all paused" : ""}. At most ${q.data?.hourlyCap ?? 0} auto-sends an hour and ${q.data?.dailyCap ?? 0} a day.`}
      </p>
      <Link href={gtmApprovalsPath()} className="text-sm font-medium text-ink underline underline-offset-2">
        Open Approvals
      </Link>
    </div>
  );
}

export const GTM_SETTINGS_SECTIONS: readonly GtmSettingsSection[] = [
  {
    id: "approvals",
    title: "Approvals",
    description: "Rules that approve items or send emails without asking each time, the kill switch, the suppression list and what the rules did.",
    body: ApprovalsSummary,
  },
  {
    id: "blog",
    title: "Blog",
    description: "A blog Reliant hosts for the org: approved long posts go on it when a person presses Publish to blog. It gets a platform address, and an org admin can bind a custom domain.",
    body: BlogSettings,
  },
  {
    id: "links",
    title: "Links",
    description: "Tag links to your own sites with UTM parameters, so a campaign's visits and sign-ups can be counted. Off until you turn it on.",
    body: LinksSettings,
  },
  {
    id: "ad-caps",
    title: "Ad caps",
    description: "The most any ad may spend, a day and in all. Ads are off until an owner or admin sets them.",
    body: AdCapsSettings,
  },
  {
    id: "events",
    title: "Events",
    description: "Where you are and which events count, for the event finder, and the feeds it reads.",
    body: EventSettingsBody,
  },
  { id: "setup", title: "Channels and facts", description: "Where GTM posts, what its copy may claim, and how it sounds.", body: ElsewhereBody },
];

export function GtmSettingsPage() {
  return (
    <GtmShell page="settings">
      <GtmSettingsView sections={GTM_SETTINGS_SECTIONS} />
    </GtmShell>
  );
}

export function GtmSettingsView({ sections }: { sections: readonly GtmSettingsSection[] }) {
  return (
    <>
      <PageHeader title="Settings" meta={<span>How GTM works for this org.</span>} className="" />
      <div className="space-y-4">
        {sections.map((s) => (
          <section key={s.id} id={s.id} aria-labelledby={`gtm-settings-${s.id}`} className="rounded-lg border border-border bg-surface p-5" data-testid={`gtm-settings-${s.id}`}>
            <h2 id={`gtm-settings-${s.id}`} className="text-base font-semibold text-ink">
              {s.title}
            </h2>
            <p className="mt-0.5 text-sm text-ink-muted">{s.description}</p>
            <div className="mt-4">{s.body()}</div>
          </section>
        ))}
      </div>
    </>
  );
}
