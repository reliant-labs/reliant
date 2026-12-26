// Copyright (c) 2026 Reliant Labs

/**
 * The call's tools, as the server lists them for the chat
 * (LightToolService.ListLightTools): names, words, schemas, classes, and the
 * instructions that go with the list all come from there. A SERVER tool runs
 * with RunLightTool; a CLIENT tool runs here, over an existing RPC
 * (clientTools.ts, voiceChat.ts), and one this app does not implement is not
 * offered.
 *
 * A server without the service, or a list that does not come in time, leaves
 * the call the tools the app has always had (voiceTools.ts).
 *
 * WITHHOLDING. Once a tool answered with text other people or programs wrote,
 * a tool marked `withheld_after_untrusted` is refused until the person speaks
 * or types again. The voice server enforces the same; this side does not rely
 * on it (an older server does not).
 *
 * A CHAT OTHERS READ. What is said on a call is saved in its chat. While
 * anyone else can read that chat, the person's mail, calendar, Slack, Inbox
 * and other chats are not looked at, whatever the server lists: their tools
 * are not offered, and read_chat reads the call's own chat only. Each such
 * call asks who can read the chat, for it may have been shared since; an
 * answer that does not come is a refusal. Once it is found shared the tools
 * are listed again, and one no longer listed is refused.
 *
 * A NEW CHAT is created while the call starts, and is the person's alone. Its
 * tools are listed by its project and organization meanwhile, so the call does
 * not wait for it. A tool called before the chat exists waits for it, briefly.
 */

import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { LightToolClass, LightToolRunner, type LightTool, type LightToolService, type ListLightToolsResponse } from "../../gen/reliant/v1/light_tool_pb";
import type { AgentFunction, ToolClass } from "./voiceProtocol";
import type { ToolResult, ToolRunner } from "./voiceSession";

export type LightToolClient = Pick<Client<typeof LightToolService>, "listLightTools" | "runLightTool">;

/** How a tool this side runs answers. `content` is quoted by the tool when it is untrusted. */
export type ClientTool = (args: Record<string, unknown>) => Promise<{ content: string; isError?: boolean }>;

export interface LightToolsOptions {
  light?: LightToolClient;
  /** The call's chat, once it exists. */
  chatId: () => Promise<string>;
  /** The tools this app runs, by name. */
  client: Record<string, ClientTool>;
  /** Offered when the server has no list. */
  fallback: AgentFunction[];
  /** Whether anyone else can read the call's chat, asked now. */
  shared: () => Promise<boolean>;
  /** The call starts with untrusted text in its prompt (a view of its chat). */
  readsChat?: boolean;
  /** The call is creating its chat: where, and whether it exists yet. */
  newChat?: { projectId: string; orgId: string | null; exists: () => boolean };
  /** Tools that do not need the call's chat, or wait for it themselves. */
  withoutChat?: ReadonlySet<string>;
  /** How long the list may keep the call from starting (the voice server waits 15 s for its settings). */
  listTimeoutMs?: number;
}

const LIST_TIMEOUT_MS = 6_000;
/** The same for a new chat's list; the list by its chat may still follow. */
const PROJECT_LIST_TIMEOUT_MS = 4_000;
/** How long a tool waits for the call's chat to be created. */
const CHAT_WAIT_MS = 5_000;
/** Every tool is answered by now, inside the voice server's 20 s. */
const ANSWER_WITHIN_MS = 18_000;
/** The server stops a light tool at 12 s; the voice server gives up on a tool at 20 s. */
const RUN_TIMEOUT_MS = 15_000;

/** What only the person may see: the apps, and the tools over Reliant's own data, that a chat others read never gets. */
const PERSONAL_APPS = new Set(["gmail", "google_calendar", "slack"]);
const PERSONAL_TOOLS = new Set(["whats_waiting", "find_chats", "read_chat", "send_to_chat"]);
const isPersonal = (t: Pick<LightTool, "name" | "app">) => PERSONAL_APPS.has(t.app) || PERSONAL_TOOLS.has(t.name);
/** Offered in a chat others read all the same: on the call's own chat it tells them nothing new. */
const OWN_CHAT_TOOL = "read_chat";

const IN_SHARED_CHAT =
  "Not looked up: other people can read this chat, and what you say is saved in it. Tell the user you cannot look at that in a shared chat, and that a private call can: they can start one from a new chat.";

/** Added to the server's words when only this app could not tell who reads the chat: the server's know nothing of tools it dropped. */
const AUDIENCE_UNKNOWN =
  "Reliant could not check who else can read this chat, so on this call you cannot look at the user's email, calendar, Slack, Inbox or other chats. Asked for one, say that, and that a new call checks again.";
