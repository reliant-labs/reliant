// Copyright (c) 2026 Reliant Labs

/** When Escape may end a voice call (contexts.ts): only from the call's own composer, with nothing else for the key to do. */

import { afterEach, describe, expect, it } from "vitest";
import { detectActiveContexts } from "../contexts";

function page({ onCall = true, draft = "", also = "" } = {}) {
  document.body.innerHTML = `
    <div data-composer>
      ${onCall ? '<div data-on-call="true"></div>' : '<div data-on-call="false"></div>'}
      <textarea data-context="chat-input"></textarea>
    </div>
    <input id="search" /><button id="other">x</button>${also}`;
  document.querySelector("textarea")!.value = draft;
}
const hangsUp = (target: string | null = null) => detectActiveContexts(target ? document.querySelector(target) : document.body).includes("voice-call");

afterEach(() => void (document.body.innerHTML = ""));

describe("Escape during a call", () => {
  it("hangs up from the call's text box and from the page around it", () => {
    page();
    expect(hangsUp("textarea")).toBe(true);
    expect(hangsUp()).toBe(true);
    expect(hangsUp("#other")).toBe(true);
  });

  it("does not where the call is not on screen, or is over", () => {
    page({ onCall: false });
    expect(hangsUp()).toBe(false);
    document.body.innerHTML = '<div data-testid="voice-away-bar"></div>';
    expect(hangsUp()).toBe(false);
  });

  it("does not with something typed in the box", () => {
    page({ draft: "half a line" });
    expect(hangsUp("textarea")).toBe(false);
    expect(hangsUp()).toBe(false);
  });

  it("does not while a menu, a dialog or another layer is open", () => {
    for (const layer of ['<div role="menu"></div>', '<div role="dialog"></div>', '<div role="listbox"></div>', "<div data-escape-layer></div>"]) {
      page({ also: layer });
      expect(hangsUp(), layer).toBe(false);
    }
  });

  it("does not from another field or a terminal", () => {
    page({ also: '<div class="xterm"><textarea id="term"></textarea></div>' });
    expect(hangsUp("#search")).toBe(false);
    expect(hangsUp("#term")).toBe(false);
  });
});
