// Copyright (c) 2026 Reliant Labs

/** The chat of a call in which nothing was said: put away only when nothing in it is anyone's. */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";
import { ChatActivity, ChatSchema, ChatState, ContentBlockType, DisplayStyle, MessageRole, MessageSchema, type Message } from "../../../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../../../gen/reliant/v1/common_pb";
import type { ChatAudience } from "../chatAudience";
import { putAwayIfEmpty, type EmptyChatDeps } from "../emptyChat";
import { VOICE_CHAT_BOOTSTRAP } from "../voiceChat";

const CHAT = "c1";
const TITLE = "Voice call · Dec 23, 9:05 AM";
const row = (role: MessageRole, content: string, extra: MessageInitShape<typeof MessageSchema> = {}): Message =>
  create(MessageSchema, { chatId: CHAT, thread: CHAT, role, contentBlocks: [{ type: ContentBlockType.TEXT, content }], ...extra });

function setup() {
  const world = {
    chat: create(ChatSchema, { id: CHAT, title: TITLE, state: ChatState.IDLE, activity: ChatActivity.RUNNING, workingThreads: 1, visibility: ResourceVisibility.PRIVATE }),
    rows: [row(MessageRole.USER, VOICE_CHAT_BOOTSTRAP), row(MessageRole.ASSISTANT, "Ready.")],
    hasMore: false,
    queued: [] as unknown[],
    questions: [] as unknown[],
    approvals: [] as unknown[],
    audience: null as ChatAudience,
    inUse: false,
    failing: "",
    restoreFails: 0,
    /** What happens as the chat is archived. */
    meanwhile: () => undefined as void,
  };
  const did: string[] = [];
  const answer = <T>(name: string, value: () => T) => vi.fn(async () => {
    if (world.failing === name) throw new Error("unreachable");
    return value();
  });
  const d = {
    clients: {
      chat: {
        getChat: answer("getChat", () => ({ chat: world.chat })),
        listMessages: answer("listMessages", () => ({ messages: [...world.rows], hasMore: world.hasMore })),
        listQueuedAgentMessages: answer("listQueuedAgentMessages", () => ({ messages: world.queued })),
      },
      questions: { listPendingQuestions: answer("listPendingQuestions", () => ({ questions: world.questions })) },
      approvals: { listApprovalsByChat: answer("listApprovalsByChat", () => ({ approvals: world.approvals })) },
    },
    audience: answer("audience", () => world.audience),
    inUse: answer("inUse", () => world.inUse),
    leave: () => {
      did.push("leave");
      return () => void did.push("come back");
    },
    archive: async () => {
      did.push("archive");
      if (world.failing === "archive") throw new Error("no answer");
      world.chat.state = ChatState.ARCHIVED;
      world.chat.activity = ChatActivity.ERROR; // its setup turn was stopped
      world.meanwhile();
    },
    restore: async () => {
      did.push("restore");
      if (world.restoreFails-- > 0) throw new Error("unreachable");
    },
    leftArchived: () => void did.push("say where it is"),
    sleep: async () => undefined,
  } as unknown as EmptyChatDeps;
  return { world, did, run: () => putAwayIfEmpty(d, CHAT, TITLE) };
}

