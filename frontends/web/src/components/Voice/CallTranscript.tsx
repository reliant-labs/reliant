// Copyright (c) 2026 Reliant Labs

import { useEffect, useRef } from "react";
import type { VoiceState } from "./voiceSession";

/**
 * A call's live transcript: the person's turns, the agent's replies (the
 * part the person did not hear struck through, and marked cut off), updates
 * the agent spoke on its own, and what the person is saying right now.
 */
export function CallTranscript({ voice, className }: { voice: Pick<VoiceState, "transcript" | "partial">; className?: string }) {
  const end = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    end.current?.scrollIntoView?.({ block: "end" });
  }, [voice.transcript.length, voice.partial]);

  if (voice.transcript.length === 0 && !voice.partial) {
    return (
      <p className={className} data-testid="voice-transcript">
        <span className="text-ui text-muted-foreground">Say something: Reliant is listening.</span>
      </p>
    );
  }

  return (
    <div className={className} data-testid="voice-transcript" aria-live="polite">
      <ul className="space-y-2">
        {voice.transcript.map((e) =>
          e.role === "user" ? (
            <li key={e.id} className="text-ui text-foreground">
              <span className="text-meta text-muted-foreground">You · </span>
              {e.text}
            </li>
          ) : (
            <li key={e.id} className="text-ui text-foreground" data-kind={e.kind}>
              <span className="text-meta text-muted-foreground">{e.narration ? "Reliant, update · " : "Reliant · "}</span>
              {e.cut && e.heardChars !== null ? (
                <>
                  {e.text.slice(0, e.heardChars)}
                  {e.heardChars < e.text.length && (
                    <span className="text-muted-foreground line-through" aria-label="not heard">
                      {e.text.slice(e.heardChars)}
                    </span>
                  )}
                  <span className="ml-2 text-meta text-muted-foreground" data-testid="voice-cut">
                    cut off
                  </span>
                </>
              ) : (
                e.text
              )}
            </li>
          ),
        )}
        {voice.partial && (
          <li className="text-ui italic text-muted-foreground" data-testid="voice-partial">
            {voice.partial}…
          </li>
        )}
      </ul>
      <div ref={end} />
    </div>
  );
}
