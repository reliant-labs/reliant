// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY live check of the voice session's server-side limits against a
 * RUNNING control-plane dev stack (scripts/voice-e2e.sh --limits). Raw
 * sockets, as the app opens them (the session token as the ["bearer",
 * <token>] subprotocols); no speech is needed.
 *
 *   1. The concurrent-call limit: the stack's voice.max_concurrent_sessions
 *      (VOICE_E2E_MAX_CONCURRENT) calls go live; one more is refused with
 *      `error` code concurrent_limit before it is ready.
 *   2. The budget cut-off: a live call whose wallet is set to a tiny balance
 *      (the script's VOICE_E2E_DRAIN command, run mid-call) is ended by the
 *      server: a spoken notice (audio_start kind "notice"), then `ended`
 *      with reason credit_exhausted, then the socket closes.
 *
 * The script restores the wallet afterwards (VOICE_E2E_RESTORE).
 */

import { execFile, execSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { DEFAULT_TUNING, bearerProtocols, buildSettings, type ServerEvent } from "../voiceProtocol";

const env = process.env;
// forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test opt-in from the runner, never bundled
const live = env.VOICE_E2E === "1";

const NodeWS = globalThis.WebSocket as unknown as new (url: string, init: { protocols?: string[] }) => WebSocket;
const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

/** One raw call: settings on `session`, every event and audio chunk recorded. */
class RawCall {
  readonly events: { at: number; ev: ServerEvent }[] = [];
  audioBytes = 0;
  closed: { code: number; reason: string } | null = null;
  private ws: WebSocket;

  constructor(greeting = "") {
    // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test endpoint and credential from the runner, never bundled
    this.ws = new NodeWS(env.VOICE_E2E_WS_URL!, { protocols: bearerProtocols(env.VOICE_E2E_TOKEN ?? null) });
    this.ws.binaryType = "arraybuffer";
    this.ws.onmessage = (m: MessageEvent) => {
      if (m.data instanceof ArrayBuffer) {
        this.audioBytes += m.data.byteLength;
        return;
      }
      const ev = JSON.parse(String(m.data)) as ServerEvent;
      this.events.push({ at: Date.now(), ev });
      if (ev.type === "session") {
        this.ws.send(JSON.stringify(buildSettings({ prompt: "You are a terse test assistant.", functions: [], tuning: DEFAULT_TUNING, greeting })));
      }
    };
    this.ws.onclose = (c: CloseEvent) => {
      this.closed = { code: c.code, reason: c.reason };
    };
  }

  /** Streams silence as a mic does, so the server's STT stays open. */
  async silence(ms: number): Promise<void> {
    const frame = new ArrayBuffer(640); // 20 ms of 16 kHz linear16
    const end = Date.now() + ms;
    while (Date.now() < end && !this.closed) {
      if (this.ws.readyState === 1) this.ws.send(frame);
      await sleep(20);
    }
  }

  async waitFor<T extends ServerEvent>(what: string, pred: (ev: ServerEvent) => ev is T, timeoutMs: number): Promise<T> {
    const deadline = Date.now() + timeoutMs;
    for (;;) {
      const hit = this.events.find((l) => pred(l.ev));
      if (hit) return hit.ev as T;
      if (Date.now() > deadline || (this.closed && !this.events.some((l) => pred(l.ev))))
        throw new Error(`timed out waiting for ${what}; events: ${JSON.stringify(this.events.map((l) => l.ev).slice(-8))}; closed: ${JSON.stringify(this.closed)}`);
      await sleep(20);
    }
  }

  close(): void {
    this.ws.close(1000, "test done");
  }
}

describe.skipIf(!live)("voice session limits, live against the dev stack", () => {
  it("refuses a call past the concurrent limit, and ends a live call whose wallet runs out", { timeout: 5 * 60_000 }, async () => {
    const report: Record<string, unknown> = {};
    // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test limit from the runner, never bundled
    const max = Number(env.VOICE_E2E_MAX_CONCURRENT ?? "2");
    const calls: RawCall[] = [];
    try {
      // ── 1: the concurrent-call limit ──
      for (let i = 0; i < max; i++) {
        const c = new RawCall();
        calls.push(c);
        await c.waitFor("ready", (e): e is ServerEvent => e.type === "ready", 20_000);
      }
      const extra = new RawCall();
      calls.push(extra);
      const refused = await extra.waitFor("the refusal", (e): e is Extract<ServerEvent, { type: "error" }> => e.type === "error", 20_000);
      expect(refused.code).toBe("concurrent_limit");
      expect(extra.events.some((l) => l.ev.type === "ready"), "the extra call must never be ready").toBe(false);
      for (let i = 0; i < 50 && !extra.closed; i++) await sleep(100);
      report.concurrent = { live: max, refused: refused, close: extra.closed };
      for (const c of calls) c.close();
      // The close handshake is not server-side teardown. The runner waits
      // for these sessions' durable final checkpoints before admitting more.
      // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test teardown command from the runner, never bundled
      await promisify(execFile)("/bin/bash", ["-ec", env.VOICE_E2E_WAIT_RELEASE!], { timeout: 65_000 });
      calls.length = 0;

      // ── 2: the budget cut-off mid-call ──
      const call = new RawCall("Hello.");
      calls.push(call);
      await call.waitFor("ready", (e): e is ServerEvent => e.type === "ready", 20_000);
      const started = Date.now();
      // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test fixture command from the runner, never bundled
      execSync(env.VOICE_E2E_DRAIN!, { stdio: "inherit" });
      const silence = call.silence(150_000);
      const notice = await call.waitFor("the spoken notice", (e): e is Extract<ServerEvent, { type: "audio_start" }> => e.type === "audio_start" && e.kind === "notice", 150_000);
      const ended = await call.waitFor("ended", (e): e is Extract<ServerEvent, { type: "ended" }> => e.type === "ended", 30_000);
      expect(ended.reason).toBe("credit_exhausted");
      for (let i = 0; i < 100 && !call.closed; i++) await sleep(100);
      expect(call.closed, "the server closes the socket after ended").not.toBeNull();
      await silence;
      const noticeText = call.events
        .filter((l) => l.ev.type === "agent_text" && (l.ev as { kind: string }).kind === "notice")
        .map((l) => (l.ev as { text: string }).text)
        .join("");
      report.budget = { notice, notice_text: noticeText, ended, close: call.closed, ended_after_drain_ms: Date.now() - started, audio_bytes: call.audioBytes };
    } finally {
      for (const c of calls) c.close();
      // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test report path from the runner, never bundled
      if (env.VOICE_E2E_REPORT) writeFileSync(env.VOICE_E2E_REPORT, JSON.stringify(report, null, 2));
    }
  });
});
