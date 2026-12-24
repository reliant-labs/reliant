// Copyright (c) 2026 Reliant Labs

/**
 * The composer's mic: speech becomes text in the box. A tap starts it and
 * another stops it; nothing is sent. Not there during a call, which has the
 * microphone, nor when the server cannot recognise speech.
 */

import { useEffect } from "react";
import { Mic } from "lucide-react";
import { useStore } from "zustand";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { cn } from "../../lib/utils";
import type { Dictation } from "./dictation";
import { fetchMicrophone, prepareMicrophone } from "./microphone";
import { useCanDictate } from "./dictationSource";
import { callActive, useVoiceCallStore } from "./voiceCallStore";

export function DictateButton({ dictation, disabled }: { dictation: Dictation; disabled?: boolean }) {
  const phase = useStore(dictation.store, (s) => s.phase);
  const onCall = useVoiceCallStore((s) => callActive(s.phase));
  const canDictate = useCanDictate();
  const shown = canDictate && !onCall;
  useEffect(() => {
    if (shown) fetchMicrophone();
  }, [shown]);
  if (!shown) return null;

  const on = phase !== "idle";
  const label = on ? "Stop dictating" : "Dictate";
  const aboutTo = () => {
    if (!on && !disabled) prepareMicrophone();
  };
  return (
    <Tooltip content={label} side="top" delay={300} triggerClassName="inline-flex">
      <button
        type="button"
        onMouseDown={(e) => e.preventDefault()} // the text box keeps the focus, and a phone its keyboard
        onClick={() => (on ? void dictation.finish() : dictation.start())}
        onPointerEnter={aboutTo}
        onPointerDown={aboutTo}
        onFocus={aboutTo}
        aria-pressed={on}
        aria-busy={phase === "finishing"}
        disabled={!on && disabled}
        aria-label={label}
        data-testid="dictate-button"
        className={cn(
          COMPOSER_ROUND_BUTTON,
          on
            ? "bg-foreground text-background hover:bg-foreground/85"
            : "text-muted-foreground hover:bg-foreground/5 hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50",
        )}
      >
        {on ? <span className="h-2.5 w-2.5 rounded-[2px] bg-current" aria-hidden /> : <Mic className="h-4 w-4" aria-hidden />}
      </button>
    </Tooltip>
  );
}
