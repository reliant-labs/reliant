// Copyright (c) 2026 Reliant Labs

/**
 * The call UI end to end inside the page: a call starts,
 * the composer becomes its call bar, what is said shows as chat messages, the
 * away bar stands in when the call's chat is not on screen, and every spoken
 * turn is saved with AppendVoiceTranscript, never SendMessage. Only the
 * outside world is faked: the control-plane socket, the browser's audio and
 * the Connect clients.
 */

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  ChatSchema,
  DisplayStyle,
  GetChatResponseSchema,
  ListMessagesResponseSchema,
  MessageRole,
  MessageSchema,
  SendMessageResponseSchema,
  StartChatResponseSchema,
  type StartChatResponse,
  WorkflowState,
} from "../../../gen/reliant/v1/chat_pb";
import { LightToolClass, LightToolRunner, LightToolSchema, ListLightToolsResponseSchema } from "../../../gen/reliant/v1/light_tool_pb";
import { ListApprovalsByChatResponseSchema } from "../../../gen/reliant/v1/approval_pb";
import { ListPendingQuestionsResponseSchema } from "../../../gen/reliant/v1/question_pb";
import { ResourceVisibility } from "../../../gen/reliant/v1/common_pb";
import type { ChatAudience } from "../chatAudience";
import { appMovesTo, resetCallPageForTests } from "../callPage";
import { callProblem, formatClock, remainingNearLimit } from "../callProblem";
import { TranscriptWriter, type TranscriptTurnInput } from "../transcriptWriter";
import { configureVoiceCall, resetVoiceCallForTests, typeOnCall, useVoiceCallStore, type VoiceCallDeps } from "../voiceCallStore";
import type { VoiceChatClients } from "../voiceChat";
import { initialVoiceState } from "../voiceSession";
import { FakeAudio, SESSION_EVENT, deniedError, flush, socketFactory, type FakeSocket } from "./fakes";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { resetSessionOwnerForTests, setSessionOwner } from "../../../lib/auth/sessionOwner";
import type { Message } from "../../../types/chat";

const navigate = vi.fn();
const page = { pathname: "/" };
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  useRouterState: ({ select }: { select: (s: { location: { pathname: string } }) => unknown }) => select({ location: page }),
}));
vi.mock("../voiceCallRuntime", () => ({}));
const approvals: { pending: unknown[] } = { pending: [] };
vi.mock("../../../hooks/approval-queries", () => ({ usePendingApprovals: () => ({ data: { approvals: approvals.pending } }) }));
const chatCache: Record<string, { title: string; orgId?: string; phoneChat?: boolean; visibility?: ResourceVisibility; workflowState?: WorkflowState }> = {};
const resolveChat = vi.fn(async (id: string) => chatCache[id]);
vi.mock("../../../hooks/chat-queries", () => ({
  getChatFromCache: (id: string) => chatCache[id],
  resolveChat: (id: string) => resolveChat(id),
  useChat: (id?: string) => ({ data: id ? chatCache[id] : undefined }),
}));
vi.mock("../../../hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "o1", name: "Acme" }] }) }));
const openChat = vi.fn();
vi.mock("../../../store/openChat", () => ({ openChat }));

const { AwayCallBar } = await import("../AwayCallBar");
const { ComposerCallBar } = await import("../ComposerCallBar");
const { useLiveTranscript, useLiveTurns, withLiveTurns } = await import("../liveTranscript");
const { SpokenText } = await import("../SpokenMarker");
const { VoiceMicButton } = await import("../VoiceMicButton");

const CHAT = "voice-chat-1";
const chatMade = () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id: CHAT, title: "Voice call" }) });

function harness(opts: { url?: string | null; light?: VoiceCallDeps["light"]; startChat?: () => Promise<StartChatResponse> } = {}) {
  const clock = { now: 0 };
  const audio = new FakeAudio(clock);
  const heard = { cues: 0 };
  audio.cue = () => {
    heard.cues++;
  };
  const { sockets, create: createSocket } = socketFactory();
  const appended: Array<{ chatId: string; turns: TranscriptTurnInput[] }> = [];
  const watched: string[] = [];
  const chat = {
    startChat: vi.fn(async (_req: { projectId: string; orgId?: string }) => (opts.startChat ? opts.startChat() : chatMade())),
    sendMessage: vi.fn(async () => create(SendMessageResponseSchema, { chatId: CHAT })),
    listMessages: vi.fn(async () => create(ListMessagesResponseSchema, { messages: [] })),
    getToolResult: vi.fn(),
    getChat: vi.fn(async () => create(GetChatResponseSchema, { chat: create(ChatSchema, { title: "Fix the build" }) })),
  };
  const audience = vi.fn(async (_chatId: string): Promise<ChatAudience> => null);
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
    audience,
    transcriptSink: {
      append: vi.fn(async (chatId: string, turns: TranscriptTurnInput[]) => {
        appended.push({ chatId, turns });
      }),
    },
    watchChat: vi.fn((chatId: string) => {
      watched.push(chatId);
      return () => undefined;
    }),
    orgId: () => "o1",
    light: opts.light,
    thinkTag: "fast",
    generalOrg: () => "org-1",
    now: () => clock.now,
    debounceMs: 1,
  };
  configureVoiceCall(deps);
  return {
    audio,
    sockets,
    appended,
    watched,
    chat,
    audience,
    deps,
    clock,
    get cues() {
      return heard.cues;
    },
  };
}

/** The parts of a chat a call touches: its timeline, its composer (call bar and mic), and the app's away bar. */
function ChatScreen({ chatId, saved = [] }: { chatId?: string; saved?: Message[] }) {
  const rows = withLiveTurns(saved, useLiveTurns(chatId));
  return (
    <>
      <ol data-testid="timeline">
        {rows.map((m) => (
          <li key={m.id} data-id={m.id}>
            <SpokenText messageId={m.id} text={m.contentBlocks[0]?.content ?? ""} />
          </li>
        ))}
      </ol>
      <ComposerCallBar chatId={chatId} />
      <VoiceMicButton chatId={chatId} projectId="p1" projectName="landing" />
    </>
  );
}

function screenFor(props: { chatId?: string; saved?: Message[]; surface?: "desktop" | "mobile"; page?: "chat" | "other" }) {
  return (
    <SurfaceProvider surface={props.surface ?? "desktop"}>
      {props.page === "other" ? <p>Inbox</p> : <ChatScreen chatId={props.chatId} saved={props.saved} />}
      <AwayCallBar />
    </SurfaceProvider>
  );
}

function renderCall(props: Parameters<typeof screenFor>[0] = {}) {
  const view = render(screenFor(props));
  return { ...view, show: (next: Parameters<typeof screenFor>[0]) => view.rerender(screenFor({ ...props, ...next })) };
}

const rows = () => screen.queryAllByRole("listitem").map((li) => li.textContent);

/** As the Phone row and page start one (components/Phone/usePhoneCall). */
function callFromPhone(): void {
  act(() => void useVoiceCallStore.getState().start({ projectId: "p1", projectName: "landing" }));
}

/** A phone chat's own button. */
function callAgain(): void {
  fireEvent.click(screen.getByTestId("voice-mic-button"));
}

async function goLive(h: ReturnType<typeof harness>, begin: () => void = callFromPhone) {
  begin();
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
  resetSessionOwnerForTests();
  setSessionOwner("user-1");
  resolveChat.mockReset();
  resolveChat.mockImplementation(async (id) => chatCache[id]);
  for (const k of Object.keys(chatCache)) delete chatCache[k];
  navigate.mockReset();
  openChat.mockReset();
  page.pathname = "/";
  resetCallPageForTests();
  approvals.pending = [];
  useLiveTranscript.setState({ chatId: null, rows: [], unheard: {} });
});

