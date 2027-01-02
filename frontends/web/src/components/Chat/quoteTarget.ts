// Copyright (c) 2026 Reliant Labs

/**
 * Where a reply's quote goes: the composer on screen for a chat. Each composer
 * registers itself while it takes text, so a chat that has none (someone
 * reading another member's chat) offers no reply.
 */

import { useEffect, useRef, type RefObject } from "react";
import { create } from "zustand";
import { quotableSelection, withQuote } from "../../lib/quoteReply";

type AddQuote = (markdown: string) => void;

const useQuoteTargets = create<{ targets: Record<string, AddQuote | undefined> }>(() => ({ targets: {} }));

/** Whether a reply to a message of this chat has a composer to go to. */
export function useCanQuote(chatId: string | null | undefined): boolean {
  return useQuoteTargets((state) => !!chatId && !!state.targets[chatId]);
}

/** Adds the quote to the chat's composer and puts the cursor below it. False: the chat has none. */
export function quoteInComposer(chatId: string, markdown: string): boolean {
  const add = useQuoteTargets.getState().targets[chatId];
  add?.(markdown);
  return !!add;
}

/**
 * Replies to the text selected in a message, if there is any and its chat has
 * a composer: what the "focus the chat" shortcut does first.
 */
export function replyToSelection(): boolean {
  const quote = quotableSelection();
  return !!quote && quoteInComposer(quote.chatId, quote.markdown);
}

interface QuoteTargetOptions {
  /** The composer's chat; none, or a composer that takes no text, registers nothing. */
  chatId: string | null | undefined;
  textarea: RefObject<HTMLTextAreaElement | null>;
  /** The composer's text, for when its box is not on screen (a question has its place). */
  text: string;
  /** Replaces what the box shows, and brings the box back if a question has its place. */
  write: (text: string) => void;
}

export function useQuoteTarget({ chatId, textarea, text, write }: QuoteTargetOptions): void {
  const latest = useRef({ text, write });
  latest.current = { text, write };
  useEffect(() => {
    if (!chatId) return;
    const add: AddQuote = (markdown) => {
      // The box, not the composer's text: dictated words still being recognised are only there.
      latest.current.write(withQuote(textarea.current?.value ?? latest.current.text, markdown));
      // The box shows the new text, or is back at all, only once that has rendered.
      requestAnimationFrame(() => {
        const box = textarea.current;
        if (!box) return;
        box.focus();
        box.setSelectionRange(box.value.length, box.value.length);
        box.scrollTop = box.scrollHeight;
      });
    };
    useQuoteTargets.setState(({ targets }) => ({ targets: { ...targets, [chatId]: add } }));
    return () =>
      useQuoteTargets.setState(({ targets }) => (targets[chatId] === add ? { targets: { ...targets, [chatId]: undefined } } : { targets }));
  }, [chatId, textarea]);
}
