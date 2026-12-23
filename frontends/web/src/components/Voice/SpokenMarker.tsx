// Copyright (c) 2026 Reliant Labs

import { Search } from "lucide-react";
import { QUIET_ROW_ICON_SLOT_CLASS } from "../Chat/QuietRow";
import { cn } from "../../lib/utils";
import { CUT_MARK, useLiveTranscript } from "./liveTranscript";

/**
 * Says that a message was spoken in a voice call (a DISPLAY_STYLE_TRANSCRIPT
 * row) to a screen reader. On screen the timeline's one "Voice call" caption
 * says it for the whole call.
 */
export function SpokenMarker() {
  return (
    <span className="sr-only" data-testid="spoken-marker">
      Spoken
    </span>
  );
}

/**
 * What the agent said, as said: speech has no markdown. The part of a cut
 * reply the person did not hear follows it, struck through, for as long as
 * this page knows it (liveTranscript.ts).
 */
export function SpokenText({ messageId, text, className }: { messageId: string; text: string; className?: string }) {
  const unheard = useLiveTranscript((s) => s.unheard[messageId]);
  const heard = unheard && text.endsWith(CUT_MARK) ? text.slice(0, -CUT_MARK.length) : text;
  return (
    <p className={cn("whitespace-pre-wrap break-words text-foreground", className)}>
      {heard}
      {unheard && (
        <>
          {" "}
          <s className="text-muted-foreground" aria-label="not heard" data-testid="voice-unheard">
            {unheard}
          </s>
        </>
      )}
    </p>
  );
}

/** What the voice looked up or did for a turn ("Searched Gmail"), as quiet as an activity row. */
export function ToolUseLine({ text }: { text: string }) {
  return (
    <div data-testid="voice-tool-use" className="flex min-h-7 min-w-0 items-center gap-2 py-1 text-ui text-muted-foreground">
      <span className={QUIET_ROW_ICON_SLOT_CLASS} aria-hidden="true">
        <Search className="size-4" />
      </span>
      <span className="min-w-0 break-words">{text}</span>
    </div>
  );
}
