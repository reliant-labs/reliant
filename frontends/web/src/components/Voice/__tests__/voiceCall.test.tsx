// Copyright (c) 2026 Reliant Labs

/**
 * The call UI end to end inside the page: the composer's mic starts a call,
 * the call bar shows its state, the live transcript (cut-off replies marked)
 * and the voice chat's approvals, Hang up ends it, and every spoken turn is
 * saved into the voice chat with AppendVoiceTranscript, never SendMessage.
 * Only the outside world is faked: the control-plane socket, the browser's
 * audio and the Connect clients.
 */

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  ChatSchema,
  DisplayStyle,
  ListMessagesResponseSchema,
  MessageSchema,
  SendMessageResponseSchema,
  StartChatResponseSchema,
} from "../../../gen/reliant/v1/chat_pb";
import { ListApprovalsByChatResponseSchema } from "../../../gen/reliant/v1/approval_pb";
import { ListPendingQuestionsResponseSchema } from "../../../gen/reliant/v1/question_pb";
import { callProblem, formatClock, remainingNearLimit } from "../callProblem";
import { TranscriptWriter, type TranscriptTurnInput } from "../transcriptWriter";
import { configureVoiceCall, resetVoiceCallForTests, useVoiceCallStore, type VoiceCallDeps } from "../voiceCallStore";
import type { VoiceChatClients } from "../voiceChat";
import { initialVoiceState } from "../voiceSession";
import { FakeAudio, SESSION_EVENT, deniedError, flush, socketFactory } from "./fakes";
import { SurfaceProvider } from "../../../lib/surfaceContext";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => navigate }));
vi.mock("../voiceCallRuntime", () => ({}));
vi.mock("../../Chat/PermissionsPanel", () => ({
  PermissionsPanel: ({ chatId }: { chatId?: string }) => <div data-testid="permissions-panel-stub">approvals of {chatId}</div>,
}));
const chatCache: Record<string, { title: string }> = {};
const messageCache: Record<string, unknown[]> = {};
vi.mock("../../../hooks/chat-queries", () => ({
  getChatFromCache: (id: string) => chatCache[id],
  resolveChat: async (id: string) => chatCache[id],
}));
vi.mock("../../../hooks/message-queries", () => ({ getMessagesFromCache: (id: string) => messageCache[id] ?? [] }));
vi.mock("../../../store/openChat", () => ({ openChat: vi.fn() }));

const { VoiceCallDock } = await import("../VoiceCallDock");
const { VoiceMicButton } = await import("../VoiceMicButton");

const CHAT = "voice-chat-1";

function harness(opts: { url?: string | null } = {}) {
  const clock = { now: 0 };
  const audio = new FakeAudio(clock);
  const { sockets, create: createSocket } = socketFactory();
  const appended: Array<{ chatId: string; turns: TranscriptTurnInput[] }> = [];
  const watched: string[] = [];
  const chat = {
    startChat: vi.fn(async () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id: CHAT, title: "Voice call" }) })),
    sendMessage: vi.fn(async () => create(SendMessageResponseSchema, { chatId: CHAT })),
    listMessages: vi.fn(async () => create(ListMessagesResponseSchema, { messages: [] })),
    getToolResult: vi.fn(),
    getChat: vi.fn(),
  };
  const clients = {
    chat,
    questions: { listPendingQuestions: vi.fn(async () => create(ListPendingQuestionsResponseSchema, { questions: [] })) },
    approvals: { listApprovalsByChat: vi.fn(async () => create(ListApprovalsByChatResponseSchema, { approvals: [] })) },
  } as unknown as VoiceChatClients;
  const deps: VoiceCallDeps = {
    sessionUrl: () => (opts.url === undefined ? "wss://cp.example.com/v1/voice/session" : opts.url),
    protocols: async () => ["bearer", "t"],
    createSocket,
    createAudio: () => audio,
    clients,
    transcriptSink: {
      append: vi.fn(async (chatId: string, turns: TranscriptTurnInput[]) => {
        appended.push({ chatId, turns });
      }),
    },
    watchChat: vi.fn((chatId: string) => {
      watched.push(chatId);
      return () => undefined;
    }),
    thinkTag: "fast",
    now: () => clock.now,
    debounceMs: 1,
  };
  configureVoiceCall(deps);
  return { audio, sockets, appended, watched, chat, deps, clock };
}

