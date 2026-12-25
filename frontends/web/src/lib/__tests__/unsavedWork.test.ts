// Copyright (c) 2026 Reliant Labs
import { afterEach, beforeAll, describe, expect, it } from "vitest";

import { hasUnsavedWork, holdUnsavedWork, watchEditedFields } from "../unsavedWork";

beforeAll(() => watchEditedFields());
afterEach(() => {
  document.body.innerHTML = "";
});

function type(selector: string, text: string) {
  const field = document.querySelector(selector)!;
  if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) field.value = text;
  else field.textContent = text;
  field.dispatchEvent(new Event("input", { bubbles: true, composed: true }));
}

describe("hasUnsavedWork", () => {
  it("is false for a page nobody typed in, whatever its fields hold", () => {
    document.body.innerHTML = `<input value="a saved name"><textarea>saved</textarea>`;
    expect(hasUnsavedWork()).toBe(false);
  });

  it.each([
    ["an input", `<input>`, "input"],
    ["a text area", `<textarea></textarea>`, "textarea"],
    ["an editable block (the composer)", `<div contenteditable="true"></div>`, "div"],
  ])("counts what was typed in %s, until it is emptied", (_, html, selector) => {
    document.body.innerHTML = html;
    type(selector, "half a message");
    expect(hasUnsavedWork()).toBe(true);
    type(selector, "  ");
    expect(hasUnsavedWork()).toBe(false);
  });

  it("forgets a field that left the page, and never counts a search box", () => {
    document.body.innerHTML = `<textarea></textarea><input type="search">`;
    type("textarea", "gone");
    type("input", "find me");
    document.querySelector("textarea")!.remove();
    expect(hasUnsavedWork()).toBe(false);
  });

  it("counts an edited code editor, whose own field stays empty", () => {
    document.body.innerHTML = `<div class="monaco-editor"><textarea></textarea></div>`;
    type("textarea", "");
    expect(hasUnsavedWork()).toBe(true);
  });

  it("counts an open dialog, and a page that says so until it lets go", () => {
    document.body.innerHTML = `<div role="dialog"></div>`;
    expect(hasUnsavedWork()).toBe(true);
    document.body.innerHTML = "";
    const [first, second] = [holdUnsavedWork(), holdUnsavedWork()];
    first();
    first();
    expect(hasUnsavedWork()).toBe(true);
    second();
    expect(hasUnsavedWork()).toBe(false);
  });
});
