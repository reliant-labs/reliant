// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: the real chat behind a voice call.
 *
 * Reliant's spawn, spawn_send, spawn_status and spawn_stop run only inside a
 * chat's workflow (spawn is built by call_llm from the node's presets and
 * started by the parent's workflow; the spawn_* tools act on the calling
 * thread's own sub-agents). So the call is backed by a real chat, started
 * through the ordinary StartChat path on the builtin agent workflow, on the
 * voice think tag's model, offered exactly those four tools (`spawn` from the
 * standard spawn presets). It is the DELEGATE: the voice model's tool call
 * goes into it as a message (SendMessage — the existing delivery into a
 * thread, which also wakes a loop parked on its sub-agents), the delegate
 * makes that one call, and Reliant's own executor runs it. The result is read
 * back from the chat's history (ListMessages, GetToolResult).
 *
 * Every piece is an existing RPC; nothing here defines or runs a Reliant
 * tool. Sub-agent reports reach the delegate's thread as agent messages
 * (sender.kind COMPLETION / FAILED / CANCELLED) and their questions as
 * pending questions; poll() turns each new one into a spoken update.
 *
 * One delegate per project, started on the first call that needs it, so a
 * call that never delegates starts no chat.
 */

import type { Client } from "@connectrpc/connect";
import {
  AgentMessageKind,
  ChatActivity,
  ContentBlockType,
  MessageRole,
  StreamingState,
  type ChatService,
  type Message,
} from "../../gen/reliant/v1/chat_pb";
import type { ProjectService, Project } from "../../gen/reliant/v1/project_pb";
import type { QuestionService, QuestionInfo } from "../../gen/reliant/v1/question_pb";
import { buildWorkflowParamsPayload } from "../../hooks/chat-model";
import { askUserQuestionItems } from "../Chat/askUserUtils";

export interface DelegateClients {
  chat: Pick<Client<typeof ChatService>, "startChat" | "sendMessage" | "listMessages" | "getToolResult" | "getChat">;
  projects: Pick<Client<typeof ProjectService>, "listProjects">;
  questions: Pick<Client<typeof QuestionService>, "listPendingQuestions">;
}

/** The Reliant tools the delegate runs for the voice model. */
export const RELAYED_TOOLS = ["spawn", "spawn_send", "spawn_status", "spawn_stop"] as const;
export type RelayedTool = (typeof RELAYED_TOOLS)[number];

/** The delegate's tools input: spawn itself comes from spawn_presets. */
export const DELEGATE_TOOLS = ["spawn_send", "spawn_status", "spawn_stop"];

/** Marks a message the voice call sent, so its thread is the delegate's root. */
export const RELAY_PREFIX = "Voice call request:";

export const DELEGATE_SYSTEM_PROMPT = `You are the delegate of a live voice call. The voice agent the user is talking to cannot run Reliant's sub-agent tools itself, so it sends you each tool call it wants made.

Each message that starts with "${RELAY_PREFIX}" names ONE tool and its arguments. Make exactly that one tool call with exactly those arguments (fill a required field you were not given, such as spawn_send's subject, briefly from the message), then reply with one short plain sentence. Never do the work yourself, never call any other tool, never add anything.

When one of your sub-agents finishes, fails or asks something, the voice call tells the user itself: reply with one short sentence and call no tool.`;

export interface DelegateOptions {
  /** The voice think tag; the delegate runs on its model. */
  thinkTag: string;
  /** Called with each spoken update (sub-agent report or question). */
  onNews?: (text: string) => void;
  /** How long a relayed call waits for its result (under the server's 20 s tool timeout). */
  resultTimeoutMs?: number;
  pollMs?: number;
  newId?: () => string;
  sleep?: (ms: number) => Promise<void>;
  now?: () => number;
}

interface Delegate {
  chatId: string;
  project: string;
  rootThread: string | null;
  lastReportSeq: bigint;
  questionsSeen: Set<string>;
  agents: Map<string, string>; // agent_id → title
}

