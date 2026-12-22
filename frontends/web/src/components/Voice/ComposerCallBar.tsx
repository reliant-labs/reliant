// Copyright (c) 2026 Reliant Labs

/**
 * The composer as the call bar: the call's state and clock, Mute and Hang up,
 * above the text box of the chat the call is in. What is said shows in the
 * timeline above it; typing still works below it. A call that failed, or that
 * the server ended, says why here and offers the one thing to do about it.
 *
 * A call started from a chat it does not belong to (a new voice chat) shows
 * in the composer it was started from until its own chat exists, and then
 * opens that chat.
 */

import { useEffect, useLayoutEffect, useRef } from "react";
import { create } from "zustand";
import Button from "../forge-ui/button";
import { CallControls, CallProblemNotice, CallStatus, DismissCall, LevelMeter, problemOf, useOpenCallChat } from "./callParts";
import { callActive, useVoiceCallStore, type VoiceCallState } from "./voiceCallStore";
import "./voiceCallRuntime";

/** How many composers show the call now: the away bar shows it when none does. */
export const useCallHome = create<{ count: number }>(() => ({ count: 0 }));

function belongsTo(s: Pick<VoiceCallState, "phase" | "chatId" | "originChatId" | "arrived">, chatId: string | null | undefined): boolean {
  if (s.phase === "idle") return false;
  if (s.chatId !== null && s.chatId === chatId) return true;
  return !s.arrived && s.originChatId === (chatId ?? null);
}

/** Whether this chat's composer (none: a new chat's) is showing a call that is on. */
export function useComposerOnCall(chatId: string | null | undefined): boolean {
  return useVoiceCallStore((s) => callActive(s.phase) && belongsTo(s, chatId));
}

export function ComposerCallBar({ chatId }: { chatId?: string | null }) {
  const shown = useVoiceCallStore((s) => belongsTo(s, chatId));
  return shown ? <CallBar chatId={chatId} /> : null;
}

function CallBar({ chatId }: { chatId?: string | null }) {
  const s = useVoiceCallStore();
  const openCallChat = useOpenCallChat();
  const open = useRef(openCallChat);
  open.current = openCallChat;

  useLayoutEffect(() => {
    useCallHome.setState((h) => ({ count: h.count + 1 }));
    return () => useCallHome.setState((h) => ({ count: h.count - 1 }));
  }, []);

  // The call's own chat exists: go there.
  const elsewhere = s.chatId !== null && s.chatId !== chatId;
  useEffect(() => {
    if (elsewhere) open.current();
  }, [elsewhere]);

  const active = callActive(s.phase);
  const problem = active ? null : problemOf(s);
  const notes = [s.chatError, s.saveError].filter((n): n is string => !!n);
  const last = s.voice.partial || s.voice.transcript.at(-1)?.text;

  return (
    <div className="mb-1 border-b border-border-subtle px-1 pb-2 pt-0.5" data-testid="voice-call-bar" role="region" aria-label="Voice call">
      <div className="flex min-h-[32px] items-center gap-2 touch:min-h-[44px]">
        {problem ? (
          <CallProblemNotice s={s} problem={problem} />
        ) : (
          <div className="flex min-w-0 flex-1 items-center gap-2.5 pl-1.5">
            {active && <LevelMeter phase={s.phase} muted={s.voice.muted} />}
            <CallStatus s={s} />
            {/* Until the chat exists there is no timeline to show it in. */}
            {active && !s.chatId && last && <span className="min-w-0 flex-1 truncate text-ui text-muted-foreground">{last}</span>}
          </div>
        )}
        {active ? <CallControls s={s} /> : <DismissCall s={s} />}
      </div>
      {notes.length > 0 && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-1.5 pt-1">
          <p className="min-w-0 flex-1 basis-56 text-ui text-warning-ink">{notes.join(" ")}</p>
          {s.saveError && !active && (
            <Button size="sm" variant="outline" className="touch:min-h-[44px]" onClick={() => void s.retrySave()} disabled={s.saving}>
              Retry saving
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
