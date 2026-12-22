// Copyright (c) 2026 Reliant Labs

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
