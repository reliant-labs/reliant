// Copyright (c) 2026 Reliant Labs

/**
 * The sample org's campaign work (made up; the repo is public): the Weekly
 * Box launch's steps with their derived counters (the campaign templates are
 * the handler's, ../handlers/reliant/gtm.ts), two workflows linked to the launch (one enabled and
 * the shop user's, one paused and a teammate's), and the workflow templates,
 * one of which waits for tools that are not here yet. Every name, number and
 * person is invented.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import { GtmItemDraftedBySchema, type GtmItemDraftedBy } from "@/gen/reliant/v1/gtm_pb";
import {
  GtmCampaignStepKind as K,
  GtmCampaignStepProgressSchema,
  GtmCampaignStepSchema,
  GtmCampaignStepStatus as S,
  type GtmCampaignStep,
} from "@/gen/reliant/v1/gtm_steps_pb";
import {
  GtmCampaignWorkflowSchema,
  GtmWorkflowPurpose as P,
  GtmWorkflowRunState,
  GtmWorkflowTemplateSchema,
  GtmWorkflowTemplateSource,
  GtmWorkflowCampaignSchema,
  GtmWorkflowSchema,
  GtmWorkflowTriggerKind,
  type GtmCampaignWorkflow,
  type GtmWorkflow,
  type GtmWorkflowTemplate,
} from "@/gen/reliant/v1/gtm_workflows_pb";

import { DEMO_CAST, DEMO_ORG } from "../shopStory";
import { APP_USER } from "../user";

/** The campaign the sample steps and workflows belong to (GTM_CAMPAIGN_IDS.weeklyBox). */
const WEEKLY_BOX = "gtm-cmp-weekly-box";

/** A teammate of the shop user's, from the demo roster (../handlers/account.ts), for a workflow that is not theirs. */
export const GTM_SAMPLE_TEAMMATE = DEMO_CAST[0].id;

const OUTREACH: [string, K, string][] = [
  ["Define angle and segments", K.CUSTOM, "Who this launch is for, and the one thing to say to each."],
  ["Find target companies", K.FIND, "Cafés and offices that brew filter coffee every day."],
  ["Find contacts", K.FIND, "The person who orders the coffee."],
  ["Research each", K.RESEARCH, "One line on what they brew now and why a weekly box fits."],
  ["Draft tailored emails", K.DRAFT, ""],
  ["Approve or auto-approve", K.APPROVE, ""],
  ["Send", K.SEND, ""],
  ["Follow up (day 3, day 7)", K.FOLLOW_UP, ""],
  ["Track replies and book tastings", K.TRACK, ""],
  ["Sync to CRM", K.CRM, ""],
  ["Review: learn from edits", K.LEARN, ""],
];

export function gtmSampleSteps(nowMs: number, person: string): GtmCampaignStep[] {
  const day = (offset: number) => timestampFromDate(new Date(nowMs + offset * 86_400_000));
  const status: S[] = [S.DONE, S.DONE, S.DONE, S.DOING, S.DOING, S.TODO, S.TODO, S.TODO, S.TODO, S.SKIPPED, S.TODO];
  // The derived counters the service computes from contacts and items (sample numbers).
  const progress: Partial<Record<number, [number, number, string]>> = { 1: [18, 18, "companies"], 2: [40, 40, "contacts"], 3: [12, 40, "researched"], 4: [5, 40, "drafted"], 6: [0, 40, "sent"] };
  return OUTREACH.map(([title, kind, descriptionMd], i) => {
    const done = status[i] === S.DONE;
    const p = progress[i];
    return create(GtmCampaignStepSchema, {
      id: `gtm-step-weekly-box-${i + 1}`, orgId: DEMO_ORG, campaignId: WEEKLY_BOX, position: i + 1, title, descriptionMd, kind, status: status[i],
      note: i === 0 ? "Two segments: cafés with a filter bar, and offices with 20+ people. (sample)" : i === 9 ? "No CRM yet: skip until there is one." : "",
      doneBy: done ? (i === 1 ? "Chat: prospect finder (sample)" : person) : "", doneAt: done ? day(-10 + i * 2) : undefined,
      revision: done ? 2 : 1, createdBy: person, updatedBy: person, createdAt: day(-14), updatedAt: day(done ? -10 + i * 2 : -14),
      progress: p ? create(GtmCampaignStepProgressSchema, { done: p[0], total: p[1], unit: p[2] }) : undefined,
    });
  });
}

