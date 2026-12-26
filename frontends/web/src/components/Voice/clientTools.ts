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
import { MessageRole, type Chat, type ChatService, type SendMessageResponse } from "../../gen/reliant/v1/chat_pb";
import type { FileSystemService } from "../../gen/reliant/v1/filesystem_pb";
import { InboxItemKind, type InboxItem, type InboxService } from "../../gen/reliant/v1/inbox_pb";
import { MemoryKind, MemoryScope, MemoryStatus, type MemoryService } from "../../gen/reliant/v1/memory_pb";
import type { ProjectService } from "../../gen/reliant/v1/project_pb";
import type { PullRequestCheck, PullRequestRecord, PullRequestRecordService } from "../../gen/reliant/v1/pull_request_record_pb";
import { gitHubRepoSlug } from "../Automations/oncallSetup";
import { gtmReviewTitle } from "../inbox/gtmReview";
import { activityOf, chatView } from "./chatView";
import type { ClientTool } from "./lightTools";
import { isUnsure, sendWhenHeard } from "./sendWhenHeard";
import { clip, untrustedBlock } from "./untrusted";
import { isSecretQuestionMetadata, VOICE_CHAT_TITLE_PREFIX } from "./voiceChat";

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
  projectId: string | null;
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
/** How far back a list of recent chats goes, and a search by the words of the titles. */
const RECENT_CHATS = 100;
const MAX_TITLES_A_DAY = 8;
const MAX_MEMORIES = 8;
const MAX_PULL_REQUESTS = 10;
const MAX_MATCHES_PER_FILE = 4;

const refused = (message: string) => ({ content: JSON.stringify({ error: message }), isError: true });
const text = (v: unknown) => (typeof v === "string" ? v.trim() : "");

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
    case "gtmReview":
      return gtmReviewTitle(p.value.count);
    case "automationLaunchFailed":
    case "automationRunPaused":
      return p.value.reason;
    default:
      return "";
  }
}

function inboxLine(item: InboxItem, since: string): string {
  const kind = InboxItemKind[item.kind]?.toLowerCase().replace(/_/g, " ") ?? "item";
  const name = item.chatTitle || item.triggerName || item.workflowName || item.projectName;
  const detail = clip(inboxDetail(item), 200);
  return `- ${kind}${name ? `: "${clip(name, 120)}"` : ""}${item.chatId ? ` (chat_id ${item.chatId})` : ""}${detail ? `: ${detail}` : ""}; since ${since}`;
}

/** The first `max` of `items`, and how many more there are. */
const some = (items: string[], max: number) => `${items.slice(0, max).join(", ")}${items.length > max ? ` and ${items.length - max} more` : ""}`;

const FAILED = new Set(["failure", "timed_out", "cancelled", "action_required", "startup_failure"]);

function checksLine(checks: PullRequestCheck[]): string {
  if (checks.length === 0) return "no checks seen";
  const red = checks.filter((c) => FAILED.has(c.conclusion)).map((c) => clip(c.name, 60));
  const running = checks.filter((c) => c.status !== "completed").length;
  if (red.length > 0) return `${red.length} of ${checks.length} checks failing: ${some(red, 5)}`;
  return running > 0 ? `${running} of ${checks.length} checks still running, none failing` : `all ${checks.length} checks finished, none failing`;
}

function prLine(r: PullRequestRecord): string {
  return `- #${r.number} "${clip(r.title, 140)}" by ${r.authorLogin}: ${r.state}${r.draft ? ", draft" : ""}; ${checksLine(r.checks)}${r.labels.length > 0 ? `; labels ${some(r.labels, 6)}` : ""}`;
}

