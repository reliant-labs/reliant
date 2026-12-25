// Copyright (c) 2026 Reliant Labs

/** The call screen's own rules: which state the rings show, how old a line is, what the page leaves out, and its buttons in every state. e2e/call-screen.spec.ts has the layout. */

import { Suspense, use, type ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ContentBlockType, DisplayStyle, MessageRole, MessageSchema } from "../../../gen/reliant/v1/chat_pb";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import type { Message } from "../../../types/chat";
import { QuestionInfoSchema } from "../../../gen/reliant/v1/question_pb";
import { answerQuestion } from "../../../hooks/question-queries";
import { toast } from "sonner";

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn(), useRouterState: () => "/chat/c1" }));
vi.mock("../voiceCallRuntime", () => ({}));
vi.mock("../../../hooks/approval-queries", () => ({ usePendingApprovals: () => ({ data: { approvals: [] } }) }));
vi.mock("../../../hooks/question-queries", () => ({ usePendingQuestions: () => ({ data: { questions: [] } }), answerQuestion: vi.fn() }));
vi.mock("../../../hooks/chat-queries", () => ({ useChat: () => ({ data: undefined }), resolveChat: vi.fn(), getChatFromCache: vi.fn() }));
vi.mock("../../../store/openChat", () => ({ openChat: vi.fn() }));

vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));

const { CallButtons, CallStage, CallQuestions } = await import("../CallScreen");
const { CallRings, ringState } = await import("../CallRings");
const { lineAges } = await import("../CallLine");
const { ComposerCallBar } = await import("../ComposerCallBar");
const { CallScreenContext } = await import("../callScreenContext");
const { AwayCallBar } = await import("../AwayCallBar");
const { LoadingSpinner } = await import("../../Layout/LoadingSpinner");
const { withoutCallPlumbing } = await import("../callTimeline");
const { RELAY_PREFIX } = await import("../voiceChat");
const { initialVoiceState } = await import("../voiceSession");
const { publishLiveTranscript } = await import("../liveTranscript");
const { resetVoiceCallForTests, useVoiceCallStore } = await import("../voiceCallStore");
type Layout = Parameters<typeof CallStage>[0]["layout"];
type VoiceState = ReturnType<typeof initialVoiceState>;

const layout = (over: Partial<Layout> = {}) => ({ shown: true, on: true, wide: true, phone: false, slim: false, buttonsInRow: false, size: 200, typing: false, openBox: vi.fn(), ...over }) as unknown as Layout;
const setCall = (phase: ReturnType<typeof useVoiceCallStore.getState>["phase"], voice: Partial<VoiceState> = {}) =>
  act(() => useVoiceCallStore.setState({ phase, chatId: "c1", voice: { ...initialVoiceState(), ...voice } }));

beforeEach(() => resetVoiceCallForTests());
afterEach(() => act(() => publishLiveTranscript(initialVoiceState(), null)));

const STATES = [
  ["starting", {}, "connecting", "Connecting…"],
  ["starting", { hearing: true }, "listening", "Go ahead, connecting…"],
  ["live", {}, "listening", "Listening"],
  ["live", { agentThinking: true }, "thinking", "Thinking…"],
  ["live", { agentSpeaking: true, agentThinking: true }, "speaking", "Speaking"],
  ["live", { muted: true }, "muted", "Muted"],
  ["reconnecting", { muted: true }, "connecting", "Reconnecting…"],
  ["reconnecting", { hearing: true }, "listening", "Go ahead, reconnecting…"],
  ["reconnecting", { hearing: true, muted: true }, "muted", "Muted"],
] as const;

