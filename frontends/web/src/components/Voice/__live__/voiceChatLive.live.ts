// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY live check of a call's voice chat alone, no speech: the voice
 * tools' `spawn` starts a REAL sub-agent through the voice chat (StartChat at
 * call start → the delegate's own spawn call → Reliant's executor), the
 * sub-agent's completion becomes the spoken update the call would narrate,
 * and spoken turns written with AppendVoiceTranscript come back from
 * ListMessages as TRANSCRIPT rows. Run by scripts/voice-e2e.sh
 * (vitest.voice-live.config.ts).
 *
 * And in an ordinary chat: work is one message to the chat's own agent, a
 * second while it works waits for its next step, and its end is told.
 */

import { describe, expect, it } from "vitest";
import { ChatActivity, DisplayStyle, MessageRole } from "../../../gen/reliant/v1/chat_pb";
import { TranscriptWriter, chatTranscriptSink } from "../transcriptWriter";
import { createVoiceChat } from "../voiceChat";
import { createVoiceTools } from "../voiceTools";
import { readChatAudience } from "../chatAudience";
import { HAND_OFF_PREFIX } from "../handOff";
import { liveClients } from "./liveClients";

// forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test opt-in from the runner, never bundled
const live = process.env.VOICE_E2E === "1";

describe.skipIf(!live)("voice chat, live against the dev stack", () => {
  it("spawns a real sub-agent, turns its completion into a spoken update, and saves spoken turns as transcript rows", { timeout: 12 * 60_000 }, async () => {
    const clients = liveClients();
    const news: string[] = [];
    const voiceChat = createVoiceChat(clients, { thinkTag: "fast", resultTimeoutMs: 120_000, onNews: (t) => news.push(t) });
    const projects = (await clients.projects.listProjects({ limit: 100 })).projects;
    expect(projects.length).toBeGreaterThan(0);

    const started = Date.now();
    const chatId = await voiceChat.start(projects[0].id);
    const runner = createVoiceTools(voiceChat, { projectId: projects[0].id, light: clients.light, clients: clients.tools, shared: async () => (await readChatAudience(clients, await voiceChat.ready())) !== null });
    const offered = await runner.prepare();
    const tools = {
      run: async (name: string, args: string) => {
        runner.personSpoke();
        return (await runner.run(name, args)).content;
      },
    };
    const writer = new TranscriptWriter(chatTranscriptSink(clients.chat));
    writer.setChat(chatId);
    writer.add({ speaker: "person", text: "Write me a two line poem about the ocean.", cut: false });
    writer.add({ speaker: "agent", text: "On it", cut: true });

    const result = await tools.run(
      "spawn",
      JSON.stringify({ preset: "general", title: "ocean poem", prompt: "Write a two line poem about the ocean and report it back. Do not use any tools." }),
    );
    const parsed = JSON.parse(result) as { ok?: boolean; pending?: boolean; result?: string; error?: string };
    expect(parsed.error, result).toBeUndefined();
    expect(parsed.ok, result).toBe(true);
    const spawnMs = Date.now() - started;

    await writer.flush();
    const rows = (await clients.chat.listMessages({ chatId, threadId: chatId, recent: 100 })).messages.filter((m) => m.displayStyle === DisplayStyle.TRANSCRIPT);
    expect(rows.map((m) => m.role)).toEqual([MessageRole.USER, MessageRole.ASSISTANT]);

    const deadline = Date.now() + 10 * 60_000;
    while (!news.some((n) => / finished/.test(n)) && Date.now() < deadline) {
      await voiceChat.poll();
      await new Promise((r) => setTimeout(r, 3000));
    }
    const done = news.find((n) => / finished/.test(n));
    expect(done, `updates: ${JSON.stringify(news)}`).toBeDefined();
    expect(done).toContain("untrusted");
    // An untrusted read: the server's notice that the tools that act are off follows the answer.
    const notice = (await clients.light.listLightTools({ chatId })).untrustedNotice;
    expect(notice).not.toBe("");
    const answer = await tools.run("call_status", "{}");
    expect(answer.endsWith(`\n\n${notice}`), answer).toBe(true);
    const status = JSON.parse(answer.slice(0, -notice.length)) as { delegated: boolean; requests_not_confirmed_yet: string[] };
    expect(status.delegated).toBe(true);
    expect(status.requests_not_confirmed_yet).toEqual([]);
    console.log(JSON.stringify({ offered: offered.definitions.map((d) => d.name), spawn_result: parsed, spawn_ms: spawnMs, completion_update: done, completion_after_ms: Date.now() - started, voice_chat: chatId }));
  });

  it("in an ordinary chat, hands work to the chat's own agent: one message, one run, and a second while it is busy waits", { timeout: 12 * 60_000 }, async () => {
    const clients = liveClients();
    const news: string[] = [];
    const project = (await clients.projects.listProjects({ limit: 100 })).projects[0];
    const chatId = (await clients.chat.startChat({ projectId: project.id, title: "Ordinary chat for a call", messages: [{ role: MessageRole.USER, content: "Reply with the single word: ready." }] })).chat!.id;
    const activity = async () => (await clients.chat.getChat({ chatId })).chat?.activity;
    const until = async (what: string, done: () => boolean | Promise<boolean>) => {
      const deadline = Date.now() + 5 * 60_000;
      while (!(await done())) {
        if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}; updates: ${JSON.stringify(news)}`);
        await new Promise((r) => setTimeout(r, 1000));
      }
    };
    await until("the chat's first answer", async () => (await activity()) === ChatActivity.IDLE);

    const voiceChat = createVoiceChat(clients, { thinkTag: "fast", onNews: (t) => news.push(t) });
    await voiceChat.join(chatId);
    expect(await voiceChat.view()).toContain("ready");
    const tools = createVoiceTools(voiceChat, { projectId: project.id, ordinary: true, light: clients.light, clients: clients.tools, shared: async () => (await readChatAudience(clients, chatId)) !== null });
    const offered = (await tools.prepare()).definitions.map((d) => d.name);
    expect(offered).toContain("spawn");
    expect(offered).not.toContain("spawn_stop");
    const spawn = (prompt: string) => tools.run("spawn", JSON.stringify({ preset: "general", prompt }));

    tools.personSpoke();
    const first = await spawn("Run the shell command `sleep 20 && echo tide`, then say what it printed. Do not use a sub-agent.");
    expect(first.isError, first.content).toBeFalsy();
    expect((await spawn("Run it again.")).content).toContain("Not sent again");
    await until("the run", async () => (await activity()) === ChatActivity.RUNNING);
    tools.personSpoke();
    const second = await spawn("When that is done, also say the word: harbour.");
    expect(second.isError, second.content).toBeFalsy();
    expect(second.content).toContain("next step");

    await until("the end of the run", async () => {
      await voiceChat.poll();
      return news.some((n) => n.startsWith("The chat's agent finished"));
    });
    const rows = (await clients.chat.listMessages({ chatId, threadId: chatId, recent: 200 })).messages;
    const handed = rows.filter((m) => m.role === MessageRole.USER && m.contentBlocks.some((b) => b.content?.startsWith(HAND_OFF_PREFIX)));
    expect(handed).toHaveLength(2);
    const said = rows.filter((m) => m.role === MessageRole.ASSISTANT).flatMap((m) => m.contentBlocks.map((b) => b.content ?? "")).join(" ").toLowerCase();
    expect(said).toContain("tide");
    expect(said).toContain("harbour");
    // The two were one run, so its end is told once.
    expect(news.filter((n) => n.startsWith("The chat's agent finished"))).toHaveLength(1);
    voiceChat.close();
    console.log(JSON.stringify({ ordinary_chat: chatId, offered, first: first.content, second: second.content, news }));
  });
});
