// Copyright (c) 2026 Reliant Labs

/** The row under the composer's text: Done and Send while a dictation is on, and no Stop for the agent. */

import { act, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DictationEvents, DictationSource } from "../dictation";

const server = vi.hoisted(() => ({ events: null as DictationEvents | null, lastWords: () => {} }));
vi.mock("../dictationSource", () => ({
  useCanDictate: () => true,
  openDictation: (events: DictationEvents): DictationSource => {
    server.events = events;
    return { finish: () => new Promise((resolve) => (server.lastWords = resolve)), close: () => server.lastWords(), level: () => 0 };
  },
}));
vi.mock("../microphone", () => ({ fetchMicrophone: vi.fn(), prepareMicrophone: vi.fn() }));
vi.mock("../VoiceMicButton", () => ({ VoiceMicButton: () => <button>Call again</button> }));
vi.mock("../ComposerCallBar", () => ({ ComposerCallBar: () => null, useComposerOnCall: () => false }));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("../../../store/chatStoreHooks", () => ({ useActiveChatId: () => null }));
vi.mock("../../../store/globalDataStore", () => ({ useModels: () => ({ models: [], tiers: {}, loading: false, error: null }) }));
vi.mock("../../Chat/AccountUsageChip", () => ({ useAccountUsageChip: () => null }));
vi.mock("../../Chat/ComposerModelName", () => ({ ComposerModelName: () => null }));

import { ComposerActionSlot } from "../../Chat/ChatActionButtons";
import { GeneralConversationInput } from "../../Chat/GeneralConversationInput";

const onStop = vi.fn();
const onSend = vi.fn().mockResolvedValue(true);

function General({ busy, text = "" }: { busy: boolean; text?: string }) {
  const [draft, setDraft] = useState(text);
  return <GeneralConversationInput draft={draft} onDraftChange={setDraft} onSend={onSend} onStop={onStop} busy={busy} sessionId="s" orgId="o" />;
}

/** The names of the row's buttons, in order. */
const row = () => {
  const mic = screen.getByTestId("dictate-button");
  let el: HTMLElement = mic;
  while (!el.querySelector('[data-testid="send-button"], [data-testid="stop-button"], [data-testid="queue-send-button"]')) el = el.parentElement!;
  return [...el.querySelectorAll("button")].map((b) => b.getAttribute("aria-label") ?? b.textContent);
};
const press = (name: string) => act(async () => fireEvent.click(screen.getByRole("button", { name })));
const hear = (words: string) => act(async () => server.events!.onWords(words, true));

beforeEach(() => {
  onStop.mockClear();
  onSend.mockClear();
});
afterEach(() => vi.useRealTimers());

describe.each([[true, "Stop the agent"], [false, "Send message"]] as const)("agent running: %s", (busy, last) => {
  it("has Done and Send in every phase of a dictation, empty or not, and is as before after it", async () => {
    render(<General busy={busy} />);
    expect(row()).toEqual(["Call again", "Dictate", last]);

    await press("Dictate"); // starting
    expect(row()).toEqual(["Done", "Send message"]);
    expect(screen.getByRole("button", { name: "Send message" })).toBeDisabled();

    await act(async () => server.events!.onListening());
    expect(row()).toEqual(["Done", "Send message"]);
    await hear("Some words.");
    expect(row()).toEqual(["Done", "Send message"]);
    const send = screen.getByRole("button", { name: "Send message" });
    if (busy) expect(send).toBeDisabled(); // nothing is queued here
    else expect(send).toBeEnabled();

    await press("Done"); // finishing
    expect(row()).toEqual(["Done", "Send message"]);
    await act(async () => server.lastWords());
    expect(row()).toEqual(["Call again", "Dictate", last]);
    expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("Some words.");
    expect(onSend).not.toHaveBeenCalled();
  });
});

it("Escape cancels the dictation and leaves the agent running", async () => {
  render(<General busy />);
  await press("Dictate");
  await hear("Some words.");
  await act(async () => void fireEvent.keyDown(screen.getByRole("textbox"), { key: "Escape" }));
  expect(screen.getByRole<HTMLTextAreaElement>("textbox").value).toBe("");
  expect(row()).toEqual(["Call again", "Dictate", "Stop the agent"]);
  expect(onStop).not.toHaveBeenCalled();
});

describe("the action slot while the agent runs and can be queued to", () => {
  const onQueue = vi.fn();
  const slot = (dictating: boolean, text: boolean) => (
    <ComposerActionSlot onSend={onSend} onStop={onStop} onQueue={onQueue} isStreaming hasContent={text} hasText={text} disabled={false} dictating={dictating} sendKeyHint="Enter" />
  );
  const names = () => screen.getAllByRole("button").map((b) => b.getAttribute("aria-label"));

  it("is Queue alone with text, and Send, disabled, without", () => {
    const { rerender } = render(slot(true, true));
    expect(names()).toEqual(["Queue message for the agent's next turn"]);
    fireEvent.click(screen.getByRole("button"));
    expect(onQueue).toHaveBeenCalledTimes(1);
    rerender(slot(true, false));
    expect(names()).toEqual(["Send message"]);
    expect(screen.getByRole("button")).toBeDisabled();
    rerender(slot(false, true));
    expect(names()).toEqual(["Stop the agent", "Queue message for the agent's next turn"]);
    rerender(slot(false, false));
    expect(names()).toEqual(["Stop the agent"]);
  });

  it("a second tap on Done, where Stop has just come up, does not stop the agent; a later one does", () => {
    vi.useFakeTimers({ toFake: ["performance"] });
    const { rerender } = render(slot(true, true));
    rerender(slot(false, true));
    vi.advanceTimersByTime(200);
    fireEvent.click(screen.getByTestId("stop-button"));
    expect(onStop).not.toHaveBeenCalled();
    vi.advanceTimersByTime(400);
    fireEvent.click(screen.getByTestId("stop-button"));
    expect(onStop).toHaveBeenCalledTimes(1);
  });
});
