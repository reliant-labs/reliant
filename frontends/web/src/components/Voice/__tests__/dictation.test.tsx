// Copyright (c) 2026 Reliant Labs

/** Dictation in a composer: its text box, bar and button, with the microphone and server played by the test. */

import { act, fireEvent, render, screen } from "@testing-library/react";
import { useCallback, useRef, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DictationEvents, DictationSource } from "../dictation";

const server = vi.hoisted(() => ({ opened: [] as Array<{ events: DictationEvents; closed: boolean; lastWords: () => void }> }));
vi.mock("../dictationSource", () => ({
  useCanDictate: () => true,
  openDictation: (events: DictationEvents): DictationSource => {
    const it = { events, closed: false, lastWords: () => {} };
    server.opened.push(it);
    return { finish: () => new Promise((resolve) => (it.lastWords = resolve)), close: () => ((it.closed = true), it.lastWords()), level: () => 0 };
  },
}));
vi.mock("../microphone", () => ({ fetchMicrophone: vi.fn(), prepareMicrophone: vi.fn() }));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("../../../store/chatStoreHooks", () => ({ useActiveChatId: () => null }));

import { ChatTextArea } from "../../Chat/ChatTextArea";
import { DictateButton } from "../DictateButton";
import { DictationBar } from "../DictationBar";
import { useDictation } from "../useDictation";
import { useVoiceCallStore } from "../voiceCallStore";

const sent = vi.fn();
const drafts = new Map<string, string>();
let renders = 0;

function Composer({ chat = "a", also }: { chat?: string; also?: string }) {
  const [text, setText] = useState(drafts.get(chat) ?? "");
  const [shown, setShown] = useState(chat);
  if (shown !== chat) {
    setShown(chat);
    setText(drafts.get(chat) ?? "");
  }
  renders++;
  const ref = useRef<HTMLTextAreaElement>(null);
  const { dictation, submitAfter, waiting } = useDictation({
    textarea: ref,
    value: text,
    setValue: setText,
    keepDraft: useCallback((t: string) => void drafts.set(chat, t), [chat]),
    submit: () => send(),
  });
  const send = () => {
    if (submitAfter()) return;
    sent(text);
    setText("");
  };
  return (
    <>
      <DictationBar dictation={dictation} />
      <ChatTextArea ref={ref} value={text} onChange={setText} onSend={send} dictation={dictation} isolated />
      <DictateButton dictation={dictation} />
      <output>{text}</output>
      {waiting && <i data-testid="waiting" />}
      {also && <button onClick={() => setText(also)}>also</button>}
    </>
  );
}

const box = () => screen.getByTestId<HTMLTextAreaElement>("chat-input");
const button = () => screen.getByTestId("dictate-button");
const now = () => server.opened[server.opened.length - 1];
const hear = (words: string, done = false) => act(async () => now().events.onWords(words, done));
const type = (text: string, caret = text.length) =>
  act(async () => {
    fireEvent.change(box(), { target: { value: text, selectionStart: caret, selectionEnd: caret } });
  });
async function dictate() {
  await act(async () => fireEvent.click(button()));
  await act(async () => now().events.onListening());
}
const stop = async () => {
  await act(async () => fireEvent.click(button()));
  await act(async () => now().lastWords());
};
const key = (k: string, more = {}) => act(async () => void fireEvent.keyDown(box(), { key: k, ...more }));

beforeEach(() => {
  server.opened = [];
  drafts.clear();
  sent.mockClear();
});
afterEach(() => act(() => useVoiceCallStore.setState({ phase: "idle" })));

describe("dictating", () => {
  it("words appear as they are recognised, stay when it stops, and nothing is sent", async () => {
    render(<Composer />);
    await type("Note:");
    await dictate();
    expect(screen.getByTestId("dictation-bar")).toHaveTextContent("Recording");
    await hear("call jon");
    expect(box().value).toBe("Note: call jon");
    await hear("Call John.", true);
    await stop();
    expect(box().value).toBe("Note: Call John.");
    expect(document.querySelector("output")).toHaveTextContent("Note: Call John.");
    expect(now().closed).toBe(true);
    expect(screen.queryByTestId("dictation-bar")).toBeNull();
    expect(sent).not.toHaveBeenCalled();
    expect(box()).toHaveAttribute("data-roomy");
    await type("");
    expect(box()).not.toHaveAttribute("data-roomy");
  });

  it("words still being recognised do not draw the composer again", async () => {
    render(<Composer />);
    await dictate();
    await hear("one");
    const before = renders;
    for (const words of ["one two", "one two three", "one two three four"]) await hear(words);
    expect(box().value).toBe("one two three four");
    expect(renders).toBe(before);
  });

  it("selected text stays: the words go behind it", async () => {
    render(<Composer />);
    await type("keep this word");
    box().focus();
    box().setSelectionRange(5, 9);
    await dictate();
    await hear("here", true);
    expect(box().value).toBe("keep this here word");
    expect(box().value.slice(box().selectionStart, box().selectionEnd)).toBe("this");
  });

  it("typing while words arrive keeps both", async () => {
    render(<Composer />);
    await dictate();
    await hear("the plan");
    await type("My notes. the plan", 10);
    await hear("The plan is ready.", true);
    expect(box().value).toBe("My notes. The plan is ready.");
  });

  it("nothing changes under a character being composed", async () => {
    render(<Composer />);
    await dictate();
    fireEvent.compositionStart(box());
    await hear("hello", true);
    expect(box().value).toBe("");
    await act(async () => void fireEvent.compositionEnd(box()));
    expect(box().value).toBe("hello");
  });

  it("says so when nothing is recognised, until something is", async () => {
    render(<Composer />);
    await dictate();
    await act(async () => now().events.onUnheard("English only."));
    expect(screen.getByTestId("dictation-bar")).toHaveTextContent("English only.");
    await hear("oh");
    expect(screen.queryByText("English only.")).toBeNull();
  });

  it("text the app puts in the box meanwhile is kept, and so are the words", async () => {
    render(<Composer also="From a prompt." />);
    await dictate();
    await hear("One.", true);
    await act(async () => fireEvent.click(screen.getByText("also")));
    await hear("two");
    expect(box().value).toContain("From a prompt.");
    expect(box().value).toContain("two");
  });
});