describe("a call that ended with nothing said", () => {
  it.each([
    ["its agent has not answered yet", (w: ReturnType<typeof setup>["world"]) => void w.rows.pop()],
    ["its agent is ready", () => undefined],
    ["Reliant left the model a hidden note", (w: ReturnType<typeof setup>["world"]) => void w.rows.push(row(MessageRole.SYSTEM, "This project has no code yet.", { displayStyle: DisplayStyle.HIDDEN }))],
    ["its machine is still waking", (w: ReturnType<typeof setup>["world"]) => void (w.chat.activity = ChatActivity.WAITING_FOR_DAEMON)],
  ])("its chat is put away, and the person taken back first: %s", async (_when, change) => {
    const t = setup();
    change(t.world);
    expect(await t.run()).toBe(true);
    expect(t.did).toEqual(["leave", "archive"]);
  });

  it.each<[string, (w: ReturnType<typeof setup>["world"]) => void]>([
    ["a spoken turn", (w) => w.rows.push(row(MessageRole.USER, "Hello", { displayStyle: DisplayStyle.TRANSCRIPT }))],
    ["a typed message", (w) => w.rows.push(row(MessageRole.USER, "Hello"))],
    ["an attachment", (w) => w.rows.push(row(MessageRole.USER, VOICE_CHAT_BOOTSTRAP, { attachments: [{ id: "a1" }] }))],
    ["a tool call", (w) => w.rows.push(create(MessageSchema, { role: MessageRole.ASSISTANT, contentBlocks: [{ type: ContentBlockType.TOOL_CALL, toolName: "spawn" }] }))],
    ["a sub-agent's message", (w) => w.rows.push(row(MessageRole.USER, "Done", { sender: { threadId: "t2" } }))],
    ["a note", (w) => w.rows.push(row(MessageRole.SYSTEM, "A note"))],
    ["rows further back", (w) => (w.hasMore = true)],
    ["no rows yet", (w) => (w.rows = [])],
    ["a second working thread", (w) => (w.chat.workingThreads = 2)],
    ["a message or hand-off still waiting to be read", (w) => w.queued.push({})],
    ["a question", (w) => w.questions.push({})],
    ["an approval", (w) => w.approvals.push({})],
    ["a new name", (w) => (w.chat.title = "Launch plan")],
    ["the organization as readers", (w) => (w.chat.visibility = ResourceVisibility.ORG)],
    ["some people as readers", (w) => (w.audience = "people")],
    ["a run that waits for the person", (w) => (w.chat.activity = ChatActivity.AWAITING_INPUT)],
    ["a run the person paused", (w) => (w.chat.activity = ChatActivity.PAUSED)],
    ["been archived by the person already", (w) => (w.chat.state = ChatState.ARCHIVED)],
    ["a draft, another call, or another tab", (w) => (w.inUse = true)],
    ...["getChat", "listMessages", "listQueuedAgentMessages", "listPendingQuestions", "listApprovalsByChat", "audience", "inUse"].map((what): [string, (w: ReturnType<typeof setup>["world"]) => void] => [`an unanswered check (${what})`, (w) => (w.failing = what)]),
  ])("is kept, untouched, when it has %s", async (_what, change) => {
    const t = setup();
    change(t.world);
    expect(await t.run()).toBe(false);
    expect(t.did).toEqual([]);
  });

  it("is kept when a call starts in it while the server is asked", async () => {
    const t = setup();
    const running = t.run();
    t.world.inUse = true;
    expect(await running).toBe(false);
    expect(t.did).toEqual([]);
  });

  it.each<[string, (w: ReturnType<typeof setup>["world"]) => void]>([
    ["a late spoken turn", (w) => w.rows.push(row(MessageRole.USER, "Wait", { displayStyle: DisplayStyle.TRANSCRIPT }))],
    ["a late message", (w) => w.queued.push({})],
    ["no answer to the second look", (w) => (w.failing = "listMessages")],
  ])("comes back, with the person, after %s as it was put away", async (_what, change) => {
    const t = setup();
    t.world.meanwhile = () => change(t.world);
    expect(await t.run()).toBe(false);
    expect(t.did).toEqual(["leave", "archive", "restore", "come back"]);
  });

  it("a restore that fails is tried again; when it never works the person is told where the chat is", async () => {
    const late = (fails: number) => {
      const t = setup();
      t.world.restoreFails = fails;
      t.world.meanwhile = () => void t.world.rows.push(row(MessageRole.USER, "Wait", { displayStyle: DisplayStyle.TRANSCRIPT }));
      return t;
    };
    const once = late(1);
    expect(await once.run()).toBe(false);
    expect(once.did).toEqual(["leave", "archive", "restore", "restore", "come back"]);
    const never = late(99);
    expect(await never.run()).toBe(false);
    expect(never.did).toEqual(["leave", "archive", "restore", "restore", "restore", "say where it is", "come back"]);
  });

  it("is restored when nobody can say whether it was archived", async () => {
    const t = setup();
    t.world.failing = "archive";
    expect(await t.run()).toBe(false);
    expect(t.did).toEqual(["leave", "archive", "restore", "come back"]);
  });
});
