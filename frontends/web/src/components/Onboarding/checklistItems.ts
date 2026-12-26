/**
 * The Setup Guide's items (OnboardingChecklist.tsx), and where a retired item's
 * progress goes. Its own module, apart from constants.ts: it reads whether this
 * deployment has a control plane, which the tour's lighter importers (the forge
 * demo's bundle) must not pull in.
 */

import { orgMembershipAvailable } from "../../services/controlPlane/members";
import type { ChecklistGroupId, ChecklistItem, ChecklistItemId, LegacyChecklistItemId } from "./types";

// ─── Checklist Items ─────────────────────────────────────────────────────────

/**
 * The Setup Guide, in two groups: getting set up, then shipping on Reliant
 * Cloud. Each item completes on a real signal, never on a click
 * (store/onboardingChecklistStore.ts `detectCompletedItems` and
 * `subscribeToStoreChanges`):
 *
 *   connect-machine    the daemon list holds a usable machine (ACTIVE, PENDING or SUSPENDED)
 *   add-api-key        a model provider is configured (provider statuses), whichever one
 *   start-chat         the chat list holds a chat
 *   add-repo           the project catalog holds a project of yours with a git remote
 *   take-product-tour  a tour journey was completed (Finish, not Exit)
 *   deploy-app         an app in the org's catalog has been deployed (`lastDeployedAt`)
 *   add-domain         the org has a domain of its own (origin "external") that is live
 *   invite-teammate    the org's seats show a second member or a pending invitation
 *
 * The "ship" items are the org's: they need a control plane; without one they
 * are neither shown nor counted.
 */
export const CHECKLIST_ITEMS: ChecklistItem[] = [
  {
    id: "connect-machine",
    group: "setup",
    title: "Connect a computer",
    description: "Agents need one to read and change code. Your own is free; a cloud machine is a paid plan",
  },
  {
    id: "add-api-key",
    group: "setup",
    title: "Connect Claude or another AI",
    description: "The AI does the work. Use an API key, or a subscription you already pay for",
  },
  {
    id: "start-chat",
    group: "setup",
    title: "Start a chat",
    description: "Say what you want in plain words: an idea, a question, a bug to fix",
  },
  {
    id: "add-repo",
    group: "setup",
    title: "Add your repository",
    description: "Have code on GitHub? Clone it so agents can work on it",
  },
  {
    id: "take-product-tour",
    group: "setup",
    title: "Take a tour",
    description: "Two minutes on an app's console, or on workflows",
  },
  {
    id: "deploy-app",
    group: "ship",
    title: "Deploy an app",
    description:
      "Put what you build online at a link anyone can open. Static sites are free in one organization per person; a server or database needs billing",
    available: () => orgMembershipAvailable,
  },
  {
    id: "add-domain",
    group: "ship",
    title: "Add a custom domain",
    description: "Your app at your own web address, like yourname.com, with HTTPS. You bring the domain name",
    available: () => orgMembershipAvailable,
  },
  {
    id: "invite-teammate",
    group: "ship",
    title: "Invite a teammate",
    description: "Work on the same apps together, and share chats and computers",
    available: () => orgMembershipAvailable,
  },
];

export const CHECKLIST_GROUPS: ReadonlyArray<{ id: ChecklistGroupId; title: string }> = [
  { id: "setup", title: "Get set up" },
  { id: "ship", title: "Ship it on Reliant Cloud" },
];

/** The items that apply in this deployment, in order: what the guide shows and counts. */
export function activeChecklistItems(): ChecklistItem[] {
  return CHECKLIST_ITEMS.filter((item) => item.available?.() ?? true);
}

const CHECKLIST_ITEM_IDS = new Set<string>(CHECKLIST_ITEMS.map((item) => item.id));

export function isChecklistItemId(id: string): id is ChecklistItemId {
  return CHECKLIST_ITEM_IDS.has(id);
}

/**
 * Where a retired id's progress goes. Workflows left the guide (the two old
 * workflow items, then "run-workflow"), as did the chat-only extras (a
 * workspace, a preset, an MCP server, the docs): their progress counts toward
 * nothing.
 */
export const LEGACY_CHECKLIST_ITEMS: Record<LegacyChecklistItemId, ChecklistItemId | null> = {
  "run-workflow": null,
  "use-custom-workflow": null,
  "create-workflow": null,
  "create-workspace": null,
  "create-preset": null,
  "install-mcp": null,
  "read-docs": null,
};

/** The old guide's required items: someone who had them all saw it retire, and is not shown the new one unasked. */
export const LEGACY_GUIDE_FINISHED: readonly string[] = [
  "add-api-key",
  "start-chat",
  "use-custom-workflow",
  "create-workflow",
  "take-product-tour",
];

/**
 * Whether these stored ids are a finished "run-workflow" guide (the one before
 * the two groups), counting the items that applied in this deployment. They saw
 * it retire too, though "add-domain" is new to them.
 */
export function finishedWorkflowGuide(stored: readonly string[]): boolean {
  const orgItems = orgMembershipAvailable ? ["deploy-app", "invite-teammate"] : [];
  return ["connect-machine", "add-api-key", "start-chat", "add-repo", "run-workflow", "take-product-tour", ...orgItems].every(
    (id) => stored.includes(id),
  );
}

/** A stored list of ids, current and retired, as the current ids it stands for. */
export function migrateChecklistIds(stored: Iterable<string>): Set<ChecklistItemId> {
  const out = new Set<ChecklistItemId>();
  for (const id of stored) {
    if (isChecklistItemId(id)) out.add(id);
    else if (id in LEGACY_CHECKLIST_ITEMS) {
      const next = LEGACY_CHECKLIST_ITEMS[id as LegacyChecklistItemId];
      if (next) out.add(next);
    }
  }
  return out;
}

export function getChecklistItem(
  id: ChecklistItemId,
): ChecklistItem | undefined {
  return CHECKLIST_ITEMS.find((item) => item.id === id);
}
