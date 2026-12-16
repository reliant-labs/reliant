// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: the agent's tools, run CLIENT-SIDE.
 *
 * Deepgram sends a FunctionCallRequest; the browser runs the tool through the
 * web app's own Connect clients (as the signed-in user, so every access check
 * is the server's usual one) and answers with a FunctionCallResponse whose
 * content is the string `run` returns. A tool never throws: a failure is a
 * `{"error": …}` answer the agent can say out loud.
 *
 * Deliberately light: no code, shell or approval tools. Anything substantive
 * goes through start_work_chat, which starts a normal chat on the user's
 * default model and returns at once. The three tools that change something
 * (send, start, stop) are `defer_until_eot`, so they never fire on a turn the
 * user had not finished.
 */

import type { Client } from "@connectrpc/connect";
import { ChatActivity, ContentBlockType, MessageRole, type ChatService, type Chat } from "../../gen/reliant/v1/chat_pb";
import type { ProjectService, Project } from "../../gen/reliant/v1/project_pb";
import type { QuestionService, QuestionInfo } from "../../gen/reliant/v1/question_pb";
import { askUserQuestionItems } from "../Chat/askUserUtils";
import type { AgentFunction } from "./voiceProtocol";

/** The RPCs the tools call (real clients, or fakes in tests). */
export interface VoiceToolClients {
  chat: Pick<Client<typeof ChatService>, "listChats" | "getChat" | "listMessages" | "sendMessage" | "startChat" | "pauseChat">;
  projects: Pick<Client<typeof ProjectService>, "listProjects">;
  questions: Pick<Client<typeof QuestionService>, "listPendingQuestions">;
}

export interface VoiceToolContext {
  /** A chat start_work_chat started: the call watches it to narrate its end. */
  onChatStarted?: (chat: { id: string; title: string }) => void;
  /** A UUID for StartChat's idempotency key. */
  newId?: () => string;
}

export const TOOL_NAMES = [
  "list_recent_chats",
  "get_chat_status",
  "list_pending_questions",
  "send_message_to_chat",
  "start_work_chat",
  "stop_chat",
] as const;
export type ToolName = (typeof TOOL_NAMES)[number];

const CHAT_REF = {
  type: "string",
  description: "The chat's id (from list_recent_chats), or a few words of its title.",
};

export const VOICE_TOOL_DEFINITIONS: AgentFunction[] = [
  {
    name: "list_recent_chats",
    description: "List the user's most recently active Reliant chats with their id, title, project and state.",
    parameters: {
      type: "object",
      properties: { limit: { type: "integer", description: "How many (default 8, max 20)." } },
    },
  },
  {
    name: "get_chat_status",
    description: "A short digest of one chat: whether it is working, finished, stopped or waiting for the user, and its latest messages.",
    parameters: { type: "object", properties: { chat: CHAT_REF }, required: ["chat"] },
  },
  {
    name: "list_pending_questions",
    description: "The questions Reliant agents are waiting for the user to answer (the inbox).",
    parameters: { type: "object", properties: {} },
  },
  {
    name: "send_message_to_chat",
    description: "Send the user's message to an existing chat, as if they typed it there.",
    parameters: {
      type: "object",
      properties: { chat: CHAT_REF, text: { type: "string", description: "The message, in the user's words." } },
      required: ["chat", "text"],
    },
    defer_until_eot: true,
  },
  {
    name: "start_work_chat",
    description:
      "Start a new Reliant chat that does real work (code, research, debugging, anything that takes more than a moment) on the user's default model. Returns at once; the chat keeps working and you will be told when it finishes or asks something.",
    parameters: {
      type: "object",
      properties: {
        goal: { type: "string", description: "What the chat should do, written as a clear instruction with every detail the user gave." },
        project: { type: "string", description: "Project name or id. Omit for the user's most recently active project." },
      },
      required: ["goal"],
    },
    defer_until_eot: true,
  },
  {
    name: "stop_chat",
    description: "Stop (pause) a chat that is working. It can be resumed later from the app.",
    parameters: { type: "object", properties: { chat: CHAT_REF }, required: ["chat"] },
    defer_until_eot: true,
  },
];

export function activityLabel(activity: ChatActivity): string {
  switch (activity) {
    case ChatActivity.RUNNING:
      return "working";
    case ChatActivity.AWAITING_INPUT:
      return "waiting for the user's answer";
    case ChatActivity.ERROR:
      return "stopped on an error";
    case ChatActivity.PAUSED:
      return "paused";
    case ChatActivity.WAITING_FOR_DAEMON:
      return "waiting for its machine";
    default:
      return "idle";
  }
}

