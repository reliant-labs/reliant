/**
 * Typing while a voice call is on in the chat: a line goes to the voice
 * agent, even with the chat's own agent working. What the voice agent cannot
 * take goes to the chat's agent as ever, after the call's transcript is saved.
 */

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { queryClient } from "../../../lib/query-client";

const CHAT_ID = "chat-call";

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver;

const { sendAgentMessageMock } = vi.hoisted(() => ({ sendAgentMessageMock: vi.fn() }));

setTransport(
  mockTransport({
    // The server leaves async questions out of the pending list.
    "QuestionService.ListPendingQuestions": { response: { questions: [] } },
    "QuestionService.ListAsyncQuestions": { response: { questions: [] } },
    "QuestionService.ResolveQuestion": { response: {} },
    "ChatService.SendAgentMessage": (req: unknown) => sendAgentMessageMock(req),
  }),
);
vi.mock("../../../lib/toast-manager", () => ({
  toast: { error: vi.fn(), info: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));
vi.mock("../../../hooks/chat-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/chat-queries")>(
    "../../../hooks/chat-queries",
  );
  return {
    ...actual,
    // The main thread's id is the chat id.
    useChat: () => ({ data: { id: CHAT_ID, workflowId: CHAT_ID }, isLoading: false }),
    getChatFromCache: () => undefined,
    // The composer reads the chat's server-side selection on mount (a GetChat).
    // Unmocked, that request reached the network guard only sometimes: after
    // the test under load, or never (flake: reliant#2366's class).
    useChatSelection: () => ({ data: undefined, isLoading: false }),
  };
});


const NO_PRESETS = { presets: [] as never[], loading: false };
const NO_MODELS = { models: [] as never[] };
const NO_SLASH_COMMANDS: never[] = [];
vi.mock("../../../store/globalDataStore", () => ({
  useModels: () => NO_MODELS,
  useGlobalDataStore: Object.assign(() => undefined, { getState: () => ({ models: [] }) }),
}));
vi.mock("../../Settings/ModelPreferences", () => ({ loadTagModelConfigs: vi.fn().mockResolvedValue({}) }));
vi.mock("../../../hooks/useSlashCommands", () => ({ useSlashCommands: () => NO_SLASH_COMMANDS }));
// The selected workflow has no inputs. One stable result, as React Query
// returns one: a fresh object per render re-derives the params every render.
vi.mock("../../../hooks/workflow-queries", async (importActual) => {
  const NO_DEFINITION = { data: { workflow: undefined, version: 0, status: "complete", validationErrors: [] } };
  return {
    ...(await importActual<typeof import("../../../hooks/workflow-queries")>()),
    fetchWorkflow: vi.fn().mockResolvedValue(NO_DEFINITION.data),
    useWorkflowDefinitionQuery: () => NO_DEFINITION,
  };
});
vi.mock("../../../hooks/preset-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/preset-queries")>()),
  usePresetsForWorkflow: () => NO_PRESETS,
  fetchDefaultPresets: vi.fn().mockResolvedValue({}),
}));
vi.mock("../settings", () => ({ ChatSettingsPopover: () => null }));
vi.mock("../WorkflowSelector", () => ({ WorkflowSelector: () => null }));

const typeOnCall = vi.fn((_chatId: string, _text: string) => true);
vi.mock("../../Voice/voiceCallStore", async (importActual) => ({
  ...(await importActual<typeof import("../../Voice/voiceCallStore")>()),
  typeOnCall: (chatId: string, text: string) => typeOnCall(chatId, text),
}));

import { ChatInput } from "../ChatInput";
import { onBeforeChatSend } from "../../../lib/beforeChatSend";
import { useVoiceCallStore } from "../../Voice/voiceCallStore";
import { initialVoiceState } from "../../Voice/voiceSession";

const onSend = vi.fn(async () => undefined);
function renderComposer(isStreaming: boolean) {
  return render(
    <QueryClientProvider client={queryClient}>
      <ChatInput onSend={onSend} chatId={CHAT_ID} isStreaming={isStreaming} />
    </QueryClientProvider>,
  );
}
async function type(text: string) {
  const editor = await screen.findByTestId("chat-input");
  editor.textContent = text;
  fireEvent.input(editor);
  await act(async () => {
    fireEvent.keyDown(editor, { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false });
  });
  return editor;
}
const onCall = (canType: boolean) => useVoiceCallStore.setState({ phase: "live", chatId: CHAT_ID, arrived: true, voice: { ...initialVoiceState(), status: "live", canType } });

beforeEach(() => {
  vi.clearAllMocks();
  queryClient.clear();
  typeOnCall.mockReturnValue(true);
  sendAgentMessageMock.mockResolvedValue({ success: true, message: "" });
});
afterEach(() => {
  queryClient.clear();
<<<<<<< HEAD
  act(() => useVoiceCallStore.setState({ phase: "idle", chatId: null, ordinary: false, voice: initialVoiceState() }));
=======
  act(() => useVoiceCallStore.setState({ phase: "idle", chatId: null, voice: initialVoiceState() }));
>>>>>>> refs/remotes/origin/main
});

describe("typing during a voice call", () => {
  it.each([true, false])("a line goes to the voice agent (the chat's own agent working: %s), and the box is cleared", async (working) => {
    onCall(true);
    renderComposer(working);
    const editor = await type("how is it going?");
    expect(typeOnCall).toHaveBeenCalledWith(CHAT_ID, "how is it going?");
    expect(onSend).not.toHaveBeenCalled();
    expect(sendAgentMessageMock).not.toHaveBeenCalled();
    await waitFor(() => expect(editor.textContent).toBe(""));
  });

<<<<<<< HEAD
  it("in an ordinary chat its agent, at work, can be stopped until something is typed; a voice chat's helper has no such button", async () => {
    onCall(true);
    renderComposer(true);
    expect(await screen.findByTestId("send-button")).toBeInTheDocument();
    expect(screen.queryByTestId("stop-button")).toBeNull();
    act(() => useVoiceCallStore.setState({ ordinary: true }));
    expect(screen.getByTestId("stop-button")).toBeInTheDocument();
    const editor = screen.getByTestId("chat-input");
    editor.textContent = "and the docs";
    fireEvent.input(editor);
    expect(await screen.findByTestId("send-button")).toBeInTheDocument();
    expect(screen.queryByTestId("stop-button")).toBeNull();
  });

=======
>>>>>>> refs/remotes/origin/main
  it("with an older voice server it goes to the chat's own agent, after what was said is saved", async () => {
    const saved = vi.fn(async () => expect(sendAgentMessageMock).not.toHaveBeenCalled());
    const off = onBeforeChatSend(saved);
    onCall(false);
    renderComposer(true);
    await type("keep going");
    await waitFor(() => expect(sendAgentMessageMock).toHaveBeenCalledWith(expect.objectContaining({ chatId: CHAT_ID, message: "keep going" })));
    expect(saved).toHaveBeenCalledWith(CHAT_ID);
    expect(typeOnCall).not.toHaveBeenCalled();
    off();
  });

  it("a line the call refuses is sent to the chat's agent, not lost", async () => {
    typeOnCall.mockReturnValue(false);
    onCall(true);
    renderComposer(true);
    await type("a very long text");
    await waitFor(() => expect(sendAgentMessageMock).toHaveBeenCalledWith(expect.objectContaining({ message: "a very long text" })));
  });
});
