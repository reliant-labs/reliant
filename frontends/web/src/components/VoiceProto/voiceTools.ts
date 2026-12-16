// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: the agent's tools.
 *
 * Owner ruling (2026-12-16): the voice agent's tools are Reliant's own
 * sub-agent tools, with their standard definitions, preset semantics and
 * execution, the same as any agent's. Nothing custom:
 *
 *   spawn          heavy work, on the standard spawn presets
 *   spawn_send     message a running sub-agent
 *   spawn_status   one short digest of a sub-agent (or all of them)
 *   spawn_stop     stop one
 *
 * None of them is defined or run here, because none can run outside a chat's
 * workflow. spawn is a virtual tool: call_llm builds its definition from the
 * node's `spawn:` presets (handlers/call_llm.go getSpawnTool), and the
 * parent's workflow starts the child (runtime/workflow.go
 * executeToolsWithSpawnSupport). spawn_send/_status/_stop are registry tools
 * scoped to the calling thread's own sub-agents (internal/llm/tools/spawn_*.go).
 * A voice call therefore needs a real chat behind it, whose root thread owns
 * the sub-agents and whose workflow runs the calls (VOICE_PROTO_README.md,
 * "Tools"). Until that backing chat exists, a call offers the model no tools
 * and refuses any call, saying why.
 */

import type { ToolRunner } from "./voiceSession";
import type { AgentFunction } from "./voiceProtocol";

/** The Reliant tools a voice call is offered once a chat backs it. */
export const VOICE_TOOL_NAMES = ["spawn", "spawn_send", "spawn_status", "spawn_stop"] as const;
export type VoiceToolName = (typeof VOICE_TOOL_NAMES)[number];

/** Where a call's tool definitions come from and where its calls run. */
export interface VoiceToolBackend extends ToolRunner {
  /** Why the call has no tools, or null when it has them. */
  unavailable: string | null;
}

export const NO_BACKING_CHAT =
  "Delegation is not wired yet: spawn, spawn_send, spawn_status and spawn_stop run only inside a Reliant chat's workflow, and no chat backs this call.";

/** The backend of a call no chat backs: no definitions, every call refused. */
export function unbackedTools(reason: string = NO_BACKING_CHAT): VoiceToolBackend {
  const definitions: AgentFunction[] = [];
  return {
    definitions,
    unavailable: reason,
    async run(name: string): Promise<string> {
      return JSON.stringify({ error: `${name}: ${reason}` });
    },
  };
}