function renderCall(props: { chatId?: string; surface?: "desktop" | "mobile" } = {}) {
  return render(
    <SurfaceProvider surface={props.surface ?? "desktop"}>
      <VoiceMicButton chatId={props.chatId} projectId="p1" projectName="landing" />
      <VoiceCallDock />
    </SurfaceProvider>,
  );
}

async function goLive(h: ReturnType<typeof harness>) {
  fireEvent.click(screen.getByTestId("voice-mic-button"));
  await act(flush);
  const ws = h.sockets[0];
  act(() => {
    ws.server(SESSION_EVENT);
    ws.server({ type: "ready" });
  });
  await act(flush);
  return ws;
}

beforeEach(() => {
  resetVoiceCallForTests();
  for (const k of Object.keys(chatCache)) delete chatCache[k];
  for (const k of Object.keys(messageCache)) delete messageCache[k];
  navigate.mockReset();
});

afterEach(() => {
  configureVoiceCall(null);
});

describe("the call UI", () => {
  it("the mic is hidden when this app has no control plane", () => {
    harness({ url: null });
    renderCall();
    expect(screen.queryByTestId("voice-mic-button")).toBeNull();
  });

  it("starts from the composer's mic: a new voice chat in the project, its stream watched, the call bar live; Hang up ends it", async () => {
    const h = harness();
    renderCall({ chatId: "other-chat" });
    await goLive(h);
    expect(h.chat.startChat).toHaveBeenCalledTimes(1);
    expect((h.chat.startChat.mock.calls[0] as unknown as [{ projectId: string }])[0].projectId).toBe("p1");
    expect(h.watched).toEqual([CHAT]);
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Listening");
    expect(screen.getByTestId("voice-mic-button")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("voice-open-chat")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("voice-hang-up"));
    await act(flush);
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Call ended");
    expect(h.sockets[0].closed?.code).toBe(1000);
    fireEvent.click(screen.getByTestId("voice-dismiss"));
    expect(screen.queryByTestId("voice-call-dock")).toBeNull();
  });

  it("from a voice chat, the mic continues it: no new chat, and the front agent hears the earlier turns", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Fix the build" };
    messageCache[CHAT] = [create(MessageSchema, { displayStyle: DisplayStyle.TRANSCRIPT })];
    h.chat.listMessages.mockImplementation(async () =>
      create(ListMessagesResponseSchema, {
        messages: [create(MessageSchema, { seq: 1n, thread: CHAT, role: 1, displayStyle: DisplayStyle.TRANSCRIPT, contentBlocks: [{ type: 1, content: "Start the deploy" }] })],
      }),
    );
    renderCall({ chatId: CHAT });
    const ws = await goLive(h);
    expect(h.chat.startChat).not.toHaveBeenCalled();
    const settings = ws.json().find((m) => m.type === "settings");
    expect(settings?.prompt).toContain("You: Start the deploy");
  });

  it("renders the live transcript: partials, and a reply cut off by the person marked with what they did not hear", async () => {
    const h = harness();
    renderCall();
    const ws = await goLive(h);
    act(() => ws.server({ type: "user_partial", text: "tell me every" }));
    expect(screen.getByTestId("voice-partial")).toHaveTextContent("tell me every");
    act(() => {
      ws.server({ type: "user_turn", turn_id: 2, text: "Tell me everything", eager: false });
      ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "First thing. Second thing." });
      ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
      ws.audio(48 * 1000);
      ws.server({ type: "barge_in", turn_id: 2 });
      ws.server({ type: "turn_cut", turn_id: 2, heard: "First thing.", generated: "First thing. Second thing.", played_ms: 300 });
    });
    const transcript = screen.getByTestId("voice-transcript");
    expect(transcript).toHaveTextContent("You · Tell me everything");
    expect(transcript).toHaveTextContent("Reliant · First thing.");
    expect(screen.getByTestId("voice-cut")).toHaveTextContent("cut off");
    expect(screen.getByLabelText("not heard")).toHaveTextContent("Second thing.");
    expect(screen.queryByTestId("voice-partial")).toBeNull();
  });

  it("the call bar's transcript scrolls in its own box", async () => {
    const h = harness();
    renderCall();
    await goLive(h);
    expect(screen.getByTestId("voice-transcript")).toHaveClass("max-h-64", "overflow-y-auto");
  });

  it("the mobile call sheet's transcript fills the sheet (the sheet scrolls), not a short box", async () => {
    const h = harness();
    renderCall({ surface: "mobile" });
    await goLive(h);
    act(() => useVoiceCallStore.getState().setSheetOpen(true));
    const transcript = within(screen.getByRole("dialog")).getByTestId("voice-transcript");
    expect(transcript).not.toHaveClass("max-h-64");
    expect(transcript).not.toHaveClass("overflow-y-auto");
  });

  it("pins the voice chat's pending approvals (the existing approval panel) in the call bar", async () => {
    const h = harness();
    renderCall();
    await goLive(h);
    expect(screen.getByTestId("permissions-panel-stub")).toHaveTextContent(`approvals of ${CHAT}`);
  });

  it("saves the transcript with AppendVoiceTranscript on hang-up, never with SendMessage", async () => {
    const h = harness();
    renderCall();
    const ws = await goLive(h);
    act(() => {
      ws.server({ type: "user_turn", turn_id: 2, text: "What's the capital of France?", eager: false });
      ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Paris, and" });
    });
    await act(async () => {
      await useVoiceCallStore.getState().hangUp();
    });
    const saved = h.appended.flatMap((a) => a.turns.map((t) => ({ chat: a.chatId, speaker: t.speaker, text: t.text, cut: t.cut })));
    expect(saved).toEqual([
      { chat: CHAT, speaker: "person", text: "What's the capital of France?", cut: false },
      { chat: CHAT, speaker: "agent", text: "Paris, and", cut: false },
    ]);
    expect(h.appended.every((a) => a.turns.every((t) => /^[0-9a-f-]{36}$/.test(t.clientTurnId)))).toBe(true);
    expect(h.chat.sendMessage).not.toHaveBeenCalled();
  });

  it("retains a failed hang-up write across dismissal and call replacement, then retries the same turns", async () => {
    const h = harness();
    const attempts: TranscriptTurnInput[][] = [];
    let failing = true;
    h.deps.transcriptSink.append = async (_chat, turns) => {
      attempts.push([...turns]);
      if (failing) throw new Error("offline");
    };
    renderCall();
    const ws = await goLive(h);
    act(() => ws.server({ type: "user_turn", turn_id: 2, text: "Keep this turn", eager: false }));
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
    expect(useVoiceCallStore.getState().saveError).toContain("offline");
    act(() => useVoiceCallStore.getState().dismiss());
    expect(useVoiceCallStore.getState().phase).toBe("ended");
    await act(async () => {
      await useVoiceCallStore.getState().start({ projectId: "other", projectName: "other" });
      await useVoiceCallStore.getState().retry();
    });
    expect(h.sockets).toHaveLength(1);
    failing = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry saving" }));
    await act(flush);
    expect(attempts).toHaveLength(2);
    expect(attempts[1]).toEqual(attempts[0]);
    expect(attempts[1][0].text).toBe("Keep this turn");
    expect(useVoiceCallStore.getState().saveError).toBeNull();
    act(() => useVoiceCallStore.getState().dismiss());
    expect(useVoiceCallStore.getState().phase).toBe("idle");
  });

  it("a refused microphone says how to allow it, creates nothing, and offers to try again", async () => {
    const h = harness();
    h.audio.refuse = deniedError();
    renderCall();
    fireEvent.click(screen.getByTestId("voice-mic-button"));
    await act(flush);
    expect(screen.getByTestId("voice-problem")).toHaveTextContent("Reliant can't use your microphone.");
    expect(screen.getByTestId("voice-problem")).toHaveTextContent(/Allow the microphone for this site/);
    expect(h.sockets).toHaveLength(0);
    expect(h.chat.startChat).not.toHaveBeenCalled();

    h.audio.refuse = null;
    fireEvent.click(screen.getByTestId("voice-problem-action"));
    await act(flush);
    expect(h.sockets).toHaveLength(1);
  });

  it.each([
    ["credit_exhausted", "Add credit"],
    ["spend_cap_reached", "an org admin can raise the cap"],
    ["concurrent_limit", "A call is already live."],
    ["unavailable", "Retry"],
  ])("a start refused with %s shows its message and what to do", async (code, expected) => {
    const h = harness();
    renderCall();
    fireEvent.click(screen.getByTestId("voice-mic-button"));
    await act(flush);
    act(() => h.sockets[0].server({ type: "error", message: `Refused: ${code}`, code }));
    await act(flush);
    const problem = screen.getByTestId("voice-problem");
    expect(problem).toHaveTextContent(expected);
    if (code === "credit_exhausted") {
      fireEvent.click(screen.getByTestId("voice-problem-action"));
      expect(navigate).toHaveBeenCalledWith({ to: "/settings/billing" });
    }
    if (code === "unavailable") {
      fireEvent.click(screen.getByTestId("voice-problem-action"));
      await act(flush);
      expect(h.sockets).toHaveLength(2);
    }
  });

  it("a call the server ended shows its message and hint, and its transcript (the notice included) is saved", async () => {
    const h = harness();
    renderCall();
    const ws = await goLive(h);
    act(() => {
      ws.server({ type: "user_turn", turn_id: 2, text: "Keep going", eager: false });
      ws.server({ type: "agent_text", turn_id: 9, kind: "notice", text: "Your credit ran out, so I have to stop." });
      ws.server({ type: "agent_done", turn_id: 9 });
      ws.server({ type: "ended", reason: "credit_exhausted", message: "Your credit ran out." });
      ws.serverClose(1000);
    });
    await act(flush);
    await waitFor(() => expect(h.appended.flatMap((a) => a.turns)).toHaveLength(2));
    expect(screen.getByTestId("voice-problem")).toHaveTextContent("Your credit ran out.");
    expect(screen.getByTestId("voice-problem-action")).toHaveTextContent("Add credit");
    expect(h.appended.flatMap((a) => a.turns.map((t) => t.text))).toEqual(["Keep going", "Your credit ran out, so I have to stop."]);
  });

  it("shows the time left only in the call's last two minutes", async () => {
    const h = harness();
    renderCall();
    await goLive(h);
    expect(screen.queryByTestId("voice-remaining")).toBeNull();
    const liveAt = useVoiceCallStore.getState().voice.liveAt!;
    act(() => useVoiceCallStore.setState((s) => ({ voice: { ...s.voice, liveAt: liveAt - (1800 - 90) * 1000 } })));
    expect(screen.getByTestId("voice-remaining")).toHaveTextContent(/^1:(2\d|3[01]) left$/);
  });
});

