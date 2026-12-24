// Copyright (c) 2026 Reliant Labs

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DictationEvents } from "../dictation";
import { dictationSource } from "../dictationSource";
import { FakeSocket } from "./fakes";

const mic = vi.hoisted(() => ({ speak: (_: Float32Array, _at: number) => {}, stopped: 0, report: { behindMs: 0, startLostMs: 0 } }));
vi.mock("../microphone", () => ({
  prepareMicrophone: () => undefined,
  openMicrophone: (_: MediaStream, onSamples: (s: Float32Array, at: number) => void) => {
    mic.speak = onSamples;
    return { started: Promise.resolve(), stop: () => (mic.stopped++, mic.report) };
  },
}));

const settle = () => vi.advanceTimersByTimeAsync(0);
const said = (n: number, at = performance.now()) => mic.speak(new Float32Array([n / 10]), at);

function setUp(over: { ask?: () => Promise<MediaStream>; supported?: () => Promise<boolean>; protocols?: () => Promise<string[]> } = {}) {
  const track = { stop: vi.fn(), onended: null as (() => void) | null };
  const stream = { getTracks: () => [track] } as unknown as MediaStream;
  const sockets: FakeSocket[] = [];
  const events = { onListening: vi.fn(), onWords: vi.fn(), onUnheard: vi.fn(), onProblem: vi.fn() } satisfies DictationEvents;
  const source = dictationSource({
    url: () => "wss://cp/v1/voice/session/dictation",
    protocols: over.protocols ?? (async () => ["bearer", "t"]),
    createSocket: () => (sockets.push(new FakeSocket("", [])), sockets[sockets.length - 1]),
    askForMicrophone: over.ask ?? (async () => stream),
    supported: over.supported ?? (async () => true),
  })(events);
  return { source, events, track, sockets };
}
const event = (s: FakeSocket, e: object) => s.onmessage?.({ data: JSON.stringify(e) });
const audio = (s: FakeSocket) => s.sent.filter((x) => typeof x !== "string").length;
const stops = (s: FakeSocket) => s.sent.filter((x) => x === '{"type":"stop"}').length;

beforeEach(() => {
  vi.useFakeTimers();
  mic.stopped = 0;
  mic.report = { behindMs: 0, startLostMs: 0 };
});
afterEach(() => vi.useRealTimers());