describe("cancel and undo", () => {
  it("cancel takes out the words and leaves what was typed, before and meanwhile", async () => {
    render(<Composer />);
    await type("Before.");
    await dictate();
    await hear("Spoken.", true);
    await type("Before. Spoken. typed");
    await hear("more");
    await act(async () => fireEvent.click(screen.getByTestId("dictation-cancel")));
    expect(box().value).toBe("Before. typed");
    expect(now().closed).toBe(true);
    await key("z", { ctrlKey: true });
    expect(box().value).toBe("Before. Spoken. typed more");
  });

  it("Escape cancels", async () => {
    render(<Composer />);
    await dictate();
    await hear("oops");
    await key("Escape");
    expect(box().value).toBe("");
  });

  it("undo takes the words out, redo puts them back; after a change by hand it is the browser's again", async () => {
    render(<Composer />);
    await type("a");
    await dictate();
    await hear("b c", true);
    await stop();
    await key("z", { metaKey: true });
    expect(box().value).toBe("a");
    await key("z", { metaKey: true, shiftKey: true });
    expect(box().value).toBe("a b c");
    await type("a b c!");
    await key("z", { metaKey: true });
    expect(box().value).toBe("a b c!");
  });
});

describe("sending", () => {
  it("waits for the last words, and sends once", async () => {
    render(<Composer />);
    await dictate();
    await hear("send thi");
    await key("Enter");
    expect(screen.getByTestId("waiting")).toBeInTheDocument();
    expect(sent).not.toHaveBeenCalled();
    await hear("Send this.", true);
    await act(async () => now().lastWords());
    expect(sent.mock.calls).toEqual([["Send this."]]);
    expect(box().value).toBe("");
  });

  it("asked again it sends at once what is there, and only once", async () => {
    render(<Composer />);
    await dictate();
    await hear("send thi");
    await key("Enter");
    await key("Enter");
    expect(sent.mock.calls).toEqual([["send thi"]]);
    await act(async () => now().lastWords());
    expect(sent).toHaveBeenCalledTimes(1);
    expect(box().value).toBe("");
    expect(screen.queryByTestId("waiting")).toBeNull();
  });

  it("does not send when the connection broke off meanwhile: the words are there to check", async () => {
    render(<Composer />);
    await dictate();
    await hear("send thi");
    await key("Enter");
    await act(async () => {
      now().events.onProblem({ title: "The connection dropped." });
      now().lastWords();
    });
    expect(sent).not.toHaveBeenCalled();
    expect(box().value).toBe("send thi");
    expect(screen.getByRole("alert")).toHaveTextContent("The connection dropped.");
    await key("Enter"); // looked at, and sent
    expect(sent.mock.calls).toEqual([["send thi"]]);
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("it stops", () => {
  it("in another chat: the words are in the draft of the one they were spoken in", async () => {
    drafts.set("b", "of b");
    const { rerender } = render(<Composer chat="a" />);
    await dictate();
    await hear("for a");
    rerender(<Composer chat="b" />);
    expect(now().closed).toBe(true);
    await hear("late");
    expect(box().value).toBe("of b");
    expect(drafts.get("a")).toBe("for a");
    expect(drafts.get("b")).toBe("of b");
  });

  it("when the composer goes away", async () => {
    const { unmount } = render(<Composer />);
    await dictate();
    await hear("half a");
    unmount();
    expect(now().closed).toBe(true);
    expect(drafts.get("a")).toBe("half a");
  });

  it("when a call starts, and there is no mic button during one", async () => {
    render(<Composer />);
    await dictate();
    await hear("before the call");
    act(() => useVoiceCallStore.setState({ phase: "starting" }));
    expect(now().closed).toBe(true);
    expect(box().value).toBe("before the call");
    expect(drafts.get("a")).toBe("before the call");
    expect(screen.queryByTestId("dictate-button")).toBeNull();
  });

  it("when another composer starts", async () => {
    render(
      <>
        <Composer chat="a" />
        <Composer chat="b" />
      </>,
    );
    const [a, b] = screen.getAllByTestId("dictate-button");
    await act(async () => fireEvent.click(a));
    await act(async () => fireEvent.click(b));
    expect(server.opened.map((o) => o.closed)).toEqual([true, false]);
  });
});