describe("the call screen", () => {
  it.each([false, true])("allows a failed answer to be retried (task: %s)", async (task) => {
    const send = vi.mocked(answerQuestion).mockReset();
    vi.mocked(toast.error).mockClear();
    let reject!: (error: Error) => void;
    send.mockImplementationOnce(() => new Promise<void>((_, fail) => { reject = fail; }));
    send.mockResolvedValueOnce(undefined);
    const questions = [create(QuestionInfoSchema, {
      questionId: "q1",
      metadata: JSON.stringify({ type: "ask_user", task, questions: [{ question: "Ready?", options: [{ label: "Yes", description: "" }] }] }),
    })];
    render(<CallQuestions layout={layout({ questions })} chatId="c1" />);
    const submit = () => {
      if (task) {
        fireEvent.click(screen.getByRole("button", { name: /mark done/i }));
      } else {
        fireEvent.click(screen.getByText("Yes"));
        fireEvent.click(screen.getByRole("button", { name: /submit/i }));
      }
    };
    const firstSubmit = screen.getByRole("button", { name: task ? /mark done/i : /submit/i });
    submit();
    expect(send).toHaveBeenCalledTimes(1);
    expect(firstSubmit).toBeDisabled();
    await act(async () => reject(new Error("Network unavailable")));
    expect(toast.error).toHaveBeenCalledWith("Could not send your answer", { description: "Network unavailable" });
    const retrySubmit = screen.getByRole("button", { name: task ? /mark done/i : /submit/i });
    if (task) expect(retrySubmit).toBeEnabled();
    else expect(screen.getByPlaceholderText("Or type your own answer...")).toBeEnabled();
    submit();
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
    const answer = { answers: [{ question: "Ready?", selected: [task ? "Done" : "Yes"] }] };
    expect(send).toHaveBeenNthCalledWith(1, "c1", "q1", answer);
    expect(send).toHaveBeenNthCalledWith(2, "c1", "q1", answer);
    expect(retrySubmit).toBeDisabled();
  });

  it.each(STATES)("%s %o: the shape and the word agree, and Hang up is there and works", (phase, voice, shape, word) => {
    for (const surface of ["desktop", "mobile"] as const) {
      const hangUp = vi.fn(async () => undefined);
      setCall(phase, voice);
      act(() => useVoiceCallStore.setState({ hangUp }));
      expect(ringState(useVoiceCallStore.getState())).toBe(shape);
      const view = render(
        <SurfaceProvider surface={surface}>
          <CallStage layout={layout({ wide: false, phone: surface === "mobile" })} />
          <CallButtons layout={layout({ wide: false, phone: surface === "mobile" })} />
        </SurfaceProvider>,
      );
      expect(screen.getByRole("status")).toHaveTextContent(word);
      expect(screen.getByTestId("call-rings")).toHaveAttribute("data-state", shape);
      fireEvent.click(screen.getByRole("button", { name: "Hang up" }));
      expect(hangUp).toHaveBeenCalledTimes(1);
      view.unmount();
    }
  });

  it("over: no Hang up, and what went wrong with its one action", () => {
    setCall("ended", { status: "ended", ended: { reason: "credit_exhausted", message: "You're out of Reliant credit." } });
    render(<CallStage layout={layout({ on: false })} />);
    expect(screen.queryByRole("button", { name: "Hang up" })).toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent("You're out of Reliant credit.");
    expect(screen.getByRole("button", { name: "Add credit" })).toBeInTheDocument();
  });

  it("Hang up names its key, but not on a phone, which has none", () => {
    setCall("live");
    const view = render(<CallButtons layout={layout()} />);
    expect(screen.getByRole("button", { name: "Hang up" })).toHaveTextContent("Esc");
    view.rerender(<CallButtons layout={layout({ wide: false, phone: true })} />);
    expect(screen.getByRole("button", { name: "Hang up" })).not.toHaveTextContent("Esc");
  });

  it("says that others read the chat, while they do", () => {
    setCall("live");
    const view = render(<CallStage layout={layout()} />);
    expect(screen.queryByTestId("voice-call-shared")).toBeNull();
    act(() => useVoiceCallStore.setState({ audience: "org" }));
    view.rerender(<CallStage layout={layout()} />);
    expect(screen.getByTestId("voice-call-shared")).toHaveTextContent("Shared");
  });

  it.each([true, false])("the rings follow the voice, and stand still under reduced motion (%s)", (reduce) => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: reduce && query.includes("reduced-motion") }));
    try {
      let level = 0;
      render(<CallRings state="speaking" size={200} level={() => level} />);
      const drawn = () => screen.getByTestId("call-rings").style.getPropertyValue("--level");
      act(() => void vi.advanceTimersByTime(100));
      const quiet = drawn();
      level = 0.2;
      act(() => void vi.advanceTimersByTime(300));
      if (reduce) expect([quiet, drawn()]).toEqual(["0.6", "0.6"]);
      else expect(Number(drawn())).toBeGreaterThan(Number(quiet));
    } finally {
      vi.unstubAllGlobals();
      vi.useRealTimers();
    }
  });

  const never = new Promise<void>(() => undefined);
  const Waits = () => {
    use(never);
    return null;
  };
  it.each([
    ["lies over the page", <LoadingSpinner key="over" />],
    ["stands in for a page React has put aside", <Waits key="instead" />],
  ])("a loading screen that %s: the call's row has Hang up, and goes again with it", async (_, loading) => {
    const hangUp = vi.fn(async () => undefined);
    setCall("live");
    act(() => useVoiceCallStore.setState({ hangUp, arrived: true }));
    const page = (over: ReactNode) => (
      <SurfaceProvider surface="desktop">
        <Suspense fallback={<p>Loading</p>}>
          <CallScreenContext.Provider value={true}>
            <ComposerCallBar chatId="c1" />
          </CallScreenContext.Provider>
          {over}
        </Suspense>
        <AwayCallBar />
      </SurfaceProvider>
    );
    const view = render(page(null));
    expect(screen.queryByTestId("voice-away-bar")).toBeNull();
    view.rerender(page(loading));
    fireEvent.click(within(screen.getByTestId("voice-away-bar")).getByRole("button", { name: "Hang up" }));
    expect(hangUp).toHaveBeenCalledTimes(1);
    view.rerender(page(null));
    await waitFor(() => expect(screen.queryByTestId("voice-away-bar")).toBeNull());
  });

  it("the composer's bar draws nothing here, but still says the call is on screen", () => {
    setCall("live");
    render(
      <CallScreenContext.Provider value={true}>
        <ComposerCallBar chatId="c1" />
      </CallScreenContext.Provider>,
    );
    expect(screen.queryByTestId("voice-call-bar")).toBeNull();
    expect(screen.getByTestId("voice-call-marker")).toHaveAttribute("data-on-call", "true");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("reads out finished lines only", () => {
    setCall("live");
    const said = { key: "k1", role: "user", text: "Is there a test?", at: 1 };
    act(() => publishLiveTranscript({ transcript: [said], partial: "And for", partialKey: "k2", partialAt: 2 } as never, "c1"));
    render(<CallStage layout={layout()} />);
    expect(screen.getByRole("log")).toHaveTextContent(/^You: Is there a test\?$/);
  });
});

