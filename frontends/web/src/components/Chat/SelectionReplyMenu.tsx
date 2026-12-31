// Copyright (c) 2026 Reliant Labs

/**
 * The menu on text selected in a message: Reply (a quote in the composer) and
 * Copy.
 *
 * It opens when the pointer lets go of a selection, or Shift when the
 * selection was made from the keyboard, and never takes focus: the selection
 * stays, and Cmd+C and extending it work as they would without the menu. It
 * follows the text when the transcript scrolls (a reply being written scrolls
 * it all the time) and goes when the selection does.
 *
 * Not for touch, where the system draws its own menu on a selection: there,
 * and for anyone who cannot select page text, "Reply to part" is one of the
 * message's actions (ReplyToPartDialog).
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, Reply } from "lucide-react";
import Popover from "../forge-ui/popover";
import { quotableSelection, type QuotableSelection } from "../../lib/quoteReply";
import { logger } from "../../lib/logger";
import { useShortcutLabel } from "../../store/shortcutsStore";
import { quoteInComposer, useCanQuote } from "./quoteTarget";

/** The panel's fixed height, so its place above the text is known before it is drawn. */
const MENU_HEIGHT_PX = 40;
const GAP_PX = 6;
const VIEWPORT_PADDING_PX = 8;
const COPIED_MS = 1200;

const ITEM_CLASS =
  "inline-flex h-8 items-center gap-1.5 rounded-md px-2.5 text-ui text-foreground hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/**
 * Where the menu goes: above the selected text on screen, or below it when
 * there is no room above. Null when none of the text is on screen.
 */
export function menuAnchor(ranges: Range[]): { x: number; y: number } | null {
  const scroller = ranges[0]?.startContainer.parentElement?.closest('[data-context="transcript"]')?.getBoundingClientRect();
  const top = Math.max(0, scroller?.top ?? 0);
  const bottom = Math.min(window.innerHeight, scroller?.bottom ?? window.innerHeight);
  const lines = ranges
    .flatMap((range) => Array.from(range.getClientRects()))
    .filter((rect) => rect.width > 0 && rect.bottom > top && rect.top < bottom);
  if (lines.length === 0) return null;
  const first = lines.reduce((a, b) => (b.top < a.top ? b : a));
  const last = lines.reduce((a, b) => (b.bottom > a.bottom ? b : a));
  const above = Math.max(first.top, top) - GAP_PX - MENU_HEIGHT_PX;
  return above >= VIEWPORT_PADDING_PX
    ? { x: first.left, y: above }
    : { x: last.left, y: Math.min(last.bottom, bottom) + GAP_PX };
}

export function SelectionReplyMenu({ chatId }: { chatId: string | null | undefined }) {
  const canReply = useCanQuote(chatId);
  const [open, setOpen] = useState<{ quote: QuotableSelection; anchor: { x: number; y: number } } | null>(null);
  const [copied, setCopied] = useState(false);
  const shortcut = useShortcutLabel("focusChat");
  const close = useCallback(() => setOpen(null), []);

  const enabled = !!chatId && canReply;
  useEffect(() => {
    if (!enabled) return;
    let timer: number | undefined;
    const read = () => {
      const quote = quotableSelection();
      const anchor = quote && quote.chatId === chatId ? menuAnchor(quote.ranges) : null;
      setCopied(false);
      setOpen(quote && anchor ? { quote, anchor } : null);
    };
    // A click on selected text clears the selection only after pointerup.
    const readSoon = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(read, 0);
    };
    const onPointerUp = (event: PointerEvent) => {
      if (event.pointerType === "touch" || event.button !== 0) return;
      if (event.target instanceof Element && event.target.closest("[data-selection-menu]")) return;
      readSoon();
    };
    const onKeyUp = (event: KeyboardEvent) => {
      if (event.key === "Shift") readSoon();
    };
    document.addEventListener("pointerup", onPointerUp);
    document.addEventListener("keyup", onKeyUp);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("pointerup", onPointerUp);
      document.removeEventListener("keyup", onKeyUp);
      setOpen(null);
    };
  }, [enabled, chatId]);

  // While open: follow the text, and go with the selection.
  const ranges = open?.quote.ranges;
  useEffect(() => {
    if (!ranges) return;
    const follow = () => {
      const anchor = menuAnchor(ranges);
      setOpen((current) => current && anchor && { ...current, anchor });
    };
    const onSelectionChange = () => {
      const selection = window.getSelection();
      if (!selection || selection.isCollapsed) setOpen(null);
    };
    window.addEventListener("scroll", follow, true);
    window.addEventListener("resize", follow);
    document.addEventListener("selectionchange", onSelectionChange);
    return () => {
      window.removeEventListener("scroll", follow, true);
      window.removeEventListener("resize", follow);
      document.removeEventListener("selectionchange", onSelectionChange);
    };
  }, [ranges]);

  const closing = useRef<number | undefined>(undefined);
  useEffect(() => {
    if (!copied) return;
    closing.current = window.setTimeout(close, COPIED_MS);
    return () => window.clearTimeout(closing.current);
  }, [copied, close]);

  if (!open) return null;

  const reply = () => {
    close();
    quoteInComposer(open.quote.chatId, open.quote.markdown);
  };

  const copy = async () => {
    try {
      // The browser's own copy of the selection, as Cmd+C does it: with its formatting.
      if (!document.execCommand("copy")) {
        await navigator.clipboard.writeText(window.getSelection()?.toString() ?? "");
      }
      setCopied(true);
    } catch (error) {
      logger.error("Failed to copy the selection:", error);
    }
  };

  return (
    <Popover
      open
      onOpenChange={(next) => !next && close()}
      anchor={open.anchor}
      label="Selected text"
      // Focus stays where it is: moving it would drop the selection.
      onOpenFocus={() => {}}
    >
      <div
        data-selection-menu
        className="box-border flex h-[38px] items-center gap-0.5 px-[3px]"
        // A press on the menu must not clear the selection it is about.
        onMouseDown={(event) => event.preventDefault()}
      >
        <button type="button" onClick={reply} className={ITEM_CLASS}>
          <Reply className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
          Reply
          {shortcut && (
            <kbd className="font-mono text-meta text-muted-foreground" aria-hidden>
              {shortcut}
            </kbd>
          )}
        </button>
        <button type="button" onClick={() => void copy()} className={ITEM_CLASS}>
          {copied ? (
            <Check className="h-3.5 w-3.5 text-success-ink" aria-hidden />
          ) : (
            <Copy className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
          )}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
    </Popover>
  );
}
