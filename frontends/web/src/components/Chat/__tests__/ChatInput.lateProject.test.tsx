/**
 * A chat's composer can be used before the chat's project and workspace are
 * selected: a link opened on a phone shows the chat first. Their arrival is
 * not another draft. Dictation goes on, and what was typed or said stays.
 *
 * The dictation is the real one, up to the browser's microphone and socket.
 */

import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithQuery } from "../../../test/renderWithQuery";
import { useProjectStore } from "../../../store/projectStore";
import { useWorktreeStore } from "../../../store/worktreeStore";
import { useWorkspaceStateStore } from "../../../store/workspaceStateStore";
import type { FakeSocket } from "../../Voice/__tests__/fakes";

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver;

const browser = vi.hoisted(() => ({
  sockets: [] as unknown[],
  /** Answers getUserMedia, which waits until then. */
  allowMicrophone: () => {},
}));
vi.mock("../../Voice/microphone", () => ({
  fetchMicrophone: () => undefined,
  prepareMicrophone: () => undefined,
  openMicrophone: () => ({ started: Promise.resolve(), stop: () => ({ behindMs: 0, startLostMs: 0 }) }),
}));
vi.mock("../../Voice/dictationSource", async (importActual) => {
  const { dictationSource } = await importActual<typeof import("../../Voice/dictationSource")>();
  const { FakeSocket } = await vi.importActual<typeof import("../../Voice/__tests__/fakes")>("../../Voice/__tests__/fakes");
  return {
    useCanDictate: () => true,
    openDictation: dictationSource({
      url: () => "wss://cp/v1/voice/session/dictation",
      protocols: async () => ["bearer", "t"],
      createSocket: (url, protocols) => {
        const socket = new FakeSocket(url, protocols);
        browser.sockets.push(socket);
        return socket;
      },
      askForMicrophone: () =>
        new Promise((resolve) => {
          browser.allowMicrophone = () => resolve({ getTracks: () => [{ stop: () => undefined, onended: null }] } as unknown as MediaStream);
        }),
      supported: async () => true,
    }),
  };
});

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("../../../lib/toast-manager", () => ({
  toast: { error: vi.fn(), info: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));
vi.mock("../../../hooks/chat-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/chat-queries")>("../../../hooks/chat-queries");
  const chats: Record<string, unknown> = {
    a: { id: "a", projectId: "p1", worktreeId: "w1" },
    b: { id: "b", projectId: "p2", worktreeId: "w2" },
  };
  return {
    ...actual,
    useChat: (id?: string) => ({ data: id ? chats[id] : undefined, isLoading: false }),
    useChatSelection: () => ({ data: undefined, isLoading: false }),
    getChatFromCache: () => undefined,
  };
});
vi.mock("../../../hooks/question-queries", () => ({
  usePendingQuestions: () => ({ data: { questions: [] }, isLoading: false }),
}));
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
    useWorkflows: () => ({ workflows: [], loading: false, error: null }),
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
vi.mock("../../../store/chatStoreHooks", () => ({ useActiveChatId: () => undefined }));

import { ChatInput } from "../ChatInput";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { emptyChatPullReads } from "@/test/chatPullReads";

const box = () => screen.getByTestId<HTMLTextAreaElement>("chat-input");
const mic = () => screen.getByTestId("dictate-button");
const sockets = () => browser.sockets as FakeSocket[];
const type = (text: string) => act(async () => void fireEvent.change(box(), { target: { value: text, selectionStart: text.length, selectionEnd: text.length } }));
const enter = () => act(async () => void fireEvent.keyDown(box(), { key: "Enter" }));

const selectProject = (id: string) => act(async () => useProjectStore.setState({ currentProject: { id } as never }));
const selectWorktree = (id: string) => act(async () => useWorktreeStore.setState({ currentWorktreeId: id }));

const drafts = () => useWorkspaceStateStore.getState();
const draftOf = (chat: string, project: string, worktree: string) => drafts().getWorktreeState(project, worktree).chatDrafts[chat] ?? "";

/** Saves what the draft's debounce still holds. */
const leavePage = () => act(() => void window.dispatchEvent(new Event("pagehide")));

const tapMic = () => act(async () => void fireEvent.click(mic()));
const allowMicrophone = () => act(async () => browser.allowMicrophone());
const hear = (words: string, done = false) => act(async () => sockets()[0].server({ type: done ? "final" : "partial", text: words }));
async function dictate() {
  await tapMic();
  await allowMicrophone();
  await waitFor(() => expect(sockets()).toHaveLength(1));
  await act(async () => sockets()[0].onopen?.({}));
}
async function done() {
  await tapMic();
  await act(async () => sockets()[0].server({ type: "done", reason: "stopped" }));
  await waitFor(() => expect(mic()).toHaveAccessibleName("Dictate"));
}