/** The real timers a test started. */
const started: Array<ReturnType<typeof setTimeout>> = [];
const { setTimeout: startTimer } = globalThis;
beforeAll(() => {
  globalThis.setTimeout = ((...args: Parameters<typeof startTimer>) => {
    const timer = startTimer(...args);
    started.push(timer);
    return timer;
  }) as typeof startTimer;
});
afterAll(() => {
  globalThis.setTimeout = startTimer;
});

afterEach(() => {
  configureVoiceCall(null);
  // None outlives its test: the six seconds of an earlier "Call ended" ran out in a later test, and took the
  // place of the notice that test held.
  for (const timer of started.splice(0)) clearTimeout(timer);
});

/** Starts a call the way only the store can now: nothing in the app starts one in an ordinary chat. */
function startInStore(opts: { projectId?: string; chatId?: string; ordinary?: boolean }) {
  act(() => {
    void useVoiceCallStore.getState().start({
      projectId: opts.projectId ?? null,
      projectName: opts.projectId ? "landing" : null,
      continueChatId: opts.chatId ?? null,
      ordinary: opts.ordinary ?? true,
      originChatId: opts.chatId ?? null,
    });
  });
}

describe("general voice calls", () => {
  it("creates a projectless general conversation in the captured organization", async () => {
    const h = harness();
    h.deps.generalOrg = () => "org-1";
    startInStore({});
    await act(flush);
    expect(h.chat.startChat).toHaveBeenCalledTimes(1);
    const request = (h.chat.startChat.mock.calls[0] as unknown as [Record<string, unknown>])[0];
    expect(request).toMatchObject({ generalChat: true, orgId: "org-1" });
    expect(request.projectId).toBeUndefined();
    expect(request.workflow).toBeUndefined();
    expect(useVoiceCallStore.getState()).toMatchObject({ chatId: CHAT, ordinary: true, projectId: null });
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
  });

  it("joins an existing general conversation rather than creating or resuming a delegate", async () => {
    const h = harness();
    chatCache["general-1"] = { title: "General conversation" };
    startInStore({ chatId: "general-1" });
    await act(flush);
    expect(h.chat.startChat).not.toHaveBeenCalled();
    expect(h.chat.getChat).toHaveBeenCalled();
    expect(useVoiceCallStore.getState()).toMatchObject({ chatId: "general-1", ordinary: true });
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
  });

  it.each(["desktop", "mobile"] as const)("opens a new general call from the originating composer (%s)", async (surface) => {
    harness();
    chatCache[CHAT] = { title: "Voice call" };
    render(<SurfaceProvider surface={surface}><ComposerCallBar /><AwayCallBar /></SurfaceProvider>);
    startInStore({});
    await act(flush);
    if (surface === "mobile") expect(navigate).toHaveBeenCalledWith({ to: `/m/chats/${CHAT}` });
    else expect(openChat).toHaveBeenCalledWith(chatCache[CHAT]);
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
  });

  it.each(["desktop", "mobile"] as const)("does not auto-open a new general call after switching org, but Return still works (%s)", async (surface) => {
    const h = harness();
    let finishStart!: (res: StartChatResponse) => void;
    h.chat.startChat.mockImplementation(() => new Promise((resolve) => { finishStart = resolve; }));
    chatCache[CHAT] = { title: "Voice call" };
    render(<SurfaceProvider surface={surface}><ComposerCallBar /><AwayCallBar /></SurfaceProvider>);
    startInStore({});
    await act(flush);
    h.deps.generalOrg = () => "org-2";
    await act(async () => { finishStart(create(StartChatResponseSchema, { chat: create(ChatSchema, { id: CHAT }) })); });
    expect(navigate).not.toHaveBeenCalled();
    expect(openChat).not.toHaveBeenCalled();
    expect(useVoiceCallStore.getState().arrived).toBe(true);
    fireEvent.click(screen.getByTestId("voice-return"));
    await act(flush);
    if (surface === "mobile") expect(navigate).toHaveBeenCalledWith({ to: `/m/chats/${CHAT}` });
    else expect(openChat).toHaveBeenCalledWith(chatCache[CHAT]);
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
  });

  it("re-checks the general call's session owner after a delayed desktop resolve", async () => {
    harness();
    chatCache[CHAT] = { title: "Voice call" };
    let finishResolve!: (chat: typeof chatCache[string]) => void;
    resolveChat.mockImplementationOnce(() => new Promise((resolve) => { finishResolve = resolve; }));
    render(<SurfaceProvider surface="desktop"><ComposerCallBar /><AwayCallBar /></SurfaceProvider>);
    startInStore({});
    await act(flush);
    expect(resolveChat).toHaveBeenCalledWith(CHAT);
    setSessionOwner("user-2");
    await act(async () => { finishResolve(chatCache[CHAT]); });
    expect(openChat).not.toHaveBeenCalled();
    expect(useVoiceCallStore.getState().arrived).toBe(true);
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
  });

  it("refuses a fresh general call if the account changes while opening the mic", async () => {
    const h = harness();
    let permitMic!: () => void;
    const capture = h.audio.startCapture.bind(h.audio);
    vi.spyOn(h.audio, "startCapture").mockImplementation(async (onFrame) => {
      await new Promise<void>((resolve) => { permitMic = resolve; });
      await capture(onFrame);
    });
    render(<ComposerCallBar />);
    startInStore({});
    await act(flush);
    setSessionOwner("user-2");
    await act(async () => { permitMic(); });
    expect(h.chat.startChat).not.toHaveBeenCalled();
    expect(h.sockets).toHaveLength(0);
    expect(h.audio.onFrame).toBeNull();
    expect(useVoiceCallStore.getState()).toMatchObject({ phase: "error", saving: false, chatId: null, saveError: null });
    expect(screen.getByTestId("voice-problem")).toHaveTextContent("Your account changed while opening the microphone.");
    fireEvent.click(screen.getByTestId("voice-dismiss"));
    expect(useVoiceCallStore.getState().phase).toBe("idle");
  });

  it("a failed organization preflight replaces the old call and Retry starts the general chat", async () => {
    const h = harness();
    await act(async () => { await useVoiceCallStore.getState().start({ projectId: "old-project", projectName: "Old project", continueChatId: "old-chat", originChatId: "old-chat" }); });
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
    h.deps.generalOrg = () => { throw new Error("Organization unavailable."); };
    render(<ComposerCallBar />);
    startInStore({});
    await act(flush);
    expect(useVoiceCallStore.getState()).toMatchObject({ phase: "error", projectId: null, projectName: null, chatId: null, originChatId: null, arrived: false, ordinary: true, saving: false });
    expect(screen.getByTestId("voice-problem")).toHaveTextContent("Organization unavailable.");
    expect(h.chat.startChat).not.toHaveBeenCalled();
    expect(h.sockets).toHaveLength(1);
    h.deps.generalOrg = () => "org-2";
    fireEvent.click(screen.getByTestId("voice-problem-action"));
    await act(flush);
    expect(h.chat.startChat).toHaveBeenCalledTimes(1);
    expect(h.chat.startChat).toHaveBeenCalledWith(expect.objectContaining({ generalChat: true, orgId: "org-2" }));
    expect(useVoiceCallStore.getState()).toMatchObject({ chatId: CHAT, ordinary: true, projectId: null });
    await act(async () => { await useVoiceCallStore.getState().hangUp(); });
  });

  it("does not start a general chat while no organization is selected", async () => {
    const h = harness();
    h.deps.generalOrg = () => "";
    render(<ComposerCallBar />);
    startInStore({});
    await act(flush);
    expect(screen.getByTestId("voice-problem")).toHaveTextContent("Your organization is not available yet.");
    expect(h.chat.startChat).not.toHaveBeenCalled();
    expect(h.sockets).toHaveLength(0);
    fireEvent.click(screen.getByTestId("voice-dismiss"));
    h.deps.generalOrg = () => "org-2";
    await act(async () => { await useVoiceCallStore.getState().retry(); });
    expect(h.chat.startChat).not.toHaveBeenCalled();
  });
});

