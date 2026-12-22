// Copyright (c) 2026 Reliant Labs

/**
 * The call while its chat is not on screen: one slim row that goes back to
 * it. It takes a row of its own in the page's layout (the phone's top edge,
 * the desktop's bottom edge), so it never covers a header or a composer.
 */

import { useEffect } from "react";
import { ChevronRight } from "lucide-react";
import { useShellFrame } from "../Layout/shell/shellFrame";
import { usePendingApprovals } from "../../hooks/approval-queries";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { CallControls, CallProblemNotice, CallStatus, DismissCall, LevelMeter, RetrySaving, problemOf, useOpenCallChat } from "./callParts";
import { useCallHome } from "./ComposerCallBar";
import { callActive, useVoiceCallStore } from "./voiceCallStore";

/** Whether the call needs the bar: nothing on screen shows it, and there is something to show. */
function useAway(): boolean {
  const home = useCallHome((h) => h.count > 0);
  const something = useVoiceCallStore((s) => callActive(s.phase) || (s.phase !== "idle" && (!!s.saveError || !!s.chatError || problemOf(s) !== null)));
  return something && !home;
}

export function AwayCallBar() {
  const away = useAway();
  const callChatId = useVoiceCallStore((s) => s.chatId);
  // The person left before the call's chat existed: it does not pull them there later.
  useEffect(() => {
    if (away && callChatId) useVoiceCallStore.getState().setArrived();
  }, [away, callChatId]);
  return away ? <Bar /> : null;
}

function Bar() {
  const s = useVoiceCallStore();
  const mobile = useSurface() === "mobile";
  const { inShell } = useShellFrame();
  const openCallChat = useOpenCallChat();
  const approvals = usePendingApprovals(s.chatId ?? undefined).data?.approvals.length ?? 0;
  const active = callActive(s.phase);
  const problem = active ? null : problemOf(s);
  return (
    <div
      role="region"
      aria-label="Voice call"
      data-testid="voice-away-bar"
      className={cn(
        "flex shrink-0 items-center gap-2 bg-background px-2 py-1",
        mobile
          ? "border-b border-border"
          : inShell
            ? "border-t border-border pb-[max(0.25rem,env(safe-area-inset-bottom))]"
            : // A page with no shell around it (the workflow builder) has no row to give.
              "fixed bottom-3 left-1/2 z-40 w-[min(420px,calc(100vw-1.5rem))] -translate-x-1/2 rounded-xl border border-border shadow-lg",
      )}
    >
      {problem ? (
        <div className="flex min-w-0 flex-1 pl-2">
          <CallProblemNotice s={s} problem={problem} />
        </div>
      ) : (
        <button
          type="button"
          onClick={openCallChat}
          disabled={!s.chatId}
          aria-label="Return to the call"
          data-testid="voice-return"
          className="flex min-h-[32px] min-w-0 flex-1 items-center gap-2.5 rounded-md px-2 text-left hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring touch:min-h-[44px]"
        >
          {active && <LevelMeter phase={s.phase} muted={s.voice.muted} />}
          {/* A phone's row has room for one thing: what waits on the person comes first. */}
          {!(mobile && approvals > 0) && <CallStatus s={s} />}
          {approvals > 0 ? (
            <span className="flex min-w-0 items-center gap-1.5 text-ui text-foreground">
              <span className="h-2 w-2 shrink-0 rounded-full bg-warning" aria-hidden />
              <span className="truncate">Needs your approval</span>
            </span>
          ) : (
            (s.saveError ?? s.chatError) && <span className="truncate text-ui text-warning-ink">{s.saveError ?? s.chatError}</span>
          )}
          {s.chatId && (
            <span className="ml-auto flex shrink-0 items-center gap-0.5 text-ui text-muted-foreground">
              {!mobile && "Return"}
              <ChevronRight className="h-4 w-4" aria-hidden />
            </span>
          )}
        </button>
      )}
      <RetrySaving s={s} />
      {active ? <CallControls s={s} /> : <DismissCall s={s} />}
    </div>
  );
}
