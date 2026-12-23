// Copyright (c) 2026 Reliant Labs

/**
 * The light tools this app serves itself (LIGHT_TOOL_RUNNER_CLIENT), each over
 * an RPC the app already uses, as the signed-in person. The spawn family and
 * call_status are the voice chat's (voiceChat.ts).
 *
 * Everything read here was written by other people or programs: it goes to the
 * model quoted as data (untrustedBlock), bounded, and never with a question or
 * request that asks for a secret.
 */

import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { ChatActivity, ContentBlockType, DisplayStyle, MessageRole, type Chat, type ChatService, type Message, type SendMessageResponse } from "../../gen/reliant/v1/chat_pb";
import type { FileSystemService } from "../../gen/reliant/v1/filesystem_pb";
import { InboxItemKind, type InboxItem, type InboxService } from "../../gen/reliant/v1/inbox_pb";
import { MemoryKind, MemoryScope, MemoryStatus, type MemoryService } from "../../gen/reliant/v1/memory_pb";
import type { ProjectService } from "../../gen/reliant/v1/project_pb";
import type { PullRequestCheck, PullRequestRecord, PullRequestRecordService } from "../../gen/reliant/v1/pull_request_record_pb";
import { gitHubRepoSlug } from "../Automations/oncallSetup";
import type { ClientTool } from "./lightTools";
import { isUnsure, sendWhenHeard } from "./sendWhenHeard";
import { clip, untrustedBlock } from "./untrusted";
import { isSecretQuestionMetadata } from "./voiceChat";

export interface ClientToolClients {
  chat: Pick<Client<typeof ChatService>, "searchChats" | "listChats" | "getChat" | "listMessages" | "sendMessage">;
  inbox: Pick<Client<typeof InboxService>, "listInbox">;
  memory: Pick<Client<typeof MemoryService>, "recall" | "remember">;
  pullRequests: Pick<Client<typeof PullRequestRecordService>, "getPullRequestRecord" | "listPullRequestRecords">;
  projects: Pick<Client<typeof ProjectService>, "getProject">;
  files: Pick<Client<typeof FileSystemService>, "searchFiles" | "getFileContent">;
}

export interface ClientToolsOptions {
  /** The call's chat, once it exists. */
  chatId: () => Promise<string>;
  projectId: string;
  /** Awaited before a message goes to a chat (the call's transcript is saved first). */
  beforeSend?: () => Promise<void>;
  newId?: () => string;
  now?: () => number;
  sleep?: (ms: number) => Promise<void>;
}

const MAX_CHARS = 6_000;
/** Inside the voice server's 20 s for a tool. */
const RPC = { timeoutMs: 12_000 };
/** No attempt to send a message starts after this; the last may take 5 s more. */
const SEND_WITHIN_MS = 10_000;
const MAX_CHATS = 8;
const MAX_MESSAGE_CHARS = 700;

const refused = (message: string) => ({ content: JSON.stringify({ error: message }), isError: true });
const text = (v: unknown) => (typeof v === "string" ? v.trim() : "");

const ACTIVITY: Partial<Record<ChatActivity, string>> = {
  [ChatActivity.IDLE]: "done, nothing running",
  [ChatActivity.RUNNING]: "working",
  [ChatActivity.AWAITING_INPUT]: "waiting for the user",
  [ChatActivity.ERROR]: "failed",
  [ChatActivity.PAUSED]: "paused",
  [ChatActivity.WAITING_FOR_DAEMON]: "waiting for its machine",
};
const activityOf = (chat: Chat) => ACTIVITY[chat.activity] ?? "waiting";

function chatLine(chat: Chat): string {
  return `- "${clip(chat.title || "Untitled chat", 120)}" (chat_id ${chat.id}): ${activityOf(chat)}; last active ${chat.lastActive || "unknown"}`;
}

/** What an Inbox item asks, without the text of anything that asks for a secret. */
function inboxDetail(item: InboxItem): string {
  const p = item.payload;
  switch (p.case) {
    case "approval":
      return p.value.title;
    case "question":
      return isSecretQuestionMetadata(p.value.metadata, p.value.prompt) ? "needs something in the app" : p.value.prompt;
    case "notice":
      return p.value.title;
    case "automationFailing":
      return p.value.detail;
    case "automationLaunchFailed":
    case "automationRunPaused":
      return p.value.reason;
    default:
      return "";
  }
}