describe("callProblem", () => {
  const ctx = { electron: false, mac: false };
  const failed = (errorCode: string | null, extra = {}) => ({ ...initialVoiceState(), status: "error" as const, error: "No.", errorCode: errorCode as never, ...extra });

  it("maps every start code and end reason", () => {
    expect(callProblem(failed("credit_exhausted"), ctx)?.action).toEqual({ kind: "link", label: "Add credit", href: "/settings/billing" });
    expect(callProblem(failed("spend_cap_reached"), ctx)?.detail).toContain("an org admin can raise the cap");
    expect(callProblem(failed("no_billing_org"), ctx)?.action).toMatchObject({ kind: "link" });
    expect(callProblem(failed("concurrent_limit"), ctx)?.title).toBe("A call is already live.");
    expect(callProblem(failed("unavailable"), ctx)?.action).toEqual({ kind: "retry", label: "Retry" });
    const ended = (reason: string) => callProblem({ ...initialVoiceState(), status: "ended", ended: { reason: reason as never, message: "Stopped." } }, ctx);
    expect(ended("credit_exhausted")?.action).toMatchObject({ href: "/settings/billing" });
    expect(ended("spend_cap_reached")?.detail).toContain("org admin");
    expect(ended("max_duration")?.detail).toContain("new call");
    expect(ended("metering_lost")?.action).toMatchObject({ kind: "retry" });
    expect(callProblem({ ...initialVoiceState(), status: "ended" }, ctx)).toBeNull();
  });

  it("tells the desktop app on a Mac where the microphone permission lives", () => {
    expect(callProblem(failed(null, { micProblem: "denied" }), { electron: true, mac: true })?.detail).toContain("System Settings → Privacy & Security → Microphone");
  });

  it("formats the time left near the limit", () => {
    expect(formatClock(65)).toBe("1:05");
    expect(remainingNearLimit({ liveAt: 0, maxSessionSeconds: 1800 }, 1000 * 1000)).toBeNull();
    expect(remainingNearLimit({ liveAt: 0, maxSessionSeconds: 1800 }, 1700 * 1000)).toBe(100);
  });
});

