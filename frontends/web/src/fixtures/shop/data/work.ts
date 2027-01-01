// Copyright (c) 2026 Reliant Labs

/**
 * shop's tasks and goals: the sample the `work` overlay serves
 * (handlers/reliant/work.ts). Alex is reading. Two tasks wait on them, six were
 * proposed by agents, five are being worked on, and the rest are ready, so
 * every part of every Tasks page has something real to show.
 */
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { JsonObject } from "@bufbuild/protobuf";

import {
  WorkActorKind,
  WorkAssigneeKind,
  WorkClaimHolderKind,
  WorkClaimRunState,
  WorkClaimState,
  WorkCommentSchema,
  WorkClaimSchema,
  WorkEventSchema,
  WorkGoalSchema,
  WorkLaneCategory,
  WorkLaneSchema,
  WorkLinkKind,
  WorkLinkSchema,
  WorkLinkStatus,
  WorkPriority,
  WorkSource,
  WorkTagSchema,
  WorkTaskSchema,
  WorkWaitKind,
  WorkWaitSchema,
  type WorkClaim,
  type WorkComment,
  type WorkEvent,
  type WorkGoal,
  type WorkLane,
  type WorkLink,
  type WorkTag,
  type WorkTask,
  type WorkWait,
} from "@/gen/reliant/v1/work_pb";

import { DAY, HOUR, MINUTE } from "../shopStory";
import { APP_USER, PROJECT_IDS, tsAgo } from "../workspace";

const ALEX = APP_USER.id;
const JON = "user-jon";
const PRIYA = "user-priya";

/** The agents' workflows, by reference, with the names the overlay gives them. */
export const WORK_AGENTS = [
  { name: "task-builder", title: "Task builder" },
  { name: "task-planner", title: "Task planner" },
  { name: "pr-review", title: "PR review" },
  { name: "pr-fixer", title: "PR fixer" },
  { name: "log-checker", title: "Log checker" },
] as const;

const person = (userId: string) => ({ kind: WorkActorKind.PERSON, userId });
const agent = (workflowName: string) => ({ kind: WorkActorKind.AGENT, userId: ALEX, workflowName });
const toPerson = (id: string) => ({ kind: WorkAssigneeKind.PERSON, id });
const toAgent = (id: string) => ({ kind: WorkAssigneeKind.AGENT, id });

const LANE_ROWS: [string, string, WorkLaneCategory][] = [
  ["lane-triage", "Triage", WorkLaneCategory.TRIAGE],
  ["lane-ready", "Ready", WorkLaneCategory.READY],
  ["lane-building", "Building", WorkLaneCategory.IN_PROGRESS],
  ["lane-review", "Review", WorkLaneCategory.REVIEW],
  ["lane-shipping", "Shipping", WorkLaneCategory.SHIPPING],
  ["lane-done", "Done", WorkLaneCategory.DONE],
  ["lane-dropped", "Dropped", WorkLaneCategory.DROPPED],
];

const TAG_ROWS: [string, string, string][] = [
  ["tag-area", "area", ""],
  ["tag-checkout", "checkout", "tag-area"],
  ["tag-privacy", "privacy", "tag-area"],
  ["tag-web", "web", "tag-area"],
  ["tag-billing", "billing", "tag-area"],
  ["tag-accounts", "accounts", "tag-area"],
  ["tag-search", "search", "tag-area"],
  ["tag-mobile", "mobile", "tag-area"],
  ["tag-customer", "customer-reported", ""],
];

interface GoalRow {
  id: string;
  title: string;
  parent?: string;
  owner: string;
  due?: number;
  closed?: boolean;
  /** How many finished tasks it already has (generated). */
  done?: number;
}

