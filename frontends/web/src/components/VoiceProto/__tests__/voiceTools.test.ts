// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";
import { frontAgentPrompt } from "../frontAgentPrompt";
import { NO_BACKING_CHAT, VOICE_TOOL_NAMES, unbackedTools } from "../voiceTools";

describe("voice tools", () => {
  it("are Reliant's own sub-agent tools and nothing custom", () => {
    expect([...VOICE_TOOL_NAMES]).toEqual(["spawn", "spawn_send", "spawn_status", "spawn_stop"]);
  });

  it("a call no chat backs offers no definitions and refuses every call, saying why", async () => {
    const tools = unbackedTools();
    expect(tools.definitions).toEqual([]);
    expect(tools.unavailable).toBe(NO_BACKING_CHAT);
    const answer = JSON.parse(await tools.run("spawn", '{"preset":"general","prompt":"x"}')) as { error: string };
    expect(answer.error).toContain("spawn:");
    expect(answer.error).toContain("no chat backs this call");
  });

  it("the prompt names no tool the call does not have", () => {
    const without = frontAgentPrompt({ projects: [], toolsUnavailable: NO_BACKING_CHAT });
    expect(without).toContain("You have no tools in this call");
    expect(without).not.toMatch(/spawn_send|start_work_chat|list_recent_chats|list_pending_questions/);
    const withTools = frontAgentPrompt({ projects: ["landing"] });
    for (const name of VOICE_TOOL_NAMES) expect(withTools).toContain(name);
    expect(withTools).not.toMatch(/start_work_chat|list_recent_chats|list_pending_questions/);
  });
});
