// Copyright (c) 2026 Reliant Labs

/**
 * Speaking into a composer's text box. It only ever writes text there: it
 * sends nothing, and needs no chat, project or machine.
 *
 * The words still being recognised live here and are drawn by the text box
 * alone (ChatTextArea). The composer gets the settled text, about once a
 * sentence, so that it does little while the microphone is read.
 *
 * One composer records at a time, and never during a call.
 */

import { createStore, type StoreApi } from "zustand/vanilla";
import type { CallProblem } from "./callProblem";
import { beginDictation, editDictated, hearWords, movedSelection, replaceSettled, settledText, settleTail, typedText, type Dictated } from "./dictationText";

/** What the microphone and the speech service report. */
export interface DictationEvents {
  /** The microphone is open: whatever is said from now on counts. */
  onListening(): void;
  /** What is heard of the current stretch; `done`: it will not change any more. */
  onWords(text: string, done: boolean): void;
  /** There is sound but nothing is recognised in it; `hint` says why that may be. */
  onUnheard(hint: string): void;
  /** It is over without `finish` or `close`: something went wrong, or the server's limit was reached. */
  onProblem(problem: CallProblem): void;
}

/** A microphone with the speech service behind it. */
export interface DictationSource {
  /** Closes the microphone; resolves once the last words were handed on, or have taken too long. */
  finish(): Promise<void>;
  /** Closes everything at once. Nothing is reported after it. */
  close(): void;
  /** How loud it is now, 0..1. */
  level(): number;
}

export type OpenDictation = (events: DictationEvents) => DictationSource;

/** The composer's text, as the composer keeps it. */
export interface DictationBox {
  element(): HTMLTextAreaElement | null;
  setValue(text: string): void;
}

export type DictationPhase = "idle" | "starting" | "listening" | "finishing";

export interface DictationState {
  phase: DictationPhase;
  /** What the box shows, when that is not simply the composer's text. */
  dictated: Dictated | null;
  /** Where the box's selection goes once it shows that. Null once it is there. */
  selection: [number, number] | null;
  /** Date.now() since the microphone is open. */
  since: number | null;
  /** Why no words come, while none do. */
  hint: string | null;
  problem: CallProblem | null;
  /** The box has held dictated text since it was last empty: a narrow composer gives it more room. */
  roomy: boolean;
}

const IDLE = { phase: "idle", since: null, hint: null } as const;

/** The box without the dictated words, and with them (null: there are none). */
function bothWays(d: Dictated) {
  const { text, marks, at } = settleTail(d);
  return {
    without: { text: typedText(d), caret: marks[0]?.start ?? at },
    words: marks.length > 0 ? { text, caret: at } : null,
  };
}

/** The dictation that is on. */
let recording: Dictation | null = null;

export class Dictation {
  readonly store: StoreApi<DictationState> = createStore(() => ({ ...IDLE, dictated: null, selection: null, problem: null, roomy: false }));
  private source: DictationSource | null = null;
  private finishing: Promise<boolean> | null = null;
  /** The composer's text as last seen or set, and what was set but not seen yet. */
  private value = "";
  private set: string[] = [];
  /** Whether the person has put the caret somewhere: before that, words go to the end. */
  private placed = false;
  /** The box before and after the words last came in or were taken out, and the caret in each. */
  private last: Record<"before" | "after", { text: string; caret: number }> | null = null;
  /** Words that wait until the person has finished composing a character (an IME). */
  private held: Array<{ words: string; done: boolean }> | null = null;

  private readonly open: OpenDictation;
  private readonly box: DictationBox;

  constructor(open: OpenDictation, box: DictationBox) {
    this.open = open;
    this.box = box;
  }

  get on(): boolean {
    return this.store.getState().phase !== "idle";
  }

  /** How loud it is now, 0..1. */
  level(): number {
    return this.source?.level() ?? 0;
  }

  start(): void {
    if (this.on) return;
    recording?.stopNow();
    recording = this;
    const { dictated, selection } = this.store.getState();
    const text = dictated?.text ?? this.value;
    const at = this.placed ? (selection?.[1] ?? this.box.element()?.selectionEnd ?? text.length) : text.length;
    this.store.setState({ phase: "starting", since: null, problem: null, roomy: true, selection: null, dictated: beginDictation(text, Math.min(at, text.length)) });
    const mine =
      <T extends unknown[]>(then: (...args: T) => void) =>
      (...args: T) => {
        if (this.source === source && this.on) then(...args);
      };
    const source: DictationSource = this.open({
      onListening: mine(() => {
        if (this.store.getState().phase === "starting") this.store.setState({ phase: "listening", since: Date.now() });
      }),
      onWords: mine((words: string, done: boolean) => {
        if (words) this.store.setState({ hint: null });
        this.hear(words, done);
      }),
      onUnheard: mine((hint: string) => this.store.setState({ hint })),
      onProblem: mine((problem: CallProblem) => {
        this.stopNow();
        this.store.setState({ problem });
      }),
    });
    this.source = source;
  }

