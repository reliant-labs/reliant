// Copyright (c) 2026 Reliant Labs

import { create, type JsonObject } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { WorkAssigneeKind, type WorkAssignee } from "@/gen/reliant/v1/work_pb";

import type { Who } from "../shared/people";
import { eventSentence } from "../Task/history";
import { parseLinkTarget } from "../Task/Links";

import { WorkActorKind, WorkAuthorSchema } from "@/gen/reliant/v1/work_pb";

const who = {
  personName: (id: string) => (id === "me" ? "You" : "Priya"),
  assigneeName: (assignee?: WorkAssignee) => (assignee?.kind === WorkAssigneeKind.AGENT ? "Task builder" : "Priya"),
} as Who;

const say = (type: string, data?: JsonObject) => {
  const sentence = eventSentence({ type, data }, who);
  return sentence && [sentence.text, sentence.object].filter(Boolean).join(" ");
};

describe("a history sentence", () => {
  it.each([
    ["task.created", { via_chat: true }, "created this from a chat"],
    ["task.created", { lane_name: "Triage", category: "triage" }, "created this in Triage"],
    ["task.updated", { fields: ["title", "done_when"] }, "changed the title and when it is done"],
    ["task.updated", { fields: ["priority"], priority: "urgent" }, "set the priority to Urgent"],
    ["task.lane_changed", { to_lane_name: "Old name", to_category: "review" }, "moved this to Old name"],
    ["task.assigned", { assignee_kind: "agent", assignee_id: "task-builder" }, "assigned this to Task builder"],
    ["task.assigned", { assignee_kind: "", assignee_id: "" }, "unassigned this"],
    ["task.waiting_changed", { change: "added", kind: "task", on_task_number: 210 }, "set this to wait on T-210"],
    ["task.waiting_changed", { change: "added", kind: "person", on_user_id: "me" }, "asked you"],
    ["task.waiting_changed", { change: "cleared", kind: "attempts", role: "build" }, "let agents try again"],
    ["task.waiting_changed", { change: "answered", kind: "person" }, "answered"],
    ["task.linked", { kind: "pull_request", ref: "acme/shop#12" }, "linked shop #12"],
    ["task.unlinked", { kind: "chat" }, "removed a chat link"],
    ["goal.linked", { kind: "url", ref: "https://example.com" }, "linked a web page"],
    ["task.claimed", { role: "fix", holder_kind: "run" }, "started fixing"],
    ["task.claim_finished", { role: "review", outcome: "done" }, "finished reviewing"],
    ["task.claim_failed", { role: "build", reason: "tests broke" }, "failed at building: tests broke"],
    ["goal.updated", { closed: true }, "closed this goal"],
  ])("%s %j", (type, data, expected) => {
    expect(say(type, data as JsonObject)).toBe(expected);
  });

  it.each([
    ["task.lane_changed", "moved this to another lane"],
    ["task.created", "created this"],
    ["task.updated", "updated this"],
    ["task.assigned", "changed the assignee"],
    ["task.waiting_changed", "changed what this waits on"],
    ["task.linked", "added a link"],
    ["task.claimed", "started working on this"],
  ])("%s without data is a shorter sentence", (type, expected) => {
    expect(say(type)).toBe(expected);
  });

  it.each([
    ["task.waiting_changed", { change: "added", kind: "attempts", role: "build" }, "Agents stopped after repeated failures"],
    ["task.waiting_changed", { change: "cleared", kind: "task", on_task_number: 210 }, "T-210 finished, so this no longer waits on it"],
    ["task.claim_failed", { role: "build", reason: "the lease ran out", holder_kind: "run" }, "Building failed: the lease ran out"],
    ["task.claim_released", { role: "fix", reason: "the run ended", holder_kind: "run" }, "Fixing stopped: the run ended"],
  ])("what Reliant did itself names no one: %s %j", (type, data, expected) => {
    const sentence = eventSentence({ type, data, actor: create(WorkAuthorSchema, { kind: WorkActorKind.SYSTEM }) }, who);
    expect(sentence).toMatchObject({ text: expected, whole: true });
  });

  it("says a person took a run's task off it, not that they stopped its work", () => {
    const actor = create(WorkAuthorSchema, { kind: WorkActorKind.PERSON, userId: "jon" });
    expect(eventSentence({ type: "task.claim_released", data: { role: "fix", holder_kind: "run" }, actor }, who)?.text).toBe("took this off a run");
  });

  it("says nothing for a type it does not know, never its data", () => {
    expect(say("task.teleported", { to: "secret" })).toBeNull();
    expect(say("task.commented")).toBeNull();
  });
});

describe("a pasted link", () => {
  it("is a pull request from its short form or its GitHub URL, else a web page", () => {
    expect(parseLinkTarget("acme/shop#12")).toEqual({ kind: 3, ref: "acme/shop#12", url: "https://github.com/acme/shop/pull/12" });
    expect(parseLinkTarget("https://github.com/acme/shop/pull/12/files")?.ref).toBe("acme/shop#12");
    expect(parseLinkTarget("https://example.com/x")).toEqual({ kind: 9, ref: "https://example.com/x", url: "https://example.com/x" });
  });

  it.each(["javascript:alert(1)", "file:///etc/passwd", "example.com", "shop#12", ""])("refuses %j", (value) => {
    expect(parseLinkTarget(value)).toBeNull();
  });
});