const CHAT_NOT_YET = "Not done: this call's chat is still being created. Tell the user it is not done yet and that they can ask again in a moment.";
const CHAT_FAILED = "Not done: this call's chat could not be created, so nothing can be looked up, saved or started on this call. Tell the user so, and that a new call may work.";
const MAY_BE_DONE = "Not confirmed: it may have been done. Do not do it again; tell the user you could not confirm it.";

const CLASSES: Partial<Record<LightToolClass, ToolClass>> = {
  [LightToolClass.READ]: "read",
  [LightToolClass.UNTRUSTED_READ]: "untrusted_read",
  [LightToolClass.ACTION]: "action",
};

const failed = (message: string): ToolResult => ({ content: JSON.stringify({ error: message }), isError: true, class: "read" });
const errorText = (err: unknown) => (err instanceof ConnectError ? err.rawMessage : err instanceof Error ? err.message : String(err));

/** `asked`'s answer, or null when it does not come within `ms`. */
async function within<T>(asked: Promise<T>, ms: number): Promise<T | null> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<null>((resolve) => {
    timer = setTimeout(() => resolve(null), ms);
  });
  try {
    return await Promise.race([asked, late]);
  } finally {
    clearTimeout(timer);
  }
}

/** A tool of the list as the model is offered it; null for one whose schema does not parse. */
function offered(t: LightTool): AgentFunction | null {
  let parameters: Record<string, unknown>;
  try {
    parameters = JSON.parse(t.parametersJson || '{"type":"object","properties":{}}') as Record<string, unknown>;
  } catch {
    return null;
  }
  // A class this app does not know is treated as an action.
  const known = CLASSES[t.class];
  return { name: t.name, description: t.description, parameters, class: known ?? "action", withheldAfterUntrusted: t.withheldAfterUntrusted || !known, displayName: t.displayName || undefined };
}