const workflowYaml = (name: string, prompt: string) =>
  [`name: ${name}`, "inputs:", "  campaign_id:", "    type: string", "    required: true", "nodes:", "  - id: run", "    type: agent", `    prompt: "${prompt}"`].join("\n");

export function gtmWorkflowTemplates(ts: (d: Date) => Timestamp, at: (day: number) => Date): GtmWorkflowTemplate[] {
  const t = (key: string, name: string, purpose: P, descriptionMd: string, extra: MessageInitShape<typeof GtmWorkflowTemplateSchema> = {}) =>
    create(GtmWorkflowTemplateSchema, {
      id: `gtm-wtpl-${key}`, orgId: DEMO_ORG, key, name, purpose, descriptionMd, source: GtmWorkflowTemplateSource.SEED, revision: 1,
      definition: workflowYaml(key, `Read get_gtm_campaign_brief for {{inputs.campaign_id}}, then ${descriptionMd.toLowerCase()}`),
      available: true, createdAt: ts(at(-40)), updatedAt: ts(at(-40)), ...extra,
    });
  return [
    t("blog-publisher", "Blog publisher", P.BLOG_PUBLISHER, "Open a pull request on the site for each approved long post.", { needsMachine: true }),
    t("crm-sync", "CRM sync", P.CRM_SYNC, "Push new contacts and replies to the CRM.", { needsMcp: true, needsMachine: true }),
    t("event-finder", "Event finder", P.EVENT_FINDER, "Every Monday, finds events near you worth going to and suggests them in Events.", { orgWide: true }),
    t("follow-up-sender", "Follow-up sender", P.FOLLOW_UP_SENDER, "Draft the follow-ups that fall due today.", { available: false, missingTools: ["list_gtm_follow_ups"] }),
    t("prospect-finder", "Prospect finder", P.PROSPECT_FINDER, "Find companies and contacts that fit the campaign's segments.", { needsMcp: true, needsMachine: true }),
    t("reply-watcher", "Reply watcher", P.REPLY_WATCHER, "Record replies to the campaign's sent email.", { available: false, missingTools: ["get_gtm_thread", "record_gtm_reply"], orgWide: true }),
    t("signal-watch", "Signal watch", P.SIGNAL_WATCH, "Every two hours, searches Hacker News for people asking for what you make.", { orgWide: true }),
    t("drafter", "Weekly drafter", P.DRAFTER, "Draft the week's emails for the researched contacts."),
  ];
}

export function gtmSampleWorkflows(nowMs: number): GtmCampaignWorkflow[] {
  const day = (offset: number) => timestampFromDate(new Date(nowMs + offset * 86_400_000));
  return [
    create(GtmCampaignWorkflowSchema, {
      id: "gtm-cwf-prospects", orgId: DEMO_ORG, campaignId: WEEKLY_BOX, workflowId: "wf-sample-prospects", workflowName: "weekly-box-prospect-finder",
      workflowSlug: "weekly-box-prospect-finder", workflowOwnerId: APP_USER.id, purpose: P.PROSPECT_FINDER, createdBy: APP_USER.name, createdAt: day(-12),
      complete: true, enabled: true, activationCount: 1, lastFiredAt: day(-1), lastRunState: GtmWorkflowRunState.SUCCEEDED, lastRunChatId: "sample-run-prospect-finder",
    }),
    create(GtmCampaignWorkflowSchema, {
      id: "gtm-cwf-drafter", orgId: DEMO_ORG, campaignId: WEEKLY_BOX, workflowId: "wf-sample-drafter", workflowName: "weekly-box-monday-drafter",
      workflowSlug: "weekly-box-monday-drafter", workflowOwnerId: GTM_SAMPLE_TEAMMATE, purpose: P.DRAFTER, label: "Mondays", createdBy: "Sam Sample", createdAt: day(-9),
      // A teammate's: the state shows, the run does not (no last_run_chat_id).
      complete: true, enabled: false, activationCount: 1, lastFiredAt: day(-8), lastRunState: GtmWorkflowRunState.FAILED,
    }),
  ];
}

