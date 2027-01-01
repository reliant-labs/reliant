/**
 * The menu on text selected in a message (SelectionReplyMenu): when it opens,
 * where, and what Reply and Copy do. The composer is a bare text box that
 * takes quotes the way the real ones do (useQuoteTarget).
 */

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { quoteSource } from "../../../lib/quoteReply";
import { useQuoteTarget } from "../quoteTarget";
import { SelectionReplyMenu } from "../SelectionReplyMenu";

function Composer() {
  const [text, setText] = useState("Typed so far");
  const ref = useRef<HTMLTextAreaElement>(null);
  useQuoteTarget({ chatId: "chat-1", textarea: ref, text, write: setText });
  return <textarea ref={ref} aria-label="Message" value={text} onChange={(e) => setText(e.target.value)} />;
}

function renderChat({ composer = true } = {}) {
  return render(
    <>
      <p {...quoteSource("chat-1", "m1")} data-testid="first">The first answer.</p>
      <p {...quoteSource("chat-1", "m2")} data-testid="second">The second answer.</p>
      <SelectionReplyMenu chatId="chat-1" />
      {composer && <Composer />}
    </>,
  );
}

const textOf = (id: string) => screen.getByTestId(id).firstChild as Text;

async function select(from: [string, number], to: [string, number], pointerType = "mouse") {
  window.getSelection()?.setBaseAndExtent(textOf(from[0]), from[1], textOf(to[0]), to[1]);
  await letGo(pointerType);
}

async function letGo(pointerType = "mouse") {
  // jsdom has no PointerEvent; the menu reads its type and button.
  const event = Object.assign(new MouseEvent("pointerup", { bubbles: true, button: 0 }), { pointerType });
  await act(async () => {
    document.body.dispatchEvent(event);
    await new Promise((resolve) => setTimeout(resolve, 5));
  });
}

const menu = () => screen.queryByRole("dialog", { name: "Selected text" });

let lineTop = 300;
beforeEach(() => {
  lineTop = 300;
  // jsdom lays nothing out.
  Range.prototype.getClientRects = () => [new DOMRect(100, lineTop, 200, 20)] as unknown as DOMRectList;
});
afterEach(() => {
  window.getSelection()?.removeAllRanges();
  Reflect.deleteProperty(Range.prototype, "getClientRects");
  Reflect.deleteProperty(document, "execCommand");
});

describe("SelectionReplyMenu", () => {
  it("quotes the selection below what is typed and puts the cursor under it", async () => {
    renderChat();
    await select(["first", 4], ["first", 16]);
    fireEvent.click(screen.getByRole("button", { name: "Reply" }));

    const box = screen.getByRole<HTMLTextAreaElement>("textbox");
    expect(box).toHaveValue("Typed so far\n\n> first answer\n\n");
    await waitFor(() => expect(box).toHaveFocus());
    expect(box.selectionStart).toBe(box.value.length);
    expect(menu()).toBeNull();
  });

  it("takes no focus and leaves the selection as it is", async () => {
    renderChat();
    await select(["first", 4], ["first", 16]);
    expect(menu()).toBeInTheDocument();
    expect(document.body).toHaveFocus();
    expect(fireEvent.mouseDown(screen.getByRole("button", { name: "Copy" }))).toBe(false);
    expect(window.getSelection()?.toString()).toBe("first answer");
  });

  it("copies as the browser does, and says so", async () => {
    const execCommand = vi.fn(() => true);
    Object.assign(document, { execCommand });
    renderChat();
    await select(["first", 4], ["first", 16]);
    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    expect(execCommand).toHaveBeenCalledWith("copy");
    expect(await screen.findByRole("button", { name: "Copied" })).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toHaveValue("Typed so far");
  });

  it("sits above the text, and below it where there is no room above", async () => {
    renderChat();
    await select(["first", 4], ["first", 16]);
    // 40px of menu and a 6px gap: it ends above the line.
    expect(menu()).toHaveStyle({ top: "254px" });

    lineTop = 20;
    fireEvent.scroll(window);
    expect(menu()).toHaveStyle({ top: "46px" });
  });

  it("opens for a selection that only reaches the start of the next message", async () => {
    renderChat();
    await select(["first", 0], ["second", 0]);
    fireEvent.click(screen.getByRole("button", { name: "Reply" }));
    expect(screen.getByRole("textbox")).toHaveValue("Typed so far\n\n> The first answer.\n\n");
  });

  it("stays away from a selection across two messages", async () => {
    renderChat();
    await select(["first", 4], ["second", 10]);
    expect(menu()).toBeNull();
  });

  it("stays away where there is no composer to reply in", async () => {
    renderChat({ composer: false });
    await select(["first", 4], ["first", 16]);
    expect(menu()).toBeNull();
  });

  it("leaves a touch selection to the system's own menu", async () => {
    renderChat();
    await select(["first", 4], ["first", 16], "touch");
    expect(menu()).toBeNull();
  });

  it("opens for a selection made with Shift and the arrows, and closes on Escape", async () => {
    renderChat();
    window.getSelection()?.setBaseAndExtent(textOf("first"), 4, textOf("first"), 9);
    await act(async () => {
      fireEvent.keyUp(document.body, { key: "Shift" });
      await new Promise((resolve) => setTimeout(resolve, 5));
    });
    expect(menu()).toBeInTheDocument();
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(menu()).toBeNull();
    expect(window.getSelection()?.toString()).toBe("first");
  });

  it("goes with the selection", async () => {
    renderChat();
    await select(["first", 4], ["first", 16]);
    window.getSelection()?.removeAllRanges();
    act(() => void document.dispatchEvent(new Event("selectionchange")));
    expect(menu()).toBeNull();
  });
});