/** Days from now a goal is due; the date is read off the pack clock. */
const GOAL_ROWS: GoalRow[] = [
  { id: "goal-trust", title: "Shoppers can trust us with their data", owner: ALEX, due: 90 },
  { id: "goal-delete", title: "Deleting an account removes everything", parent: "goal-trust", owner: ALEX, due: 29 },
  { id: "goal-logs", title: "Nothing personal is left in logs and exports", parent: "goal-delete", owner: PRIYA, due: 22, done: 3 },
  { id: "goal-files", title: "Uploaded files and saved cards are removed too", parent: "goal-delete", owner: JON, due: 29, done: 4 },
  { id: "goal-signin", title: "Only the right people can reach an account", parent: "goal-trust", owner: JON, due: 15, done: 5 },
  { id: "goal-secrets", title: "A card number never appears in a log", parent: "goal-trust", owner: PRIYA, due: -19, done: 7, closed: true },
  { id: "goal-pay", title: "Stores can pay for shop without asking us", owner: ALEX, due: 57 },
  { id: "goal-seats", title: "A store pays for its staff's seats", parent: "goal-pay", owner: ALEX },
  { id: "goal-tax", title: "Invoices and tax are right in the EU", parent: "goal-pay", owner: PRIYA, due: -13, done: 4 },
  { id: "goal-stock", title: "The shop tells the truth about stock", owner: JON, done: 2 },
  { id: "goal-plan", title: "We plan our own work in Reliant", owner: JON, due: 30, done: 1 },
  { id: "goal-region", title: "Shoppers can choose where their data is stored", owner: ALEX },
];

interface TaskRow {
  n: number;
  title: string;
  lane: string;
  priority?: WorkPriority;
  tags?: string[];
  assignee?: { kind: WorkAssigneeKind; id: string };
  by?: { kind: WorkActorKind; userId: string; workflowName?: string };
  goal?: string;
  description?: string;
  doneWhen?: string;
  projects?: string[];
  privateProject?: boolean;
  age?: number;
}

const { URGENT, HIGH, MEDIUM, LOW, NONE } = WorkPriority;

