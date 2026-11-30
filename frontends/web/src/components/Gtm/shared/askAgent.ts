// Copyright (c) 2026 Reliant Labs

/**
 * "Ask the agent" on a GTM page: a regular chat with a page's prompt waiting
 * in the composer, unsent (AskAgentButton.tsx). This module is the part with
 * no React: where the chat starts, and the prompts.
 *
 * Where the chat starts (gtmChatRoute):
 *
 *   workspace  The person has a machine: a fresh workspace on it, the
 *              prompt in its composer (startAskReliantChat, `send: false`).
 *              The agent reads the code from the checkout.
 *   new_chat   They have none (or the list could not be read): the project's
 *              new-chat view, the prompt in its composer. That view picks the
 *              machine itself, and for someone with none it is No machine: a
 *              chat on Reliant's servers, offered the integrations its owner
 *              has connected (GitHub's read tools included, with a note naming
 *              the project's repository; NO_MACHINE_CHATS.md stream B). No
 *              credential is added or asked for here.
 *   copy       No chat can start: the forge shell or a demo (AskAgentModeProvider
 *              mode="handoff"), or no project to start it in. The prompt is
 *              offered to copy instead.
 *
 * The tools the prompts name are the GTM agent tools (internal/llm/tools/
 * gtm_tools.go). save_gtm_positioning and save_gtm_fact ship in the same
 * release (feat/gtm-agent-facts).
 */

/** Where an ask's chat starts; see the module comment. */
export type GtmChatRoute = "workspace" | "new_chat" | "copy";

export interface GtmChatRouteInput {
  /** AskAgentModeProvider says no chat can start here. */
  handoff: boolean;
  /** A project to start the chat in. */
  hasProject: boolean;
  /** The person's machines; undefined when the list could not be read. */
  daemons: readonly unknown[] | undefined;
}

export function gtmChatRoute({ handoff, hasProject, daemons }: GtmChatRouteInput): GtmChatRoute {
  if (handoff || !hasProject) return "copy";
  // An unread list is not "no machine": the new-chat view waits for the
  // answer before it picks, so it decides, not this.
  return daemons && daemons.length > 0 ? "workspace" : "new_chat";
}

/** A workspace name (and branch) of its own for each ask. */
export function askWorkspaceName(slug: string): string {
  return `ask-gtm-${slug}-${Math.random().toString(36).slice(2, 8)}`;
}

/** What a fact needs before it may be SOURCED, and what stays a person's; shared by the fact prompts. */
const FACT_RULES =
  "Save each fact with save_gtm_fact as SOURCED, never VERIFIED: verifying is a person's call. A SOURCED fact needs its source and a short excerpt quoted from it. " +
  "Never overwrite a person's edit: on a revision conflict, re-read the current version and propose your change instead of saving over it.";

/** Positioning & facts › Ask the agent. */
export const POSITIONING_ASK_PROMPT =
  "Research our product and propose facts with sources. Read our positioning and current facts first (get_gtm_positioning). " +
  "Then read our website, docs and other public pages about the product, and find facts copy could claim: what it does, who it is for, numbers, integrations, pricing. " +
  `For each, the source is the page's URL. ${FACT_RULES} Skip anything you cannot source.`;

/** Campaigns › Ask the agent. */
export const CAMPAIGNS_ASK_PROMPT =
  "Review our campaigns and draft what they are missing. Read our positioning (get_gtm_positioning), the campaigns (list_gtm_campaigns), our channels (list_gtm_channels) and what is planned (list_gtm_calendar). " +
  "For each active campaign, find a channel it plans that has nothing drafted, and draft the post or email for it with save_gtm_item, tied to the campaign and channel. " +
  "Check every claim in a draft with check_gtm_claims and keep only what our verified facts support. Leave everything a draft for a person to review; tell me what you drafted and why.";

/** Calendar › Ask the agent. */
export const CALENDAR_ASK_PROMPT =
  "Fill the gaps in our GTM calendar for the next four weeks. Read what is planned (list_gtm_calendar), our channels (list_gtm_channels), our campaigns (list_gtm_campaigns) and our positioning (get_gtm_positioning). " +
  "Where a channel goes a week or more with nothing planned, draft a post or email for a fitting campaign with save_gtm_item and give it a scheduled_at in that gap. " +
  "Check every claim with check_gtm_claims. Scheduling never publishes: leave everything a draft for a person to review, and list what you planned.";

/**
 * Positioning & facts › Draft from our code and site. `onMachine`: the chat
 * starts in a checkout (route "workspace"); otherwise it has no machine and
 * reads the code through GitHub, when its owner has GitHub connected.
 */
export function draftPositioningPrompt({ onMachine }: { onMachine: boolean }): string {
  const read = onMachine
    ? "Read this project's code and docs in this workspace (the README, docs, the product's pages and copy), and our public website and docs."
    : "Read this project's repository through the GitHub tools (github__repo_get_tree, github__repo_get_content, github__code_search) and our public website and docs. If you have no GitHub tools, say so and work from the public site and docs alone; do not ask me for a token.";
  return [
    "Draft our positioning and facts from our code and site.",
    "Start with get_gtm_positioning to see what is already there.",
    read,
    "Then draft the positioning with save_gtm_positioning: positioning_md (what it is, for whom, why it is different), the audiences, the business type and the business models.",
    "Propose facts copy could claim with save_gtm_fact.",
    `Each fact's source is either a commit-pinned GitHub permalink to the lines that show it (https://github.com/<owner>/<repo>/blob/<full 40-character commit SHA>/<path>#L<start>-L<end>, never a branch name) or the URL of the docs or product page that says it. ${FACT_RULES}`,
    "When you are done, summarize what you drafted and which facts need a person to verify them.",
  ].join(" ");
}