beforeEach(() => {
  browser.sockets = [];
  setTransport(mockTransport(emptyChatPullReads()));
  useProjectStore.setState({ currentProject: null });
  useWorktreeStore.setState({ currentWorktreeId: null });
  drafts().reset();
});
afterEach(() => setTransport(null));

describe("dictating as the chat's project arrives", () => {
  it("goes on when the project arrives while the microphone starts", async () => {
    renderWithQuery(<ChatInput onSend={vi.fn()} chatId="a" />);
    await tapMic();
    expect(mic()).toHaveAccessibleName("Done");
    await selectProject("p1");
    await allowMicrophone();
    // One assertion for both: ended, it says Dictate again and never opens a socket.
    await waitFor(() => expect({ button: mic().getAttribute("aria-label"), sockets: sockets().length }).toEqual({ button: "Done", sockets: 1 }));
    expect(screen.getByTestId("dictation-bar")).toHaveTextContent("Recording");
  });

  it("goes on when the project arrives while words come in", async () => {
    renderWithQuery(<ChatInput onSend={vi.fn()} chatId="a" />);
    await dictate();
    await hear("One.", true);
    await hear("tw");
    await selectProject("p1");
    expect(mic()).toHaveAccessibleName("Done");
    expect(sockets()[0].closed).toBeNull();
    await hear("Two.", true);
    expect(box().value).toBe("One. Two.");
    await done();
    expect(box().value).toBe("One. Two.");
    await waitFor(() => expect(draftOf("a", "p1", "w1")).toBe("One. Two."));
  });

  it("goes on when the workspace arrives late", async () => {
    await selectProject("p1");
    renderWithQuery(<ChatInput onSend={vi.fn()} chatId="a" />);
    await dictate();
    await hear("One.", true);
    await selectWorktree("w1");
    expect(mic()).toHaveAccessibleName("Done");
    expect(sockets()[0].closed).toBeNull();
    await hear("Two.", true);
    await done();
    expect(box().value).toBe("One. Two.");
    await waitFor(() => expect(draftOf("a", "p1", "w1")).toBe("One. Two."));
  });

  it("goes on in a new chat, and puts the saved draft first once it is over", async () => {
    drafts().setNewChatDraft("p1", "Saved.");
    renderWithQuery(<ChatInput onSend={vi.fn()} />);
    await dictate();
    await hear("new wor");
    await selectProject("p1");
    expect(mic()).toHaveAccessibleName("Done");
    await hear("New words.", true);
    expect(box().value).toBe("New words."); // nothing jumps while someone speaks
    leavePage();
    expect(drafts().getNewChatDraft("p1")).toBe("Saved.\nNew words.");
    await waitFor(() => expect(box().value).toBe("Saved.\nNew words."));
  });

  it("puts the saved draft in when nothing was said", async () => {
    drafts().setNewChatDraft("p1", "Saved.");
    renderWithQuery(<ChatInput onSend={vi.fn()} />);
    await dictate();
    await selectProject("p1");
    await done();
    await waitFor(() => expect(box().value).toBe("Saved."));
    expect(drafts().getNewChatDraft("p1")).toBe("Saved.");
  });

  it("Send sends the words the box shows, and leaves the saved draft", async () => {
    drafts().setNewChatDraft("p1", "Saved.");
    const onSend = vi.fn().mockResolvedValue(undefined);
    renderWithQuery(<ChatInput onSend={onSend} />);
    await dictate();
    await selectProject("p1");
    await hear("New words.", true);
    await enter();
    await act(async () => sockets()[0].server({ type: "done", reason: "stopped" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0][0]).toBe("New words.");
    await waitFor(() => expect(box().value).toBe("Saved."));
    leavePage();
    expect(drafts().getNewChatDraft("p1")).toBe("Saved.");
  });
});

describe("dictating as another draft is shown", () => {
  it("ends in another chat, whose project comes with it: the words are the old chat's", async () => {
    drafts().setChatDraft("p2", "w2", "b", "of b");
    await selectProject("p1");
    await selectWorktree("w1");
    const { rerender } = renderWithQuery(<ChatInput onSend={vi.fn()} chatId="a" />);
    await dictate();
    await hear("for a");
    // The context can change before the chat on screen does.
    await selectProject("p2");
    await selectWorktree("w2");
    rerender(<ChatInput onSend={vi.fn()} chatId="b" />);
    await waitFor(() => expect(mic()).toHaveAccessibleName("Dictate"));
    expect(sockets()[0].closed).not.toBeNull();
    expect(box().value).toBe("of b");
    expect(draftOf("a", "p1", "w1")).toBe("for a");
    expect(draftOf("b", "p2", "w2")).toBe("of b");
  });

  it("ends when a new chat goes from one project to another, and each keeps its draft", async () => {
    drafts().setNewChatDraft("p2", "of p2");
    await selectProject("p1");
    renderWithQuery(<ChatInput onSend={vi.fn()} />);
    await dictate();
    await hear("for p1");
    await selectProject("p2");
    expect(mic()).toHaveAccessibleName("Dictate");
    expect(sockets()[0].closed).not.toBeNull();
    expect(box().value).toBe("of p2");
    expect(drafts().getNewChatDraft("p1")).toBe("for p1");
    expect(drafts().getNewChatDraft("p2")).toBe("of p2");
  });
});

describe("typing before the chat's project arrives", () => {
  it("keeps what was typed, and saves it as the chat's draft", async () => {
    renderWithQuery(<ChatInput onSend={vi.fn()} chatId="a" />);
    await type("typed early");
    await selectProject("p1");
    await selectWorktree("w1");
    expect(box().value).toBe("typed early");
    await waitFor(() => expect(draftOf("a", "p1", "w1")).toBe("typed early"));
  });

  it("shows a draft saved under the project's main workspace, as a phone used to", async () => {
    drafts().setChatDraft("p1", "main", "a", "from before");
    renderWithQuery(<ChatInput onSend={vi.fn()} chatId="a" />);
    await selectProject("p1");
    await selectWorktree("main");
    expect(box().value).toBe("from before");
    expect(draftOf("a", "p1", "w1")).toBe("from before");
    expect(draftOf("a", "p1", "main")).toBe("");
  });

  it("puts a new chat's saved draft first", async () => {
    drafts().setNewChatDraft("p1", "Saved.");
    renderWithQuery(<ChatInput onSend={vi.fn()} />);
    await type("typed early");
    await selectProject("p1");
    expect(box().value).toBe("Saved.\ntyped early");
    expect(drafts().getNewChatDraft("p1")).toBe("Saved.\ntyped early");
  });

  it("loads the saved draft into an empty box", async () => {
    drafts().setNewChatDraft("p1", "Saved.");
    renderWithQuery(<ChatInput onSend={vi.fn()} />);
    await selectProject("p1");
    expect(box().value).toBe("Saved.");
  });

  it("a new chat's last keystrokes stay in the project they were typed in", async () => {
    await selectProject("p1");
    renderWithQuery(<ChatInput onSend={vi.fn()} />);
    await type("for p1");
    await selectProject("p2"); // before the draft's debounce has saved it
    expect(box().value).toBe("");
    leavePage();
    expect(drafts().getNewChatDraft("p1")).toBe("for p1");
    expect(drafts().getNewChatDraft("p2")).toBe("");
  });
});

describe("sending before the chat's project arrives", () => {
  it("sends what is in the box, and leaves no draft of it", async () => {
    const onSend = vi.fn().mockResolvedValue(undefined);
    renderWithQuery(<ChatInput onSend={onSend} chatId="a" />);
    await type("ship it");
    await enter();
    expect(onSend.mock.calls[0][0]).toBe("ship it");
    await selectProject("p1");
    await selectWorktree("w1");
    leavePage();
    expect(box().value).toBe("");
    expect(draftOf("a", "p1", "w1")).toBe("");
  });

  it("leaves no draft when the same text was saved before", async () => {
    drafts().setNewChatDraft("p1", "ship it");
    const onSend = vi.fn().mockResolvedValue(undefined);
    renderWithQuery(<ChatInput onSend={onSend} />);
    await type("ship it");
    await selectProject("p1");
    expect(box().value).toBe("ship it");
    await enter();
    expect(onSend.mock.calls[0][0]).toBe("ship it");
    leavePage();
    expect(box().value).toBe("");
    expect(drafts().getNewChatDraft("p1")).toBe("");
  });

  it("on a phone, a project that arrives during the send leaves only the draft saved before", async () => {
    drafts().setNewChatDraft("p1", "Saved.");
    let sent = () => {};
    const onSend = vi.fn(() => new Promise<void>((resolve) => (sent = resolve)));
    renderWithQuery(
      <SurfaceProvider surface="mobile">
        <ChatInput onSend={onSend} />
      </SurfaceProvider>,
    );
    await type("ship it");
    await act(async () => void fireEvent.click(screen.getByTestId("send-button")));
    expect(onSend).toHaveBeenCalledTimes(1);
    await selectProject("p1");
    await act(async () => sent());
    await waitFor(() => expect(box().value).toBe("Saved."));
    expect(drafts().getNewChatDraft("p1")).toBe("Saved.");
  });
});
