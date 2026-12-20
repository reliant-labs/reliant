// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY live check of the call's backing chat alone, no speech: the voice
 * tools' `spawn` starts a REAL sub-agent through the delegate chat (StartChat
 * → the delegate's own spawn call → Reliant's executor), and the sub-agent's
 * completion becomes the spoken update the call would narrate. Run by
 * scripts/voice-proto-e2e.sh (vitest.voice-live.config.ts).
 */

import { describe, expect, it } from "vitest";
import { createDelegate } from "../delegateChat";
import { createVoiceTools } from "../voiceTools";
import { liveClients } from "./liveClients";

const live = process.env.VOICE_E2E === "1";

describe.skipIf(!live)("voice backing chat, live against the dev stack", () => {
  it("spawns a real sub-agent and turns its completion into a spoken update", { timeout: 12 * 60_000 }, async () => {
    const clients = liveClients();
    const news: string[] = [];
    const delegate = createDelegate(clients, { thinkTag: "fast", resultTimeoutMs: 120_000, onNews: (t) => news.push(t) });
    const tools = createVoiceTools(delegate);
    const projects = await delegate.projects();
    expect(projects.length).toBeGreaterThan(0);

    const started = Date.now();
    const result = await tools.run(
      "spawn",
      JSON.stringify({ preset: "general", title: "ocean poem", prompt: "Write a two line poem about the ocean and report it back. Do not use any tools.", project: projects[0].name }),
    );
    const parsed = JSON.parse(result) as { ok?: boolean; pending?: boolean; result?: string; error?: string };
    expect(parsed.error, result).toBeUndefined();
    expect(parsed.ok, result).toBe(true);
    expect(delegate.chats()).toHaveLength(1);
    const spawnMs = Date.now() - started;

    const deadline = Date.now() + 10 * 60_000;
    while (!news.some((n) => / finished/.test(n)) && Date.now() < deadline) {
      await delegate.poll();
      await new Promise((r) => setTimeout(r, 3000));
    }
    const done = news.find((n) => / finished/.test(n));
    expect(done, `updates: ${JSON.stringify(news)}`).toBeDefined();
    const status = JSON.parse(await tools.run("call_status", "{}")) as { delegated: boolean };
    expect(status.delegated).toBe(true);
    console.log(JSON.stringify({ spawn_result: parsed, spawn_ms: spawnMs, completion_update: done, completion_after_ms: Date.now() - started, backing_chat: delegate.chats()[0] }));
  });
});