/** What the linked samples say of themselves and when they run; a workflow linked in the page has neither. */
const LINKED_SAMPLE: Record<string, Pick<MessageInitShape<typeof GtmWorkflowSchema>, "description" | "triggers">> = {
  "wf-sample-prospects": {
    description: "Finds cafés and offices that brew filter coffee every day, and records who orders the coffee.",
    triggers: [{ triggerId: "gtm-trg-prospects", kind: GtmWorkflowTriggerKind.SCHEDULE, enabled: true, schedule: { cron: ["0 9 * * 1"], timezone: "UTC" } }],
  },
  // A teammate's private one: listed by its link, so without its description.
  "wf-sample-drafter": { triggers: [{ kind: GtmWorkflowTriggerKind.SCHEDULE, schedule: { cron: ["0 8 * * 1"], timezone: "owner", own: true } }] },
};

/** ListGtmWorkflows: the linked workflows, and the org-wide ones no campaign links. */
export function gtmOrgWorkflows(links: readonly GtmCampaignWorkflow[], campaignName: (id: string) => string, nowMs: number): GtmWorkflow[] {
  const day = (offset: number) => timestampFromDate(new Date(nowMs + offset * 86_400_000));
  const linked = new Map<string, GtmWorkflow>();
  for (const l of links) {
    const w =
      linked.get(l.workflowId) ??
      create(GtmWorkflowSchema, {
        workflowId: l.workflowId, workflowName: l.workflowName, workflowSlug: l.workflowSlug, workflowOwnerId: l.workflowOwnerId, complete: l.complete, enabled: l.enabled,
        activationCount: l.activationCount, lastFiredAt: l.lastFiredAt, lastRunState: l.lastRunState, lastRunChatId: l.lastRunChatId, ...LINKED_SAMPLE[l.workflowId],
      });
    w.campaigns.push(create(GtmWorkflowCampaignSchema, { campaignId: l.campaignId, campaignName: campaignName(l.campaignId), purpose: l.purpose, label: l.label }));
    linked.set(l.workflowId, w);
  }
  const orgWide = [
    create(GtmWorkflowSchema, {
      workflowId: "wf-sample-signals", workflowName: "signal-watch", workflowSlug: "signal-watch", workflowOwnerId: APP_USER.id, complete: true, enabled: true, activationCount: 1,
      description: "Searches Hacker News for people asking for fresh coffee by post, and leaves a digest in your Inbox.",
      triggers: [{ triggerId: "gtm-trg-signals", kind: GtmWorkflowTriggerKind.SCHEDULE, enabled: true, schedule: { cron: ["0 */2 * * *"], timezone: "UTC" } }],
      lastFiredAt: day(0), lastRunState: GtmWorkflowRunState.RUNNING, lastRunChatId: "sample-run-signal-watch",
    }),
    create(GtmWorkflowSchema, {
      workflowId: "wf-sample-events", workflowName: "event-finder", workflowSlug: "event-finder", workflowOwnerId: APP_USER.id, complete: true,
      description: "Finds events near Portland worth going to, and suggests them in Events.",
      triggers: [{ kind: GtmWorkflowTriggerKind.SCHEDULE, schedule: { cron: ["0 13 * * 1"], timezone: "UTC" } }],
    }),
  ];
  return [...linked.values(), ...orgWide].sort((a, b) => a.workflowName.localeCompare(b.workflowName));
}

/** The workflow that drafted a sample item, by item id: the user's, with its run, or a teammate's, without. */
const DRAFTED_BY: Record<string, { workflowId: string; chatId?: string }> = {
  "gtm-item-roastery-post": { workflowId: "wf-sample-drafter" },
  "gtm-item-club-thread": { workflowId: "wf-sample-signals", chatId: "sample-run-signal-watch" },
  "gtm-item-outreach": { workflowId: "wf-sample-prospects", chatId: "sample-run-prospect-finder" },
};

/** What GetItem says drafted an item, from the workflows the page lists. */
export function gtmDraftedBy(itemId: string, workflows: GtmWorkflow[]): GtmItemDraftedBy | undefined {
  const by = DRAFTED_BY[itemId];
  const w = by && workflows.find((x) => x.workflowId === by.workflowId);
  if (!w) return undefined;
  return create(GtmItemDraftedBySchema, { workflowId: w.workflowId, workflowName: w.workflowName, workflowSlug: w.workflowSlug, workflowOwnerId: w.workflowOwnerId, chatId: by.chatId ?? "" });
}