it("a line is newest, last or older; other rows have no age", () => {
  expect([...lineAges([true, false, true, true, false])]).toEqual([[0, "older"], [2, "last"], [3, "newest"]]);
  expect(lineAges([false]).size).toBe(0);
});

describe("what the call screen leaves out of the timeline", () => {
  const row = (id: string, role: MessageRole, block: object, displayStyle = DisplayStyle.UNSPECIFIED): Message => create(MessageSchema, { id, chatId: "c1", thread: "c1", role, displayStyle, contentBlocks: [{ id: `${id}-0`, index: 0, ...block }] });
  const asks = (id: string, tool: string) => row(id, MessageRole.USER, { type: ContentBlockType.TEXT, content: `${RELAY_PREFIX} call \`${tool}\` with {} [ref ${id}]` });
  const calls = (id: string, toolName: string) => row(id, MessageRole.ASSISTANT, { type: ContentBlockType.TOOL_CALL, toolCallId: id, toolName });
  const rows = [asks("r1", "spawn"), calls("m1", "spawn"), asks("r2", "spawn_send"), calls("m2", "spawn_send"), row("s1", MessageRole.USER, { type: ContentBlockType.TEXT, content: "Hello" }, DisplayStyle.TRANSCRIPT)];
  it("a sub-agent it started stays; a message passed on to one goes, here only", () => {
    expect(withoutCallPlumbing(rows, true).map((m) => m.id)).toEqual(["m1", "s1"]);
    expect(withoutCallPlumbing(rows).map((m) => m.id)).toEqual(["m1", "m2", "s1"]);
  });
});
