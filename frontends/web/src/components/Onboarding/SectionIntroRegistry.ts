/**
 * The note each section shows the first time someone opens it: what it is and
 * why they would use it, in plain words. One table, so every intro reads in
 * one voice and a claim about the product is checked in one place. Each
 * sentence must be true of the page it sits on.
 *
 * SectionIntro.tsx draws it; store/sectionIntroStore.ts remembers it.
 */

import type { ConsolePage } from "@/components/Forge/Console/paths";
import type { LearnSection } from "@/lib/learnLinks";
import { newChatPath } from "@/lib/paths";

export interface SectionIntroEntry {
  title: string;
  body: string;
  /** The section's guide (lib/learnLinks.tsx). */
  learn: LearnSection;
  action?: { label: string; href: () => string };
}

export const SECTION_INTROS = {
  domains: {
    title: "Use your own domain",
    body: "Put your app on an address you own, such as example.com. Once it is deployed, add the domain here, publish the DNS records shown, and Reliant sets up HTTPS.",
    learn: "domains",
  },
  data: {
    title: "Look inside your database",
    body: "See the tables and rows your app has saved, and how the database is doing. Each environment has its own, and browsing changes nothing.",
    learn: "data",
  },
  observability: {
    title: "See what your app is doing",
    body: "Errors, logs, traces and metrics from your running app show up here. Start here when something breaks or feels slow.",
    learn: "observability",
  },
  "site-insights": {
    title: "See how your site does for visitors",
    body: "How fast each page of your website is for real visitors. For static sites Reliant hosts, it also checks search and accessibility after each release.",
    learn: "site-insights",
  },
  analytics: {
    title: "Learn who uses your app",
    body: "Who your users are, what they do and where they come from, based on what your app reports.",
    learn: "analytics",
  },
  releases: {
    title: "Every version you have shipped",
    body: "A release is one build of your app. See where each one is running, move that same build to production, or roll back to an earlier one.",
    learn: "releases",
  },
  environments: {
    title: "Where your app runs",
    body: "An environment is one running copy of your app, such as prod or staging. See what each one runs, whether it is healthy and how its last deploy went.",
    learn: "environments",
  },
  secrets: {
    title: "Keys and passwords for your app",
    body: "Keep API keys and passwords out of your code, separately for each environment. A saved value cannot be read back here, so keep your own copy.",
    learn: "secrets",
  },
  security: {
    title: "Known security problems in your releases",
    body: "Reliant records what each release is made of and checks it for known vulnerabilities, so you know what to update.",
    learn: "security",
  },
  sandboxes: {
    title: "Where your agents work",
    body: "Agents need a computer to read and change code: your own, which is free, or a cloud sandbox on a paid plan.",
    learn: "sandboxes",
  },
  connectors: {
    title: "Let agents use your other tools",
    body: "Connect accounts such as GitHub, Slack or Gmail so agents can act through them for you, or add MCP servers to give agents more tools.",
    learn: "connectors",
  },
  usage: {
    title: "What you use and what it costs",
    body: "Static sites are free within their limits. Anything that runs server code or a database needs billing turned on.",
    learn: "usage-billing",
  },
  workflows: {
    title: "Workflows run behind the scenes",
    body: "A workflow is the steps an agent follows, and your chats already use one. Come here when you want your own steps, or agents that run on a schedule.",
    learn: "workflows",
    action: { label: "Start a chat", href: () => newChatPath() },
  },
} satisfies Record<string, SectionIntroEntry>;

export type SectionIntroId = keyof typeof SECTION_INTROS;

/** By page kind rather than Learn section: some console pages have an intro and no Learn link in the bar. */
const BY_CONSOLE_PAGE: Partial<Record<ConsolePage["kind"], SectionIntroId>> = {
  domains: "domains",
  data: "data",
  "obs-overview": "observability",
  "obs-view": "observability",
  dashboard: "observability",
  "site-insights": "site-insights",
  "speed-insights": "site-insights",
  events: "analytics",
  analytics: "analytics",
  releases: "releases",
  release: "releases",
  environments: "environments",
  environment: "environments",
  secrets: "secrets",
  vulnerabilities: "security",
  vulnerability: "security",
  sboms: "security",
  usage: "usage",
};

export function consolePageIntro(page: ConsolePage): SectionIntroId | undefined {
  return BY_CONSOLE_PAGE[page.kind];
}

/** An area page (Layout/AreaShell.tsx) names its section by its Learn link. */
const BY_AREA: Partial<Record<LearnSection, SectionIntroId>> = {
  connectors: "connectors",
  "usage-billing": "usage",
};

export function areaIntro(learn: LearnSection | undefined): SectionIntroId | undefined {
  return learn && BY_AREA[learn];
}
