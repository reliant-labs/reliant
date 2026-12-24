// Copyright (c) 2026 Reliant Labs

/**
 * The text box while someone dictates into it: what was typed, the words
 * heard, and which are which. Words come in stretches: each is sent again and
 * again as it is recognised better (the tail), then once for good.
 *
 * Whatever was typed stays: words go in after a selection, never over it,
 * and cancelling takes out only them. Words the person has changed while
 * they were still being recognised are theirs: only later words follow.
 */

interface Range {
  start: number;
  end: number;
}

export interface Dictated {
  /** All the box shows. */
  text: string;
  /** The dictated parts of it that are settled, in order. */
  marks: Range[];
  /** The words still being recognised, with the spaces put around them. */
  tail: Range | null;
  /** Where the next words go. */
  at: number;
  /** Words of the current stretch heard so far. */
  heard: number;
  /** How many of them the person has changed: those are not put in again. */
  taken: number;
}

export function beginDictation(text: string, at: number): Dictated {
  return { text, marks: [], tail: null, at, heard: 0, taken: 0 };
}

/** The box without the words still being recognised. */
export function settledText({ text, tail }: Dictated): string {
  return tail ? text.slice(0, tail.start) + text.slice(tail.end) : text;
}

/** The box without anything dictated. */
export function typedText(d: Dictated): string {
  return [...settleTail(d).marks].reverse().reduce((text, m) => text.slice(0, m.start) + text.slice(m.end), d.text);
}

/** Takes the words still being recognised as they are. */
export function settleTail(d: Dictated): Dictated {
  if (!d.tail) return d;
  const marks = [...d.marks, d.tail].sort((a, b) => a.start - b.start);
  return { ...d, marks, tail: null, taken: d.heard };
}

/** Where `range` is once from..to has become `length` characters that are not part of it. */
function around(range: Range, from: number, to: number, length: number): Range[] {
  const moved = length - (to - from);
  return [
    { start: range.start, end: Math.min(range.end, from) },
    { start: Math.max(range.start, to) + moved, end: range.end + moved },
  ].filter((r) => r.end > r.start);
}

/** Puts in what was heard of the current stretch; `done`: it will not change any more. */
export function hearWords(d: Dictated, heard: string, done: boolean): Dictated {
  const all = heard.trim().split(/\s+/).filter(Boolean);
  const words = all.slice(d.taken).join(" ");
  const from = d.tail?.start ?? d.at;
  const to = d.tail?.end ?? d.at;
  const before = d.text.slice(0, from);
  const after = d.text.slice(to);
  const lead = words && /[^\s([{“‘]$/.test(before) && !/^[.,!?;:]/.test(words) ? " " : "";
  const trail = words && /^[^\s.,!?;:)\]}”’]/.test(after) ? " " : "";
  const put = lead + words + trail;
  const range = { start: from, end: from + put.length };
  const marks = d.marks.flatMap((m) => around(m, from, to, put.length));
  const next: Dictated = {
    text: before + put + after,
    marks,
    tail: put ? range : null,
    at: range.end - trail.length,
    heard: all.length,
    taken: d.taken,
  };
  return done ? { ...settleTail(next), heard: 0, taken: 0 } : next;
}

/** Where a caret or selection of the box is once `next` has been heard. A caret behind the last word stays behind it. */
export function movedSelection(d: Dictated, next: Dictated, start: number, end: number): [number, number] {
  if (start === end && start === d.at) return [next.at, next.at];
  const from = d.tail?.start ?? d.at;
  const to = d.tail?.end ?? d.at;
  const move = (c: number) => (c <= from ? c : c >= to ? c + next.text.length - d.text.length : Math.min(c, next.at));
  return [move(start), move(end)];
}

/** What changed from `old` to `text`: from..to of the old became `length` characters. `caret` is where an edit by hand ended. */
function difference(old: string, text: string, caret?: number): { from: number; to: number; length: number } {
  const shorter = Math.min(old.length, text.length);
  let same = 0;
  if (caret !== undefined && text.length - caret <= shorter && old.endsWith(text.slice(caret))) same = text.length - caret;
  else while (same < shorter && old[old.length - 1 - same] === text[text.length - 1 - same]) same++;
  let from = 0;
  while (from < shorter - same && old[from] === text[from]) from++;
  return { from, to: old.length - same, length: text.length - same - from };
}

/** The person has changed the box to `text`. */
export function editDictated(before: Dictated, text: string, caret?: number): Dictated {
  if (text === before.text) return before;
  const { from, to, length } = difference(before.text, text, caret);
  const { tail } = before;
  const changesWords = tail && (from === to ? from > tail.start && from <= before.at : from < tail.end && to > tail.start);
  const d = changesWords ? settleTail(before) : before;
  const moved = length - (to - from);
  return {
    ...d,
    text,
    marks: d.marks.flatMap((m) => around(m, from, to, length)),
    tail: d.tail && (around(d.tail, from, to, length)[0] ?? null),
    at: d.at < from ? d.at : d.at >= to ? d.at + moved : from + length,
  };
}

/** The app has changed the box's settled text (a prompt was inserted, the box was cleared). */
export function replaceSettled(d: Dictated, settled: string): Dictated {
  const { from, to, length } = difference(settledText(d), settled);
  const shown = (c: number) => (d.tail && c > d.tail.start ? c + d.tail.end - d.tail.start : c);
  const put = settled.slice(from, from + length);
  return editDictated(d, d.text.slice(0, shown(from)) + put + d.text.slice(shown(to)), shown(from) + length);
}