const TASK_ROWS: TaskRow[] = [
  {
    n: 214, title: "The activity log keeps a shopper's email address after their account is deleted", lane: "lane-review", priority: HIGH, tags: ["tag-privacy", "tag-customer"], assignee: toAgent("task-builder"), by: agent("log-checker"), goal: "goal-logs",
    description: "When someone deletes their account, the activity log still shows their email address beside every change they made. The log should keep what happened and when, without saying who.",
    doneWhen: "- No row in the activity log holds the name or email address of a deleted account.\n- The log says \"Deleted account\" where the name was.\n- Rows written before this change are cleaned once, and the job says how many it changed.",
    projects: [PROJECT_IDS.shop, PROJECT_IDS.docs],
  },
  { n: 187, title: "A signed-out phone can stay signed in after its password is changed", lane: "lane-building", priority: URGENT, tags: ["tag-accounts"], assignee: toAgent("task-builder"), by: person(JON), goal: "goal-signin", projects: [PROJECT_IDS.shop],
    description: "Changing a password only stops new sign-ins. A phone that is already signed in keeps working until the app restarts.",
    doneWhen: "A session made before a password change stops working within one minute." },
  { n: 231, title: "Let a store pay for its staff's seats", lane: "lane-ready", priority: HIGH, tags: ["tag-billing"], assignee: toPerson(ALEX), by: person(ALEX), goal: "goal-seats", projects: [] },
  { n: 210, title: "The account deletion job runs for every store, not only the first one", lane: "lane-ready", priority: HIGH, tags: ["tag-privacy"], assignee: toAgent("task-builder"), by: person(PRIYA), goal: "goal-files" },
  { n: 244, title: "Address and Payment tabs on the account page do nothing when tapped", lane: "lane-ready", priority: HIGH, tags: ["tag-web"], assignee: toAgent("task-builder"), by: person(JON) },
  { n: 236, title: "Deleting a review leaves its uploaded photos in storage", lane: "lane-ready", priority: HIGH, tags: ["tag-privacy"], by: person(PRIYA), goal: "goal-files" },
  { n: 228, title: "A saved card accepts a second owner after an account merge", lane: "lane-ready", priority: HIGH, tags: ["tag-accounts"], assignee: toAgent("task-builder"), by: person(JON), goal: "goal-signin" },
  { n: 225, title: "Invoices show the old store address after it is changed", lane: "lane-ready", priority: MEDIUM, tags: ["tag-billing"], assignee: toPerson(PRIYA), by: person(PRIYA), goal: "goal-tax" },
  { n: 212, title: "The sales report counts a refunded order as income", lane: "lane-ready", priority: MEDIUM, tags: ["tag-billing"], by: person(JON), goal: "goal-tax" },
  { n: 221, title: "Show which orders use a product before someone removes it", lane: "lane-ready", priority: MEDIUM, tags: ["tag-web"], by: person(ALEX), goal: "goal-stock" },
  { n: 219, title: "A scheduled sale changes time zone when its owner travels", lane: "lane-ready", priority: MEDIUM, tags: ["tag-web"], assignee: toAgent("task-builder"), by: person(ALEX) },
  { n: 172, title: "Exports older than 29 days are deleted", lane: "lane-ready", priority: MEDIUM, tags: ["tag-privacy"], by: person(PRIYA), goal: "goal-logs" },
  { n: 177, title: "Error reports keep a deleted shopper's name", lane: "lane-ready", priority: LOW, tags: ["tag-privacy"], by: agent("log-checker"), goal: "goal-logs" },
  { n: 239, title: "Stock banner shows the wrong warehouse's count (London's 494 while editing Leeds)", lane: "lane-building", priority: HIGH, tags: ["tag-web"], assignee: toAgent("task-builder"), by: person(ALEX), goal: "goal-stock" },
  { n: 241, title: "Find an order by the text of a delivery note", lane: "lane-building", priority: MEDIUM, tags: ["tag-search"], assignee: toAgent("task-builder"), by: person(JON) },
  { n: 233, title: "Bring our open GitHub issues in as tasks", lane: "lane-building", priority: MEDIUM, tags: ["tag-web"], assignee: toPerson(JON), by: person(JON), goal: "goal-plan" },
  { n: 229, title: "Staff see their own sales on the reports page", lane: "lane-building", priority: LOW, tags: ["tag-billing"], assignee: toPerson(PRIYA), by: person(PRIYA), goal: "goal-seats" },
  { n: 226, title: "A preview link shows a blank page until the store wakes", lane: "lane-review", priority: MEDIUM, tags: ["tag-web"], assignee: toAgent("task-builder"), by: person(ALEX) },
  { n: 218, title: "Warn before a release that drops a column still in use", lane: "lane-review", priority: MEDIUM, tags: ["tag-web"], assignee: toPerson(PRIYA), by: person(PRIYA), privateProject: true },
  { n: 262, title: "Order history on the account page stops at 50 orders", lane: "lane-triage", tags: ["tag-web"], by: agent("log-checker"), priority: NONE,
    description: "A shopper with more than 50 orders cannot reach the older ones.", doneWhen: "Every past order can be opened from the account page." },
  { n: 261, title: "Try the payment provider a second time before a checkout fails", lane: "lane-triage", tags: ["tag-checkout"], by: agent("task-planner"), priority: NONE },
  { n: 260, title: "A removed delivery partner still shows as connected", lane: "lane-triage", tags: ["tag-web"], by: agent("log-checker"), priority: NONE },
  { n: 259, title: "On a phone, the cart drawer covers the pay button when the keyboard opens", lane: "lane-triage", tags: ["tag-mobile"], by: agent("task-planner"), priority: NONE },
  { n: 258, title: "The domains page has two Save buttons", lane: "lane-triage", tags: ["tag-web"], by: agent("task-planner"), priority: NONE },
  { n: 257, title: "A discount code that fails to apply gives no reason", lane: "lane-triage", tags: ["tag-checkout"], by: agent("log-checker"), priority: NONE },
  { n: 201, title: "Delete an account from the account page", lane: "lane-done", priority: HIGH, goal: "goal-delete", by: person(ALEX) },
  { n: 202, title: "Email a receipt when an account is deleted", lane: "lane-done", priority: MEDIUM, goal: "goal-delete", by: person(ALEX) },
  { n: 199, title: "Keep the checkout open in two tabs", lane: "lane-dropped", priority: LOW, by: person(JON) },
];

