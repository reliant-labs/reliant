// Copyright (c) 2026 Reliant Labs

/**
 * WorkService over shop's tasks (../../data/work.ts), writes kept in memory.
 * It keeps the proto's rules a page depends on: claim order (priority,
 * position, number), paging with total_count, expected_version (ABORTED when a
 * task moved on), what MINE and OTHERS mean, and a history entry with every
 * change.
 */
import { clone, create, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import {
  WorkActorKind,
  WorkAssigneeKind,
  WorkClaimHolderKind,
  WorkClaimRunState,
  WorkClaimOutcome,
  WorkClaimSchema,
  WorkClaimState,
  WorkCommentSchema,
  WorkEventSchema,
  WorkGoalSchema,
  WorkLaneCategory,
  WorkLaneSchema,
  WorkLinkKind,
  WorkLinkSchema,
  WorkPriority,
  WorkService,
  WorkSource,
  WorkTaskRefSchema,
  WorkTagSchema,
  WorkTaskSchema,
  WorkWaitKind,
  WorkWaitSchema,
  WorkWaitScope,
  type WorkAssignee,
  type WorkGoal,
  type WorkTask,
  type WorkWait,
} from "@/gen/reliant/v1/work_pb";

import { workWorld, type WorkWorld } from "../../data/work";
import { DEMO_ORG } from "../../shopStory";
import { APP_USER, tsAgo } from "../../workspace";
import { serve } from "../serve";
import { workAccess } from "./workAccess";

/** The writes the overlay answers on a read-only transport: every rpc not declared NO_SIDE_EFFECTS. */
export const WORK_ANSWERS = WorkService.methods
  .filter((method) => !method.name.startsWith("Get") && !method.name.startsWith("List"))
  .map((method) => `${WorkService.typeName}/${method.name}`);

const me = { kind: WorkActorKind.PERSON, userId: APP_USER.id };

const CATEGORY_NAMES: Partial<Record<WorkLaneCategory, string>> = {
  [WorkLaneCategory.TRIAGE]: "triage",
  [WorkLaneCategory.READY]: "ready",
  [WorkLaneCategory.IN_PROGRESS]: "in_progress",
  [WorkLaneCategory.REVIEW]: "review",
  [WorkLaneCategory.SHIPPING]: "shipping",
  [WorkLaneCategory.DONE]: "done",
  [WorkLaneCategory.DROPPED]: "dropped",
};
const PRIORITY_NAMES = ["none", "urgent", "high", "medium", "low", "none"];
const LINK_KIND_NAMES = ["", "chat", "run", "pull_request", "release", "error_issue", "github_issue", "linear_issue", "task", "url"];
const WAIT_KIND_NAMES = ["", "task", "person", "condition", "attempts"];

const notFound = (what: string) => new ConnectError(`no such ${what}`, Code.NotFound);
const stale = () => new ConnectError("it changed since it was read", Code.Aborted);
const refused = (message: string) => new ConnectError(message, Code.FailedPrecondition);
const invalid = (message: string) => new ConnectError(message, Code.InvalidArgument);

function paginate<T>(rows: T[], pageSize: number, token: string) {
  const size = Math.min(pageSize || 50, 200);
  const from = token ? Number(token) : 0;
  const next = from + size;
  return { rows: rows.slice(from, next), nextPageToken: next < rows.length ? String(next) : "", totalCount: rows.length };
}

export function workHandlers(world: WorkWorld = workWorld()): MockHandlers {
  let serial = 1000;
  const newId = (kind: string) => `${kind}-${++serial}`;

  const task = (id: string) => {
    const found = world.tasks.find((t) => t.id === id);
    if (!found) throw notFound("task");
    return found;
  };
  const lane = (id: string) => {
    const found = world.lanes.find((l) => l.id === id);
    if (!found) throw notFound("lane");
    return found;
  };
  const tag = (id: string) => {
    const found = world.tags.find((t) => t.id === id);
    if (!found) throw notFound("tag");
    return found;
  };
  const namedOnce = (rows: { id: string; name: string }[], name: string, taken: string, self = "") => {
    if (!name.trim()) throw invalid("name: required");
    if (rows.some((row) => row.id !== self && row.name.toLowerCase() === name.trim().toLowerCase())) throw new ConnectError(taken, Code.AlreadyExists);
  };
  const LANE_TAKEN = "a lane with that name exists";
  const TAG_TAKEN = "a tag with that name is already there";
  const CATEGORY_WORDS: Partial<Record<WorkLaneCategory, string>> = {
    [WorkLaneCategory.TRIAGE]: "triage",
    [WorkLaneCategory.READY]: "ready",
    [WorkLaneCategory.DONE]: "done",
    [WorkLaneCategory.DROPPED]: "dropped",
  };
  const MAX_TAG_DEPTH = 5;
  /** Where a tag may sit: not under itself, and no deeper than the server allows. */
  const mayNest = (tagId: string, parentId: string) => {
    if (!parentId) return;
    tag(parentId);
    if (tagId && tagsUnder(tagId).has(parentId)) throw refused("a tag cannot sit under itself or its own descendant");
    const depth = (id: string): number => (id ? 1 + depth(tag(id).parentTagId) : 0);
    const height = (id: string): number => 1 + Math.max(0, ...world.tags.filter((t) => t.parentTagId === id).map((t) => height(t.id)));
    if (depth(parentId) + (tagId ? height(tagId) : 1) > MAX_TAG_DEPTH) throw refused(`tags nest at most ${MAX_TAG_DEPTH} deep`);
  };
  const REQUIRED = [WorkLaneCategory.TRIAGE, WorkLaneCategory.READY, WorkLaneCategory.DONE, WorkLaneCategory.DROPPED];
  const keepsRequired = (leaving: { id: string; category: WorkLaneCategory }) => {
    if (REQUIRED.includes(leaving.category) && !world.lanes.some((l) => l.id !== leaving.id && l.category === leaving.category)) {
      throw refused(`this is the only ${CATEGORY_WORDS[leaving.category]} lane, and every board needs one`);
    }
  };
  const goal = (id: string) => {
    const found = world.goals.find((g) => g.id === id);
    if (!found) throw notFound("goal");
    return found;
  };

  const event = (target: { taskId?: string; goalId?: string }, type: string, data: JsonObject = {}) =>
    world.events.push(create(WorkEventSchema, { id: newId("event"), ...target, type, actor: me, occurredAt: tsAgo(0), data }));

  const touch = (t: WorkTask) => {
    t.version += 1;
    t.updatedAt = tsAgo(0);
  };

  const refOf = (t: WorkTask) =>
    create(WorkTaskRefSchema, { id: t.id, number: t.number, title: t.title, priority: t.priority, laneId: t.laneId, category: t.category, goalId: t.goalId, assignee: t.assignee });

  // A task's own open_waits don't repeat the task; ListWorkWaits names it.
  const waitOut = (w: WorkWait) => {
    const out = clone(WorkWaitSchema, w);
    out.task = undefined;
    if (w.onTask) out.onTask = refOf(task(w.onTask.id));
    return out;
  };
  const openWaits = (taskId: string) => world.waits.filter((w) => w.taskId === taskId && !w.clearedAt);
  const activeClaims = (taskId: string) => world.claims.filter((c) => c.taskId === taskId && c.state === WorkClaimState.ACTIVE);
  const listedWait = (w: WorkWait) => {
    const out = waitOut(w);
    out.task = refOf(task(w.taskId));
    return out;
  };
  const finished = (category: WorkLaneCategory) => category === WorkLaneCategory.DONE || category === WorkLaneCategory.DROPPED;
  const claimOut = (c: WorkWorld["claims"][number]) => {
    const out = clone(WorkClaimSchema, c);
    out.task = refOf(task(c.taskId));
    return out;
  };
  const taskOut = (t: WorkTask) => {
    const out = clone(WorkTaskSchema, t);
    out.openWaits = openWaits(t.id).map(waitOut);
    out.activeClaims = activeClaims(t.id).map(claimOut);
    return out;
  };

  const claimOrder = (a: WorkTask, b: WorkTask) =>
    (a.priority || WorkPriority.NONE) - (b.priority || WorkPriority.NONE) || a.position - b.position || Number(a.number - b.number);

  /** A wait that asks the reader: on a person or on failed attempts, naming them or anyone. */
  const asksMe = (w: WorkWait) =>
    (w.kind === WorkWaitKind.PERSON || w.kind === WorkWaitKind.ATTEMPTS) && (!w.onUserId || w.onUserId === APP_USER.id);

  const descendants = (ids: { id: string; parent: string }[], root: string) => {
    const out = new Set([root]);
    for (let grew = true; grew; ) {
      grew = false;
      for (const row of ids) {
        if (!out.has(row.id) && out.has(row.parent)) {
          out.add(row.id);
          grew = true;
        }
      }
    }
    return out;
  };
  const goalsUnder = (id: string) => descendants(world.goals.map((g) => ({ id: g.id, parent: g.parentGoalId })), id);
  const tagsUnder = (id: string) => descendants(world.tags.map((t) => ({ id: t.id, parent: t.parentTagId })), id);

  const goalOut = (g: WorkGoal) => {
    const under = goalsUnder(g.id);
    const counted = world.tasks.filter((t) => under.has(t.goalId) && t.category !== WorkLaneCategory.DROPPED);
    const out = clone(WorkGoalSchema, g);
    out.tasksDone = counted.filter((t) => t.category === WorkLaneCategory.DONE).length;
    out.tasksTotal = counted.length;
    return out;
  };

  const assigneeData = (assignee: WorkAssignee | undefined): JsonObject => ({
    assignee_kind: assignee?.kind === WorkAssigneeKind.PERSON ? "person" : assignee?.kind === WorkAssigneeKind.AGENT ? "agent" : "",
    assignee_id: assignee?.id ?? "",
  });

  const laneChange = (t: WorkTask, laneId: string) => {
    const from = lane(t.laneId);
    const to = lane(laneId);
    if (from.id === to.id) return;
    t.laneId = to.id;
    t.category = to.category;
    event({ taskId: t.id }, "task.lane_changed", {
      from_lane_id: from.id, to_lane_id: to.id, from_lane_name: from.name, to_lane_name: to.name,
      from_category: CATEGORY_NAMES[from.category] ?? "", to_category: CATEGORY_NAMES[to.category] ?? "",
    });
  };

  /** As the server has it: an unknown wait is not found, a cleared one refused. */
  const openWait = (waitId: string) => {
    const wait = world.waits.find((w) => w.id === waitId);
    if (!wait) throw notFound("wait");
    if (wait.clearedAt) throw refused("the wait is already cleared");
    return wait;
  };
  const clearWait = (waitId: string, change: "cleared" | "answered" | "taken_over") => {
    const wait = openWait(waitId);
    wait.clearedAt = tsAgo(0);
    wait.clearedBy = create(WorkWaitSchema, { createdBy: me }).createdBy;
    const t = task(wait.taskId);
    touch(t);
    event({ taskId: t.id }, "task.waiting_changed", { change, kind: WAIT_KIND_NAMES[wait.kind] ?? "", ...(wait.role ? { role: wait.role } : {}) });
    return wait;
  };

  const newClaim = (t: WorkTask, role: string) => {
    if (activeClaims(t.id).some((c) => c.role === role)) throw refused(`someone already holds the ${role} role on this task`);
    const claim = create(WorkClaimSchema, {
      id: newId("claim"), taskId: t.id, role, holderKind: WorkClaimHolderKind.PERSON, userId: APP_USER.id,
      state: WorkClaimState.ACTIVE, fence: 1n, createdAt: tsAgo(0),
    });
    world.claims.push(claim);
    event({ taskId: t.id }, "task.claimed", { role, holder_kind: "person" });
    return claim;
  };

  const addComment = (target: { taskId?: string; goalId?: string }, body: string) => {
    if (!body.trim()) throw invalid("a comment needs some text");
    const comment = create(WorkCommentSchema, { id: newId("comment"), ...target, author: me, body, createdAt: tsAgo(0) });
    world.comments.push(comment);
    event(target, target.taskId ? "task.commented" : "goal.commented");
    return comment;
  };

  const commentsOf = (target: { taskId?: string; goalId?: string }) =>
    world.comments.filter((c) => (target.taskId ? c.taskId === target.taskId : c.goalId === target.goalId));

  return serve(WorkService, {
    getWorkAccess: workAccess(true),

    listWorkLanes: () => ({ lanes: [...world.lanes].sort((a, b) => a.position - b.position) }),
    listWorkTags: () => ({ tags: world.tags }),

    createWorkLane: (req) => {
      namedOnce(world.lanes, req.name, LANE_TAKEN);
      const l = create(WorkLaneSchema, { id: newId("lane"), name: req.name.trim(), category: req.category, position: Math.max(...world.lanes.map((x) => x.position)) + 1 });
      world.lanes.push(l);
      return { lane: l };
    },
    updateWorkLane: (req) => {
      const l = lane(req.laneId);
      if (req.name !== undefined && req.name !== l.name) {
        namedOnce(world.lanes, req.name, LANE_TAKEN, l.id);
        l.name = req.name.trim();
      }
      if (req.category !== undefined && req.category !== l.category) {
        keepsRequired(l);
        l.category = req.category;
        for (const t of world.tasks) if (t.laneId === l.id) t.category = l.category;
      }
      return { lane: l };
    },
    reorderWorkLanes: (req) => {
      if (req.laneIds.length !== world.lanes.length || new Set(req.laneIds).size !== req.laneIds.length) throw invalid("lane_ids: every lane of the board, once");
      req.laneIds.forEach((id, i) => (lane(id).position = i));
      return { lanes: [...world.lanes].sort((a, b) => a.position - b.position) };
    },
    deleteWorkLane: (req) => {
      const gone = lane(req.laneId);
      keepsRequired(gone);
      const held = world.tasks.filter((t) => t.laneId === gone.id);
      if (held.length && !req.moveToLaneId) throw refused("the lane holds tasks; name a lane to move them to");
      for (const t of held) {
        laneChange(t, req.moveToLaneId);
        touch(t);
        if (finished(t.category)) {
          for (const wait of world.waits.filter((w) => !w.clearedAt && w.onTask?.id === t.id)) wait.clearedAt = tsAgo(0);
        }
      }
      world.lanes.splice(world.lanes.indexOf(gone), 1);
      return {};
    },

    createWorkTag: (req) => {
      mayNest("", req.parentTagId);
      namedOnce(world.tags.filter((t) => t.parentTagId === req.parentTagId), req.name, TAG_TAKEN);
      const t = create(WorkTagSchema, { id: newId("tag"), name: req.name.trim(), parentTagId: req.parentTagId, color: req.color });
      world.tags.push(t);
      return { tag: t };
    },
    updateWorkTag: (req) => {
      const t = tag(req.tagId);
      const parentId = req.parentTagId ?? t.parentTagId;
      if (req.parentTagId !== undefined) mayNest(t.id, parentId);
      namedOnce(world.tags.filter((other) => other.parentTagId === parentId), req.name ?? t.name, TAG_TAKEN, t.id);
      if (req.name !== undefined) t.name = req.name.trim();
      if (req.parentTagId !== undefined) t.parentTagId = req.parentTagId;
      if (req.color !== undefined) t.color = req.color;
      return { tag: t };
    },
    deleteWorkTag: (req) => {
      const gone = tag(req.tagId);
      if (world.tags.some((t) => t.parentTagId === gone.id)) throw refused("the tag has tags under it; move or delete those first");
      world.tags.splice(world.tags.indexOf(gone), 1);
      for (const held of [...world.tasks, ...world.goals]) held.tagIds = held.tagIds.filter((id) => id !== gone.id);
      return {};
    },

    listWorkGoals: (req) => {
      const tags = req.tagId ? tagsUnder(req.tagId) : null;
      const rows = world.goals.filter((g) => (req.includeClosed || !g.closedAt) && (!tags || g.tagIds.some((id) => tags.has(id))));
      const page = paginate(rows, req.pageSize, req.pageToken);
      return { goals: page.rows.map(goalOut), nextPageToken: page.nextPageToken, totalCount: page.totalCount };
    },
    getWorkGoal: (req) => {
      const g = goal(req.goalId);
      const comments = commentsOf({ goalId: g.id });
      return { goal: goalOut(g), links: world.links.filter((l) => l.goalId === g.id), comments, commentCount: comments.length };
    },
    createWorkGoal: (req) => {
      if (!req.title.trim()) throw invalid("a goal needs a title");
      const g = create(WorkGoalSchema, {
        id: newId("goal"), title: req.title.trim(), description: req.description, doneWhen: req.doneWhen, ownerUserId: req.ownerUserId,
        dueOn: req.dueOn, parentGoalId: req.parentGoalId, tagIds: req.tagIds, version: 1, createdBy: me, createdAt: tsAgo(0), updatedAt: tsAgo(0),
      });
      world.goals.push(g);
      event({ goalId: g.id }, "goal.created");
      return { goal: goalOut(g) };
    },
    updateWorkGoal: (req) => {
      const g = goal(req.goalId);
      if (g.version !== req.expectedVersion) throw stale();
      if (req.parentGoalId && goalsUnder(g.id).has(req.parentGoalId)) throw refused("a goal cannot be inside itself");
      const fields: string[] = [];
      for (const [key, name] of [["title", "title"], ["description", "description"], ["doneWhen", "done_when"], ["ownerUserId", "owner_user_id"], ["dueOn", "due_on"], ["parentGoalId", "parent_goal_id"]] as const) {
        const value = req[key];
        if (value === undefined || value === g[key]) continue;
        g[key] = value;
        fields.push(name);
      }
      if (req.tagIds) {
        g.tagIds = req.tagIds.ids;
        fields.push("tag_ids");
      }
      if (req.closed !== undefined) g.closedAt = req.closed ? tsAgo(0) : undefined;
      g.version += 1;
      g.updatedAt = tsAgo(0);
      event({ goalId: g.id }, "goal.updated", { fields, ...(req.closed !== undefined ? { closed: req.closed } : {}) });
      return { goal: goalOut(g) };
    },

    listWorkTasks: (req) => {
      if (req.directGoalOnly && !req.goalId) throw invalid("direct_goal_only needs goal_id");
      const goals = req.goalId ? (req.directGoalOnly ? new Set([req.goalId]) : goalsUnder(req.goalId)) : null;
      const tags = req.tagId ? tagsUnder(req.tagId) : null;
      const search = req.search?.trim().toLowerCase();
      const rows = world.tasks.filter((t) => {
        const waits = openWaits(t.id);
        return (
          (!req.laneIds.length || req.laneIds.includes(t.laneId)) &&
          (!req.categories.length || req.categories.includes(t.category)) &&
          (!goals || goals.has(t.goalId)) &&
          (!tags || t.tagIds.some((id) => tags.has(id))) &&
          (!req.assignee?.kind || (t.assignee?.kind === req.assignee.kind && (!req.assignee.id || t.assignee.id === req.assignee.id))) &&
          (!req.unassigned || !t.assignee?.kind) &&
          (!req.projectIds.length || t.projects.some((p) => req.projectIds.includes(p.projectId))) &&
          (req.waiting === undefined || waits.length > 0 === req.waiting) &&
          (!req.waitingOnUserId || waits.some((w) => (w.kind === WorkWaitKind.PERSON || w.kind === WorkWaitKind.ATTEMPTS) && (!w.onUserId || w.onUserId === req.waitingOnUserId))) &&
          (req.claimed === undefined || activeClaims(t.id).length > 0 === req.claimed) &&
          (req.createdByKind === undefined || t.createdBy?.kind === req.createdByKind) &&
          (!search || t.title.toLowerCase().includes(search))
        );
      });
      const page = paginate(rows.sort(claimOrder), req.pageSize, req.pageToken);
      return { tasks: page.rows.map(taskOut), nextPageToken: page.nextPageToken, totalCount: page.totalCount };
    },
    getWorkTask: (req) => {
      const t = world.tasks.find((row) => (req.ref.case === "number" ? row.number === req.ref.value : row.id === req.ref.value));
      if (!t) throw notFound("task");
      const comments = commentsOf({ taskId: t.id });
      return {
        task: taskOut(t),
        links: world.links.filter((l) => l.taskId === t.id),
        comments,
        commentCount: comments.length,
        claims: world.claims.filter((c) => c.taskId === t.id).map(claimOut).reverse(),
      };
    },
    createWorkTask: (req) => {
      if (!req.title.trim()) throw invalid("a task needs a title");
      const target = req.laneId ? lane(req.laneId) : world.lanes.find((l) => l.category === WorkLaneCategory.TRIAGE)!;
      const number = world.nextNumber++;
      const t = create(WorkTaskSchema, {
        id: `task-${number}`, number: BigInt(number), title: req.title.trim(), description: req.description, doneWhen: req.doneWhen,
        laneId: target.id, category: target.category, position: number, priority: req.priority || WorkPriority.NONE, goalId: req.goalId,
        assignee: req.assignee, tagIds: req.tagIds, projects: req.projectIds.map((projectId) => ({ projectId })),
        source: WorkSource.RELIANT, createdBy: me, version: 1, createdAt: tsAgo(0), updatedAt: tsAgo(0),
      });
      world.tasks.push(t);
      event({ taskId: t.id }, "task.created", { lane_id: target.id, lane_name: target.name, category: CATEGORY_NAMES[target.category] ?? "" });
      return { task: taskOut(t) };
    },
    updateWorkTask: (req) => {
      const t = task(req.taskId);
      if (t.version !== req.expectedVersion) throw stale();
      const fields: string[] = [];
      for (const [key, name] of [["title", "title"], ["description", "description"], ["doneWhen", "done_when"], ["goalId", "goal_id"]] as const) {
        const value = req[key];
        if (value === undefined || value === t[key]) continue;
        t[key] = value;
        fields.push(name);
      }
      if (req.priority !== undefined && req.priority !== t.priority) {
        t.priority = req.priority;
        fields.push("priority");
      }
      if (req.tagIds) {
        t.tagIds = req.tagIds.ids;
        fields.push("tag_ids");
      }
      if (req.projectIds) {
        const kept = t.projects.filter((p) => p.private);
        t.projects = [...create(WorkTaskSchema, { projects: req.projectIds.ids.map((projectId) => ({ projectId })) }).projects, ...kept];
        fields.push("project_ids");
      }
      if (fields.length) event({ taskId: t.id }, "task.updated", { fields, ...(fields.includes("priority") ? { priority: PRIORITY_NAMES[t.priority]! } : {}) });
      if (req.assignee) {
        t.assignee = req.assignee.kind ? req.assignee : undefined;
        event({ taskId: t.id }, "task.assigned", assigneeData(t.assignee));
      }
      touch(t);
      return { task: taskOut(t) };
    },
    moveWorkTask: (req) => {
      const t = task(req.taskId);
      if (t.version !== req.expectedVersion) throw stale();
      const moved = lane(req.laneId).id !== t.laneId;
      laneChange(t, req.laneId);
      // Position orders a lane within one priority; the neighbour may be of any.
      const lanePeers = world.tasks.filter((row) => row.id !== t.id && row.laneId === t.laneId).sort((a, b) => a.position - b.position || Number(a.number - b.number));
      const neighbourId = req.beforeTaskId || req.afterTaskId;
      if (neighbourId) {
        const at = lanePeers.findIndex((row) => row.id === neighbourId);
        if (at < 0) throw invalid("before_task_id: a task of the lane moved to");
        const other = lanePeers[at]!;
        const far = lanePeers[req.beforeTaskId ? at - 1 : at + 1];
        t.position = far ? (far.position + other.position) / 2 : other.position + (req.beforeTaskId ? -1 : 1);
      } else if (moved) {
        t.position = (lanePeers.at(-1)?.position ?? 0) + 1;
      }
      touch(t);
      if (finished(t.category)) {
        for (const wait of world.waits.filter((w) => !w.clearedAt && w.onTask?.id === t.id)) wait.clearedAt = tsAgo(0);
      }
      return { task: taskOut(t) };
    },

    listWorkWaits: (req) => {
      // A finished task's waits ask nothing of anyone.
      const open = world.waits.filter((w) => !w.clearedAt && !finished(task(w.taskId).category));
      const mine = new Set(open.filter(asksMe).map((w) => w.taskId));
      const rows = open
        .filter((w) => (req.scope === WorkWaitScope.MINE ? asksMe(w) : req.scope === WorkWaitScope.OTHERS ? !mine.has(w.taskId) : true))
        .sort((a, b) => claimOrder(task(a.taskId), task(b.taskId)));
      const page = paginate(rows, req.pageSize, req.pageToken);
      return { waits: page.rows.map(listedWait), nextPageToken: page.nextPageToken, totalCount: page.totalCount, taskCount: new Set(rows.map((w) => w.taskId)).size };
    },
    addWorkWait: (req) => {
      const t = task(req.taskId);
      if (req.kind === WorkWaitKind.TASK && req.onTaskId === t.id) throw refused("a task cannot wait on itself");
      if (req.kind === WorkWaitKind.CONDITION && !req.note.trim()) throw invalid("say what it waits for");
      const init: MessageInitShape<typeof WorkWaitSchema> = { id: newId("wait"), taskId: t.id, kind: req.kind, onUserId: req.onUserId, note: req.note, createdBy: me, createdAt: tsAgo(0) };
      if (req.kind === WorkWaitKind.TASK) init.onTask = { id: task(req.onTaskId).id };
      const wait = create(WorkWaitSchema, init);
      world.waits.push(wait);
      touch(t);
      event({ taskId: t.id }, "task.waiting_changed", {
        change: "added", kind: WAIT_KIND_NAMES[req.kind] ?? "",
        ...(req.onTaskId ? { on_task_number: Number(task(req.onTaskId).number) } : {}),
        ...(req.onUserId ? { on_user_id: req.onUserId } : {}),
      });
      return { wait: waitOut(wait) };
    },
    clearWorkWait: (req) => ({ wait: waitOut(clearWait(req.waitId, "cleared")) }),
    answerWorkWait: (req) => {
      const wait = openWait(req.waitId);
      const comment = addComment({ taskId: wait.taskId }, req.body);
      return { wait: waitOut(clearWait(req.waitId, "answered")), comment };
    },
    takeOverWorkWait: (req) => {
      const wait = openWait(req.waitId);
      if (wait.kind !== WorkWaitKind.ATTEMPTS) throw refused("only a task agents stopped on can be taken over");
      if (openWaits(wait.taskId).length > 1) throw refused("the task also waits on something else");
      clearWait(wait.id, "taken_over");
      const t = task(wait.taskId);
      t.assignee = create(WorkTaskSchema, { assignee: { kind: WorkAssigneeKind.PERSON, id: APP_USER.id } }).assignee;
      const claim = newClaim(t, wait.role || "build");
      return { claim: claimOut(claim), task: taskOut(t) };
    },

    listWorkClaims: (req) => {
      const rows = world.claims
        .filter((c) => c.state === WorkClaimState.ACTIVE && (!req.taskId || c.taskId === req.taskId))
        .sort((a, b) => Number((a.createdAt?.seconds ?? 0n) - (b.createdAt?.seconds ?? 0n)));
      const page = paginate(rows, req.pageSize, req.pageToken);
      return { claims: page.rows.map(claimOut), nextPageToken: page.nextPageToken, totalCount: page.totalCount };
    },
    claimWorkTask: (req) => {
      const t = task(req.taskId);
      if (openWaits(t.id).length) throw refused("a waiting task cannot be claimed");
      return { claim: claimOut(newClaim(t, req.role)), task: taskOut(t) };
    },
    claimNextWorkTask: () => ({}),
    finishWorkClaim: (req) => {
      const claim = world.claims.find((c) => c.id === req.claimId);
      if (!claim) throw notFound("claim");
      const state = req.outcome === WorkClaimOutcome.DONE ? WorkClaimState.DONE : req.outcome === WorkClaimOutcome.FAILED ? WorkClaimState.FAILED : WorkClaimState.RELEASED;
      // Asked again: the same answer. Ended another way: refused.
      if (claim.state !== WorkClaimState.ACTIVE) {
        if (claim.state === state) return { claim: claimOut(claim) };
        throw refused("this claim is no longer held");
      }
      claim.state = state;
      claim.endedAt = tsAgo(0);
      claim.runState = WorkClaimRunState.UNSPECIFIED;
      claim.reason = req.reason;
      const released = claim.state === WorkClaimState.RELEASED;
      const outcome = released ? "released" : claim.state === WorkClaimState.FAILED ? "failed" : "done";
      event({ taskId: claim.taskId }, released ? "task.claim_released" : claim.state === WorkClaimState.FAILED ? "task.claim_failed" : "task.claim_finished", {
        role: claim.role, outcome, ...(claim.reason ? { reason: claim.reason } : {}), holder_kind: claim.holderKind === WorkClaimHolderKind.PERSON ? "person" : "run",
      });
      return { claim: claimOut(claim) };
    },

    listWorkComments: (req) => {
      const page = paginate(commentsOf(req), req.pageSize, req.pageToken);
      return { comments: page.rows, nextPageToken: page.nextPageToken, totalCount: page.totalCount };
    },
    addWorkComment: (req) => ({ comment: addComment(req.taskId ? { taskId: req.taskId } : { goalId: req.goalId }, req.body) }),

    addWorkLink: (req) => {
      const target = req.taskId ? { taskId: task(req.taskId).id } : { goalId: goal(req.goalId).id };
      if (!req.ref.trim() && !req.url.trim()) throw invalid("a link needs a target");
      const link = create(WorkLinkSchema, { id: newId("link"), ...target, kind: req.kind, ref: req.ref, url: req.url, title: req.title, createdBy: me, createdAt: tsAgo(0) });
      world.links.push(link);
      const named = req.kind === WorkLinkKind.PULL_REQUEST || req.kind === WorkLinkKind.URL;
      event(target, req.taskId ? "task.linked" : "goal.linked", { kind: LINK_KIND_NAMES[req.kind] ?? "", ...(named ? { ref: req.ref } : {}) });
      return { link };
    },
    removeWorkLink: (req) => {
      const at = world.links.findIndex((l) => l.id === req.linkId);
      if (at < 0) throw notFound("link");
      const [link] = world.links.splice(at, 1);
      event(link!.taskId ? { taskId: link!.taskId } : { goalId: link!.goalId }, link!.taskId ? "task.unlinked" : "goal.unlinked", { kind: LINK_KIND_NAMES[link!.kind] ?? "" });
      return {};
    },

    listWorkEvents: (req) => {
      if (req.orgId !== DEMO_ORG) throw notFound("org");
      const rows = world.events
        .filter((e) => (req.taskId ? e.taskId === req.taskId : req.goalId ? e.goalId === req.goalId : true))
        .sort((a, b) => Number((b.occurredAt?.seconds ?? 0n) - (a.occurredAt?.seconds ?? 0n)));
      const page = paginate(rows, req.pageSize, req.pageToken);
      return { events: page.rows, nextPageToken: page.nextPageToken, totalCount: page.totalCount };
    },
  });
}