describe("TranscriptWriter", () => {
  it("buffers until the chat exists, writes in spoken order with stable ids, and retries a failed write with the same ids", async () => {
    const calls: Array<{ chatId: string; turns: TranscriptTurnInput[] }> = [];
    let fail = true;
    let n = 0;
    const writer = new TranscriptWriter(
      {
        append: async (chatId, turns) => {
          calls.push({ chatId, turns: [...turns] });
          if (fail) {
            fail = false;
            throw new Error("unavailable");
          }
        },
      },
      { batchMs: 0, retryMs: 0, newId: () => `id-${++n}` },
    );
    writer.add({ speaker: "person", text: "Hello", cut: false });
    writer.add({ speaker: "agent", text: "Hi —", cut: true });
    writer.add({ speaker: "person", text: "  ", cut: false }); // nothing said
    await writer.flush();
    expect(calls).toHaveLength(0); // no chat yet
    writer.setChat("c1");
    await writer.flush();
    await writer.flush();
    expect(calls.map((c) => c.turns.map((t) => t.clientTurnId))).toEqual([
      ["id-1", "id-2"],
      ["id-1", "id-2"],
    ]);
    expect(calls[1].turns[1]).toMatchObject({ speaker: "agent", cut: true });
    expect(writer.pending()).toBe(0);
  });

  it("never marks a person's turn cut, and writes at most 50 turns at a time", async () => {
    const sizes: number[] = [];
    const cuts: boolean[] = [];
    const writer = new TranscriptWriter(
      {
        append: async (_c, turns) => {
          sizes.push(turns.length);
          cuts.push(...turns.map((t) => t.cut));
        },
      },
      { batchMs: 0 },
    );
    writer.setChat("c1");
    for (let i = 0; i < 120; i++) writer.add({ speaker: "person", text: `t${i}`, cut: true });
    await writer.flush();
    expect(sizes).toEqual([50, 50, 20]);
    expect(cuts.every((c) => !c)).toBe(true);
  });
});