const FILLER_TITLES = [
  "Sort the order list by delivery date", "A long product name runs off the invoice", "Remember the last used delivery address", "Export customers as a spreadsheet",
  "The search box loses focus after a filter changes", "Show the tax rate beside each line of an order", "A gift card balance rounds the wrong way", "Reorder photos on a product",
  "Warn before leaving a half-written product", "A coupon applies twice when the page is reloaded", "The store's opening hours ignore bank holidays", "Print packing slips four to a page",
  "A returned item does not go back into stock", "Let staff add a note to a customer", "The dashboard forgets the chosen date range", "An emailed link opens the wrong store",
  "Bulk edit prices", "Show delivery cost before the address is typed", "A deleted category leaves products hidden", "Keep the cart when signing in",
  "Order numbers skip after a failed payment", "A refund cannot be partial", "Images over 10 MB fail without saying why", "The weekly summary email is sent twice",
  "Add a second contact for a supplier", "A product with no price can be bought", "The keyboard cannot reach the size picker", "Say which field is wrong on the address form",
];

export interface WorkWorld {
  lanes: WorkLane[];
  tags: WorkTag[];
  goals: WorkGoal[];
  tasks: WorkTask[];
  waits: WorkWait[];
  claims: WorkClaim[];
  links: WorkLink[];
  comments: WorkComment[];
  events: WorkEvent[];
  nextNumber: number;
}

const isoDay = (ago: number) => {
  const seconds = tsAgo(ago).seconds;
  return new Date(Number(seconds) * 1000).toISOString().slice(0, 10);
};

