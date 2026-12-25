// Copyright (c) 2026 Reliant Labs

/** Dictation in one composer, and its text box while words arrive. */

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { useStore } from "zustand";
import { registerDraftFlush } from "../../lib/draftFlush";
import { Dictation } from "./dictation";
import { openDictation } from "./dictationSource";
import { callActive, useVoiceCallStore } from "./voiceCallStore";

export interface UseDictationOptions {
  textarea: RefObject<HTMLTextAreaElement | null>;
  /** The composer's text. */
  value: string;
  setValue: (text: string) => void;
  /** Keeps `text` as the draft it was spoken into, even once the composer shows another. A new function means another draft. */
  keepDraft: (text: string) => void;
  /** Sends or queues what is in the box. */
  submit: () => void;
}

export function useDictation({ textarea, value, setValue, keepDraft, submit }: UseDictationOptions) {
  const latest = useRef({ setValue, submit });
  latest.current = { setValue, submit };
  const [dictation] = useState(() => new Dictation(openDictation, { element: () => textarea.current, setValue: (text) => latest.current.setValue(text) }));

  useLayoutEffect(() => dictation.valueIs(value), [dictation, value]);

  // A layout effect, so that its clean-up runs before the composer reads the next draft.
  useLayoutEffect(() => {
    const keep = (text: string | null) => {
      if (text !== null) keepDraft(text);
    };
    const stopAndKeep = () => {
      const text = dictation.on ? (dictation.store.getState().dictated?.text ?? null) : null;
      dictation.stopNow();
      keep(text);
    };
    const unregister = registerDraftFlush(stopAndKeep);
    // A call takes the microphone, and may take the page to its own chat at once.
    const uncall = useVoiceCallStore.subscribe((s) => {
      if (callActive(s.phase)) stopAndKeep();
    });
    return () => {
      unregister();
      uncall();
      keep(dictation.leave());
    };
  }, [dictation, keepDraft]);

  // Escape, where the app's shortcuts have it (config/shortcuts.yaml).
  useEffect(() => {
    const cancel = () => dictation.cancel();
    window.addEventListener("cancel-dictation", cancel);
    return () => window.removeEventListener("cancel-dictation", cancel);
  }, [dictation]);

  const dictating = useStore(dictation.store, (s) => s.phase !== "idle");
  /** The box shows text, though the composer may not have it yet. */
  const hasWords = useStore(dictation.store, (s) => !!s.dictated?.text.trim());

  /** A submit waits for the last words. */
  const [waiting, setWaiting] = useState(false);
  const waits = useRef(false);
  const [finished, setFinished] = useState(0);
  useEffect(() => {
    if (finished > 0) latest.current.submit(); // by now with the last words in the composer's text
  }, [finished]);
  /**
   * Stops a dictation that is on and submits once its last words are in, or at
   * once when asked again. False when none is on: the caller submits.
   */
  const submitAfter = useCallback((): boolean => {
    if (!dictation.on) return false;
    const submitNow = () => setFinished((n) => n + 1);
    if (waits.current) {
      dictation.stopNow(); // the wait below then ends without submitting
      submitNow();
      return true;
    }
    waits.current = true;
    setWaiting(true);
    void dictation.finish().then((well) => {
      waits.current = false;
      setWaiting(false);
      if (well) submitNow();
    });
    return true;
  }, [dictation]);

  return { dictation, dictating, hasWords, submitAfter, waiting };
}

const NONE = new Dictation(
  () => {
    throw new Error("this text box takes no dictation");
  },
  { element: () => null, setValue: () => undefined },
);

/** What the text box shows and does with its changes: only it is drawn again for every word. */
export function useDictatedBox(dictation: Dictation | undefined, textarea: RefObject<HTMLTextAreaElement | null>, value: string, onChange: (text: string) => void) {
  const store = (dictation ?? NONE).store;
  const dictated = useStore(store, (s) => s.dictated);
  const selection = useStore(store, (s) => s.selection);
  const roomy = useStore(store, (s) => s.roomy);
  /** Puts the caret where it belongs among the words. Out of focus that waits: Safari would take the focus. */
  const placeCaret = useCallback(() => {
    const el = textarea.current;
    const { selection } = store.getState();
    if (!selection || !el || document.activeElement !== el) return;
    el.setSelectionRange(...selection);
    store.setState({ selection: null });
  }, [store, textarea]);
  useLayoutEffect(placeCaret, [placeCaret, selection]);
  const change = useCallback(
    (text: string, caret?: number) => {
      dictation?.caretPlaced();
      if (!dictation?.edit(text, caret)) onChange(text);
    },
    [dictation, onChange],
  );
  const onFocus = useCallback(() => {
    dictation?.caretPlaced();
    placeCaret();
  }, [dictation, placeCaret]);
  /** A tap or click puts the caret itself. */
  const onPointerDown = useCallback(() => {
    if (store.getState().selection) store.setState({ selection: null });
  }, [store]);
  /** Escape drops the dictation, undo and redo take its words out and put them back. True: it was for the dictation. */
  const onKey = useCallback(
    (e: KeyboardEvent<HTMLTextAreaElement>): boolean => {
      if (!dictation || e.nativeEvent.isComposing) return false;
      if (e.key === "Escape" && dictation.on) {
        dictation.cancel();
        return true;
      }
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return false;
      const key = e.key.toLowerCase();
      if (key === "z") return dictation.undo(e.shiftKey);
      return key === "y" && !e.shiftKey && dictation.undo(true);
    },
    [dictation],
  );
  const composing = {
    onCompositionStart: () => dictation?.composing(true),
    onCompositionEnd: () => dictation?.composing(false),
  };
  return { shown: dictated?.text ?? value, roomy, change, onFocus, onPointerDown, onKey, composing };
}