function clip(text: string, max: number): string {
  const flat = text.replace(/\s+/g, " ").trim();
  return flat.length <= max ? flat : `${flat.slice(0, max - 1)}…`;
}

function chatTime(c: Chat): string {
  return c.lastMessageAt || c.updatedAt || c.createdAt || "";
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

/** The last user/assistant text messages of a chat, newest last. */
export async function latestMessages(
  clients: Pick<VoiceToolClients, "chat">,
  chatId: string,
  count: number,
): Promise<Array<{ role: "user" | "assistant"; text: string }>> {
  const res = await clients.chat.listMessages({ chatId, recent: Math.max(count * 3, 6) });
  const out: Array<{ role: "user" | "assistant"; text: string }> = [];
  for (const m of res.messages) {
    if (m.role !== MessageRole.USER && m.role !== MessageRole.ASSISTANT) continue;
    const text = m.contentBlocks
      .filter((b) => b.type === ContentBlockType.TEXT && b.content)
      .map((b) => b.content ?? "")
      .join(" ")
      .trim();
    if (!text) continue;
    out.push({ role: m.role === MessageRole.USER ? "user" : "assistant", text });
  }
  return out.slice(-count);
}

export function createVoiceTools(clients: VoiceToolClients, ctx: VoiceToolContext = {}) {
  let projectsCache: { at: number; projects: Project[] } | null = null;
  // Chats this call started: "the chat you just started" resolves to the newest.
  const started: Array<{ id: string; title: string }> = [];

  async function projects(): Promise<Project[]> {
    if (projectsCache && Date.now() - projectsCache.at < 60_000) return projectsCache.projects;
    const res = await clients.projects.listProjects({ limit: 100 });
    projectsCache = { at: Date.now(), projects: res.projects };
    return res.projects;
  }

  async function recentChats(limit: number): Promise<Chat[]> {
    const res = await clients.chat.listChats({ limit: Math.max(limit, 20) });
    return [...res.chats].sort((a, b) => chatTime(b).localeCompare(chatTime(a))).slice(0, limit);
  }

  /** A chat by id, else by title words; an ambiguous or unknown ref is an error string. */
  async function resolveChat(ref: string): Promise<Chat | string> {
    const wanted = (ref ?? "").trim();
    if (!wanted) return "Which chat? Give its id or part of its title.";
    const chats = await recentChats(50);
    const byId = chats.find((c) => c.id === wanted);
    if (byId) return byId;
    if (/^(the )?(one|chat) (i|you) (just )?started$|^(the )?(last|latest) (one|chat)$/i.test(wanted) && started.length > 0) {
      const last = started[started.length - 1];
      const hit = chats.find((c) => c.id === last.id);
      if (hit) return hit;
      const got = await clients.chat.getChat({ chatId: last.id });
      if (got.chat) return got.chat;
    }
    if (/^[0-9a-f-]{20,}$/i.test(wanted)) {
      try {
        const got = await clients.chat.getChat({ chatId: wanted });
        if (got.chat) return got.chat;
      } catch {
        // fall through to the title match
      }
    }
    const words = wanted.toLowerCase().split(/\W+/).filter((w) => w.length > 2);
    const scored = chats
      .map((c) => {
        const title = (c.title || "").toLowerCase();
        const score = title.includes(wanted.toLowerCase()) ? 100 : words.filter((w) => title.includes(w)).length;
        return { c, score };
      })
      .filter((s) => s.score > 0)
      .sort((a, b) => b.score - a.score);
    if (scored.length === 0) return `No recent chat matches "${wanted}".`;
    if (scored.length > 1 && scored[1].score === scored[0].score) {
      return `Several chats match "${wanted}": ${scored
        .slice(0, 4)
        .map((s) => `"${s.c.title}"`)
        .join(", ")}. Which one?`;
    }
    return scored[0].c;
  }

  async function resolveProject(ref: string | undefined): Promise<Project | string> {
    const all = await projects();
    if (all.length === 0) return "The user has no projects yet.";
    const wanted = (ref ?? "").trim().toLowerCase();
    if (!wanted) {
      // The project of the most recently active chat, else the most recently active project.
      const [latest] = await recentChats(1);
      const p = latest && all.find((x) => x.id === latest.projectId);
      return p ?? [...all].sort((a, b) => (b.lastActive || "").localeCompare(a.lastActive || ""))[0];
    }
    const hit =
      all.find((p) => p.id === ref) ??
      all.find((p) => p.name.toLowerCase() === wanted) ??
      all.find((p) => p.name.toLowerCase().includes(wanted));
    return hit ?? `No project matches "${ref}". Projects: ${all.map((p) => p.name).slice(0, 10).join(", ")}.`;
  }

  const handlers: Record<ToolName, (args: Record<string, unknown>) => Promise<string>> = {
    async list_recent_chats(args) {
      const limit = Math.min(Math.max(Number(args.limit) || 8, 1), 20);
      const [chats, ps] = await Promise.all([recentChats(limit), projects()]);
      const names = new Map(ps.map((p) => [p.id, p.name]));
      return JSON.stringify({
        chats: chats.map((c) => ({
          id: c.id,
          title: c.title || "(untitled)",
          project: names.get(c.projectId) ?? c.projectId,
          state: activityLabel(c.activity),
          last_active: chatTime(c),
        })),
      });
    },

    async get_chat_status(args) {
      const chat = await resolveChat(String(args.chat ?? ""));
      if (typeof chat === "string") return errorAnswer(chat);
      const [fresh, messages] = await Promise.all([clients.chat.getChat({ chatId: chat.id }), latestMessages(clients, chat.id, 4)]);
      const c = fresh.chat ?? chat;
      const out: Record<string, unknown> = {
        id: c.id,
        title: c.title || "(untitled)",
        state: activityLabel(c.activity),
        latest: messages.map((m) => ({ from: m.role, text: clip(m.text, 300) })),
      };
      if (c.activity === ChatActivity.AWAITING_INPUT) {
        const q = await clients.questions.listPendingQuestions({ chatId: c.id });
        out.waiting_on = q.questions.map(questionText);
      }
      return JSON.stringify(out);
    },

    async list_pending_questions() {
      const res = await clients.questions.listPendingQuestions({});
      const ids = [...new Set(res.questions.map((q) => q.chatId))];
      const chats = await recentChats(50);
      const titles = new Map(chats.filter((c) => ids.includes(c.id)).map((c) => [c.id, c.title]));
      return JSON.stringify({
        questions: res.questions.slice(0, 10).map((q) => ({
          chat_id: q.chatId,
          chat: titles.get(q.chatId) ?? "(a chat)",
          question: clip(questionText(q), 300),
          asked_at: q.createdAt,
        })),
        total: res.questions.length,
      });
    },

    async send_message_to_chat(args) {
      const text = String(args.text ?? "").trim();
      if (!text) return errorAnswer("There is no message to send.");
      const chat = await resolveChat(String(args.chat ?? ""));
      if (typeof chat === "string") return errorAnswer(chat);
      await clients.chat.sendMessage({ chatId: chat.id, messages: [{ role: MessageRole.USER, content: text }] });
      return JSON.stringify({ sent: true, chat: chat.title || chat.id });
    },

    async start_work_chat(args) {
      const goal = String(args.goal ?? "").trim();
      if (!goal) return errorAnswer("What should the new chat do?");
      const project = await resolveProject(typeof args.project === "string" ? args.project : undefined);
      if (typeof project === "string") return errorAnswer(project);
      const res = await clients.chat.startChat({
        projectId: project.id,
        title: clip(goal, 60),
        messages: [{ role: MessageRole.USER, content: goal }],
        clientMessageId: (ctx.newId ?? (() => crypto.randomUUID()))(),
      });
      const chat = res.chat;
      if (!chat) return errorAnswer("The chat did not start.");
      const entry = { id: chat.id, title: chat.title || clip(goal, 60) };
      started.push(entry);
      ctx.onChatStarted?.(entry);
      return JSON.stringify({ started: true, chat_id: chat.id, title: entry.title, project: project.name });
    },

    async stop_chat(args) {
      const chat = await resolveChat(String(args.chat ?? ""));
      if (typeof chat === "string") return errorAnswer(chat);
      await clients.chat.pauseChat({ chatId: chat.id });
      return JSON.stringify({ stopped: true, chat: chat.title || chat.id });
    },
  };

  return {
    definitions: VOICE_TOOL_DEFINITIONS,
    /** Run one call; `argsJson` is Deepgram's JSON-encoded arguments string. */
    async run(name: string, argsJson: string): Promise<string> {
      const handler = (handlers as Record<string, (a: Record<string, unknown>) => Promise<string>>)[name];
      if (!handler) return errorAnswer(`Unknown tool ${name}.`);
      let args: Record<string, unknown> = {};
      try {
        args = argsJson ? (JSON.parse(argsJson) as Record<string, unknown>) : {};
      } catch {
        return errorAnswer("The tool arguments were not valid JSON.");
      }
      try {
        return await handler(args);
      } catch (err) {
        return errorAnswer(err instanceof Error ? err.message : String(err));
      }
    },
    /** Project names for the system prompt. */
    projects,
  };
}

export type VoiceTools = ReturnType<typeof createVoiceTools>;
