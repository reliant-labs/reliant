// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: the agent's tools.
 *
 * Owner rulings (2026-12-16): heavy work goes through Reliant's own `spawn`
 * with its standard presets, beside a small set of tools, all from existing
 * building blocks:
 *
 *   spawn, spawn_send,     Reliant's sub-agent tools, made by the call's
 *   spawn_status,          backing chat and run by Reliant's executor
 *   spawn_stop             (delegateChat.ts)
 *   call_status            one quick digest of this call's work and pending
 *                          questions, read with existing RPCs (GetChat,
 *                          ListMessages, ListPendingQuestions), no model turn
 *
 * The four spawn-family definitions here only say what the voice model must
 * pass on; the tools the delegate calls are Reliant's own, with their own
 * definitions. `project` is the voice side's: it picks which project's
 * delegate runs the call.
 */

import type { ToolRunner } from "./voiceSession";
import type { AgentFunction } from "./voiceProtocol";
import { RELAYED_TOOLS, type DelegateChat, type RelayedTool } from "./delegateChat";

export const VOICE_TOOL_NAMES = [...RELAYED_TOOLS, "call_status"] as const;
export type VoiceToolName = (typeof VOICE_TOOL_NAMES)[number];

/** The standard spawn presets (builtin agent workflow's spawn_presets default). */
export const SPAWN_PRESETS = ["general", "researcher", "code_reviewer"];

const AGENT_ID = { type: "string", description: "The sub-agent's agent_id, from call_status or the spawn result. Never read it aloud." };
const PROJECT = { type: "string", description: "Project name. Omit to keep this call's project (or the most recently active one)." };

export const VOICE_TOOL_DEFINITIONS: AgentFunction[] = [
  {
    name: "spawn",
    description:
      "Start a Reliant sub-agent for real work (code, research, debugging, anything that takes more than a moment). Returns once Reliant has started it; you are told when it finishes.",
    parameters: {
      type: "object",
      properties: {
        preset: { type: "string", enum: SPAWN_PRESETS, description: "general for most work; researcher to investigate; code_reviewer to review." },
        prompt: { type: "string", description: "The task as a clear, complete instruction with every detail the user gave." },
        title: { type: "string", description: "A few words naming the task." },
        project: PROJECT,
      },
      required: ["preset", "prompt"],
    },
  },
  {
    name: "spawn_send",
    description: "Pass the user's words to a running sub-agent.",
    parameters: {
      type: "object",
      properties: { agent_id: AGENT_ID, message: { type: "string", description: "The message, in the user's words." }, project: PROJECT },
      required: ["agent_id", "message"],
    },
  },
  {
    name: "spawn_status",
    description: "Reliant's detailed status of one sub-agent (or all of them). Slower than call_status; use it when the user wants detail.",
    parameters: { type: "object", properties: { agent_id: AGENT_ID, project: PROJECT } },
  },
  {
    name: "spawn_stop",
    description: "Stop a sub-agent.",
    parameters: { type: "object", properties: { agent_id: AGENT_ID, project: PROJECT }, required: ["agent_id"] },
  },
  {
    name: "call_status",
    description: "A quick digest of the work started in this call: sub-agents, their latest reports, and questions waiting for the user. Instant.",
    parameters: { type: "object", properties: {} },
  },
];

/** The tools of a call backed by a delegate chat. */
export function createVoiceTools(delegate: DelegateChat): ToolRunner {
  return {
    definitions: VOICE_TOOL_DEFINITIONS,
    async run(name: string, argsJson: string): Promise<string> {
      let args: Record<string, unknown> = {};
      try {
        args = argsJson ? (JSON.parse(argsJson) as Record<string, unknown>) : {};
      } catch {
        return JSON.stringify({ error: "The tool arguments were not valid JSON." });
      }
      try {
        if (name === "call_status") return await delegate.status();
        if ((RELAYED_TOOLS as readonly string[]).includes(name)) return await delegate.relay(name as RelayedTool, args);
        return JSON.stringify({ error: `Unknown tool ${name}.` });
      } catch (err) {
        return JSON.stringify({ error: err instanceof Error ? err.message : String(err) });
      }
    },
  };
}
