// Copyright (c) 2026 Reliant Labs

/**
 * The call's backing chat against fake Connect clients: every tool the
 * voice model calls goes through existing RPCs (StartChat / SendMessage in,
 * ListMessages / GetToolResult out), and its spawn-family calls are made by
 * the chat's agent, never here.
 */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";
import {
  AgentMessageKind,
  ChatActivity,
  ChatSchema,
  ContentBlockSchema,
  ContentBlockType,
  GetChatResponseSchema,
  GetToolResultResponseSchema,
  ListMessagesResponseSchema,
  MessageRole,
  MessageSchema,
  MessageSenderSchema,
  SendMessageResponseSchema,
  StartChatResponseSchema,
  StreamingState,
  type Message,
  type MessageSender,
} from "../../../gen/reliant/v1/chat_pb";
import { ListProjectsResponseSchema, ProjectSchema } from "../../../gen/reliant/v1/project_pb";
import { ListPendingQuestionsResponseSchema, QuestionInfoSchema, type QuestionInfo } from "../../../gen/reliant/v1/question_pb";
import { protoValueToJs } from "../../../api/proto-utils";
import { frontAgentPrompt } from "../frontAgentPrompt";
import { DELEGATE_TOOLS, RELAY_PREFIX, createDelegate, relayMessage, type DelegateClients } from "../delegateChat";
import { VOICE_TOOL_DEFINITIONS, VOICE_TOOL_NAMES, createVoiceTools } from "../voiceTools";

const ROOT = "root-thread";

/** A fake Reliant: one chat whose history the test scripts as the delegate's agent. */
function fakeReliant() {
  const msgs: Message[] = [];
  let seq = 0n;
  const questions: QuestionInfo[] = [];
  const add = (m: { role: MessageRole; thread?: string; sender?: MessageSender; blocks: Array<Record<string, unknown>> }) => {
    seq += 1n;
    const { blocks, ...rest } = m;
    const msg = create(MessageSchema, {
      chatId: "chat-1",
      thread: ROOT,
      seq,
      streamingState: StreamingState.COMPLETE,
      ...rest,
      contentBlocks: blocks.map((b) => create(ContentBlockSchema, b)),
    });
    msgs.push(msg);
    return msg;
  };
  /** What the delegate's agent does with a relayed request: one call, its result. */
  let agent: (text: string) => void = () => undefined;
  const chat = {
    startChat: vi.fn(async (req: { messages: Array<{ content: string }> }) => {
      add({ role: MessageRole.USER, blocks: [{ type: ContentBlockType.TEXT, content: req.messages[0].content }] });
      agent(req.messages[0].content);
      return create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "chat-1", title: "Voice call" }) });
    }),
    sendMessage: vi.fn(async (req: { messages: Array<{ content: string }> }) => {
      add({ role: MessageRole.USER, blocks: [{ type: ContentBlockType.TEXT, content: req.messages[0].content }] });
      agent(req.messages[0].content);
      return create(SendMessageResponseSchema, { chatId: "chat-1" });
    }),
    listMessages: vi.fn(async (req: { recent?: number; threadId?: string }) => {
      const own = req.threadId ? msgs.filter((m) => m.thread === req.threadId) : msgs;
      return create(ListMessagesResponseSchema, { messages: own.slice(-(req.recent ?? 50)) });
    }),
    getToolResult: vi.fn(async () => create(GetToolResultResponseSchema, { content: "the full result", isError: false })),
    getChat: vi.fn(async () => create(GetChatResponseSchema, { chat: create(ChatSchema, { id: "chat-1", activity: ChatActivity.RUNNING, workingThreads: 1 }) })),
  };
  const clients = {
    chat,
    projects: {
      listProjects: vi.fn(async () =>
        create(ListProjectsResponseSchema, {
          projects: [create(ProjectSchema, { id: "p1", name: "landing", lastActive: "2026-12-16T05:00:00Z" })],
        }),
      ),
    },
    questions: { listPendingQuestions: vi.fn(async () => create(ListPendingQuestionsResponseSchema, { questions })) },
  } as unknown as DelegateClients;
  /** The agent answers every request by making the named call, which Reliant runs. */
  const callsMade: Array<{ tool: string; input: string }> = [];
  const runRequests = (result: (tool: string) => { content: string; isError?: boolean; elided?: boolean }) => {
    agent = (text) => {
      const m = /call `(\w+)` with (.*)$/.exec(text);
      if (!m) return;
      const [, tool, input] = m;
      callsMade.push({ tool, input });
      const id = `call-${callsMade.length}`;
      add({ role: MessageRole.ASSISTANT, blocks: [{ type: ContentBlockType.TOOL_CALL, toolName: tool, toolCallId: id, input }] });
      const r = result(tool);
      add({
        role: MessageRole.TOOL,
        blocks: [{ type: ContentBlockType.TOOL_RESULT, toolCallId: id, content: r.elided ? "" : r.content, isError: r.isError ?? false, bodyElided: r.elided ?? false }],
      });
    };
  };
  return { msgs, add, questions, clients, chat, callsMade, runRequests, setAgent: (f: (text: string) => void) => (agent = f) };
}