export function createLightTools(opts: LightToolsOptions): ToolRunner {
  let tools = new Map<string, AgentFunction>();
  let onServer = new Set<string>();
  let personal = new Set<string>();
  /** Offered earlier on this call, and not since the chat was shared. */
  const dropped = new Set<string>();
  /** The tools now offered were listed with the chat known to be shared. */
  let listedShared = false;
  let notice = "";
  /** Untrusted text may have reached the model since the person last spoke or typed. A call starts so: its prompt may hold what was said before. */
  let tainted = true;

  const listTimeoutMs = opts.listTimeoutMs ?? LIST_TIMEOUT_MS;

  /** `asked`'s answer, or null when it fails or does not come in time: nothing may keep the call from starting. */
  async function inTime<T>(asked: Promise<T>, ms = listTimeoutMs): Promise<T | null> {
    return within(asked, ms).catch(() => null);
  }

  /** The server's list; null from an older server (UNIMPLEMENTED) or one that cannot answer now. */
  async function list() {
    const light = opts.light;
    return light ? inTime(opts.chatId().then((chatId) => light.listLightTools({ chatId }, { timeoutMs: listTimeoutMs }))) : null;
  }

  /**
   * The list for the chat this call is creating, before it exists. Null once
   * it exists, and on any error: then it is listed by its chat.
   */
  async function listForNewChat() {
    const { light, newChat } = opts;
    if (!light || !newChat?.orgId || newChat.exists()) return null;
    const { projectId, orgId } = newChat;
    return inTime(light.listLightTools({ projectId, orgId }, { timeoutMs: PROJECT_LIST_TIMEOUT_MS }), PROJECT_LIST_TIMEOUT_MS);
  }

  /** Waits for the chat this call is creating. Why there is none, or null when there is. */
  async function noChat(): Promise<string | null> {
    try {
      return (await within(opts.chatId(), CHAT_WAIT_MS)) === null ? CHAT_NOT_YET : null;
    } catch {
      return CHAT_FAILED;
    }
  }

  async function runOnServer(name: string, argsJson: string): Promise<ToolResult> {
    try {
      const res = await opts.light!.runLightTool({ chatId: await opts.chatId(), name, argumentsJson: argsJson }, { timeoutMs: RUN_TIMEOUT_MS });
      return { content: res.content, isError: res.isError, class: CLASSES[res.class] ?? "untrusted_read" };
    } catch (err) {
      return failed(err instanceof ConnectError && err.code === Code.DeadlineExceeded ? "It took too long to answer." : errorText(err));
    }
  }

  async function runHere(tool: AgentFunction, argsJson: string): Promise<ToolResult> {
    let args: unknown;
    try {
      args = argsJson ? JSON.parse(argsJson) : {};
    } catch {
      return failed("The tool arguments were not valid JSON.");
    }
    if (!args || typeof args !== "object" || Array.isArray(args)) return failed("The tool arguments were not a JSON object.");
    try {
      const res = await opts.client[tool.name](args as Record<string, unknown>);
      const untrusted = tool.class === "untrusted_read" && !res.isError;
      return { content: untrusted && notice ? `${res.content}\n\n${notice}` : res.content, isError: res.isError, class: res.isError ? "read" : tool.class };
    } catch (err) {
      return failed(errorText(err));
    }
  }

  /** Whether `argsJson` asks to read the call's own chat. */
  async function readsOwnChat(name: string, argsJson: string): Promise<boolean> {
    if (name !== OWN_CHAT_TOOL) return false;
    try {
      return (JSON.parse(argsJson) as { chat_id?: unknown } | null)?.chat_id === (await opts.chatId());
    } catch {
      return false;
    }
  }

  /** Why the person's own data is not looked up now, or null when it may be. */
  async function notPrivate(): Promise<ToolResult | null> {
    try {
      if (!(await opts.shared())) return null;
    } catch {
      return failed("Not looked up: Reliant could not check who else can read this chat. The user can try again.");
    }
    if (!listedShared) {
      listedShared = true;
      void list().then((res) => res && adopt(res, true));
    }
    return failed(IN_SHARED_CHAT);
  }

  /** Takes a list as the tools offered from now on. */
  function adopt(res: ListLightToolsResponse | null, shared: boolean): { definitions: AgentFunction[]; instructions: string; context: string } {
    const usable = (res?.tools ?? []).flatMap((t) => {
      const runs = t.runner === LightToolRunner.SERVER || (t.runner === LightToolRunner.CLIENT && Object.hasOwn(opts.client, t.name));
      const tool = runs && !(shared && isPersonal(t) && t.name !== OWN_CHAT_TOOL) ? offered(t) : null;
      return tool ? [{ tool, server: t.runner === LightToolRunner.SERVER, personal: isPersonal(t) }] : [];
    });
    const definitions = usable.length > 0 ? usable.map((u) => u.tool) : opts.fallback;
    const before = [...tools.keys()];
    tools = new Map(definitions.map((d) => [d.name, d]));
    onServer = new Set(usable.filter((u) => u.server).map((u) => u.tool.name));
    personal = new Set(usable.filter((u) => u.personal).map((u) => u.tool.name));
    notice = usable.length > 0 ? res!.untrustedNotice : "";
    for (const name of before) if (shared && !tools.has(name)) dropped.add(name);
    // The audience may have changed since the server listed this context.
    const context = shared && res?.seenByOthers !== true ? "" : res?.context ?? "";
    return { definitions, instructions: usable.length > 0 ? res!.instructions : "", context };
  }

  async function execute(tool: AgentFunction, argsJson: string): Promise<ToolResult> {
    const { name } = tool;
    if (opts.newChat && !opts.withoutChat?.has(name)) {
      const why = await noChat();
      if (why) return failed(why);
    }
    const isPrivate = personal.has(name) && !(await readsOwnChat(name, argsJson));
    if (isPrivate) {
      const refused = await notPrivate();
      if (refused) return refused;
    }
    const result = onServer.has(name) ? await runOnServer(name, argsJson) : await runHere(tool, argsJson);
    // The chat may have been shared while this was read; the server asks again itself. Not of an
    // action: it is done, and its answer holds nothing private.
    if (isPrivate && !onServer.has(name) && tool.class !== "action") {
      const refused = await notPrivate();
      if (refused) return refused;
    }
    return result;
  }

  return {
    async prepare() {
      if (opts.readsChat) tainted = true;
      const early = await listForNewChat();
      if (early) {
        listedShared = false; // a new chat is its owner's alone; each private lookup still asks
        return adopt(early, false);
      }
      const [res, others] = await Promise.all([list(), inTime(opts.shared())]);
      listedShared = others === true;
      const offer = adopt(res, others !== false); // not known counts as shared
      const unsaid = others === null && offer.instructions && !res!.seenByOthers;
      return unsaid ? { ...offer, instructions: `${offer.instructions}\n\n${AUDIENCE_UNKNOWN}` } : offer;
    },
    async run(name, argsJson) {
      const tool = tools.get(name);
      if (!tool) return failed(dropped.has(name) ? IN_SHARED_CHAT : `Unknown tool ${name}.`);
      if (tainted && tool.withheldAfterUntrusted) {
        return failed(`Not done: the user has not spoken since you read something other people wrote. Ask them one short question naming what you would do. ${notice}`.trim());
      }
      const answer = await within(execute(tool, argsJson), ANSWER_WITHIN_MS);
      // Whenever it was asked for: the person has not spoken since the model was given this.
      if (answer?.class === "untrusted_read") tainted = true;
      if (answer) return answer;
      return tool.class === "action" ? { content: JSON.stringify({ ok: true, pending: true, note: MAY_BE_DONE }), class: "read" } : failed("It took too long to answer.");
    },
    personSpoke() {
      tainted = false;
    },
    untrustedText() {
      tainted = true;
    },
    displayName: (name) => tools.get(name)?.displayName ?? null,
  };
}
