// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings (`/gtm/settings`): GTM's own settings, one section each.
 * A section is a row of GTM_SETTINGS_SECTIONS: a title, a line saying what it
 * is for, and its body. Approvals (auto-approve rules, components/Gtm/
 * Approvals) joins as one more row; the page and the nav do not change.
 */

import type { ReactNode } from "react";

import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import { gtmPath } from "@/lib/paths";

import { GtmShell } from "../shared/GtmShell";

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
      .
    </p>
  );
}

export const GTM_SETTINGS_SECTIONS: readonly GtmSettingsSection[] = [
  { id: "setup", title: "Channels and facts", description: "Where GTM posts, and what its copy may claim.", body: ElsewhereBody },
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
          <section key={s.id} aria-labelledby={`gtm-settings-${s.id}`} className="rounded-lg border border-border bg-surface p-5" data-testid={`gtm-settings-${s.id}`}>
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
