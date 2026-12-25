// Copyright (c) 2026 Reliant Labs

/**
 * The voice agent's tools: the server's list for the chat (lightTools.ts),
 * and, for a server that has none, the ones defined here.
 *
 * Owner rulings (2026-12-16): heavy work goes through Reliant's own `spawn`
 * with its standard presets, beside a small set of tools, all from existing
 * building blocks:
 *
 *   spawn, spawn_send,     Reliant's sub-agent tools, made by the call's
 *   spawn_status,          voice chat and run by Reliant's executor
 *   spawn_stop             (voiceChat.ts)
 *   call_status            one quick digest of this call's work, pending
 *                          questions and approvals, read with existing RPCs
 *                          (GetChat, ListMessages, ListPendingQuestions,
 *                          ListApprovalsByChat), no model turn
 *
 * The four spawn-family definitions here only say what the voice model must
 * pass on; the tools the delegate calls are Reliant's own, with their own
 * definitions. Every call runs in the voice chat's project.
 */

import type { ToolRunner } from "./voiceSession";
import type { AgentFunction } from "./voiceProtocol";
import { createClientTools, type ClientToolClients } from "./clientTools";
import { createLightTools, type ClientTool, type LightToolClient } from "./lightTools";
import { RELAYED_TOOLS, type VoiceChat } from "./voiceChat";

export const VOICE_TOOL_NAMES = [...RELAYED_TOOLS, "call_status"] as const;
export type VoiceToolName = (typeof VOICE_TOOL_NAMES)[number];

/** The standard spawn presets (builtin agent workflow's spawn_presets default). */
export const SPAWN_PRESETS = ["general", "researcher", "code_reviewer"];

const AGENT_ID = { type: "string", description: "The sub-agent's agent_id, from call_status or the spawn result. Never read it aloud." };

export const VOICE_TOOL_DEFINITIONS: AgentFunction[] = [
  {
    name: "spawn",
    class: "action",
    withheldAfterUntrusted: true,
    description:
      "Start a Reliant sub-agent for real work (code, research, debugging, anything that takes more than a moment). Returns once Reliant has started it; you are told when it finishes.",
    parameters: {
      type: "object",
      properties: {
        preset: { type: "string", enum: SPAWN_PRESETS, description: "general for most work; researcher to investigate; code_reviewer to review." },
        prompt: { type: "string", description: "The task as a clear, complete instruction with every detail the user gave." },
        title: { type: "string", description: "A few words naming the task." },
      },
      required: ["preset", "prompt"],
    },
  },
  {
    name: "spawn_send",
    class: "action",
    withheldAfterUntrusted: true,
    description: "Pass the user's words to a running sub-agent.",
    parameters: {
      type: "object",
      properties: { agent_id: AGENT_ID, message: { type: "string", description: "The message, in the user's words." } },
      required: ["agent_id", "message"],
    },
  },
  {
    name: "spawn_status",
    class: "untrusted_read",
    description: "Reliant's detailed status of one sub-agent (or all of them). Slower than call_status; use it when the user wants detail.",
    parameters: { type: "object", properties: { agent_id: AGENT_ID } },
  },
  {
    name: "spawn_stop",
    class: "action",
    withheldAfterUntrusted: true,
    description: "Stop a sub-agent.",
    parameters: { type: "object", properties: { agent_id: AGENT_ID }, required: ["agent_id"] },
  },
  {
    name: "call_status",
    class: "untrusted_read",
    description:
      "A quick digest of the work started in this call: sub-agents, their latest reports, and questions or approvals waiting for the user. Instant.",
    parameters: { type: "object", properties: {} },
  },
];

export interface VoiceToolsOptions {
  light?: LightToolClient;
  /** The app's clients for the tools it serves itself; none leaves only the voice chat's. */
  clients?: ClientToolClients;
  projectId: string | null;
  beforeSend?: () => Promise<void>;
  /** Whether anyone else can read the call's chat, asked now. */
  shared: () => Promise<boolean>;
  /** The call is in one of the person's ordinary chats, not in a voice chat. */
  ordinary?: boolean;
  /** The call creates its chat, in this project and organization (null: not known now). */
  newChat?: { projectId: string; orgId: string | null };
  listTimeoutMs?: number;
}

/**
 * How a call hands work over. A voice chat's agent makes the voice's
 * spawn-family call. An ordinary chat's own agent is given the work itself
 * (handOff.ts): it is no sub-agent, so there is none to message, check or
 * stop, and `call_status` says how it is doing.
 */
function workTools(voiceChat: VoiceChat, ordinary: boolean): Record<string, ClientTool> {
  if (ordinary) return { spawn: voiceChat.handOff.spawn };
  return Object.fromEntries(
    RELAYED_TOOLS.map((name): [string, ClientTool] => [
      name,
      async (args) => {
        const content = await voiceChat.relay(name, args);
        return { content, isError: content.startsWith('{"error"') };
      },
    ]),
  );
}

/** The tools of a call. */
export function createVoiceTools(voiceChat: VoiceChat, opts: VoiceToolsOptions): ToolRunner {
  const chatId = () => voiceChat.ready();
  const own = { ...workTools(voiceChat, opts.ordinary ?? false), call_status: async () => ({ content: await voiceChat.status() }) };
  const tools = createLightTools({
    light: opts.light,
    chatId,
    client: { ...(opts.clients ? createClientTools(opts.clients, { chatId, projectId: opts.projectId, beforeSend: opts.beforeSend }) : {}), ...own },
    fallback: VOICE_TOOL_DEFINITIONS.filter((d) => Object.hasOwn(own, d.name)),
    shared: opts.shared,
    readsChat: opts.ordinary,
    newChat: opts.newChat && { ...opts.newChat, exists: () => voiceChat.chatId() !== null },
    // Work asked for waits in relay(); a pull request is the project's.
    withoutChat: new Set([...Object.keys(own), "pr_status"]),
    listTimeoutMs: opts.listTimeoutMs,
  });
  return {
    ...tools,
    personSpoke() {
      voiceChat.handOff.newRequest();
      tools.personSpoke();
    },
  };
}