export function workWorld(): WorkWorld {
  const lanes = LANE_ROWS.map(([id, name, category], position) => create(WorkLaneSchema, { id, name, category, position }));
  const categoryOf = new Map(lanes.map((lane) => [lane.id, lane.category]));
  const tags = TAG_ROWS.map(([id, name, parentTagId]) => create(WorkTagSchema, { id, name, parentTagId }));

  const goals = GOAL_ROWS.map((g, i) =>
    create(WorkGoalSchema, {
      id: g.id, title: g.title, ownerUserId: g.owner, parentGoalId: g.parent ?? "",
      dueOn: g.due === undefined ? "" : isoDay(-g.due * DAY),
      closedAt: g.closed ? tsAgo(20 * DAY) : undefined,
      version: 1, createdBy: person(ALEX), createdAt: tsAgo((60 - i) * DAY), updatedAt: tsAgo(DAY),
    }),
  );
  const finished = GOAL_ROWS.flatMap((g) => Array.from({ length: g.done ?? 0 }, (_, i) => ({ goal: g.id, title: `${FILLER_TITLES[i % FILLER_TITLES.length]} (shipped)` })));

  const rows: TaskRow[] = [
    ...TASK_ROWS,
    ...FILLER_TITLES.map((title, i): TaskRow => ({ n: 130 + i, title, lane: "lane-ready", priority: i % 3 === 0 ? MEDIUM : LOW, by: person(i % 2 ? JON : PRIYA), age: (30 + i) * DAY })),
    ...finished.map((f, i): TaskRow => ({ n: 60 + i, title: f.title, lane: "lane-done", priority: MEDIUM, goal: f.goal, by: person(ALEX), age: (50 + i) * DAY })),
  ];
  const tasks = rows.map((r, i) =>
    create(WorkTaskSchema, {
      id: `task-${r.n}`, number: BigInt(r.n), title: r.title, description: r.description ?? "", doneWhen: r.doneWhen ?? "",
      laneId: r.lane, category: categoryOf.get(r.lane)!, position: i + 1, priority: r.priority ?? NONE, goalId: r.goal ?? "",
      assignee: r.assignee, tagIds: r.tags ?? [],
      // The shop's work names the shop unless a row says otherwise.
      projects: [...(r.projects ?? (r.privateProject ? [] : [PROJECT_IDS.shop])).map((projectId) => ({ projectId })), ...(r.privateProject ? [{ private: true }] : [])],
      source: WorkSource.RELIANT, createdBy: r.by ?? person(ALEX), version: 1,
      createdAt: tsAgo(r.age ?? 6 * DAY), updatedAt: tsAgo(HOUR),
    }),
  );

  const wait = (init: MessageInitShape<typeof WorkWaitSchema>) => create(WorkWaitSchema, init);
  const waits = [
    wait({ id: "wait-231", taskId: "task-231", kind: WorkWaitKind.PERSON, onUserId: ALEX, note: "Who pays for the rest of the month when a staff member leaves: the store, or us?", createdBy: agent("task-planner"), createdAt: tsAgo(2 * DAY) }),
    wait({
      id: "wait-187", taskId: "task-187", kind: WorkWaitKind.ATTEMPTS, role: "build", onUserId: "", failureCount: 3,
      failureReasons: ["The test phone signed back in with its saved session.", "The sign-in test ran out of time after 10 minutes.", "Two existing sign-in tests broke."],
      createdBy: { kind: WorkActorKind.SYSTEM }, createdAt: tsAgo(4 * HOUR),
    }),
    wait({ id: "wait-218", taskId: "task-218", kind: WorkWaitKind.PERSON, onUserId: PRIYA, note: "Is the old column safe to drop?", createdBy: agent("pr-review"), createdAt: tsAgo(DAY) }),
    wait({ id: "wait-214", taskId: "task-214", kind: WorkWaitKind.TASK, onTask: { id: "task-210" }, createdBy: person(PRIYA), createdAt: tsAgo(10 * MINUTE) }),
    wait({ id: "wait-229", taskId: "task-229", kind: WorkWaitKind.TASK, onTask: { id: "task-212" }, createdBy: person(PRIYA), createdAt: tsAgo(3 * DAY) }),
  ];

  const claim = (id: string, taskId: string, role: string, ago: number, holder: MessageInitShape<typeof WorkClaimSchema>) =>
    create(WorkClaimSchema, { id, taskId, role, state: WorkClaimState.ACTIVE, createdAt: tsAgo(ago), fence: 1n, ...holder });
  const run = (workflowName: string, chatId = "shop-chat-cart-totals") => ({ holderKind: WorkClaimHolderKind.RUN, userId: ALEX, workflowName, runId: `root-of-${chatId}`, chatId, leaseUntil: tsAgo(-15 * MINUTE) });
  const claims = [
    claim("claim-233", "task-233", "build", 2 * DAY, { holderKind: WorkClaimHolderKind.PERSON, userId: JON }),
    claim("claim-239", "task-239", "build", 34 * MINUTE, { ...run("task-builder"), runState: WorkClaimRunState.STOPPED }),
    claim("claim-214", "task-214", "fix", 12 * MINUTE, { ...run("pr-fixer"), runState: WorkClaimRunState.WORKING }),
    claim("claim-241", "task-241", "build", 8 * MINUTE, { ...run("task-builder"), runState: WorkClaimRunState.CHAT_WAITING_FOR_INPUT }),
    claim("claim-226", "task-226", "review", 4 * MINUTE, { ...run("pr-review"), runId: "", chatId: "", private: true }),
  ];

  const link = (id: string, taskId: string, kind: WorkLinkKind, ref: string, title: string, extra: { url?: string; status?: WorkLinkStatus } = {}) =>
    create(WorkLinkSchema, { id, taskId, kind, ref, title, createdBy: agent("task-builder"), createdAt: tsAgo(5 * HOUR), ...extra });
  const pr = (id: string, repo: string, number: number, title: string, status: WorkLinkStatus) =>
    link(id, "task-214", WorkLinkKind.PULL_REQUEST, `acme/${repo}#${number}`, title, { url: `https://github.com/acme/${repo}/pull/${number}`, status });
  const links = [
    pr("link-1", "shop", 571, "Show \"Deleted account\" in the activity log", WorkLinkStatus.MERGED),
    pr("link-2", "shop", 594, "Clean old activity rows once", WorkLinkStatus.OPEN),
    pr("link-3", "shop-docs", 231, "Say what deleting an account removes", WorkLinkStatus.DRAFT),
    link("link-4", "task-214", WorkLinkKind.CHAT, "shop-chat-cart-totals", "Find every place the log stores an email address"),
    // A private link says only its kind: the server sends nothing else of it.
    create(WorkLinkSchema, { id: "link-5", taskId: "task-214", kind: WorkLinkKind.CHAT, private: true }),
    link("link-6", "task-187", WorkLinkKind.PULL_REQUEST, "acme/shop#288", "Drop saved sessions on a password change", { url: "https://github.com/acme/shop/pull/288", status: WorkLinkStatus.CLOSED }),
    create(WorkLinkSchema, { id: "link-7", taskId: "task-187", kind: WorkLinkKind.CHAT, private: true }),
  ];

  const comment = (id: string, taskId: string, author: MessageInitShape<typeof WorkCommentSchema>["author"], ago: number, body: string) =>
    create(WorkCommentSchema, { id, taskId, author, body, createdAt: tsAgo(ago) });
  const comments = [
    comment("comment-1", "task-214", agent("pr-review"), 40 * MINUTE, "The clean-up job skips stores that have no products, so their rows keep the email address. Asked for changes on **#594**."),
    comment("comment-2", "task-214", person(PRIYA), 8 * MINUTE, "A customer asked about this on Monday. I told them it would be fixed in January, so please keep it ahead of the other log work."),
  ];

  const event = (id: string, taskId: string, type: string, actor: MessageInitShape<typeof WorkEventSchema>["actor"], ago: number, data: JsonObject = {}) =>
    create(WorkEventSchema, { id, taskId, type, actor, occurredAt: tsAgo(ago), data });
  const events = [
    event("event-1", "task-214", "task.created", agent("log-checker"), 3 * DAY, { via_chat: true, lane_id: "lane-triage", lane_name: "Triage", category: "triage" }),
    event("event-2", "task-214", "task.lane_changed", person(ALEX), 3 * DAY - HOUR, { from_lane_id: "lane-triage", to_lane_id: "lane-ready", from_lane_name: "Triage", to_lane_name: "Ready", from_category: "triage", to_category: "ready" }),
    event("event-3", "task-214", "task.updated", person(ALEX), 3 * DAY - 2 * HOUR, { fields: ["priority"], priority: "high" }),
    event("event-4", "task-214", "task.assigned", person(ALEX), 3 * DAY - 2 * HOUR, { assignee_kind: "agent", assignee_id: "task-builder" }),
    event("event-5", "task-214", "task.updated", person(PRIYA), 2 * DAY, { fields: ["done_when", "tag_ids"] }),
    event("event-6", "task-214", "task.claimed", agent("task-builder"), DAY, { role: "build", holder_kind: "run" }),
    event("event-7", "task-214", "task.lane_changed", agent("task-builder"), DAY - HOUR, { from_lane_id: "lane-ready", to_lane_id: "lane-building", from_lane_name: "Ready", to_lane_name: "Building", from_category: "ready", to_category: "in_progress" }),
    event("event-8", "task-214", "task.linked", agent("task-builder"), 5 * HOUR, { kind: "pull_request", ref: "acme/shop#571" }),
    event("event-9", "task-214", "task.claim_finished", agent("task-builder"), 3 * HOUR, { role: "build", outcome: "done", holder_kind: "run" }),
    event("event-10", "task-214", "task.linked", agent("task-builder"), 2 * HOUR, { kind: "pull_request", ref: "acme/shop#594" }),
    event("event-11", "task-214", "task.lane_changed", agent("task-builder"), 2 * HOUR - MINUTE, { from_lane_id: "lane-building", to_lane_id: "lane-review", from_lane_name: "Building", to_lane_name: "Review", from_category: "in_progress", to_category: "review" }),
    event("event-12", "task-214", "task.commented", agent("pr-review"), 40 * MINUTE),
    event("event-13", "task-214", "task.claimed", agent("pr-fixer"), 12 * MINUTE, { role: "fix", holder_kind: "run" }),
    event("event-14", "task-214", "task.waiting_changed", person(PRIYA), 10 * MINUTE, { change: "added", kind: "task", on_task_number: 210 }),
    event("event-15", "task-214", "task.commented", person(PRIYA), 8 * MINUTE),
  ];

  return { lanes, tags, goals, tasks, waits, claims, links, comments, events, nextNumber: 263 };
}