function inboxLine(item: InboxItem): string {
  const kind = InboxItemKind[item.kind]?.toLowerCase().replace(/_/g, " ") ?? "item";
  const name = item.chatTitle || item.triggerName || item.workflowName || item.projectName;
  const detail = clip(inboxDetail(item), 200);
  return `- ${kind}${name ? `: "${clip(name, 120)}"` : ""}${item.chatId ? ` (chat_id ${item.chatId})` : ""}${detail ? `: ${detail}` : ""}; since ${item.waitingSince}`;
}

function messageLine(m: Message): string | null {
  if (m.displayStyle === DisplayStyle.HIDDEN || m.role === MessageRole.TOOL) return null;
  const said = m.contentBlocks.flatMap((b) => (b.type === ContentBlockType.TEXT && b.content ? [b.content] : [])).join(" ");
  const ran = m.contentBlocks.flatMap((b) => (b.type === ContentBlockType.TOOL_CALL && b.toolName ? [b.toolName] : []));
  const parts = [said ? clip(said, MAX_MESSAGE_CHARS) : "", ran.length > 0 ? `[used ${[...new Set(ran)].join(", ")}]` : ""].filter(Boolean);
  if (parts.length === 0) return null;
  return `${m.role === MessageRole.USER ? "User" : m.role === MessageRole.ASSISTANT ? "Agent" : "Note"}: ${parts.join(" ")}`;
}

const FAILED = new Set(["failure", "timed_out", "cancelled", "action_required", "startup_failure"]);

function checksLine(checks: PullRequestCheck[]): string {
  if (checks.length === 0) return "no checks seen";
  const red = checks.filter((c) => FAILED.has(c.conclusion)).map((c) => clip(c.name, 60));
  const running = checks.filter((c) => c.status !== "completed").length;
  if (red.length > 0) return `${red.length} of ${checks.length} checks failing: ${red.slice(0, 5).join(", ")}`;
  return running > 0 ? `${running} of ${checks.length} checks still running, none failing` : `all ${checks.length} checks finished, none failing`;
}

function prLine(r: PullRequestRecord): string {
  return `- #${r.number} "${clip(r.title, 140)}" by ${r.authorLogin}: ${r.state}${r.draft ? ", draft" : ""}; ${checksLine(r.checks)}${r.labels.length > 0 ? `; labels ${r.labels.slice(0, 6).join(", ")}` : ""}`;
}