describe("the call UI", () => {
  it("a phone chat has no Call again when this app has no control plane", () => {
    harness({ url: null });
    chatCache[CHAT] = { title: "Fix the deploy", phoneChat: true };
    renderCall({ chatId: CHAT });
    expect(screen.queryByTestId("voice-mic-button")).toBeNull();
  });

  it("a new call: a new chat's composer is the call bar at once, the call's chat is made in the project and opened; Hang up ends it", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Voice call", phoneChat: true };
    const view = renderCall();
    callFromPhone();
    // On the tap, before anything has answered.
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Connecting…");
    expect(screen.queryByTestId("voice-mic-button")).toBeNull();
    await act(flush);
    expect(h.chat.startChat).toHaveBeenCalledTimes(1);
    expect((h.chat.startChat.mock.calls[0] as unknown as [{ projectId: string }])[0].projectId).toBe("p1");
    expect(h.watched).toEqual([CHAT]);
    await waitFor(() => expect(openChat).toHaveBeenCalledWith({ title: "Voice call", phoneChat: true }));

    view.show({ chatId: CHAT });
    act(() => h.sockets[0].server(SESSION_EVENT));
    // What is said from here on is kept, so it says so, but not that it listens: the answer still waits.
    const status = screen.getByRole("status"); // one live region, so a screen reader is told of each change
    expect(status).toHaveTextContent("Go ahead, connecting…");
    expect(h.cues).toBe(0);
    await act(flush);
    act(() => h.sockets[0].server({ type: "ready" }));
    expect(screen.getByRole("status")).toBe(status);
    expect(status).toHaveTextContent("Listening");
    expect(h.cues).toBe(1); // once
    expect(screen.getByTestId("voice-elapsed")).toHaveTextContent("0:00");
    expect(screen.queryByTestId("voice-away-bar")).toBeNull();

    fireEvent.click(screen.getByTestId("voice-hang-up"));
    await act(flush);
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Call ended");
    expect(h.sockets[0].closed?.code).toBe(1000);
    fireEvent.click(screen.getByTestId("voice-dismiss"));
    expect(screen.queryByTestId("voice-call-bar")).toBeNull();
    expect(screen.getByTestId("voice-mic-button")).toBeEnabled();
  });

  describe("a new chat that is still being created", () => {
    const LIST = create(ListLightToolsResponseSchema, {
      instructions: "<how>",
      tools: [create(LightToolSchema, { name: "spawn", parametersJson: '{"type":"object"}', class: LightToolClass.ACTION, runner: LightToolRunner.CLIENT, withheldAfterUntrusted: true })],
    });

    async function calling() {
      const waiting: Array<{ resolve: (r: StartChatResponse) => void; reject: (e: Error) => void }> = [];
      const listLightTools = vi.fn(async (_req: unknown) => LIST);
      const h = harness({ light: { listLightTools, runLightTool: vi.fn() } as unknown as VoiceCallDeps["light"], startChat: () => new Promise((resolve, reject) => waiting.push({ resolve, reject })) });
      renderCall();
      callFromPhone();
      await act(flush);
      const ws = h.sockets[0];
      act(() => ws.server(SESSION_EVENT));
      await act(flush);
      await act(flush);
      return { h, ws, waiting, listLightTools };
    }
    const settings = (ws: { json(): Array<Record<string, unknown>> }) => ws.json().filter((m) => m.type === "settings");
    const say = (ws: { server(m: Record<string, unknown>): void }, turn: number, text: string) => act(() => ws.server({ type: "user_turn", turn_id: turn, text, eager: false }));

    it("does not hold the call up: settings go with the tools of its project and organization, and what is said is saved in order, once, when it exists", async () => {
      const { h, ws, waiting, listLightTools } = await calling();
      expect(settings(ws)).toHaveLength(1);
      expect(JSON.stringify(settings(ws)[0])).toContain("<how>");
      expect(listLightTools.mock.calls).toEqual([[{ projectId: "p1", orgId: "o1" }, expect.anything()]]);
      expect(h.chat.startChat.mock.calls[0][0]).toMatchObject({ projectId: "p1", orgId: "o1" });
      expect(h.audience).not.toHaveBeenCalled();
      act(() => ws.server({ type: "ready" }));
      say(ws, 1, "First.");
      say(ws, 2, "Second.");
      await act(flush);
      expect(h.appended).toEqual([]);
      await act(async () => {
        waiting[0].resolve(chatMade());
        await flush();
      });
      await waitFor(() => expect(h.appended.flatMap((a) => a.turns.map((x) => x.text))).toEqual(["First.", "Second."]));
      expect(h.appended.every((a) => a.chatId === CHAT)).toBe(true);
      await act(() => useVoiceCallStore.getState().hangUp());
      expect(h.appended.flatMap((a) => a.turns)).toHaveLength(2);
      expect(settings(ws)).toHaveLength(1);
    });

    // Every order in which the chat, its tools and the voice server can answer; the chat may fail too.
    const orders = [
      ["chat", "tools", "session"], ["chat", "session", "tools"], ["tools", "chat", "session"],
      ["tools", "session", "chat"], ["session", "chat", "tools"], ["session", "tools", "chat"],
    ].flatMap((order) => [true, false].map((made) => ({ order, made, name: `${order.join(", ")}${made ? "" : " (the chat fails)"}` })));
    it.each(orders)("whichever comes first, the server gets one settings with the tools: $name", async ({ order, made }) => {
      let chat!: { resolve: (r: StartChatResponse) => void; reject: (e: Error) => void };
      let tools!: (r: typeof LIST) => void;
      const listLightTools = vi.fn((_req: unknown) => new Promise<typeof LIST>((resolve) => (tools = resolve)));
      const h = harness({ light: { listLightTools, runLightTool: vi.fn() } as unknown as VoiceCallDeps["light"], startChat: () => new Promise((resolve, reject) => (chat = { resolve, reject })) });
      renderCall();
      callFromPhone();
      await act(flush);
      const ws = h.sockets[0];
      const steps: Record<string, () => void> = {
        chat: () => (made ? chat.resolve(chatMade()) : chat.reject(new Error("no machine"))),
        tools: () => tools(LIST),
        session: () => ws.server(SESSION_EVENT),
      };
      for (const step of order) {
        await act(async () => {
          steps[step]();
          await flush();
          await flush();
        });
      }
      expect(settings(ws)).toHaveLength(1);
      expect(JSON.stringify(settings(ws)[0])).toContain("<how>");
      expect(listLightTools).toHaveBeenCalledTimes(1);
      act(() => ws.server({ type: "ready" }));
      say(ws, 1, "Hello.");
      await act(() => useVoiceCallStore.getState().hangUp());
      expect(h.appended.flatMap((x) => x.turns.map((t) => t.text))).toEqual(made ? ["Hello."] : []);
      expect(!!useVoiceCallStore.getState().saveError).toBe(!made);
    });

    it("work asked for first is sent once, when the chat exists", async () => {
      const { h, ws, waiting } = await calling();
      act(() => ws.server({ type: "ready" }));
      say(ws, 1, "Fix the build.");
      act(() => ws.server({ type: "tool_call", turn_id: 1, id: "c1", name: "spawn", arguments: '{"prompt":"Fix the build"}' }));
      await act(flush);
      expect(h.chat.sendMessage).not.toHaveBeenCalled();
      await act(async () => {
        waiting[0].resolve(chatMade());
        await flush();
      });
      await waitFor(() => expect(h.chat.sendMessage).toHaveBeenCalledTimes(1));
      expect(h.appended.flatMap((a) => a.turns.map((x) => x.text))).toEqual(["Fix the build."]);
    });

    it("one that could not be created is said, starts no work, and Retry saving keeps what was said", async () => {
      const { h, ws, waiting } = await calling();
      act(() => ws.server({ type: "ready" }));
      say(ws, 1, "Fix the build.");
      act(() => ws.server({ type: "agent_done", turn_id: 1 }));
      await act(async () => {
        waiting[0].reject(new Error("no machine"));
        await flush();
      });
      const told = () => ws.json().filter((m) => m.type === "narrate").map((m) => String(m.text));
      expect(told()).toEqual([expect.stringContaining("could not create this call's chat")]);
      expect(useVoiceCallStore.getState().chatError).toContain("no machine");
      say(ws, 2, "Start it anyway.");
      act(() => ws.server({ type: "tool_call", turn_id: 2, id: "c1", name: "spawn", arguments: '{"prompt":"Fix the build"}' }));
      await act(flush);
      await waitFor(() => expect(ws.json().find((m) => m.type === "tool_result")?.content).toContain("error"));
      expect(h.chat.sendMessage).not.toHaveBeenCalled();
      expect(told()).toHaveLength(1);
      await act(() => useVoiceCallStore.getState().hangUp());
      expect(useVoiceCallStore.getState().saveError).toBeTruthy();
      const saving = useVoiceCallStore.getState().retrySave();
      await act(flush);
      await act(async () => {
        waiting[1].resolve(chatMade());
        await saving;
      });
      expect(h.appended.flatMap((a) => a.turns.map((x) => x.text))).toEqual(["Fix the build.", "Start it anyway."]);
    });

    it("one that fails before the server is ready is said once it is", async () => {
      const { ws, waiting } = await calling();
      await act(async () => {
        waiting[0].reject(new Error("no machine"));
        await flush();
      });
      expect(ws.json().some((m) => m.type === "narrate")).toBe(false);
      act(() => ws.server({ type: "ready" }));
      expect(ws.json().filter((m) => m.type === "narrate")).toHaveLength(1);
    });

    it.each([["Note this."], []])("hanging up first: what was said is saved once it exists (%s)", async (...said: string[]) => {
      const { h, ws, waiting } = await calling();
      act(() => ws.server({ type: "ready" }));
      said.forEach((text, i) => say(ws, i + 1, text));
      const over = useVoiceCallStore.getState().hangUp();
      await act(flush);
      await act(async () => {
        waiting[0].resolve(chatMade());
        await over;
      });
      expect(h.appended.flatMap((a) => a.turns.map((x) => x.text))).toEqual(said);
      expect(useVoiceCallStore.getState()).toMatchObject({ phase: "ended", chatId: CHAT, saveError: null });
    });
  });

  it("from a phone chat, Call again continues it: no new chat, and the front agent hears the earlier turns", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Fix the deploy", phoneChat: true };
    h.chat.listMessages.mockImplementation(async () =>
      create(ListMessagesResponseSchema, {
        messages: [create(MessageSchema, { seq: 1n, thread: CHAT, role: 1, displayStyle: DisplayStyle.TRANSCRIPT, contentBlocks: [{ type: 1, content: "Start the deploy" }] })],
      }),
    );
    renderCall({ chatId: CHAT });
    const ws = await goLive(h, callAgain);
    expect(h.chat.startChat).not.toHaveBeenCalled();
    const settings = ws.json().find((m) => m.type === "settings");
    expect(settings?.prompt).toContain("You: Start the deploy");
  });

  it.each([
    ["a chat begun by typing", { chatId: "chat-9" }],
    ["one titled like a call", { chatId: "chat-10" }],
    ["a new chat", {}],
  ])("%s has no call button: calls start under Phone", (_what, at) => {
    harness();
    chatCache["chat-9"] = { title: "Fix the build" };
    chatCache["chat-10"] = { title: "Voice call · Dec 21, 9:05 AM" };
    renderCall(at);
    expect(screen.queryByTestId("voice-mic-button")).toBeNull();
  });

  it("a general phone chat is called again as one, with no project", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Stripe fees", phoneChat: true };
    render(<VoiceMicButton chatId={CHAT} />);
    callAgain();
    await act(flush);
    expect(h.sockets).toHaveLength(1);
    expect(h.chat.startChat).not.toHaveBeenCalled();
    expect(useVoiceCallStore.getState()).toMatchObject({ projectId: null, chatId: CHAT });
  });

  // The store still holds a call in an ordinary chat (handOff.ts); nothing in the app starts one.
  describe("a call held in an ordinary chat (the store's)", () => {
    const own = "chat-9";
    const promptOf = (ws: { json(): Array<Record<string, unknown>> }) => String(ws.json().find((m) => m.type === "settings")?.prompt);
    const inOwn = () => startInStore({ projectId: "p1", chatId: own, ordinary: true });
    beforeEach(() => {
      chatCache[own] = { title: "Fix the build", orgId: "o1" };
    });

    it("the call is in that chat: none is made, the voice is shown what it holds, and what is said is saved there", async () => {
      const h = harness();
      h.chat.listMessages.mockImplementation(async () =>
        create(ListMessagesResponseSchema, { messages: [create(MessageSchema, { seq: 1n, thread: own, role: MessageRole.ASSISTANT, contentBlocks: [{ type: 1, content: "Two tests still fail." }] })] }),
      );
      renderCall({ chatId: own });
      const ws = await goLive(h, inOwn);
      expect(h.chat.startChat).not.toHaveBeenCalled();
      expect(h.watched).toEqual([own]);
      expect(promptOf(ws)).toContain("Agent: Two tests still fail.");
      expect(promptOf(ws)).toContain("the chat's agent does the work, not a sub-agent");
      expect(promptOf(ws)).not.toContain("Other people can read this chat");
      expect(screen.queryByTestId("voice-call-shared")).toBeNull();
      act(() => ws.server({ type: "user_turn", turn_id: 1, text: "Which ones?" }));
      fireEvent.click(screen.getByTestId("voice-hang-up"));
      await act(flush);
      expect(h.appended.map((a) => a.chatId)).toEqual([own]);
      expect(h.chat.sendMessage).not.toHaveBeenCalled();
    });

    it("a spoken request for work is one message to the chat's own agent, after what was said is saved", async () => {
      const h = harness();
      renderCall({ chatId: own });
      const ws = await goLive(h, inOwn);
      h.chat.sendMessage.mockImplementation(async () => {
        expect(h.appended.flatMap((a) => a.turns.map((t) => t.text))).toEqual(["Fix the build"]);
        return create(SendMessageResponseSchema, { chatId: own });
      });
      act(() => {
        ws.server({ type: "user_turn", turn_id: 2, text: "Fix the build", eager: true });
        ws.server({ type: "tool_call", turn_id: 2, id: "c1", name: "spawn", arguments: '{"preset":"general","prompt":"Fix the build."}' });
      });
      await waitFor(() => expect(ws.json().filter((m) => m.type === "tool_result")).toHaveLength(1));
      expect(ws.json().at(-1)).toMatchObject({ id: "c1", content: expect.stringContaining("The chat's agent is on it") });
      expect(h.chat.sendMessage).toHaveBeenCalledTimes(1);
      expect(h.chat.sendMessage).toHaveBeenCalledWith(expect.objectContaining({ chatId: own, messages: [{ role: MessageRole.USER, content: "From a voice call: Fix the build." }] }), expect.anything());
      fireEvent.click(screen.getByTestId("voice-hang-up"));
      await act(flush);
      expect(h.chat.sendMessage).toHaveBeenCalledTimes(1);
    });
  });

  describe("from a phone chat", () => {
    const vc = "voice-chat-9";
    const promptOf = (ws: { json(): Array<Record<string, unknown>> }) => String(ws.json().find((m) => m.type === "settings")?.prompt);
    beforeEach(() => {
      chatCache[vc] = { title: "Fix the deploy", orgId: "o1", phoneChat: true };
    });

    it("one that is not shared starts at once, in it", async () => {
      const h = harness();
      renderCall({ chatId: vc });
      expect(screen.getByRole("button", { name: "Call again" })).toBeEnabled();
      await goLive(h, callAgain);
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(h.chat.startChat).not.toHaveBeenCalled();
      expect(h.watched).toEqual([vc]);
      expect(useVoiceCallStore.getState()).toMatchObject({ chatId: vc, ordinary: false });
    });

    it("one whose agent has not run yet has nowhere to save it: a new one", async () => {
      const h = harness();
      chatCache[vc].workflowState = WorkflowState.PENDING;
      renderCall({ chatId: vc });
      expect(screen.getByRole("button", { name: "Start a call in a new chat" })).toBeInTheDocument();
      await goLive(h, callAgain);
      expect(h.chat.startChat).toHaveBeenCalledTimes(1);
    });

    it("shared with the organization: says who can read the call before anything listens; Cancel starts nothing", async () => {
      const h = harness();
      const capture = vi.spyOn(h.audio, "startCapture");
      chatCache[vc].visibility = ResourceVisibility.ORG;
      h.audience.mockResolvedValue("org");
      renderCall({ chatId: vc });
      fireEvent.click(screen.getByTestId("voice-mic-button"));
      expect(screen.getByRole("dialog")).toHaveTextContent("This chat is shared with Acme. Members can read everything said in the call.");
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      await act(flush);
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(capture).not.toHaveBeenCalled();

      fireEvent.click(screen.getByTestId("voice-mic-button"));
      fireEvent.click(screen.getByTestId("voice-start-shared"));
      await act(flush);
      act(() => {
        h.sockets[0].server(SESSION_EVENT);
        h.sockets[0].server({ type: "ready" });
      });
      await act(flush);
      expect(h.chat.startChat).not.toHaveBeenCalled();
      expect(screen.getByTestId("voice-call-shared")).toHaveTextContent("Shared");
      expect(promptOf(h.sockets[0])).toContain("Other people can read this chat");
    });

    it("shared with people, or from another device: the server's answer asks too, and a private call is a new one", async () => {
      const h = harness();
      h.audience.mockResolvedValue("people");
      renderCall({ chatId: vc });
      fireEvent.click(screen.getByTestId("voice-mic-button"));
      await act(flush);
      expect(screen.getByRole("dialog")).toHaveTextContent("shared with other people");
      expect(h.sockets).toHaveLength(0);
      h.audience.mockResolvedValue(null);
      fireEvent.click(screen.getByTestId("voice-start-private"));
      await act(flush);
      expect(h.chat.startChat).toHaveBeenCalledTimes(1);
      expect(h.watched).toEqual([CHAT]);
    });

    it.each([
      ["fails", () => Promise.reject(new Error("down"))],
      ["does not come within 3 seconds", () => new Promise<never>(() => undefined)],
    ])("when the answer to who can read it %s, says so and lets the person decide; nothing listens before that", async (_what, answer) => {
      vi.useFakeTimers();
      try {
        const h = harness();
        const capture = vi.spyOn(h.audio, "startCapture");
        h.audience.mockImplementation(answer);
        renderCall({ chatId: vc });
        fireEvent.click(screen.getByTestId("voice-mic-button"));
        await act(() => vi.advanceTimersByTimeAsync(3_000));
        expect(screen.getByRole("dialog")).toHaveTextContent("Reliant could not check who can read this chat.");
        expect(screen.getByTestId("voice-start-private")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Cancel" })).toBeInTheDocument();
        expect(capture).not.toHaveBeenCalled();
        expect(h.sockets).toHaveLength(0);
        fireEvent.click(screen.getByTestId("voice-start-shared"));
        await act(() => vi.advanceTimersByTimeAsync(0));
        expect(capture).toHaveBeenCalledTimes(1);
        expect(h.chat.startChat).not.toHaveBeenCalled();
      } finally {
        vi.useRealTimers();
      }
    });

    it("a person who left the chat while it was asked is not put on a call", async () => {
      const h = harness();
      let answer!: (a: ChatAudience) => void;
      h.audience.mockImplementation(() => new Promise((r) => (answer = r)));
      const view = renderCall({ chatId: vc });
      fireEvent.click(screen.getByTestId("voice-mic-button"));
      view.show({ page: "other" });
      await act(async () => answer(null));
      await act(flush);
      expect(h.sockets).toHaveLength(0);
    });

    it.each([
      ["starts the call", null],
      ["asks first, and Cancel clears the notice then", "people"],
    ] as const)("Call again pressed as \"Call ended\" is about to clear still %s", async (_what, reads) => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
      try {
        const h = harness();
        // The call screen's button: there only while the notice is.
        const Screen = () => (useVoiceCallStore((s) => s.phase) === "ended" ? <VoiceMicButton chatId={vc} projectId="p1" projectName="landing" labelled /> : null);
        render(<Screen />);
        act(() => void useVoiceCallStore.getState().start({ projectId: "p1", projectName: "landing", continueChatId: vc }));
        await later(0);
        act(() => void useVoiceCallStore.getState().hangUp());
        await later(5_000);
        let answer!: (a: ChatAudience) => void;
        h.audience.mockImplementation(() => new Promise((r) => (answer = r)));
        callAgain();
        await later(2_000);
        await act(async () => answer(reads));
        await later(0);
        if (reads) {
          expect(h.sockets).toHaveLength(1);
          fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
          expect(useVoiceCallStore.getState().phase).toBe("idle");
        } else {
          expect(h.sockets).toHaveLength(2);
          expect(useVoiceCallStore.getState()).toMatchObject({ phase: "starting", chatId: vc });
        }
      } finally {
        vi.useRealTimers();
      }
    });

    it("shared during the call: the bar says so, and still does once it is private again", async () => {
      const h = harness();
      const view = renderCall({ chatId: vc });
      await goLive(h, callAgain);
      expect(screen.queryByTestId("voice-call-shared")).toBeNull();
      act(() => useVoiceCallStore.setState({ audience: "org" }));
      expect(screen.getByTestId("voice-call-shared")).toBeInTheDocument();
      view.show({ page: "other" });
      view.show({ page: "chat" });
      expect(screen.getByTestId("voice-call-shared")).toBeInTheDocument();
    });
  });

  it("what is said shows in the timeline as it is said, and the saved rows take its place: no duplicate, the same row", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Voice call" };
    const view = renderCall({ chatId: CHAT });
    const ws = await goLive(h);
    act(() => ws.server({ type: "user_partial", text: "what's the capital" }));
    expect(rows()).toEqual(["what's the capital"]);
    const row = screen.getByRole("listitem");
    act(() => ws.server({ type: "user_turn", turn_id: 2, text: "What's the capital of France?", eager: false }));
    expect(rows()).toEqual(["What's the capital of France?"]);
    expect(screen.getByRole("listitem")).toBe(row); // the same row, not a new one
    act(() => {
      ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Paris." });
      ws.server({ type: "agent_done", turn_id: 2 });
    });
    await waitFor(() => expect(rows()).toEqual(["What's the capital of France?", "Paris."]));
    await waitFor(() => expect(h.appended.flatMap((a) => a.turns)).toHaveLength(2));

    // The chat's stream delivers the rows, under the ids they were saved with.
    const saved = h.appended.flatMap((a) => a.turns).map((t, i) =>
      create(MessageSchema, { id: t.clientTurnId, seq: BigInt(i + 5), role: i === 0 ? 1 : 2, displayStyle: DisplayStyle.TRANSCRIPT, contentBlocks: [{ type: 1, content: t.text }] }),
    );
    view.show({ saved: saved.slice(0, 1) });
    expect(rows()).toEqual(["What's the capital of France?", "Paris."]);
    view.show({ saved });
    expect(rows()).toEqual(["What's the capital of France?", "Paris."]);
    expect(screen.getAllByRole("listitem")[0]).toBe(row);
  });

  it("a reply the person cut off keeps what they did not hear struck through, once saved too", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Voice call" };
    const view = renderCall({ chatId: CHAT });
    const ws = await goLive(h);
    act(() => {
      ws.server({ type: "user_turn", turn_id: 2, text: "Tell me everything", eager: false });
      ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "First thing. Second thing." });
      ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
      ws.audio(48 * 1000);
      ws.server({ type: "barge_in", turn_id: 2 });
      ws.server({ type: "turn_cut", turn_id: 2, heard: "First thing.", generated: "First thing. Second thing.", played_ms: 300 });
    });
    expect(rows()[1]).toBe("First thing. Second thing.");
    expect(screen.getByTestId("voice-unheard")).toHaveTextContent(/^Second thing\.$/);
    await waitFor(() => expect(h.appended.flatMap((a) => a.turns)).toHaveLength(2));
    const saved = h.appended.flatMap((a) => a.turns).map((t) =>
      // The server ends a cut turn with a dash.
      create(MessageSchema, { id: t.clientTurnId, displayStyle: DisplayStyle.TRANSCRIPT, contentBlocks: [{ type: 1, content: t.cut ? `${t.text} —` : t.text }] }),
    );
    view.show({ saved });
    expect(rows()[1]).toBe("First thing. Second thing.");
    expect(screen.getByTestId("voice-unheard")).toHaveTextContent(/^Second thing\.$/);
  });

  it("a typed line is said to the voice agent: it shows at once, is saved once like a spoken one, and starts no run", async () => {
    const h = harness();
    chatCache[CHAT] = { title: "Voice call" };
    renderCall({ chatId: CHAT });
    callFromPhone();
    await act(flush);
    const ws = h.sockets[0];
    ws.server({ ...SESSION_EVENT, resumed: false });
    await act(flush);
    act(() => ws.server({ type: "ready" }));
    expect(typeOnCall("another-chat", "Hi")).toBe(false);
    act(() => void typeOnCall(CHAT, "Any mail from Anna?"));
    expect(rows()).toEqual(["Any mail from Anna?"]);
    const id = ws.json().find((m) => m.type === "user_text")?.client_turn_id;
    act(() => ws.server({ type: "user_turn", turn_id: 2, text: "Any mail from Anna?", eager: false, typed: true, client_turn_id: id }));
    expect(rows()).toEqual(["Any mail from Anna?"]);
    await waitFor(() => expect(h.appended.flatMap((a) => a.turns)).toEqual([{ clientTurnId: id, speaker: "person", text: "Any mail from Anna?", cut: false }]));
    expect(h.chat.sendMessage).not.toHaveBeenCalled();
  });

  it("Mute sends silence and says so; the state still shows the agent", async () => {
    const h = harness();
    renderCall({ chatId: CHAT });
    const ws = await goLive(h);
    fireEvent.click(screen.getByRole("button", { name: "Mute" }));
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Muted");
    expect(screen.getByRole("button", { name: "Unmute" })).toHaveAttribute("aria-pressed", "true");
    h.audio.mic(1);
    expect(ws.pcmFrames()).toBe(1);
    fireEvent.click(screen.getByRole("button", { name: "Unmute" }));
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Listening");
  });

  it("a dropped connection says so in the call bar, comes back in the same chat, and loses nothing", async () => {
    const h = harness();
    renderCall({ chatId: CHAT });
    const ws = await goLive(h);
    act(() => ws.server({ type: "user_turn", turn_id: 2, text: "Keep this", eager: false }));
    act(() => ws.serverClose(1012));
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Reconnecting…");
    expect(screen.getByTestId("voice-hang-up")).toBeInTheDocument();
    await waitFor(() => expect(h.sockets).toHaveLength(2));
    await act(flush);
    act(() => {
      h.sockets[1].server({ ...SESSION_EVENT, session_id: "s2", resumed: true });
    });
    await act(flush);
    act(() => h.sockets[1].server({ type: "ready" }));
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Listening");
    expect(rows()).toEqual(["Keep this"]);
    expect(h.watched).toEqual([CHAT]);
  });

  describe("away from the call's chat", () => {
    it.each(["desktop", "mobile"] as const)("one slim bar (%s) has the state, the controls and the way back; it goes when the chat is on screen", async (surface) => {
      const h = harness();
      chatCache[CHAT] = { title: "Voice call" };
      const view = renderCall({ chatId: CHAT, surface });
      await goLive(h);
      expect(screen.queryByTestId("voice-away-bar")).toBeNull();
      view.show({ page: "other" });
      const bar = screen.getByTestId("voice-away-bar");
      expect(bar).toHaveTextContent("Listening");
      // In the page's flow, so it covers nothing (on a phone, the chat header).
      if (surface === "mobile") expect(bar.className).not.toMatch(/fixed|absolute/);
      fireEvent.click(screen.getByTestId("voice-return"));
      await act(flush);
      if (surface === "mobile") expect(navigate).toHaveBeenCalledWith({ to: `/m/chats/${CHAT}` });
      else expect(openChat).toHaveBeenCalled();
      view.show({ page: "chat" });
      expect(screen.queryByTestId("voice-away-bar")).toBeNull();
      view.show({ page: "other" });
      fireEvent.click(screen.getByTestId("voice-hang-up"));
      await act(flush);
      expect(screen.queryByTestId("voice-away-bar")).toBeNull();
    });

    it("says when a sub-agent waits for approval", async () => {
      const h = harness();
      const view = renderCall({ chatId: CHAT });
      await goLive(h);
      approvals.pending = [{}];
      view.show({ page: "other" });
      expect(screen.getByTestId("voice-away-bar")).toHaveTextContent("Needs your approval");
    });

    /** A call whose chat is created only when `made` is called. */
    function slowChat(h: ReturnType<typeof harness>) {
      chatCache[CHAT] = { title: "Voice call" };
      let made!: () => void;
      h.chat.startChat.mockImplementation(async () => {
        await new Promise<void>((resolve) => { made = resolve; });
        return create(StartChatResponseSchema, { chat: create(ChatSchema, { id: CHAT }) });
      });
      return () => made();
    }

    it("a phone still loading: the app's own move to the Chats list, after the tap, does not lose the call's chat", async () => {
      const made = slowChat(harness());
      // The tap lands on the desktop page a phone loads first, before the hand-off.
      const view = renderCall({ surface: "desktop" });
      callFromPhone();
      await act(flush);
      appMovesTo("/m/chats?general=1");
      page.pathname = "/m/chats";
      view.show({ surface: "mobile", page: "other" });
      made();
      await act(flush);
      expect(navigate).toHaveBeenCalledWith({ to: `/m/chats/${CHAT}` });
    });

    it("the app's own move that lands after the call's chat was opened does not keep it", async () => {
      const h = harness();
      chatCache[CHAT] = { title: "Voice call" };
      const view = renderCall({ surface: "mobile", page: "chat" });
      await goLive(h);
      expect(navigate).toHaveBeenCalledTimes(1);
      appMovesTo("/m/chats");
      page.pathname = "/m/chats";
      view.show({ page: "other" });
      await act(flush);
      expect(navigate).toHaveBeenCalledTimes(2);
      expect(navigate).toHaveBeenLastCalledWith({ to: `/m/chats/${CHAT}` });
    });

    it.each(["desktop", "mobile"] as const)("a person who goes elsewhere before the call's chat exists stays there (%s), with the bar", async (surface) => {
      const made = slowChat(harness());
      const view = renderCall({ surface });
      callFromPhone();
      await act(flush);
      page.pathname = surface === "mobile" ? "/m/chats" : "/inbox";
      view.show({ page: "other" });
      made();
      await act(flush);
      expect(navigate).not.toHaveBeenCalled();
      expect(openChat).not.toHaveBeenCalled();
      expect(screen.getByTestId("voice-away-bar")).toBeInTheDocument();
      // Back where they tapped: still theirs to open.
      page.pathname = "/";
      view.show({ page: "chat" });
      await act(flush);
      expect(navigate).not.toHaveBeenCalled();
      expect(openChat).not.toHaveBeenCalled();
      fireEvent.click(screen.getByTestId("voice-return"));
      await act(flush);
      if (surface === "mobile") expect(navigate).toHaveBeenCalledWith({ to: `/m/chats/${CHAT}` });
      else expect(openChat).toHaveBeenCalled();
    });

    it("a person who presses Back while the call's chat is opening is not brought back to it", async () => {
      const h = harness();
      chatCache[CHAT] = { title: "Voice call" };
      const view = renderCall({ surface: "mobile", page: "chat" });
      await goLive(h);
      expect(navigate).toHaveBeenCalledTimes(1);
      page.pathname = `/m/chats/${CHAT}`;
      view.show({ page: "other" }); // its screen is still loading
      page.pathname = "/";
      view.show({ page: "other" });
      await act(flush);
      expect(navigate).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId("voice-away-bar")).toBeInTheDocument();
    });

    it("once the call's chat has been on screen, even the app's own move does not reopen it", async () => {
      const h = harness();
      chatCache[CHAT] = { title: "Voice call" };
      page.pathname = `/m/chats/${CHAT}`;
      const view = renderCall({ surface: "mobile", page: "chat", chatId: CHAT });
      await goLive(h);
      navigate.mockClear();
      appMovesTo("/m/chats");
      page.pathname = "/m/chats";
      view.show({ page: "other" });
      await act(flush);
      expect(navigate).not.toHaveBeenCalled();
    });
  });

  it("needs no machine: the call talks, and shows what is said, while the chat is still waiting for one", async () => {
    const h = harness();
    h.chat.startChat.mockImplementation(() => new Promise(() => undefined));
    renderCall();
    const ws = await goLive(h);
    expect(screen.getByTestId("voice-call-status")).toHaveTextContent("Listening");
    act(() => ws.server({ type: "user_turn", turn_id: 2, text: "Are you there?", eager: false }));
    expect(screen.getByTestId("voice-call-bar")).toHaveTextContent("Are you there?");
  });

  it("saves the transcript with AppendVoiceTranscript on hang-up, never with SendMessage", async () => {
    const h = harness();
    renderCall();
    const ws = await goLive(h);
    act(() => {
      ws.server({ type: "user_turn", turn_id: 2, text: "What's the capital of France?", eager: false });
      ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Paris, and" });
      ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
      ws.audio(48 * 200);
      ws.server({ type: "agent_done", turn_id: 2 });
    });
    h.clock.now = 5_000; // all there is of it has sounded
    await act(async () => new Promise((r) => setTimeout(r, 150)));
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

  it("retains a failed hang-up write across dismissal, then retries the same turns", async () => {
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
    failing = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry saving" }));
    await act(flush);
    await act(flush);
    expect(attempts).toHaveLength(2);
    expect(attempts[1]).toEqual(attempts[0]);
    expect(attempts[1][0].text).toBe("Keep this turn");
    expect(useVoiceCallStore.getState().saveError).toBeNull();
    act(() => useVoiceCallStore.getState().dismiss());
    expect(useVoiceCallStore.getState().phase).toBe("idle");
  });

  describe("a call right after another whose words are not saved yet", () => {
    const say = (ws: FakeSocket, text: string) => act(() => ws.server({ type: "user_turn", turn_id: 2, text, eager: false }));
    const hangUp = async () => {
      fireEvent.click(screen.getByTestId("voice-hang-up"));
      await act(flush);
    };
    const saved = (h: ReturnType<typeof harness>) => h.appended.map((a) => [a.chatId, a.turns.map((t) => t.text).join(" ")]);
    const start = async (h: ReturnType<typeof harness>, n: number, opts: { continueChatId?: string } = {}) => {
      act(() => void useVoiceCallStore.getState().start({ projectId: "p1", projectName: "landing", ...opts }));
      await act(flush);
      expect(h.sockets).toHaveLength(n);
      act(() => {
        h.sockets[n - 1].server(SESSION_EVENT);
        h.sockets[n - 1].server({ type: "ready" });
      });
      await act(flush);
      return h.sockets[n - 1];
    };

    it("starts at once while the first call's chat is still being made; each one's words go to its own chat", async () => {
      const h = harness();
      let made!: (res: StartChatResponse) => void;
      h.chat.startChat.mockImplementationOnce(() => new Promise((resolve) => { made = resolve; }));
      h.chat.startChat.mockImplementationOnce(async () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "second" }) }));
      renderCall();
      say(await goLive(h), "First call.");
      await hangUp();
      expect(useVoiceCallStore.getState().saving).toBe(true);

      const second = await start(h, 2);
      expect(useVoiceCallStore.getState()).toMatchObject({ phase: "live", chatId: "second", earlierUnsaved: 1 });
      say(second, "Second call.");
      await act(async () => made(create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "first" }) })));
      await act(flush);
      expect(useVoiceCallStore.getState()).toMatchObject({ chatId: "second", earlierUnsaved: 0 });
      await hangUp();
      await act(flush);
      expect(saved(h)).toEqual([["first", "First call."], ["second", "Second call."]]);
    });

    it("goes on trying to save the first call, and makes its chat again when that had failed", async () => {
      const h = harness();
      h.chat.startChat.mockRejectedValueOnce(new Error("no machine"));
      renderCall();
      say(await goLive(h), "First call.");
      await hangUp();
      h.chat.startChat.mockImplementationOnce(async () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "second" }) }));
      h.chat.startChat.mockImplementationOnce(async () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "first" }) }));
      await start(h, 2);
      await act(flush);
      expect(saved(h).flat()).toContain("First call.");
      expect(useVoiceCallStore.getState().earlierUnsaved).toBe(0);
    });

    it("while they can't be saved every page says so, also after the next call is over and gone; Retry saves them", async () => {
      const h = harness();
      const append = h.deps.transcriptSink.append;
      let failing = true;
      h.deps.transcriptSink.append = (chat, turns) => (failing && chat === "first" ? Promise.reject(new Error("offline")) : append(chat, turns));
      for (const id of ["first", "second"]) h.chat.startChat.mockImplementationOnce(async () => create(StartChatResponseSchema, { chat: create(ChatSchema, { id }) }));
      const view = renderCall();
      say(await goLive(h), "First call.");
      await hangUp();
      say(await start(h, 2), "Second call.");
      await act(flush);
      const row = () => screen.queryByTestId("voice-earlier-unsaved");
      expect(row()).toHaveTextContent("Couldn't save an earlier call yet. Keep this page open, or what was said is lost.");
      await hangUp();
      await act(flush);
      act(() => useVoiceCallStore.getState().dismiss());
      expect(useVoiceCallStore.getState().phase).toBe("idle");
      view.show({ page: "other" });
      expect(row()).toHaveTextContent("Keep this page open");
      expect(saved(h)).toEqual([["second", "Second call."]]);
      failing = false;
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));
      await act(flush);
      expect(saved(h)).toEqual([["second", "Second call."], ["first", "First call."]]);
      expect(row()).toBeNull();
    });

    it("called again in the same chat, the first call's words are saved before the second's", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const h = harness();
        const append = h.deps.transcriptSink.append;
        let failing = true;
        h.deps.transcriptSink.append = (chat, turns) => (failing ? Promise.reject(new Error("offline")) : append(chat, turns));
        renderCall();
        say(await goLive(h), "First call.");
        await hangUp();
        say(await start(h, 2, { continueChatId: CHAT }), "Second call.");
        await act(() => vi.advanceTimersByTimeAsync(2_000));
        failing = false;
        await act(() => vi.advanceTimersByTimeAsync(60_000));
        expect(saved(h)).toEqual([[CHAT, "First call."], [CHAT, "Second call."]]);
      } finally {
        vi.useRealTimers();
      }
    });
  });

  describe("Hang up ends the call at once, whatever else is still going on", () => {
    const never = () => new Promise<never>(() => undefined);
    const hangsUp = async (h: ReturnType<typeof harness>) => {
      const button = screen.getByTestId("voice-hang-up");
      expect(button).toBeEnabled();
      fireEvent.click(button);
      expect(useVoiceCallStore.getState().phase).toBe("ended");
      expect(h.audio.onFrame).toBeNull();
      await act(flush);
      expect(h.audio.onFrame).toBeNull();
      expect(h.sockets.every((s) => s.readyState === 3)).toBe(true);
    };
    const tap = async () => {
      callFromPhone();
      await act(flush);
    };

    it("the browser asks for the microphone", async () => {
      const h = harness();
      let allow = () => {};
      const capture = h.audio.startCapture.bind(h.audio);
      h.audio.startCapture = async (onFrame) => {
        await new Promise<void>((resolve) => { allow = resolve; });
        await capture(onFrame);
      };
      renderCall();
      await tap();
      fireEvent.click(screen.getByTestId("voice-hang-up"));
      expect(useVoiceCallStore.getState().phase).toBe("ended");
      await act(async () => allow());
      await act(flush);
      expect(h.audio.onFrame).toBeNull();
      expect(h.sockets).toHaveLength(0);
    });

    it("the sign-in is being read, or the server has not answered", async () => {
      const h = harness();
      h.deps.protocols = never;
      renderCall();
      await tap();
      await hangsUp(h);
      act(() => useVoiceCallStore.getState().dismiss());
      h.deps.protocols = async () => ["bearer", "t"];
      await tap();
      expect(useVoiceCallStore.getState().phase).toBe("starting");
      await hangsUp(h);
    });

    it("the machine is offline: the chat is not made, no tool list comes", async () => {
      const h = harness();
      h.chat.startChat.mockImplementation(never);
      renderCall();
      await tap();
      await hangsUp(h);
    });

    it("an approval waits, and a request to the chat hangs", async () => {
      const h = harness();
      renderCall();
      await goLive(h);
      h.chat.sendMessage.mockImplementation(never);
      h.deps.transcriptSink.append = never;
      act(() => {
        h.sockets[0].server({ type: "user_turn", turn_id: 2, text: "Push it.", eager: false });
        h.sockets[0].server({ type: "tool_call", turn_id: 2, id: "t1", name: "spawn", arguments: "{}" });
      });
      await act(flush);
      await hangsUp(h);
    });

    it("it reconnects", async () => {
      const h = harness();
      renderCall();
      await goLive(h);
      act(() => h.sockets[0].serverClose(1006));
      expect(useVoiceCallStore.getState().phase).toBe("reconnecting");
      await hangsUp(h);
    });
  });

  it("a refused microphone says how to allow it, creates nothing, and offers to try again", async () => {
    const h = harness();
    h.audio.refuse = deniedError();
    renderCall();
    callFromPhone();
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
    callFromPhone();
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

  it("shows the time left only in the call's last two minutes, the time elapsed before that", async () => {
    const h = harness();
    renderCall({ chatId: CHAT });
    await goLive(h);
    expect(screen.queryByTestId("voice-remaining")).toBeNull();
    expect(screen.getByTestId("voice-elapsed")).toBeInTheDocument();
    const at = useVoiceCallStore.getState().voice.connectedAt!;
    act(() => useVoiceCallStore.setState((s) => ({ voice: { ...s.voice, connectedAt: at - (1800 - 90) * 1000 } })));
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
    expect(ended("recognition_lost")?.action).toMatchObject({ kind: "retry" });
    expect(ended("provider_unavailable")?.action).toMatchObject({ kind: "retry" });
    for (const reason of ["provider_limited", "provider_signed_out", "provider_refused"]) {
      expect(ended(reason)).toMatchObject({ title: "Stopped.", action: { kind: "link", href: "/settings/ai" } });
    }
    expect(callProblem({ ...initialVoiceState(), status: "ended" }, ctx)).toBeNull();
    expect(callProblem({ ...initialVoiceState(), status: "ended", lost: true }, ctx)).toMatchObject({ title: "The call dropped.", action: { kind: "retry" } });
  });

  it("tells the desktop app on a Mac where the microphone permission lives", () => {
    expect(callProblem(failed(null, { micProblem: "denied" }), { electron: true, mac: true })?.detail).toContain("System Settings → Privacy & Security → Microphone");
  });

  it("formats the time left near the limit", () => {
    expect(formatClock(65)).toBe("1:05");
    expect(remainingNearLimit({ connectedAt: 0, maxSessionSeconds: 1800 }, 1000 * 1000)).toBeNull();
    expect(remainingNearLimit({ connectedAt: 0, maxSessionSeconds: 1800 }, 1700 * 1000)).toBe(100);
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