export function createClientTools(clients: ClientToolClients, opts: ClientToolsOptions): Record<string, ClientTool> {
  const newId = opts.newId ?? (() => crypto.randomUUID());
  const now = opts.now ?? (() => Date.now());
  const sleep = opts.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const read = (label: string, body: string, none: string) => ({ content: body.trim() ? untrustedBlock(label, body, MAX_CHARS) : none });
  /**
   * A list, as many of its whole lines as fit. `leftOut` is told how many
   * those are and says what is not shown, or "": a list that is cut without a
   * word is taken for all there is.
   */
  const list = (label: string, lines: string[], none: string, leftOut: (shown: number) => string) => {
    let size = 0;
    const fit = lines.filter((line, i) => (size += line.length + (i > 0 ? 1 : 0)) <= MAX_CHARS);
    const rest = leftOut(fit.length);
    return { content: [fit.length > 0 ? untrustedBlock(label, fit.join("\n"), MAX_CHARS) : none, rest].filter(Boolean).join("\n") };
  };

  /** The person's day `at` falls on, in their own time zone (the one the prompt names), as they would say it. */
  function dayOf(at: Date): string {
    const today = new Date(now());
    const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
    const part = (o: Intl.DateTimeFormatOptions) => at.toLocaleDateString("en-GB", o);
    const day = `${part({ weekday: "long" })} ${part({ day: "numeric", month: "long" })}${at.getFullYear() === today.getFullYear() ? "" : ` ${at.getFullYear()}`}`;
    if (at.toDateString() === today.toDateString()) return `today, ${day}`;
    return at.toDateString() === yesterday.toDateString() ? `yesterday, ${day}` : day;
  }

  /** A server's time as the person's day, their time of day, or both. */
  function when(time: string, show: "day" | "clock" | "both" = "both"): string {
    const at = new Date(time);
    if (Number.isNaN(at.getTime())) return "an unknown time";
    const clock = `at ${at.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })}`;
    return show === "clock" ? clock : show === "day" ? dayOf(at) : `${dayOf(at)} ${clock}`;
  }

  /** `underItsDay`: the day is the heading above it. */
  const chatLine = (chat: Chat, underItsDay = false) =>
    `- "${clip(chat.title || "Untitled chat", 120)}" (chat_id ${chat.id}): ${activityOf(chat)}; last active ${when(chat.lastActive, underItsDay ? "clock" : "both")}`;

  /** The recent chats without the call's own, newest first, and whether there are older ones. */
  async function recentChats(own: string | null): Promise<{ chats: Chat[]; more: boolean }> {
    // Room for the call's own chat, and for one that is not shown: it says that there are more.
    const chats = (await clients.chat.listChats({ projectId: "", limit: RECENT_CHATS + 2 }, RPC)).chats.filter((c) => c.id !== own);
    return { chats: chats.slice(0, RECENT_CHATS), more: chats.length > RECENT_CHATS };
  }

  /** The chats that match, best first, without the call's own. `onlyRecent`: older ones were not looked through. */
  async function findChats(query: string, own: string | null): Promise<{ chats: Chat[]; onlyRecent: boolean }> {
    const found = (await clients.chat.searchChats({ projectId: "", query, limit: MAX_CHATS + 2 }, RPC)).chats;
    const words = query.toLowerCase().split(/\W+/).filter((w) => w.length > 2 && w !== "chat");
    if (found.length > 0 || words.length === 0) return { chats: found.filter((c) => c.id !== own), onlyRecent: false };
    // The search finds the phrase as said; a person rarely says a title as it is written.
    const recent = await recentChats(own);
    const score = (c: Chat) => words.filter((w) => c.title.toLowerCase().includes(w)).length;
    const chats = recent.chats.map((c) => ({ c, s: score(c) })).filter((x) => x.s > 0).sort((a, b) => b.s - a.s).map((x) => x.c);
    return { chats, onlyRecent: recent.more };
  }

  /**
   * The recent chats under the days they were last active on: the newest in
   * full, the older ones by title alone. "What was I working on yesterday?" is
   * asked of this list. Every day is there with its count; titles are what
   * gives way, the oldest days' first.
   */
  function recentList(chats: Chat[], more: boolean) {
    const oldest = when(chats.at(-1)?.lastActive ?? "", "day");
    const days = new Map<string, { full: string[]; byTitle: Chat[] }>();
    chats.forEach((c, i) => {
      const name = when(c.lastActive, "day");
      const day = days.get(name) ?? { full: [], byTitle: [] };
      days.set(name, day);
      if (i < MAX_CHATS) day.full.push(chatLine(c, true));
      else day.byTitle.push(c);
    });
    const parts = [...days].map(([name, { full, byTitle }]) => {
      const n = full.length + byTitle.length;
      const heading = `${name}, ${more && name === oldest ? "at least " : ""}${n} ${n === 1 ? "chat" : "chats"}`;
      if (full.length === 0) return { lines: [heading], titlesAfter: ":\n- ", byTitle };
      return { lines: [`${heading}:`, ...full, ...(byTitle.length > 0 ? [`- ${byTitle.length} more`] : [])], titlesAfter: ": ", byTitle };
    });
    let room = MAX_CHARS - parts.flatMap((p) => p.lines).join("\n").length;
    const lines = parts.map((p) => {
      // A call's own title says nothing of what it was about.
      const isCall = (c: Chat) => c.title.startsWith(VOICE_CHAT_TITLE_PREFIX);
      const titles = [...p.byTitle.filter((c) => !isCall(c)), ...p.byTitle.filter(isCall)].map((c) => `"${clip(c.title || "Untitled chat", 60)}"`);
      let named = "";
      for (let n = Math.min(titles.length, MAX_TITLES_A_DAY); n > 0 && !named; n--) if (some(titles, n).length + p.titlesAfter.length <= room) named = `${p.titlesAfter}${some(titles, n)}`;
      room -= named.length;
      return `${p.lines.join("\n")}${named}`;
    });
    return list("Chats", lines, "No chat matches.", () =>
      [
        chats.length > MAX_CHATS ? `The ${MAX_CHATS} most recently active chats are shown in full, the older ones by day with titles only; to get the chat_id of one, search for words from its title.` : "",
        more ? `This is not all of the user's chats: only the ${chats.length} most recently active, back to ${oldest}. There are older ones, so never say there are none from then or earlier.` : "",
      ].filter(Boolean).join(" "),
    );
  }

  return {
    async whats_waiting() {
      const res = await clients.inbox.listInbox({ limit: 20 }, RPC);
      return list(`Inbox, ${res.blockingCount} blocking a run`, res.items.map((item) => inboxLine(item, when(item.waitingSince))), "Nothing is waiting for the user.", (shown) =>
        res.truncated || shown < res.items.length ? `Not the whole Inbox: only ${shown} items are shown, the most pressing first. There are more.` : "",
      );
    },

    async find_chats(args) {
      const own = await opts.chatId().catch(() => null);
      const query = text(args.query);
      if (!query) {
        const recent = await recentChats(own);
        return recentList(recent.chats, recent.more);
      }
      const { chats, onlyRecent } = await findChats(query, own);
      return list("Chats", chats.slice(0, MAX_CHATS).map((c) => chatLine(c)), "No chat matches.", (shown) =>
        [
          chats.length > shown ? `Not all of them: more chats match than the ${shown} shown.` : "",
          onlyRecent ? `Only the titles of the ${RECENT_CHATS} most recent chats were searched; older ones may match too.` : "",
        ].filter(Boolean).join(" "),
      );
    },

    async read_chat(args) {
      const chatId = text(args.chat_id);
      if (!chatId) return refused("chat_id is required: find the chat first.");
      const [chat, page] = await Promise.all([clients.chat.getChat({ chatId }, RPC), clients.chat.listMessages({ chatId, threadId: chatId, recent: 20 }, RPC)]);
      return read("Chat", chatView(chat.chat, page.messages, MAX_CHARS - 100, page.hasMore), "The chat has no messages.");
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
      const res = await clients.memory.recall({ query: text(args.query), chatId, threadId: chatId, limit: MAX_MEMORIES }, RPC);
      // Not asked for one more, as for chats: the server notes what is recalled as used.
      return list("Memory", res.memories.map((m) => `- ${clip(m.subject, 120)}: ${clip(m.body, 500)}`), "Nothing is remembered about that.", (shown) =>
        res.memories.length >= MAX_MEMORIES || shown < res.memories.length ? `Only the ${shown} closest memories are shown; there may be more. More words in the query narrow it.` : "",
      );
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
      if (!opts.projectId) return refused("This call has no project. Start a call in a project to check its pull requests.");
      const project = (await clients.projects.getProject({ projectId: opts.projectId }, RPC)).project;
      const repository = gitHubRepoSlug(project?.remoteUrl ?? "");
      if (!repository) return refused("This project has no GitHub repository.");
      const number = typeof args.number === "number" ? args.number : Number.parseInt(text(args.number), 10);
      if (Number.isInteger(number) && number > 0) {
        try {
          const { record } = await clients.pullRequests.getPullRequestRecord({ repository, number }, RPC);
          return read(`Pull request in ${repository}`, record ? prLine(record) : "", `Reliant has no record of pull request ${number}.`);
        } catch (err) {
          if (err instanceof ConnectError && err.code === Code.NotFound) return refused(`Reliant has no record of pull request ${number} in ${repository}.`);
          throw err;
        }
      }
      const { records, nextPageToken } = await clients.pullRequests.listPullRequestRecords({ repository, state: "open", pageSize: 200 }, RPC);
      const newest = [...records].sort((a, b) => b.number - a.number).slice(0, MAX_PULL_REQUESTS);
      const count = `${records.length}${nextPageToken ? " or more" : ""}`;
      return list(`${count} open pull requests in ${repository}, newest first`, newest.map(prLine), `No pull request is open in ${repository}.`, (shown) =>
        records.length > shown ? `Not all of them: ${shown} of the ${count} open pull requests are shown. Ask for any other by its number.` : "",
      );
    },

    async search_files(args) {
      if (!opts.projectId) return refused("This call has no project. Start a call in a project to search its files.");
      const query = text(args.query);
      if (!query) return refused("query is required.");
      const res = await clients.files.searchFiles({ projectId: opts.projectId, chatId: await opts.chatId(), query, maxResults: 30, contextLines: 0 }, RPC);
      const lines = res.results.flatMap((r) => r.matches.slice(0, MAX_MATCHES_PER_FILE).map((m) => `${r.path}:${m.lineNumber}: ${clip(m.lineContent, 200)}`));
      return list(`${res.totalMatches}${res.truncated ? " or more" : ""} matches`, lines, "Nothing in this project matches.", (shown) =>
        res.truncated || shown < res.totalMatches ? `Not all of them: only ${shown} matches are shown, at most ${MAX_MATCHES_PER_FILE} of each file. A longer query narrows it.` : "",
      );
    },

    async read_file(args) {
      if (!opts.projectId) return refused("This call has no project. Start a call in a project to read its files.");
      const path = text(args.path);
      if (!path) return refused("path is required.");
      const res = await clients.files.getFileContent({ projectId: opts.projectId, chatId: await opts.chatId(), path }, RPC);
      return read(`File ${clip(path, 200)}`, res.content, "The file is empty.");
    },
  };
}
