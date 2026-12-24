// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";
import { beginDictation, editDictated, hearWords, movedSelection, replaceSettled, settledText, typedText, type Dictated } from "../dictationText";

/** A box as "typed | text", the caret at the bar. */
const box = (s: string) => beginDictation(s.replace("|", ""), s.indexOf("|"));
const hear = (d: Dictated, ...partials: string[]) => partials.reduce((x, w) => hearWords(x, w, false), d);
const done = (d: Dictated, words: string) => hearWords(d, words, true);
/** Types `put` over from..to by hand. */
const type = (d: Dictated, put: string, from: number, to = from) => editDictated(d, d.text.slice(0, from) + put + d.text.slice(to), from + put.length);

describe("words go in at the cursor", () => {
  it.each([
    ["|", "Hello there.", "Hello there."],
    ["Fix|", "the bug", "Fix the bug"],
    ["Fix |", "the bug", "Fix the bug"],
    ["Fix | now", "the bug", "Fix the bug now"],
    ["Fix |now", "the bug", "Fix the bug now"],
    ["|now", "do it", "do it now"],
    ["(|)", "maybe", "(maybe)"],
    ["Line\n|", "Next", "Line\nNext"],
    ["Really|", "?", "Really?"],
  ])("%s", (start, words, text) => {
    const d = done(hear(box(start), words.slice(0, 3)), words);
    expect(d.text).toBe(text);
    expect(typedText(d)).toBe(start.replace("|", ""));
  });

  it("each stretch replaces its own partial words and follows the one before", () => {
    let d = hear(box("a |z"), "I scream", "ice cream");
    expect(d.text).toBe("a ice cream z");
    expect(settledText(d)).toBe("a z");
    d = hear(done(d, "Ice cream."), "and", "and cake");
    expect(d.text).toBe("a Ice cream. and cake z");
    expect(settledText(d)).toBe("a Ice cream. z");
    expect(typedText(d)).toBe("a z");
  });

  it("a stretch that turns out to be nothing leaves nothing", () => {
    expect(done(hear(box("a|b"), "uh"), "").text).toBe("ab");
  });
});

describe("typing while words arrive", () => {
  it("elsewhere: the words go on being corrected", () => {
    let d = hear(box("ab |"), "hello word");
    d = type(d, "X", 1);
    expect(done(d, "Hello world.").text).toBe("aXb Hello world.");
    expect(typedText(d)).toBe("aXb ");
  });

  it("right before them: a typed space is not one of theirs", () => {
    let d = hear(box("ab|"), "hello word");
    d = type(d, " ", 2);
    expect(done(d, "Hello world.").text).toBe("ab Hello world.");
  });

  it("in them: the person's version stays, and only later words follow", () => {
    let d = hear(box("|"), "call Jon");
    d = type(d, "John", 5, 8);
    expect(settledText(d)).toBe("call John");
    d = hear(d, "call Jon tomorrow");
    expect(d.text).toBe("call John tomorrow");
    expect(done(done(d, "Call Jon tomorrow morning."), "Thanks.").text).toBe("call John tomorrow morning. Thanks.");
  });

  it("behind them: what comes next follows what was typed", () => {
    let d = done(box("|"), "One.");
    d = type(d, " two", 4);
    expect(done(d, "Three.").text).toBe("One. two Three.");
    expect(typedText(d)).toBe(" two");
  });

  it("emptied: words said later still arrive, the deleted ones do not", () => {
    const d = type(hear(box("draft |"), "some words"), "", 0, "draft some words".length);
    expect(hear(d, "some words more").text).toBe("more");
  });

  it("cancelling keeps what was typed inside dictated words", () => {
    const d = type(done(box("a |"), "one two"), "TYPED", 6);
    expect(typedText(d)).toBe("a TYPED");
  });
});

describe("the app changes the box", () => {
  it("text put behind leaves the words being recognised as they are", () => {
    const d = replaceSettled(hear(box("a |"), "one"), "a \n\nprompt");
    expect(settledText(d)).toBe("a \n\nprompt");
    expect(done(d, "One.").text).toContain("One.");
  });
  it("cleared", () => {
    const d = replaceSettled(done(box("a |"), "one"), "");
    expect(d).toMatchObject({ text: "", marks: [], at: 0 });
  });
});

describe("the caret", () => {
  const after = (d: Dictated, words: string, start: number, end = start) => movedSelection(d, hearWords(d, words, false), start, end);
  it("follows the last word", () => {
    expect(after(box("ab|"), "cd", 2)).toEqual([5, 5]);
    expect(after(hear(box("ab|z"), "cd"), "cdef", 5)).toEqual([7, 7]);
  });
  it("stays where the person put it", () => {
    const d = hear(box("ab| yz"), "cd");
    expect(after(d, "cdef", 1)).toEqual([1, 1]);
    expect(after(d, "cdef", 8)).toEqual([10, 10]);
  });
  it("a selection keeps its text: the words come after it", () => {
    const d = box("abc|");
    expect(after(d, "cd", 0, 3)).toEqual([0, 3]);
    expect(after(hear(d, "cd"), "cdef", 0, 3)).toEqual([0, 3]);
  });
});

it("any mix of words and typing: what was typed is what remains without the words", () => {
  let seed = 7;
  const random = (n: number) => (seed = (seed * 1103515245 + 12345) % 2147483648) % n;
  for (let run = 0; run < 400; run++) {
    let d = box("Typed first|, then more");
    let said = 0;
    for (let step = 0; step < 12; step++) {
      if (random(3) > 0) {
        const words = Array.from({ length: 1 + random(4) }, () => `w${said}`).join(" ");
        d = hearWords(d, words, random(2) === 0);
        said++;
      } else {
        const typed = typedText(d);
        const at = random(d.text.length + 1);
        d = type(d, "#", at);
        expect(typedText(d).replaceAll("#", "")).toBe(typed.replaceAll("#", ""));
        expect(typedText(d).length).toBe(typed.length + 1);
      }
      for (const r of [...d.marks, ...(d.tail ? [d.tail] : [])]) expect(r.start < r.end && r.end <= d.text.length).toBe(true);
    }
  }
});
