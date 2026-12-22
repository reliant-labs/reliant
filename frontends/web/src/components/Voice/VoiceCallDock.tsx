// Copyright (c) 2026 Reliant Labs

/**
 * The call's controls, over every page while a call is on (or has just
 * ended or failed):
 *
 *   desktop, web and Electron   a call bar at the top right: the call's
 *                               state, the live transcript, the voice chat's
 *                               pending approvals (the approve tap happens
 *                               there), Open chat and Hang up
 *   mobile                      a pill at the top (state, time, hang up)
 *                               that opens the call sheet with the same
 *                               content
 *
 * A failed start or a call the server ended shows what happened and the one
 * thing to do about it (callProblem.ts): allow the mic, add credit, retry.
 */

import { useEffect, useState, type ReactNode } from "react";
import { useNavigate } from "@tanstack/react-router";
import { ChevronDown, ChevronUp, Mic, PhoneOff, X } from "lucide-react";
import Button from "../forge-ui/button";
import Modal from "../forge-ui/modal";
import { PermissionsPanel } from "../Chat/PermissionsPanel";
import { isElectron } from "../../lib/constants";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { mobileChatPath } from "@/lib/paths";
import { resolveChat } from "../../hooks/chat-queries";
import { openChat } from "../../store/openChat";
import { CallTranscript } from "./CallTranscript";
import { callProblem, formatClock, remainingNearLimit, type CallProblem } from "./callProblem";
import { useVoiceCallStore, type VoiceCallState } from "./voiceCallStore";
import "./voiceCallRuntime";

const isMac = () => typeof navigator !== "undefined" && /mac/i.test(navigator.platform || navigator.userAgent);

/** One word for where the call is. */
export function callStatusLabel(s: Pick<VoiceCallState, "phase" | "voice" | "saving">): string {
  if (s.phase === "starting") return "Connecting…";
  if (s.phase === "live") {
    if (s.voice.agentSpeaking) return "Speaking";
    if (s.voice.agentThinking) return "Thinking…";
    if (s.voice.partial) return "Hearing you";
    return "Listening";
  }
  if (s.phase === "ended") return s.saving ? "Saving the call…" : "Call ended";
  if (s.phase === "error") return "Call didn't start";
  return "";
}