function delegateFor(f: ReturnType<typeof fakeReliant>, onNews?: (t: string) => void) {
  let clock = 0;
  return createDelegate(f.clients, {
    thinkTag: "fast",
    onNews,
    newId: () => "id-1",
    pollMs: 10,
    resultTimeoutMs: 100,
    now: () => clock,
    sleep: async (ms) => {
      clock += ms;
    },
  });
}

describe("voice tools", () => {
  it("are the spawn family plus one quick read, and nothing removed comes back", () => {
    expect([...VOICE_TOOL_NAMES]).toEqual(["spawn", "spawn_send", "spawn_status", "spawn_stop", "call_status"]);
    expect(VOICE_TOOL_DEFINITIONS.map((d) => d.name)).toEqual([...VOICE_TOOL_NAMES]);
    const prompt = frontAgentPrompt({ projects: ["landing"] });
    for (const name of VOICE_TOOL_NAMES) expect(prompt).toContain(name);
    expect(prompt).not.toMatch(/start_work_chat|list_recent_chats|list_pending_questions/);
  });
});

describe("backing chat", () => {
  it("the first spawn starts a real chat on the builtin agent with Reliant's own spawn tools, and returns what Reliant's spawn returned", async () => {
    const f = fakeReliant();
    f.runRequests(() => ({ content: 'Spawned "Add a README" as agent_id: agent-7 (status: running)\n\n<system>\nbackground\n</system>' }));
    const tools = createVoiceTools(delegateFor(f));

    const out = JSON.parse(await tools.run("spawn", JSON.stringify({ preset: "general", prompt: "Add a README", title: "Add a README" })));

    expect(f.chat.startChat).toHaveBeenCalledTimes(1);
    const req = f.chat.startChat.mock.calls[0][0] as unknown as { projectId: string; workflow: string; workflowParams: Record<string, never>; messages: Array<{ content: string }> };
    expect(req.projectId).toBe("p1");
    expect(req.workflow).toBe("builtin://agent");
    const params = Object.fromEntries(Object.entries(req.workflowParams).map(([k, v]) => [k, protoValueToJs(v)]));
    expect(params).toMatchObject({ model: { tags: ["fast"] }, tools: DELEGATE_TOOLS, mode: "auto" });
    expect(req.messages[0].content).toBe(relayMessage("spawn", { preset: "general", prompt: "Add a README", title: "Add a README" }));
    // The delegate made the call; this side never ran a tool.
    expect(f.callsMade).toEqual([{ tool: "spawn", input: '{"preset":"general","prompt":"Add a README","title":"Add a README"}' }]);
    expect(out).toMatchObject({ ok: true, project: "landing" });
    expect(out.result).toContain("agent_id: agent-7");
    expect(out.result).not.toContain("<system>");
  });

  it("later calls go into the same chat with SendMessage, and read only results after them", async () => {
    const f = fakeReliant();
    f.runRequests((tool) => (tool === "spawn" ? { content: "Spawned \"x\" as agent_id: agent-7 (status: running)" } : { content: `${tool} done` }));
    const tools = createVoiceTools(delegateFor(f));
    await tools.run("spawn", '{"preset":"general","prompt":"x"}');
    const sent = JSON.parse(await tools.run("spawn_send", '{"agent_id":"agent-7","message":"use British spelling"}'));
    const stopped = JSON.parse(await tools.run("spawn_stop", '{"agent_id":"agent-7"}'));
    expect(f.chat.startChat).toHaveBeenCalledTimes(1);
    expect(f.chat.sendMessage).toHaveBeenCalledTimes(2);
    expect(sent.result).toBe("spawn_send done");
    expect(stopped.result).toBe("spawn_stop done");
  });

  it("reads an elided result through GetToolResult, and passes a tool error on", async () => {
    const f = fakeReliant();
    f.runRequests((tool) => (tool === "spawn_status" ? { content: "", elided: true } : { content: "agent not found", isError: true }));
    const tools = createVoiceTools(delegateFor(f));
    expect(JSON.parse(await tools.run("spawn_status", "{}")).result).toBe("the full result");
    expect(JSON.parse(await tools.run("spawn_stop", '{"agent_id":"nope"}'))).toEqual({ error: "agent not found" });
  });

  it("says so when the delegate answered without making the call, and when Reliant has not confirmed in time", async () => {
    const f = fakeReliant();
    f.setAgent(() => {
      f.add({ role: MessageRole.ASSISTANT, blocks: [{ type: ContentBlockType.TEXT, content: "I can't do that." }] });
    });
    const tools = createVoiceTools(delegateFor(f));
    expect(JSON.parse(await tools.run("spawn", '{"preset":"general","prompt":"x"}')).error).toContain("made no spawn call");

    f.setAgent(() => undefined); // still waiting for its machine
    expect(JSON.parse(await tools.run("spawn_status", "{}"))).toMatchObject({ ok: true, pending: true });
  });

  it("call_status digests this call's work from existing RPCs, with no model turn", async () => {
    const f = fakeReliant();
    const tools = createVoiceTools(delegateFor(f));
    expect(JSON.parse(await tools.run("call_status", "{}"))).toMatchObject({ delegated: false });

    f.runRequests(() => ({ content: "Spawned \"README\" as agent_id: agent-7 (status: running)" }));
    await tools.run("spawn", '{"preset":"general","prompt":"Add a README","title":"README"}');
    f.questions.push(
      create(QuestionInfoSchema, { questionId: "q1", chatId: "chat-1", metadata: JSON.stringify({ type: "ask_user", questions: [{ question: "Which license?" }] }) }),
    );
    const turnsBefore = f.callsMade.length;
    const digest = JSON.parse(await tools.run("call_status", "{}"));
    expect(f.callsMade.length).toBe(turnsBefore); // no relayed call
    expect(digest.work[0]).toMatchObject({
      project: "landing",
      delegate: "working",
      sub_agents_working: 1,
      sub_agents: [{ agent_id: "agent-7", title: "README" }],
      questions: ["Which license?"],
    });
  });

  it("speaks each sub-agent report and each new question once", async () => {
    const f = fakeReliant();
    const news: string[] = [];
    const delegate = delegateFor(f, (t) => news.push(t));
    f.runRequests(() => ({ content: "Spawned \"README\" as agent_id: agent-7 (status: running)" }));
    await createVoiceTools(delegate).run("spawn", '{"preset":"general","prompt":"x"}');
    expect(f.msgs[0].contentBlocks[0].content?.startsWith(RELAY_PREFIX)).toBe(true);

    f.add({
      role: MessageRole.USER,
      sender: create(MessageSenderSchema, { threadId: "agent-7", title: "README", kind: AgentMessageKind.COMPLETION, subject: "README added and pushed" }),
      blocks: [{ type: ContentBlockType.TEXT, content: "long report" }],
    });
    f.add({ role: MessageRole.USER, thread: "agent-7", sender: create(MessageSenderSchema, { kind: AgentMessageKind.COMPLETION, title: "nested" }), blocks: [] });
    f.questions.push(create(QuestionInfoSchema, { questionId: "q1", metadata: JSON.stringify({ type: "ask_user", questions: [{ question: "Which license?" }] }) }));
    await delegate.poll();
    await delegate.poll();
    expect(news).toEqual(["README finished: README added and pushed", "A sub-agent has a question for you: Which license? (answer it in the app)."]);
  });

  // What a live run writes (seen on the dev stack): no sender row reaches the
  // delegate's thread, only Reliant's system line and then the delegate's answer.
  it("speaks a sub-agent's end from the system line, once the delegate has answered it", async () => {
    const f = fakeReliant();
    const news: string[] = [];
    const delegate = delegateFor(f, (t) => news.push(t));
    f.runRequests(() => ({ content: "Spawned \"ocean poem\" as agent_id: agent-9 (status: running)" }));
    await createVoiceTools(delegate).run("spawn", '{"preset":"general","prompt":"x"}');

    f.add({ role: MessageRole.SYSTEM, blocks: [{ type: ContentBlockType.TEXT, content: 'spawn "ocean poem" completed' }] });
    await delegate.poll();
    expect(news).toEqual([]);

    f.add({ role: MessageRole.ASSISTANT, blocks: [{ type: ContentBlockType.TEXT, content: "The poem is done: the tide writes secrets in foam." }] });
    await delegate.poll();
    await delegate.poll();
    expect(news).toEqual(["ocean poem finished: The poem is done: the tide writes secrets in foam."]);
  });
});
