import { Loader2 } from "lucide-react";
import { cn } from "../../lib/utils";

const LABEL = "Loading conversation…";
const CATCHING_UP_LABEL = "Catching up…";

/**
 * Covers the chat timeline while it catches up with nothing of its own to
 * read (lib/timelineCatchUp timelineCatchUpCovers). Another thread's
 * transcript under it is blurred and dimmed; an empty one has nothing to blur, so only the label shows. The overlay
 * itself takes the pointer — clicks and wheel never reach the content being
 * replaced — while the host makes that content inert for the keyboard.
 *
 * The visual label is aria-hidden: the announcement comes from
 * TimelineCatchUpStatus, a live region that stays mounted so assistive tech
 * hears the change.
 *
 * `leaving`: the timeline has caught up and is usable under it already. The
 * overlay only fades out, and lets every pointer through while it does.
 */
export function TimelineCatchUpOverlay({
  hasContent,
  leaving = false,
}: {
  hasContent: boolean;
  leaving?: boolean;
}) {
  return (
    <div
      data-testid="timeline-catchup-overlay"
      data-leaving={leaving || undefined}
      aria-hidden="true"
      className={cn(
        "absolute inset-0 z-20 flex items-center justify-center",
        leaving ? "timeline-catchup-out pointer-events-none" : "timeline-catchup-in",
        hasContent && "bg-background/40 backdrop-blur-xs",
      )}
      // Under floating chrome the frame runs beneath both bars; center the
      // label in the part of it that is actually visible. 0 where docked.
      style={{ paddingTop: "var(--chat-top-inset, 0px)", paddingBottom: "var(--chat-bottom-inset, 0px)" }}
    >
      <span className="flex items-center gap-2 rounded-full border border-border bg-card px-3 py-1.5 text-sm text-muted-foreground shadow-sm">
        <Loader2 className="h-3.5 w-3.5 motion-safe:animate-spin" />
        {LABEL}
      </span>
    </div>
  );
}

/**
 * Says a cached transcript is catching up, without covering it: the reader
 * goes on reading and scrolling. At the top of the frame, clear of the newest
 * messages and the scroll-to-bottom button.
 */
export function TimelineCatchingUpIndicator({ leaving = false }: { leaving?: boolean }) {
  return (
    <div
      data-testid="timeline-catching-up"
      data-leaving={leaving || undefined}
      aria-hidden="true"
      className={cn(
        "pointer-events-none absolute inset-x-0 z-20 flex justify-center",
        leaving ? "timeline-catchup-out" : "timeline-catchup-in",
      )}
      // Below the floating top bar; the inset is unset, so 0, where it docks.
      style={{ top: "calc(var(--chat-top-inset, 0px) + 0.75rem)" }}
    >
      <span className="flex items-center gap-2 rounded-full border border-border bg-card px-3 py-1 text-xs text-muted-foreground shadow-sm">
        <Loader2 className="h-3 w-3 motion-safe:animate-spin" />
        {CATCHING_UP_LABEL}
      </span>
    </div>
  );
}

/** Polite announcement of either; mounted always, filled while one is shown. */
export function TimelineCatchUpStatus({ covered, catchingUp }: { covered: boolean; catchingUp: boolean }) {
  return (
    <div
      role="status"
      aria-live="polite"
      className="sr-only"
      data-testid="timeline-catchup-status"
    >
      {covered ? LABEL : catchingUp ? CATCHING_UP_LABEL : null}
    </div>
  );
}
