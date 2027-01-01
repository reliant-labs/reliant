// Copyright (c) 2026 Reliant Labs

/**
 * "Reply to part": pick a part of a message in a read-only text field and
 * quote it. The way to reply to a part from the keyboard, with a screen reader
 * and on a phone, where the page's text cannot be selected (a phone's message
 * is a long-press surface, see useLongPress).
 *
 * The field holds the message's own Markdown, so what is picked is quoted as
 * it was written.
 */

import { useEffect, useRef, useState } from "react";
import Button from "../forge-ui/button";
import Textarea from "../forge-ui/textarea";
import { useSurface } from "../../lib/surfaceContext";
import { markdownOfSlice } from "../../lib/quoteReply";
import { ComposerSheet } from "./ComposerSheet";
import { quoteInComposer } from "./quoteTarget";

export function ReplyToPartDialog({ chatId, text, onClose }: { chatId: string; text: string; onClose: () => void }) {
  const field = useRef<HTMLTextAreaElement>(null);
  const [picked, setPicked] = useState(false);
  const isMobile = useSurface() === "mobile";

  // Not React's onSelect: browsers fire selectionchange on the field itself,
  // which React drops, so a selection made without a mouse or a key (a phone's
  // handles) would never be seen.
  useEffect(() => {
    const read = () => {
      const { selectionStart = 0, selectionEnd = 0 } = field.current ?? {};
      setPicked(selectionEnd > selectionStart);
    };
    document.addEventListener("selectionchange", read);
    return () => document.removeEventListener("selectionchange", read);
  }, []);

  const reply = () => {
    const { selectionStart = 0, selectionEnd = 0 } = field.current ?? {};
    const part = selectionEnd > selectionStart ? markdownOfSlice(text, selectionStart, selectionEnd) : "";
    onClose();
    quoteInComposer(chatId, part.trim() ? part : text);
  };

  return (
    <ComposerSheet title="Reply to part of this message" onClose={onClose}>
      <p id="reply-to-part-help" className="text-ui text-muted-foreground">
        Select the part you want to reply to.
      </p>
      <Textarea
        ref={field}
        readOnly
        value={text}
        aria-label="Message text"
        aria-describedby="reply-to-part-help"
        rows={12}
        // 16px on a phone: iOS zooms into a smaller field.
        textareaSize={isMobile ? "lg" : "md"}
      />
      <div className="flex justify-end">
        <Button onClick={reply} className={isMobile ? "min-h-[44px] w-full" : undefined}>
          {picked ? "Reply with selection" : "Reply with whole message"}
        </Button>
      </div>
    </ComposerSheet>
  );
}