describe("the speech-to-text session", () => {
  it("what is said before it is connected is sent first, and words come back", async () => {
    const { events, sockets } = setUp();
    await settle();
    expect(events.onListening).toHaveBeenCalledTimes(1);
    said(1);
    said(2);
    expect(sockets[0].sent).toEqual([]);
    sockets[0].onopen?.({});
    said(3);
    expect(sockets[0].sent.map((b) => new Int16Array(b as ArrayBuffer)[0])).toEqual([3276, 6553, 9830]);
    event(sockets[0], { type: "partial", text: "hi" });
    event(sockets[0], { type: "final", text: "Hi." });
    expect(events.onWords.mock.calls).toEqual([["hi", false], ["Hi.", true]]);
  });

  it("a stop closes the microphone and waits for the last words", async () => {
    const { source, events, sockets, track } = setUp();
    await settle();
    sockets[0].onopen?.({});
    const done = vi.fn();
    void source.finish().then(done);
    said(1); // the end of the last word
    await vi.advanceTimersByTimeAsync(100);
    said(2);
    await settle();
    expect(audio(sockets[0])).toBe(2);
    expect(track.stop).toHaveBeenCalled();
    expect(stops(sockets[0])).toBe(1);
    expect(done).not.toHaveBeenCalled();
    event(sockets[0], { type: "final", text: "Last." });
    event(sockets[0], { type: "done", reason: "stopped" });
    await settle();
    expect(events.onWords).toHaveBeenCalledWith("Last.", true);
    expect(done).toHaveBeenCalled();
    expect(events.onProblem).not.toHaveBeenCalled();
  });

  it("a page that was busy as it stopped: the sound that waited is sent before the stop", async () => {
    const { source, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    const at = performance.now();
    void source.finish();
    await vi.advanceTimersByTimeAsync(100); // the timers run first
    said(1, at + 36);
    await settle();
    expect(stops(sockets[0])).toBe(0);
    said(2, at + 100);
    await settle();
    expect(sockets[0].sent.map((x) => typeof x)).toEqual(["object", "object", "string"]);
  });

  it("a microphone that gives nothing more does not hold the stop up", async () => {
    const { source, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    void source.finish();
    await vi.advanceTimersByTimeAsync(600);
    expect(stops(sockets[0])).toBe(1);
  });

  it("a stop before it is connected still sends what was said", async () => {
    const { source, sockets } = setUp();
    await settle();
    said(1);
    void source.finish();
    await vi.advanceTimersByTimeAsync(100);
    said(2);
    await vi.advanceTimersByTimeAsync(400);
    sockets[0].onopen?.({});
    expect(audio(sockets[0])).toBe(2);
    expect(stops(sockets[0])).toBe(1);
  });

  it("a server that never answers a stop is not waited for longer than 3 s", async () => {
    const { source, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    const done = vi.fn();
    void source.finish().then(done);
    await vi.advanceTimersByTimeAsync(100);
    said(1);
    await vi.advanceTimersByTimeAsync(3_000);
    expect(done).toHaveBeenCalled();
    expect(sockets[0].closed).not.toBeNull();
  });

  it("closing says nothing more, and asks the server for nothing", async () => {
    const { source, events, sockets, track } = setUp();
    await settle();
    sockets[0].onopen?.({});
    source.close();
    expect(track.stop).toHaveBeenCalled();
    expect(stops(sockets[0])).toBe(0);
    expect(sockets[0].closed).not.toBeNull();
    expect(sockets[0].onmessage).toBeNull();
    expect(events.onProblem).not.toHaveBeenCalled();
  });

  it("closed while the browser still asks for the microphone: it is let go and nothing connects", async () => {
    let allow = (_: MediaStream) => {};
    const track = { stop: vi.fn() };
    const { source, events, sockets } = setUp({ ask: () => new Promise((resolve) => (allow = resolve)) });
    source.close();
    allow({ getTracks: () => [track] } as unknown as MediaStream);
    await settle();
    expect(track.stop).toHaveBeenCalled();
    expect(sockets).toHaveLength(0);
    expect(events.onListening).not.toHaveBeenCalled();
  });
});

describe("what went wrong", () => {
  const title = (events: { onProblem: { mock: { calls: unknown[][] } } }) => (events.onProblem.mock.calls[0]?.[0] as { title: string }).title;

  it("the microphone is refused: nothing connects, so nothing is billed", async () => {
    const { events, sockets } = setUp({ ask: () => Promise.reject(Object.assign(new Error(), { name: "NotAllowedError" })) });
    await settle();
    expect(title(events)).toBe("Reliant can't use your microphone.");
    expect(sockets).toHaveLength(0);
  });

  it.each([
    ["has dictation", "Dictation could not connect.", async () => true],
    ["has none", "Dictation isn't available here yet.", async () => false],
    ["cannot be asked", "Dictation could not connect.", () => Promise.reject(new Error("offline"))],
  ])("the socket never opens, and the server %s", async (_, text, supported) => {
    const { events, sockets } = setUp({ supported });
    await settle();
    sockets[0].onclose?.({ code: 1006 });
    await settle();
    expect(title(events)).toBe(text);
  });

  it("no credit offers adding some; the microphone closes", async () => {
    const { events, sockets, track } = setUp();
    await settle();
    sockets[0].onopen?.({});
    event(sockets[0], { type: "error", code: "credit_exhausted", message: "You're out of credit." });
    expect(events.onProblem).toHaveBeenCalledWith(expect.objectContaining({ title: "You're out of credit.", action: expect.objectContaining({ label: "Add credit" }) }));
    expect(track.stop).toHaveBeenCalled();
  });

  it("the server ends it: its words are shown", async () => {
    const { events, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    event(sockets[0], { type: "done", reason: "idle", message: "Dictation stopped after a minute without speech." });
    sockets[0].onclose?.({ code: 1000 });
    expect(events.onProblem).toHaveBeenCalledTimes(1);
    expect(title(events)).toBe("Dictation stopped after a minute without speech.");
  });

  it("the connection drops, also while the last words are awaited", async () => {
    const { source, events, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    void source.finish();
    await vi.advanceTimersByTimeAsync(100);
    sockets[0].onclose?.({ code: 1006 });
    expect(title(events)).toBe("Connection lost. Your text is kept.");
  });

  it.each([
    ["sound lost while recording", { behindMs: 700, startLostMs: 40 }, "Some words may be missing."],
    ["a microphone that was slow to start", { behindMs: 1_400, startLostMs: 1_380 }, undefined],
    ["clocks a little apart", { behindMs: 480, startLostMs: 0 }, undefined],
  ])("%s: told once the last words are in", async (_, report, told) => {
    const { source, events, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    mic.report = report;
    void source.finish();
    await vi.advanceTimersByTimeAsync(600);
    expect(events.onProblem).not.toHaveBeenCalled();
    event(sockets[0], { type: "final", text: "Last." });
    event(sockets[0], { type: "done", reason: "stopped" });
    expect(events.onWords).toHaveBeenCalledWith("Last.", true);
    expect(events.onProblem.mock.calls.map(([p]) => p.title)).toEqual(told ? [told] : []);
  });

  it.each(["idle", "max_duration", "stopped"])("sound was lost and the server is done (%s) before the last sound is read: told before the stop is over", async (reason) => {
    const { source, events, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    mic.report = { behindMs: 700, startLostMs: 0 };
    const order: string[] = [];
    events.onProblem.mockImplementation((p: { title: string }) => void order.push(p.title));
    void source.finish().then(() => order.push("over"));
    event(sockets[0], { type: "done", reason });
    await vi.advanceTimersByTimeAsync(5_000);
    expect(order).toEqual(["Some words may be missing.", "over"]);
    expect(mic.stopped).toBe(1);
    expect(stops(sockets[0])).toBe(0);
  });

  it("sound was lost and the server ends it by itself: both are told", async () => {
    const { events, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    mic.report = { behindMs: 700, startLostMs: 0 };
    event(sockets[0], { type: "done", reason: "idle", message: "Dictation stopped." });
    expect(events.onProblem).toHaveBeenCalledWith(expect.objectContaining({ title: "Dictation stopped.", detail: "Some words may be missing." }));
  });

  it("no sign-in within 15 s is given up", async () => {
    const { events } = setUp({ protocols: () => new Promise(() => {}) });
    await vi.advanceTimersByTimeAsync(15_000);
    expect(title(events)).toBe("Connection lost. Your text is kept.");
  });

  it("five seconds of sound without a word is said once; silence and words do not count", async () => {
    const { events, sockets } = setUp();
    await settle();
    sockets[0].onopen?.({});
    const second = (loud: boolean) => mic.speak(new Float32Array(16_000).fill(loud ? 0.1 : 0.001), performance.now());
    for (let i = 0; i < 6; i++) second(true); // not yet heard by the server
    event(sockets[0], { type: "ready" });
    for (let i = 0; i < 20; i++) second(false);
    for (let i = 0; i < 4; i++) second(true);
    event(sockets[0], { type: "partial", text: "word" });
    for (let i = 0; i < 4; i++) second(true);
    expect(events.onUnheard).not.toHaveBeenCalled();
    for (let i = 0; i < 4; i++) second(true);
    expect(events.onUnheard).toHaveBeenCalledTimes(1);
    event(sockets[0], { type: "done", reason: "idle", message: "Dictation stopped after a minute without speech." });
    expect(events.onProblem).toHaveBeenCalledWith(expect.objectContaining({ detail: expect.stringContaining("English only") }));
  });
});
