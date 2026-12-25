// Copyright (c) 2026 Reliant Labs

/**
 * The line above the composer's text while someone dictates: that the
 * microphone is on, for how long, and Cancel, which takes the words out
 * again. A dictation that could not start or broke off says why here.
 */

import { useEffect, useState } from "react";
import { X } from "lucide-react";
import { useStore } from "zustand";
import Button from "../forge-ui/button";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { cn } from "../../lib/utils";
import { formatClock } from "./callProblem";
import { LevelBars, ProblemNotice } from "./callParts";
import type { Dictation, DictationPhase } from "./dictation";

const LABEL: Record<Exclude<DictationPhase, "idle">, string> = {
  starting: "Starting the microphone…",
  listening: "Recording",
  finishing: "Adding the last words…",
};

function Clock({ since }: { since: number }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  return <span className="text-ui tabular-nums text-muted-foreground">{formatClock((now - since) / 1000)}</span>;
}

export function DictationBar({ dictation }: { dictation: Dictation }) {
  const phase = useStore(dictation.store, (s) => s.phase);
  const since = useStore(dictation.store, (s) => s.since);
  const hint = useStore(dictation.store, (s) => s.hint);
  const problem = useStore(dictation.store, (s) => s.problem);
  if (phase === "idle" && !problem) return null;
  return (
    <div className="mb-1 border-b border-border-subtle px-1 pb-2 pt-0.5" data-testid="dictation-bar" data-dictating={phase !== "idle"} role="region" aria-label="Dictation">
      <div className="flex min-h-[32px] items-center gap-2 touch:min-h-[44px]">
        {phase === "idle" && problem ? (
          <>
            <ProblemNotice problem={problem} onRetry={() => dictation.start()} />
            <button
              type="button"
              onClick={() => dictation.dismissProblem()}
              aria-label="Dismiss"
              className={cn(COMPOSER_ROUND_BUTTON, "text-muted-foreground hover:bg-foreground/5 hover:text-foreground")}
            >
              <X className="h-4 w-4" aria-hidden />
            </button>
          </>
        ) : (
          <>
            <div className="flex min-w-0 flex-1 items-center gap-2.5 pl-1.5">
              <LevelBars live={phase === "listening"} pulse={phase !== "listening"} level={() => dictation.level()} />
              <span role="status" className="min-w-0 text-ui font-medium text-foreground">
                {phase !== "idle" && LABEL[phase]}
                {hint && <span className="block font-normal text-muted-foreground">{hint}</span>}
              </span>
              {since !== null && <Clock since={since} />}
            </div>
            <Button size="sm" variant="ghost" className="shrink-0 touch:min-h-[44px]" data-testid="dictation-cancel" onClick={() => dictation.cancel()}>
              Cancel
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
