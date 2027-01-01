// Copyright (c) 2026 Reliant Labs

/**
 * A WorkEvent as a sentence: "Priya set this to wait on T-210". Pure.
 *
 * `data` is read key by key: a missing one gives a shorter sentence, and an
 * event type this build does not know gives nothing (never its raw data).
 * Lane names are the ones the event stored, since a lane may have been renamed
 * or removed since.
 */

import type { JsonObject, JsonValue } from "@bufbuild/protobuf";

import { WorkActorKind, WorkAssigneeKind, WorkLaneCategory, type WorkAssignee, type WorkEvent } from "@/gen/reliant/v1/work_pb";

import { parsePullRequestRef, priorityLabel, roleWords } from "../shared/model";
import type { Who } from "../shared/people";

export type EventMark = "created" | "moved" | "changed" | "assigned" | "waiting" | "linked" | "working" | "done" | "failed";

export interface Sentence {
  mark: EventMark;
  /** What follows the actor's name. */
  text: string;
  /** The thing it was done to or with, set apart: a lane, a task, a person. */
  object?: string;
  /** `text` is the whole sentence: Reliant did it, so naming an actor would mislead. */
  whole?: boolean;
  /** The lane a move went to, for its icon. */
  category?: WorkLaneCategory;
}

const text = (value: JsonValue | undefined): string => (typeof value === "string" ? value : "");

const CATEGORY_BY_NAME: Record<string, WorkLaneCategory> = {
  triage: WorkLaneCategory.TRIAGE,
  ready: WorkLaneCategory.READY,
  in_progress: WorkLaneCategory.IN_PROGRESS,
  review: WorkLaneCategory.REVIEW,
  shipping: WorkLaneCategory.SHIPPING,
  done: WorkLaneCategory.DONE,
  dropped: WorkLaneCategory.DROPPED,
};

const PRIORITY_BY_NAME: Record<string, number> = { urgent: 1, high: 2, medium: 3, low: 4, none: 5 };

const FIELD_WORDS: Record<string, string> = {
  title: "the title",
  description: "the description",
  done_when: "when it is done",
  priority: "the priority",
  goal_id: "the goal",
  tag_ids: "the tags",
  project_ids: "the projects",
  owner_user_id: "the owner",
  due_on: "the due date",
  parent_goal_id: "the goal it is part of",
};

const LINK_WORDS: Record<string, string> = {
  chat: "a chat",
  run: "a run",
  pull_request: "a pull request",
  release: "a release",
  error_issue: "an error",
  github_issue: "a GitHub issue",
  linear_issue: "a Linear issue",
  task: "a task",
  url: "a web page",
};

function joined(words: string[]): string {
  return words.length < 2 ? (words[0] ?? "") : `${words.slice(0, -1).join(", ")} and ${words[words.length - 1]}`;
}

function changedFields(data: JsonObject): string {
  const fields = Array.isArray(data.fields) ? data.fields : [];
  return joined(fields.map((field) => FIELD_WORDS[text(field)]).filter((word): word is string => !!word));
}

function assigned(data: JsonObject, who: Who): Sentence {
  const kind = data.assignee_kind;
  const id = text(data.assignee_id);
  if (kind === "") return { mark: "assigned", text: "unassigned this" };
  if ((kind === "person" || kind === "agent") && id) {
    const assignee = { kind: kind === "person" ? WorkAssigneeKind.PERSON : WorkAssigneeKind.AGENT, id } as WorkAssignee;
    const name = who.assigneeName(assignee);
    return { mark: "assigned", text: "assigned this to", object: name === "You" ? "you" : name };
  }
  return { mark: "assigned", text: "changed the assignee" };
}

const capitalized = (words: string) => words.charAt(0).toUpperCase() + words.slice(1);

