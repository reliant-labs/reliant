// Copyright (c) 2026 Reliant Labs

import { Mic } from "lucide-react";
import { cn } from "../../lib/utils";

/**
 * Marks a chat message that was said out loud in a voice call (a
 * DISPLAY_STYLE_TRANSCRIPT row): the turn renders as a normal turn, with this
 * small caption above it.
 */
export function SpokenMarker({ className }: { className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-1 text-meta text-muted-foreground", className)} data-testid="spoken-marker">
      <Mic className="h-3 w-3" aria-hidden />
      Spoken
    </span>
  );
}
