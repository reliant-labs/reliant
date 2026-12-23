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
 */

import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { LightToolClass, LightToolRunner, type LightTool, type LightToolService } from "../../gen/reliant/v1/light_tool_pb";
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
  /** How long the list may keep the call from starting (the voice server waits 15 s for its settings). */
  listTimeoutMs?: number;
}

const LIST_TIMEOUT_MS = 6_000;
/** The server stops a light tool at 12 s; the voice server gives up on a tool at 20 s. */
const RUN_TIMEOUT_MS = 15_000;

const CLASSES: Partial<Record<LightToolClass, ToolClass>> = {
  [LightToolClass.READ]: "read",
  [LightToolClass.UNTRUSTED_READ]: "untrusted_read",
  [LightToolClass.ACTION]: "action",
};

const failed = (message: string): ToolResult => ({ content: JSON.stringify({ error: message }), isError: true, class: "read" });
const errorText = (err: unknown) => (err instanceof ConnectError ? err.rawMessage : err instanceof Error ? err.message : String(err));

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
  let notice = "";
  /** Untrusted text was read since the person last spoke or typed. */
  let tainted = false;
  /** Counts the person's turns: a tool still running when they speak again no longer taints. */
  let turn = 0;

  async function list() {
    if (!opts.light) return null;
    const light = opts.light;
    const timeoutMs = opts.listTimeoutMs ?? LIST_TIMEOUT_MS;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const late = new Promise<null>((resolve) => {
      timer = setTimeout(() => resolve(null), timeoutMs);
    });
    try {
      return await Promise.race([opts.chatId().then((chatId) => light.listLightTools({ chatId }, { timeoutMs })), late]);
    } catch {
      return null; // an older server (UNIMPLEMENTED), or one that cannot answer now
    } finally {
      clearTimeout(timer);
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

  return {
    async prepare() {
      const res = await list();
      const usable = (res?.tools ?? []).flatMap((t) => {
        const runs = t.runner === LightToolRunner.SERVER || (t.runner === LightToolRunner.CLIENT && Object.hasOwn(opts.client, t.name));
        const tool = runs ? offered(t) : null;
        return tool ? [{ tool, server: t.runner === LightToolRunner.SERVER }] : [];
      });
      const definitions = usable.length > 0 ? usable.map((u) => u.tool) : opts.fallback;
      tools = new Map(definitions.map((d) => [d.name, d]));
      onServer = new Set(usable.filter((u) => u.server).map((u) => u.tool.name));
      notice = usable.length > 0 ? res!.untrustedNotice : "";
      return { definitions, instructions: usable.length > 0 ? res!.instructions : "" };
    },
    async run(name, argsJson) {
      const tool = tools.get(name);
      if (!tool) return failed(`Unknown tool ${name}.`);
      if (tainted && tool.withheldAfterUntrusted) {
        return failed(`Not done: the user has not spoken since you read something other people wrote. Ask them one short question naming what you would do. ${notice}`.trim());
      }
      const askedIn = turn;
      const result = onServer.has(name) ? await runOnServer(name, argsJson) : await runHere(tool, argsJson);
      if (result.class === "untrusted_read" && turn === askedIn) tainted = true;
      return result;
    },
    personSpoke() {
      turn++;
      tainted = false;
    },
    displayName: (name) => tools.get(name)?.displayName ?? null,
  };
}