function waiting(data: JsonObject, who: Who, system: boolean): Sentence {
  const mark = "waiting";
  const kind = text(data.kind);
  const onTask = typeof data.on_task_number === "number" ? `T-${data.on_task_number}` : "";
  if (system) {
    if (text(data.change) === "added" && kind === "attempts") return { mark, text: "Agents stopped after repeated failures", whole: true };
    if (text(data.change) === "cleared" && onTask) return { mark, text: `${onTask} finished, so this no longer waits on it`, whole: true };
  }
  switch (text(data.change)) {
    case "added": {
      if (kind === "task" && typeof data.on_task_number === "number") return { mark, text: "set this to wait on", object: `T-${data.on_task_number}` };
      if (kind === "task") return { mark, text: "set this to wait on another task" };
      if (kind === "person") {
        const userId = text(data.on_user_id);
        if (!userId) return { mark, text: "asked for an answer" };
        const name = who.personName(userId);
        return { mark, text: "asked", object: name === "You" ? "you" : name };
      }
      if (kind === "attempts") return { mark, text: "stopped after repeated failures" };
      return { mark, text: kind === "condition" ? "set this to wait on a condition" : "set this to wait" };
    }
    case "cleared":
      if (kind === "attempts") return { mark, text: "let agents try again" };
      return onTask ? { mark, text: "stopped this waiting on", object: onTask } : { mark, text: "cleared a wait" };
    case "answered":
      return { mark, text: "answered" };
    case "taken_over":
      return { mark, text: "took this over" };
    default:
      return { mark, text: "changed what this waits on" };
  }
}

function linked(data: JsonObject, removed: boolean): Sentence {
  const kind = text(data.kind);
  const pr = kind === "pull_request" ? parsePullRequestRef(text(data.ref)) : null;
  if (pr) return { mark: "linked", text: removed ? "removed the link to" : "linked", object: `${pr.repo} #${pr.number}` };
  const word = LINK_WORDS[kind];
  if (removed) return { mark: "linked", text: word ? `removed ${word} link` : "removed a link" };
  return { mark: "linked", text: word ? `linked ${word}` : "added a link" };
}

export function eventSentence(event: Pick<WorkEvent, "type" | "data"> & { actor?: WorkEvent["actor"] }, who: Who): Sentence | null {
  const data: JsonObject = event.data ?? {};
  const role = text(data.role);
  const goal = event.type.startsWith("goal.");
  // Reliant itself: a lease that ran out, a run that ended.
  const system = event.actor?.kind === WorkActorKind.SYSTEM;
  const reason = text(data.reason);
  const because = reason ? `: ${reason}` : "";
  switch (event.type) {
    case "task.created": {
      const category = CATEGORY_BY_NAME[text(data.category)];
      if (data.via_chat === true) return { mark: "created", text: "created this from a chat" };
      const lane = text(data.lane_name);
      return lane ? { mark: "created", text: "created this in", object: lane, category } : { mark: "created", text: "created this" };
    }
    case "goal.created":
      return { mark: "created", text: "created this goal" };
    case "task.updated":
    case "goal.updated": {
      if (goal && data.closed === true) return { mark: "done", text: "closed this goal" };
      if (goal && data.closed === false) return { mark: "changed", text: "reopened this goal" };
      const fields = changedFields(data);
      const priority = PRIORITY_BY_NAME[text(data.priority)];
      if (priority && Array.isArray(data.fields) && data.fields.length === 1) {
        return { mark: "changed", text: "set the priority to", object: priorityLabel(priority) };
      }
      return { mark: "changed", text: fields ? `changed ${fields}` : "updated this" };
    }
    case "task.lane_changed": {
      const lane = text(data.to_lane_name);
      return lane
        ? { mark: "moved", text: "moved this to", object: lane, category: CATEGORY_BY_NAME[text(data.to_category)] }
        : { mark: "moved", text: "moved this to another lane" };
    }
    case "task.assigned":
      return assigned(data, who);
    case "task.waiting_changed":
      return waiting(data, who, system);
    case "task.linked":
    case "goal.linked":
      return linked(data, false);
    case "task.unlinked":
    case "goal.unlinked":
      return linked(data, true);
    case "task.claimed":
      return { mark: "working", text: role ? `started ${roleWords(role).verb}` : "started working on this" };
    case "task.claim_finished":
      return { mark: "done", text: role ? `finished ${roleWords(role).verb}` : "finished working on this" };
    case "task.claim_released": {
      const what = role ? roleWords(role).verb : "work";
      if (system) return { mark: "changed", text: `${capitalized(what)} stopped${because}`, whole: true };
      // A person ending a claim may be ending someone else's, and a run keeps going.
      if (event.actor?.kind === WorkActorKind.PERSON && data.holder_kind === "run") return { mark: "changed", text: "took this off a run" };
      return { mark: "changed", text: role ? `stopped ${what}` : "stopped working on this" };
    }
    case "task.claim_failed": {
      if (system) return { mark: "failed", text: `${capitalized(role ? roleWords(role).verb : "work")} failed${because}`, whole: true };
      return { mark: "failed", text: `${role ? `failed at ${roleWords(role).verb}` : "failed to finish"}${because}` };
    }
    default:
      // `commented` shows as the comment itself; anything newer than this build says nothing.
      return null;
  }
}
