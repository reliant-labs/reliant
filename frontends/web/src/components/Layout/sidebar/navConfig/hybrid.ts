// Copyright (c) 2026 Reliant Labs

/**
 * THE NAV (U17, owner 2026-12-17; was U6e's hybrid): eight console groups,
 * deep rather than wide.
 *
 *   Find · switcher (the shell draws them above)
 *   Overview · Inbox (count) · Tasks ▾ (Goals; count, org-gated) · Agents › ·
 *   Services ▾ (Releases, Environments, Previews) ·
 *   Observability ▾ (Dashboards, Logs, Traces, Errors, Alerts, Runbooks, More views ▾) ·
 *   Tests ▾ · Data ▾ (Databases, Storage, Auth, Admin actions behind ADMIN_ACTIONS_UI) ·
 *   Insights ▾ (Product analytics, Experiments, ML ›, Sessions, Site insights) ·
 *   Security ▾ (Vulnerabilities, SBOMs, Secrets, Activity) ·
 *   GTM › (org-gated) · Configure ▾ (Domains, Usage)
 *   footer: Usage & billing · Help · Settings
 *
 * Every console URL is the one it was: only the grouping moved.
 *
 * Agents › also lists the Inbox (under New chat), so a chat's drill-in reaches
 * it in one click; /inbox itself is the top level, its row there the one lit.
 *
 * Only Agents, ML and GTM drill in (their rows replace the nav, under a
 * "‹ Area" header, on their routes). Everything else is an accordion or a
 * link; Services and Observability are both: their label opens their page,
 * their chevron folds them. Settings is a plain link; on its pages its
 * sections take the column. The desktop nav, the narrow window's drawer and
 * the phone's drawer all draw this one config.
 */

import { agentsArea, configureGroup, dataGroup, footer, gtmArea, inbox, insightsGroup, observabilityGroup, overview, securityGroup, servicesGroup, tasksGroup } from "./items";
// The one importer of Settings' sections: they are the app's (settings.tsx).
import { settingsSections } from "./settings";
import { testsGroup } from "./tests";
import type { NavConfig } from "./types";

export const hybridNav: NavConfig = {
  items: [overview, inbox, tasksGroup, agentsArea, servicesGroup, observabilityGroup, testsGroup, dataGroup, insightsGroup, securityGroup, gtmArea, configureGroup],
  footer,
  sectionPages: [settingsSections],
};