/** Seconds left near the server's limit, ticking while the call is live. */
function useRemaining(s: Pick<VoiceCallState, "phase" | "voice">): number | null {
  const [now, setNow] = useState(() => Date.now());
  const live = s.phase === "live";
  useEffect(() => {
    if (!live) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [live]);
  return live ? remainingNearLimit(s.voice, now) : null;
}

function StatusDot({ phase, speaking }: { phase: VoiceCallState["phase"]; speaking: boolean }) {
  return (
    <span
      aria-hidden
      className={cn(
        "inline-block h-2 w-2 shrink-0 rounded-full",
        phase === "live" ? "bg-info" : phase === "starting" ? "bg-info/60" : phase === "error" ? "bg-destructive" : "bg-muted-foreground",
        speaking && "animate-pulse",
      )}
    />
  );
}

function ProblemBlock({ problem, onRetry }: { problem: CallProblem; onRetry: () => void }) {
  const navigate = useNavigate();
  const action = problem.action;
  return (
    <div className="space-y-2" data-testid="voice-problem" role="alert">
      <p className="text-ui font-medium text-foreground">{problem.title}</p>
      {problem.detail && <p className="text-ui text-muted-foreground">{problem.detail}</p>}
      {action && (
        <Button
          size="sm"
          variant="outline"
          data-testid="voice-problem-action"
          onClick={() => {
            if (action.kind === "retry") onRetry();
            else void navigate({ to: action.href });
          }}
        >
          {action.label}
        </Button>
      )}
    </div>
  );
}

/**
 * Everything inside the bar and the sheet. The bar's transcript scrolls in a
 * box of its own (DESKTOP_TRANSCRIPT); the sheet's fills the sheet, whose
 * body scrolls, rather than a short box above empty space.
 */
function CallBody({ s, transcriptClassName }: { s: VoiceCallState; transcriptClassName?: string }) {
  const problem = callProblem(s.voice, { electron: isElectron(), mac: isMac() });
  const active = s.phase === "live" || s.phase === "starting";
  return (
    <div className="space-y-3">
      {problem && <ProblemBlock problem={problem} onRetry={() => void s.retry()} />}
      {s.chatError && <p className="text-ui text-warning-ink">{s.chatError}</p>}
      {s.saveError && <p className="text-ui text-warning-ink">{s.saveError}</p>}
      {s.saveError && !active && <Button size="sm" onClick={() => void s.retrySave()} disabled={s.saving}>Retry saving</Button>}
      {(active || s.voice.transcript.length > 0) && <CallTranscript voice={s.voice} className={transcriptClassName} />}
      {s.chatId && (
        <section aria-label="Waiting for your approval" data-testid="voice-approvals">
          <PermissionsPanel chatId={s.chatId} />
        </section>
      )}
    </div>
  );
}

function useOpenCallChat(): (() => void) | null {
  const chatId = useVoiceCallStore((s) => s.chatId);
  const surface = useSurface();
  const navigate = useNavigate();
  const setSheetOpen = useVoiceCallStore((s) => s.setSheetOpen);
  if (!chatId) return null;
  return () => {
    if (surface === "mobile") {
      setSheetOpen(false);
      void navigate({ to: mobileChatPath(chatId) });
      return;
    }
    void resolveChat(chatId).then((chat) => {
      if (chat) void openChat(chat);
    });
  };
}

function HeaderActions({ s, compact }: { s: VoiceCallState; compact?: boolean }) {
  const openCallChat = useOpenCallChat();
  const active = s.phase === "live" || s.phase === "starting";
  return (
    <div className="flex shrink-0 items-center gap-1">
      {openCallChat && !compact && (
        <Button size="sm" variant="ghost" onClick={openCallChat} data-testid="voice-open-chat">
          Open chat
        </Button>
      )}
      {active ? (
        <Button size="sm" variant="danger" leftIcon={<PhoneOff />} onClick={() => void s.hangUp()} data-testid="voice-hang-up">
          Hang up
        </Button>
      ) : (
        <Button size="sm" variant="ghost" icon={<X />} aria-label="Close" onClick={s.dismiss} data-testid="voice-dismiss" disabled={s.saving} />
      )}
    </div>
  );
}

function StatusLine({ s, remaining }: { s: VoiceCallState; remaining: number | null }): ReactNode {
  return (
    <div className="flex min-w-0 items-center gap-2">
      <StatusDot phase={s.phase} speaking={s.voice.agentSpeaking} />
      <span className="truncate text-ui font-medium text-foreground" data-testid="voice-call-status">
        {callStatusLabel(s)}
      </span>
      {remaining !== null && (
        <span className="shrink-0 text-meta tabular-nums text-muted-foreground" data-testid="voice-remaining">
          {formatClock(remaining)} left
        </span>
      )}
    </div>
  );
}

const DESKTOP_TRANSCRIPT = "max-h-64 overflow-y-auto";

function DesktopCallBar({ s }: { s: VoiceCallState }) {
  const remaining = useRemaining(s);
  const [collapsed, setCollapsed] = useState(false);
  // The composer's mic asks to show the call: expand the bar.
  useEffect(() => {
    if (!s.sheetOpen) return;
    setCollapsed(false);
    s.setSheetOpen(false);
  }, [s.sheetOpen, s]);
  return (
    <div
      className="fixed right-4 top-[calc(var(--shell-bar-h)+0.5rem)] z-40 w-[min(380px,calc(100vw-2rem))] rounded-xl border border-border bg-card shadow-lg"
      data-testid="voice-call-dock"
      role="region"
      aria-label="Voice call"
    >
      <div className="flex items-center justify-between gap-2 px-3 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <button
            type="button"
            onClick={() => setCollapsed((c) => !c)}
            aria-expanded={!collapsed}
            aria-label={collapsed ? "Show the call" : "Hide the call"}
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {collapsed ? <ChevronDown className="h-4 w-4" /> : <ChevronUp className="h-4 w-4" />}
          </button>
          <StatusLine s={s} remaining={remaining} />
        </div>
        <HeaderActions s={s} />
      </div>
      {!collapsed && (
        <div className="max-h-[70vh] overflow-y-auto border-t border-border px-3 py-3">
          <CallBody s={s} transcriptClassName={DESKTOP_TRANSCRIPT} />
        </div>
      )}
    </div>
  );
}

function MobileCall({ s }: { s: VoiceCallState }) {
  const remaining = useRemaining(s);
  const openCallChat = useOpenCallChat();
  return (
    <>
      <div
        className="fixed inset-x-3 top-[max(0.5rem,env(safe-area-inset-top))] z-40 flex items-center justify-between gap-2 rounded-full border border-border bg-card py-1 pl-4 pr-1 shadow-lg"
        data-testid="voice-call-dock"
        role="region"
        aria-label="Voice call"
      >
        <button
          type="button"
          className="flex min-h-[44px] min-w-0 flex-1 items-center text-left"
          onClick={() => s.setSheetOpen(true)}
          aria-label="Show the call"
        >
          <StatusLine s={s} remaining={remaining} />
        </button>
        <HeaderActions s={s} compact />
      </div>
      {s.sheetOpen && (
        <Modal
          open
          title={
            <span className="inline-flex items-center gap-2">
              <Mic className="h-4 w-4 text-muted-foreground" aria-hidden />
              Voice call
            </span>
          }
          description={s.projectName ?? undefined}
          onClose={() => s.setSheetOpen(false)}
          size="md"
          sheetOnMobile
          footer={
            <div className="flex w-full items-center justify-between gap-2">
              {openCallChat ? (
                <Button variant="ghost" onClick={openCallChat}>
                  Open chat
                </Button>
              ) : (
                <span />
              )}
              {s.phase === "live" || s.phase === "starting" ? (
                <Button variant="danger" leftIcon={<PhoneOff />} onClick={() => void s.hangUp()}>
                  Hang up
                </Button>
              ) : (
                <Button variant="ghost" onClick={s.dismiss} disabled={s.saving}>
                  Close
                </Button>
              )}
            </div>
          }
        >
          <div className="space-y-3">
            <StatusLine s={s} remaining={remaining} />
            <CallBody s={s} />
          </div>
        </Modal>
      )}
    </>
  );
}

export function VoiceCallDock() {
  const s = useVoiceCallStore();
  const surface = useSurface();
  if (s.phase === "idle") return null;
  return surface === "mobile" ? <MobileCall s={s} /> : <DesktopCallBar s={s} />;
}