  /** Stops once the last words are in. False: it was cancelled, left or failed instead. */
  finish(): Promise<boolean> {
    if (this.finishing) return this.finishing;
    const source = this.source;
    if (!source) return Promise.resolve(true);
    this.store.setState({ phase: "finishing" });
    this.finishing = source.finish().then(() => {
      if (this.source !== source) return false;
      this.stopNow();
      return true;
    });
    return this.finishing;
  }

  /** Stops at once, with the words as they are now. */
  stopNow(): void {
    const { dictated, selection } = this.store.getState();
    if (!this.on || !dictated) return;
    this.close();
    const { without, words } = bothWays(dictated);
    this.last = words && { before: without, after: words };
    this.show(settleTail(dictated), selection);
  }

  /** Stops at once and takes the dictated words out again. What was typed stays. */
  cancel(): void {
    const { dictated } = this.store.getState();
    if (!this.on || !dictated) return;
    this.close();
    const { without, words } = bothWays(dictated);
    this.last = words && { before: words, after: without };
    this.showAt(without);
  }

  /** The composer goes away or shows another draft: stops at once and returns the text to keep, if words were arriving. */
  leave(): string | null {
    const { dictated } = this.store.getState();
    const text = this.on && dictated ? dictated.text : null;
    if (this.on) this.close();
    this.set = [];
    this.last = null;
    this.placed = false;
    this.store.setState({ dictated: null, selection: null, problem: null, roomy: false });
    return text;
  }

  dismissProblem(): void {
    this.store.setState({ problem: null });
  }

  /** From here on the box's own caret counts. */
  caretPlaced(): void {
    this.placed = true;
  }

  /** Someone changes the box to `text`. False: it shows the composer's own text, to be changed there. */
  edit(text: string, caret?: number): boolean {
    const { dictated } = this.store.getState();
    if (dictated) this.show(editDictated(dictated, text, caret), null);
    return dictated !== null;
  }

  /** Undoes or redoes the last dictation, or its cancelling. False: the box has changed since. */
  undo(redo: boolean): boolean {
    if (this.on || !this.last) return false;
    const { before, after } = this.last;
    if ((this.store.getState().dictated?.text ?? this.value) !== (redo ? before : after).text) return false;
    this.showAt(redo ? after : before);
    return true;
  }

  /** A character is being composed in the box, which must not change under it. */
  composing(on: boolean): void {
    const held = this.held ?? [];
    this.held = on ? held : null;
    if (!on) held.forEach(({ words, done }) => this.hear(words, done));
  }

  /** The composer's text is now `value`. */
  valueIs(value: string): void {
    const seen = value === this.value ? this.set.length : this.set.indexOf(value) + 1;
    this.set = this.set.slice(seen);
    if (seen === 0 && value !== this.value) {
      this.set = [];
      this.value = value;
      if (value === "") this.placed = false;
      const { dictated, problem } = this.store.getState();
      // Sent or cleared, the text that a problem was about is gone.
      this.store.setState({ dictated: this.on && dictated ? replaceSettled(dictated, value) : dictated, selection: null, problem: value === "" ? null : problem });
    }
    this.letGo();
  }

  private hear(words: string, done: boolean): void {
    if (this.held) return void this.held.push({ words, done });
    const { dictated, selection } = this.store.getState();
    if (!dictated) return;
    const next = hearWords(dictated, words, done);
    const el = this.box.element();
    const [start, end] = selection ?? (el && this.placed ? [el.selectionStart, el.selectionEnd] : [dictated.at, dictated.at]);
    this.show(next, movedSelection(dictated, next, start, end));
  }

  private close(): void {
    this.source?.close();
    this.source = null;
    this.finishing = null;
    if (recording === this) recording = null;
    this.store.setState(IDLE);
  }

  private showAt({ text, caret }: { text: string; caret: number }): void {
    this.show(beginDictation(text, caret), [caret, caret]);
  }

  private show(dictated: Dictated, selection: [number, number] | null): void {
    this.store.setState({ dictated, selection });
    const text = settledText(dictated);
    if (text !== this.value) {
      this.value = text;
      this.set.push(text);
      this.box.setValue(text);
    }
    this.letGo();
  }

  /** Once it is over and the composer has the text, the box shows the composer's again. */
  private letGo(): void {
    if (!this.on && this.set.length === 0) this.store.setState((s) => ({ dictated: null, roomy: s.roomy && this.value !== "" }));
  }
}
