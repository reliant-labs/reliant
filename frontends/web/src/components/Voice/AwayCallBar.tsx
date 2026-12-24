// Copyright (c) 2026 Reliant Labs

/**
 * The call while its chat is not on screen: one slim row that goes back to
 * it. It takes a row of its own in the page's layout (the phone's top edge,
 * the desktop's bottom edge), so it never covers a header or a composer.
 *
 * Every shell mounts it, so it is also what opens a new call's chat, and
 * where an earlier call says that its words are not saved yet: on every page,
 * the call's own too, until they are.
 */

import { useEffect, useRef } from "react";
import { useRouterState } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useLoadingOverPage } from "../Layout/loadingOverPage";
import { useShellFrame } from "../Layout/shell/shellFrame";
import Button from "../forge-ui/button";
import { usePendingApprovals } from "../../hooks/approval-queries";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { CallControls, CallProblemNotice, CallStatus, DismissCall, LevelMeter, RetrySaving, problemOf, useOpenCallChat } from "./callParts";
import { isPageOfChat, personMovedTo } from "./callPage";
import { useCallHome } from "./ComposerCallBar";
import { callActive, canAutoOpenCall, useVoiceCallStore } from "./voiceCallStore";

/** Whether the call needs the bar: nothing on screen shows it, or a loading screen lies over what does, and there is something to show. */
function useAway(): boolean {
  const home = useCallHome((h) => h.count > 0);
  const covered = useLoadingOverPage();
  const something = useVoiceCallStore((s) => callActive(s.phase) || (s.phase !== "idle" && (!!s.saveError || !!s.chatError || problemOf(s) !== null)));
  return something && (!home || covered);
}

/**
 * Opens a starting call's chat once it exists, wherever the app itself moved
 * the page meanwhile (callPage.ts). A person who goes to another page first
 * stays there, with the bar to come back by.
 */
function useOpenNewCallChat(): void {
  const chatId = useVoiceCallStore((s) => (callActive(s.phase) && !s.arrived ? s.chatId : null));
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const openCallChat = useOpenCallChat();
  const open = useRef(openCallChat);
  open.current = openCallChat;
  useEffect(() => {
    const s = useVoiceCallStore.getState();
    const left = personMovedTo(pathname) && !(s.chatId && isPageOfChat(pathname, s.chatId));
    if (left && callActive(s.phase) && !s.arrived) s.setArrived();
  }, [pathname]);
  useEffect(() => {
    if (!chatId || useVoiceCallStore.getState().arrived || isPageOfChat(pathname, chatId)) return;
    open.current(() => {
      if (useVoiceCallStore.getState().arrived) return false;
      if (!canAutoOpenCall(chatId)) {
        if (useVoiceCallStore.getState().chatId === chatId) useVoiceCallStore.getState().setArrived();
        return false;
      }
      return true;
    });
  }, [chatId, pathname]);
}

export function AwayCallBar() {
  useOpenNewCallChat();
  const away = useAway();
  const unsaved = useVoiceCallStore((s) => s.earlierUnsaved);
  const { inShell } = useShellFrame();
  const mobile = useSurface() === "mobile";
  if (!away && unsaved === 0) return null;
  const rows = (
    <>
      {unsaved > 0 && <EarlierCalls count={unsaved} />}
      {away && <Bar />}
    </>
  );
  // A page with no shell around it (the workflow builder) has no row to give.
  return mobile || inShell ? rows : <div className="fixed bottom-3 left-1/2 z-40 flex w-[min(420px,calc(100vw-1.5rem))] -translate-x-1/2 flex-col gap-2">{rows}</div>;
}

/** Where a row of the page is, or a card of its own over a page that has none to give. */
function useRowClass(): string {
  const mobile = useSurface() === "mobile";
  const { inShell } = useShellFrame();
  if (mobile) return "border-b border-border";
  return inShell ? "border-t border-border" : "rounded-xl border border-border shadow-lg";
}

function EarlierCalls({ count }: { count: number }) {
  const failed = useVoiceCallStore((s) => s.earlierFailed);
  const retry = useVoiceCallStore((s) => s.retryEarlier);
  const calls = count === 1 ? "an earlier call" : `${count} earlier calls`;
  return (
    <div role="status" data-testid="voice-earlier-unsaved" className={cn("flex shrink-0 items-center gap-3 bg-background px-4 py-1.5", useRowClass())}>
      <p className={cn("min-w-0 flex-1 text-ui", failed ? "text-warning-ink" : "text-muted-foreground")}>
        {failed ? `Couldn't save ${calls} yet. Keep this page open, or what was said is lost.` : `Saving ${calls}. Keep this page open.`}
      </p>
      {failed && (
        <Button size="sm" variant="outline" className="shrink-0 touch:min-h-[44px]" onClick={retry}>
          Retry
        </Button>
      )}
    </div>
  );
}

function Bar() {
  const s = useVoiceCallStore();
  const mobile = useSurface() === "mobile";
  const { inShell } = useShellFrame();
  const rowClass = useRowClass();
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
        rowClass,
        inShell && !mobile && "pb-[max(0.25rem,env(safe-area-inset-bottom))]",
      )}
    >
      {problem ? (
        <div className="flex min-w-0 flex-1 pl-2">
          <CallProblemNotice s={s} problem={problem} />
        </div>
      ) : (
        <button
          type="button"
          onClick={() => openCallChat()}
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