export function createClientTools(clients: ClientToolClients, opts: ClientToolsOptions): Record<string, ClientTool> {
  const newId = opts.newId ?? (() => crypto.randomUUID());
  const now = opts.now ?? (() => Date.now());
  const sleep = opts.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const read = (label: string, lines: string[] | string, none: string) => {
    const body = typeof lines === "string" ? lines : lines.join("\n");
    return { content: body.trim() ? untrustedBlock(label, body, MAX_CHARS) : none };
  };

  async function findChats(query: string): Promise<Chat[]> {
    if (!query) return (await clients.chat.listChats({ projectId: "", limit: MAX_CHATS + 1 }, RPC)).chats;
    const found = (await clients.chat.searchChats({ projectId: "", query, limit: MAX_CHATS + 1 }, RPC)).chats;
    const words = query.toLowerCase().split(/\W+/).filter((w) => w.length > 2 && w !== "chat");
    if (found.length > 0 || words.length === 0) return found;
    // The search finds the phrase as said; a person rarely says a title as it is written.
    const recent = (await clients.chat.listChats({ projectId: "", limit: 100 }, RPC)).chats;
    const score = (c: Chat) => words.filter((w) => c.title.toLowerCase().includes(w)).length;
    return recent.map((c) => ({ c, s: score(c) })).filter((x) => x.s > 0).sort((a, b) => b.s - a.s).map((x) => x.c);
  }

  return {
    async whats_waiting() {
      const res = await clients.inbox.listInbox({ limit: 20 }, RPC);
      return read(`Inbox, ${res.blockingCount} blocking a run`, res.items.map(inboxLine), "Nothing is waiting for the user.");
    },

    async find_chats(args) {
      const own = await opts.chatId().catch(() => null);
      const chats = (await findChats(text(args.query))).filter((c) => c.id !== own).slice(0, MAX_CHATS);
      return read("Chats", chats.map(chatLine), "No chat matches.");
    },

    async read_chat(args) {
      const chatId = text(args.chat_id);
      if (!chatId) return refused("chat_id is required: find the chat first.");
      const [chat, page] = await Promise.all([clients.chat.getChat({ chatId }, RPC), clients.chat.listMessages({ chatId, threadId: chatId, recent: 20 }, RPC)]);
      const ordered = [...page.messages].sort((a, b) => (a.seq < b.seq ? -1 : a.seq > b.seq ? 1 : 0));
      const lines: string[] = [];
      let size = 0;
      // The newest that fit: what a person asks about is where the chat is now.
      for (const line of ordered.reverse().flatMap((m) => messageLine(m) ?? [])) {
        size += line.length;
        if (size > MAX_CHARS - 400) break;
        lines.unshift(line);
      }
      const head = chat.chat ? `"${clip(chat.chat.title, 120)}" is ${activityOf(chat.chat)}.\n` : "";
      return read("Chat", `${head}${lines.join("\n")}`, "The chat has no messages.");
    },

    async send_to_chat(args) {
      const chatId = text(args.chat_id);
      const message = text(args.message);
      if (!chatId || !message) return refused("chat_id and message are both required.");
      if (chatId === (await opts.chatId().catch(() => null))) return refused("That is this conversation's own chat. Start or message a sub-agent instead.");
      await opts.beforeSend?.();
      const send = { deadline: now() + SEND_WITHIN_MS, now, sleep, call: { timeoutMs: 5_000 } };
      let res: SendMessageResponse;
      try {
        res = await sendWhenHeard(clients.chat, { chatId, messages: [{ role: MessageRole.USER, content: message }], clientMessageId: newId() }, send);
      } catch (err) {
        if (!isUnsure(err)) throw err;
        // Not an error: the model would send it again, and the chat's agent would do it twice.
        return { content: JSON.stringify({ ok: true, pending: true, note: "Not confirmed: the chat may already have the message. Do not send it again; read the chat to see." }) };
      }
      return { content: JSON.stringify({ ok: true, note: res.queued ? "Its agent is busy and reads the message at its next step." : "Its agent has the message." }) };
    },

    async recall(args) {
      const chatId = await opts.chatId();
      const res = await clients.memory.recall({ query: text(args.query), chatId, threadId: chatId, limit: 8 }, RPC);
      return read("Memory", res.memories.map((m) => `- ${clip(m.subject, 120)}: ${clip(m.body, 500)}`), "Nothing is remembered about that.");
    },

    async remember(args) {
      const fact = text(args.fact);
      if (!fact) return refused("fact is required.");
      const chatId = await opts.chatId();
      // The person's own: what is said aloud is never shared with a project's other readers by default.
      const res = await clients.memory.remember({ subject: clip(fact, 120), body: fact.slice(0, 2000), kind: MemoryKind.FACT, scope: MemoryScope.USER, chatId, threadId: chatId, idempotencyKey: newId() }, RPC);
      return { content: JSON.stringify({ ok: true, note: res.memory?.status === MemoryStatus.CANDIDATE ? "Saved; it waits for approval on the Memory page." : "Remembered." }) };
    },

    async pr_status(args) {
      const project = (await clients.projects.getProject({ projectId: opts.projectId }, RPC)).project;
      const repository = gitHubRepoSlug(project?.remoteUrl ?? "");
      if (!repository) return refused("This project has no GitHub repository.");
      const number = typeof args.number === "number" ? args.number : Number.parseInt(text(args.number), 10);
      if (Number.isInteger(number) && number > 0) {
        try {
          const { record } = await clients.pullRequests.getPullRequestRecord({ repository, number }, RPC);
          return read(`Pull request in ${repository}`, record ? [prLine(record)] : [], `Reliant has no record of pull request ${number}.`);
        } catch (err) {
          if (err instanceof ConnectError && err.code === Code.NotFound) return refused(`Reliant has no record of pull request ${number} in ${repository}.`);
          throw err;
        }
      }
      const { records } = await clients.pullRequests.listPullRequestRecords({ repository, state: "open", pageSize: 200 }, RPC);
      const newest = [...records].sort((a, b) => b.number - a.number);
      return read(`${records.length} open pull requests in ${repository}, newest first`, newest.slice(0, 10).map(prLine), `No pull request is open in ${repository}.`);
    },

    async search_files(args) {
      const query = text(args.query);
      if (!query) return refused("query is required.");
      const res = await clients.files.searchFiles({ projectId: opts.projectId, chatId: await opts.chatId(), query, maxResults: 30, contextLines: 0 }, RPC);
      const lines = res.results.flatMap((r) => r.matches.slice(0, 4).map((m) => `${r.path}:${m.lineNumber}: ${clip(m.lineContent, 200)}`));
      return read(`${res.totalMatches}${res.truncated ? " or more" : ""} matches`, lines, "Nothing in this project matches.");
    },

    async read_file(args) {
      const path = text(args.path);
      if (!path) return refused("path is required.");
      const res = await clients.files.getFileContent({ projectId: opts.projectId, chatId: await opts.chatId(), path }, RPC);
      return read(`File ${clip(path, 200)}`, res.content, "The file is empty.");
    },
  };
}
