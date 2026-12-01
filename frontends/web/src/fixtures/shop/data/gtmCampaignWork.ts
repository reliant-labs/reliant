// Copyright (c) 2026 Reliant Labs

/**
 * The sample org's campaign work (made up; the repo is public): the Weekly
 * Box launch's steps with their derived counters, the campaign templates
 * (outreach, blog post), two workflows linked to the launch (one enabled and
 * the shop user's, one paused and a teammate's), and the workflow templates,
 * one of which waits for tools that are not here yet. Every name, number and
 * person is invented.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import { GtmItemFormat } from "@/gen/reliant/v1/gtm_pb";
import {
  GtmCampaignStepKind as K,
  GtmCampaignStepProgressSchema,
  GtmCampaignStepSchema,
  GtmCampaignStepStatus as S,
  GtmCampaignTemplateSchema,
  GtmCampaignTemplateSource,
  GtmCampaignTemplateStepSchema,
  type GtmCampaignStep,
  type GtmCampaignTemplate,
} from "@/gen/reliant/v1/gtm_steps_pb";
import {
  GtmCampaignWorkflowSchema,
  GtmWorkflowPurpose as P,
  GtmWorkflowRunState,
  GtmWorkflowTemplateSchema,
  GtmWorkflowTemplateSource,
  type GtmCampaignWorkflow,
  type GtmWorkflowTemplate,
} from "@/gen/reliant/v1/gtm_workflows_pb";

import { DEMO_ORG } from "../shopStory";
import { APP_USER } from "../user";

/** The campaign the sample steps and workflows belong to (GTM_CAMPAIGN_IDS.weeklyBox). */
const WEEKLY_BOX = "gtm-cmp-weekly-box";

/** A teammate of the shop user's, for a workflow that is not theirs. */
export const GTM_SAMPLE_TEAMMATE = "00000000-0000-4000-8000-0000000be7a5";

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

const BLOG: [string, K, string][] = [
  ["Outline", K.CUSTOM, ""],
  ["Draft", K.DRAFT, ""],
  ["Check claims", K.APPROVE, ""],
  ["Review", K.APPROVE, ""],
  ["Publish on the site", K.PUBLISH, ""],
  ["Share on the forums", K.SEND, ""],
  ["Measure", K.TRACK, ""],
];

const templateSteps = (steps: [string, K, string][]) => steps.map(([title, kind, descriptionMd]) => create(GtmCampaignTemplateStepSchema, { title, kind, descriptionMd }));

export function gtmCampaignTemplates(ts: (d: Date) => Timestamp, at: (day: number) => Date): GtmCampaignTemplate[] {
  return [
    create(GtmCampaignTemplateSchema, {
      id: "gtm-ctpl-blog-post", orgId: DEMO_ORG, key: "blog-post", name: "Blog post", source: GtmCampaignTemplateSource.SEED, revision: 1,
      descriptionMd: "From outline to a published, shared and measured post.", steps: templateSteps(BLOG),
      defaultFormats: [GtmItemFormat[GtmItemFormat.LONG_POST]], createdAt: ts(at(-40)), updatedAt: ts(at(-40)),
    }),
    create(GtmCampaignTemplateSchema, {
      id: "gtm-ctpl-outreach", orgId: DEMO_ORG, key: "outreach", name: "Outreach", source: GtmCampaignTemplateSource.SEED, revision: 1,
      descriptionMd: "Find, research and write to the right people, follow up, and learn from the replies.", steps: templateSteps(OUTREACH),
      defaultFormats: [GtmItemFormat[GtmItemFormat.COLD_OUTREACH], GtmItemFormat[GtmItemFormat.EMAIL]], createdAt: ts(at(-40)), updatedAt: ts(at(-40)),
    }),
  ];
}

/** A template step as a campaign's step, TODO, at `position`. */
export function stepFromTemplate(orgId: string, campaignId: string, id: string, position: number, t: { title: string; descriptionMd: string; kind: K }, now: Timestamp, by: string): GtmCampaignStep {
  return create(GtmCampaignStepSchema, { id, orgId, campaignId, position, title: t.title, descriptionMd: t.descriptionMd, kind: t.kind, status: S.TODO, revision: 1, createdBy: by, updatedBy: by, createdAt: now, updatedAt: now });
}

export function gtmSampleSteps(nowMs: number, person: string): GtmCampaignStep[] {
  const day = (offset: number) => timestampFromDate(new Date(nowMs + offset * 86_400_000));
  const status: S[] = [S.DONE, S.DONE, S.DONE, S.DOING, S.DOING, S.TODO, S.TODO, S.TODO, S.TODO, S.SKIPPED, S.TODO];
  // The derived counters the service computes from contacts and items (sample numbers).
  const progress: Partial<Record<number, [number, number, string]>> = { 1: [18, 18, "companies"], 2: [40, 40, "contacts"], 3: [12, 40, "researched"], 4: [5, 40, "drafted"], 6: [0, 40, "sent"] };
  return OUTREACH.map(([title, kind, descriptionMd], i) => {
    const done = status[i] === S.DONE;
    const p = progress[i];
    return create(GtmCampaignStepSchema, {
      id: `gtm-step-weekly-box-${i + 1}`, orgId: DEMO_ORG, campaignId: WEEKLY_BOX, position: i, title, descriptionMd, kind, status: status[i],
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
    t("follow-up-sender", "Follow-up sender", P.FOLLOW_UP_SENDER, "Draft the follow-ups that fall due today.", { available: false, missingTools: ["list_gtm_follow_ups"] }),
    t("prospect-finder", "Prospect finder", P.PROSPECT_FINDER, "Find companies and contacts that fit the campaign's segments.", { needsMcp: true, needsMachine: true }),
    t("reply-watcher", "Reply watcher", P.REPLY_WATCHER, "Record replies to the campaign's sent email.", { available: false, missingTools: ["get_gtm_thread", "record_gtm_reply"] }),
    t("weekly-drafter", "Weekly drafter", P.DRAFTER, "Draft the week's emails for the researched contacts."),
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