function clip(text: string, max: number): string {
  const flat = text.replace(/\s+/g, " ").trim();
  return flat.length <= max ? flat : `${flat.slice(0, max - 1)}…`;
}

function errorAnswer(message: string): string {
  return JSON.stringify({ error: message });
}

/** The question texts of an ask_user QuestionInfo. */
export function questionText(q: QuestionInfo): string {
  const items = askUserQuestionItems(q.metadata);
  if (items && items.length > 0) return items.map((i) => i.question).join(" / ");
  return "(a question with no text)";
}

/** The message that asks the delegate to make one call. */
export function relayMessage(tool: RelayedTool, args: Record<string, unknown>): string {
  return `${RELAY_PREFIX} call \`${tool}\` with ${JSON.stringify(args)}`;
}

const SPAWNED = /agent_id: ([\w-]+)/;

/** The line Reliant writes into a parent's thread when its sub-agent ends (drain_agent_messages.go spawnNotification). */
const SPAWN_REPORT = /^spawn "(.+)" (completed|failed|cancelled)$/;

function textOf(m: Message): string {
  return m.contentBlocks
    .filter((b) => b.type === ContentBlockType.TEXT && b.content)
    .map((b) => b.content ?? "")
    .join(" ")
    .trim();
}

export function createDelegate(clients: DelegateClients, opts: DelegateOptions) {
  const delegates = new Map<string, Delegate>(); // project id → delegate
  const sleep = opts.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const now = opts.now ?? (() => Date.now());
  const pollMs = opts.pollMs ?? 400;
  const resultTimeoutMs = opts.resultTimeoutMs ?? 15_000;
  let projectsCache: Project[] | null = null;

  async function projects(): Promise<Project[]> {
    if (!projectsCache) projectsCache = (await clients.projects.listProjects({ limit: 100 })).projects;
    return projectsCache;
  }

  async function resolveProject(ref: string | undefined): Promise<Project | string> {
    const all = await projects();
    if (all.length === 0) return "The user has no projects yet.";
    const wanted = (ref ?? "").trim().toLowerCase();
    if (!wanted) {
      // A call that already delegates keeps its project; else the most recently active one.
      const first = delegates.values().next().value as Delegate | undefined;
      const current = first && all.find((p) => p.id === first.project);
      return current ?? [...all].sort((a, b) => (b.lastActive || "").localeCompare(a.lastActive || ""))[0];
    }
    const hit =
      all.find((p) => p.id === ref) ??
      all.find((p) => p.name.toLowerCase() === wanted) ??
      all.find((p) => p.name.toLowerCase().includes(wanted));
    return hit ?? `No project matches "${ref}". Projects: ${all.map((p) => p.name).slice(0, 10).join(", ")}.`;
  }

  /** The delegate's history, oldest first (its root thread once known). */
  async function history(d: Delegate, recent = 30): Promise<Message[]> {
    const res = await clients.chat.listMessages({ chatId: d.chatId, recent, ...(d.rootThread ? { threadId: d.rootThread } : {}) });
    const msgs = [...res.messages].sort((a, b) => (a.seq < b.seq ? -1 : a.seq > b.seq ? 1 : 0));
    if (!d.rootThread) {
      const ours = msgs.find((m) => m.role === MessageRole.USER && textOf(m).startsWith(RELAY_PREFIX));
      if (ours) d.rootThread = ours.thread;
    }
    return d.rootThread ? msgs.filter((m) => m.thread === d.rootThread) : msgs;
  }

  /** Sends text into the project's delegate, starting it on first use. */
  async function deliver(project: Project, text: string): Promise<{ d: Delegate; baseline: bigint }> {
    const existing = delegates.get(project.id);
    const clientMessageId = (opts.newId ?? (() => crypto.randomUUID()))();
    if (existing) {
      const before = await history(existing, 1);
      const baseline = before.length ? before[before.length - 1].seq : 0n;
      await clients.chat.sendMessage({ chatId: existing.chatId, messages: [{ role: MessageRole.USER, content: text }], clientMessageId });
      return { d: existing, baseline };
    }
    const res = await clients.chat.startChat({
      projectId: project.id,
      title: "Voice call",
      workflow: "builtin://agent",
      workflowParams: buildWorkflowParamsPayload({
        model: { tags: [opts.thinkTag] },
        tools: DELEGATE_TOOLS,
        mode: "auto",
        system_prompt: DELEGATE_SYSTEM_PROMPT,
      }),
      messages: [{ role: MessageRole.USER, content: text }],
      clientMessageId,
    });
    if (!res.chat) throw new Error("the delegate chat did not start");
    const d: Delegate = {
      chatId: res.chat.id,
      project: project.id,
      rootThread: null,
      lastReportSeq: 0n,
      questionsSeen: new Set(),
      agents: new Map(),
    };
    delegates.set(project.id, d);
    return { d, baseline: 0n };
  }

  /**
   * The result of the delegate's call to `tool` after baseline: the tool
   * result Reliant's executor wrote, or the delegate's text when it made no
   * call, or null while neither has happened.
   */
  async function resultAfter(d: Delegate, tool: RelayedTool, baseline: bigint): Promise<{ content: string; isError: boolean } | null> {
    const msgs = (await history(d)).filter((m) => m.seq > baseline);
    for (const m of msgs) {
      const call = m.contentBlocks.find((b) => b.type === ContentBlockType.TOOL_CALL && b.toolName === tool);
      if (!call?.toolCallId) continue;
      for (const r of msgs) {
        const block = r.contentBlocks.find((b) => b.type === ContentBlockType.TOOL_RESULT && b.toolCallId === call.toolCallId);
        if (!block) continue;
        if (block.content && !block.bodyElided && !block.truncated) return { content: block.content, isError: block.isError ?? false };
        const full = await clients.chat.getToolResult({ chatId: d.chatId, toolCallId: call.toolCallId });
        return { content: full.content, isError: full.isError };
      }
      return null; // called, not answered yet
    }
    const reply = msgs.find((m) => m.role === MessageRole.ASSISTANT && textOf(m) && m.streamingState !== StreamingState.STREAMING);
    if (reply && !msgs.some((m) => m.contentBlocks.some((b) => b.type === ContentBlockType.TOOL_CALL))) {
      return { content: `The delegate made no ${tool} call: ${clip(textOf(reply), 300)}`, isError: true };
    }
    return null;
  }

  async function relay(tool: RelayedTool, args: Record<string, unknown>): Promise<string> {
    const { project: projectRef, ...toolArgs } = args;
    const project = await resolveProject(typeof projectRef === "string" ? projectRef : undefined);
    if (typeof project === "string") return errorAnswer(project);
    const { d, baseline } = await deliver(project, relayMessage(tool, toolArgs));
    const deadline = now() + resultTimeoutMs;
    while (now() < deadline) {
      await sleep(pollMs);
      const result = await resultAfter(d, tool, baseline);
      if (!result) continue;
      if (result.isError) return errorAnswer(clip(result.content, 600));
      const spawned = tool === "spawn" ? SPAWNED.exec(result.content) : null;
      if (spawned) d.agents.set(spawned[1], typeof toolArgs.title === "string" ? toolArgs.title : clip(String(toolArgs.prompt ?? ""), 60));
      return JSON.stringify({ ok: true, project: project.name, result: clip(result.content.replace(/<system>[\s\S]*?<\/system>/g, ""), 600) });
    }
    // Delivered, not confirmed: a first call also waits for the chat's machine.
    return JSON.stringify({ ok: true, pending: true, project: project.name, note: `Reliant has the ${tool} request; it has not confirmed it yet.` });
  }

  /** call_status: this call's delegated work, from existing RPCs only. */
  async function status(): Promise<string> {
    if (delegates.size === 0) return JSON.stringify({ delegated: false, note: "Nothing has been started in this call." });
    const out = [];
    for (const d of delegates.values()) {
      const [chat, questions, msgs] = await Promise.all([
        clients.chat.getChat({ chatId: d.chatId }),
        clients.questions.listPendingQuestions({ chatId: d.chatId }),
        history(d),
      ]);
      const reports = msgs
        .filter((m) => m.sender && m.sender.kind !== AgentMessageKind.UNSPECIFIED)
        .slice(-5)
        .map((m) => ({ agent: m.sender?.title || m.sender?.threadId, kind: AgentMessageKind[m.sender?.kind ?? 0]?.toLowerCase(), about: clip(m.sender?.subject || textOf(m), 200) }));
      const projectName = (await projects()).find((p) => p.id === d.project)?.name ?? d.project;
      out.push({
        project: projectName,
        delegate: chat.chat?.activity === ChatActivity.RUNNING ? "working" : "idle",
        sub_agents_working: chat.chat?.workingThreads ?? 0,
        sub_agents: [...d.agents].map(([id, title]) => ({ agent_id: id, title })),
        recent_reports: reports,
        questions: questions.questions.map((q) => clip(questionText(q), 200)),
      });
    }
    return JSON.stringify({ delegated: true, work: out });
  }

  /** One look for new sub-agent reports and questions; each becomes a spoken update. */
  async function poll(): Promise<void> {
    for (const d of delegates.values()) {
      const msgs = await history(d);
      let seen = d.lastReportSeq;
      for (let i = 0; i < msgs.length; i++) {
        const m = msgs[i];
        if (m.seq <= d.lastReportSeq) continue;
        const kind = m.sender?.kind;
        if (kind === AgentMessageKind.COMPLETION || kind === AgentMessageKind.FAILED || kind === AgentMessageKind.CANCELLED) {
          const who = m.sender?.title || "A sub-agent";
          const verb = kind === AgentMessageKind.COMPLETION ? "finished" : kind === AgentMessageKind.FAILED ? "failed" : "was cancelled";
          const about = clip(m.sender?.subject || textOf(m), 220);
          opts.onNews?.(`${who} ${verb}${about ? `: ${about}` : "."}`);
        }
        // How a report actually reaches the delegate's own thread: Reliant's
        // drain writes a system line, `spawn "<title>" completed`, and the
        // delegate's model then answers with what the sub-agent reported. The
        // update is spoken once that answer exists, so it carries the result.
        const report = m.role === MessageRole.SYSTEM ? SPAWN_REPORT.exec(textOf(m)) : null;
        if (report) {
          const answer = msgs.slice(i + 1).find((r) => r.role === MessageRole.ASSISTANT && textOf(r) && r.streamingState !== StreamingState.STREAMING);
          if (!answer) break; // not answered yet: the next poll speaks it
          const verb = report[2] === "completed" ? "finished" : report[2] === "failed" ? "failed" : "was cancelled";
          opts.onNews?.(`${report[1]} ${verb}: ${clip(textOf(answer), 220)}`);
        }
        seen = m.seq;
      }
      d.lastReportSeq = seen;
      const q = await clients.questions.listPendingQuestions({ chatId: d.chatId });
      for (const question of q.questions) {
        if (d.questionsSeen.has(question.questionId)) continue;
        d.questionsSeen.add(question.questionId);
        opts.onNews?.(`A sub-agent has a question for you: ${clip(questionText(question), 220)} (answer it in the app).`);
      }
    }
  }

  return {
    relay,
    status,
    poll,
    projects,
    /** The chats backing this call (tests, the page). */
    chats(): string[] {
      return [...delegates.values()].map((d) => d.chatId);
    },
  };
}

export type DelegateChat = ReturnType<typeof createDelegate>;
