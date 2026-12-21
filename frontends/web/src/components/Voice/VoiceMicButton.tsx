// Copyright (c) 2026 Reliant Labs

/**
 * The composer's mic: starts a voice call in the composer's project. From a
 * voice chat it continues that chat (its transcript and its sub-agents);
 * anywhere else it starts a new voice chat. While a call is on it shows the
 * call instead of starting another. Hidden when this app has no control
 * plane: there is no voice service to call.
 */

import { Mic } from "lucide-react";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { getChatFromCache } from "../../hooks/chat-queries";
import { getMessagesFromCache } from "../../hooks/message-queries";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { isVoiceChat } from "./voiceChat";
import { useVoiceCallStore, voiceAvailable } from "./voiceCallStore";
import "./voiceCallRuntime";

export interface VoiceMicButtonProps {
  /** The chat the composer writes to; none in a new chat. */
  chatId?: string | null;
  projectId?: string | null;
  projectName?: string | null;
  disabled?: boolean;
}

export function VoiceMicButton({ chatId, projectId, projectName, disabled }: VoiceMicButtonProps) {
  const phase = useVoiceCallStore((s) => s.phase);
  const start = useVoiceCallStore((s) => s.start);
  const setSheetOpen = useVoiceCallStore((s) => s.setSheetOpen);
  const mobile = useSurface() === "mobile";
  if (!voiceAvailable()) return null;

  const onCall = phase === "live" || phase === "starting";
  const canStart = !!projectId && !disabled;
  const label = onCall ? "Show the call" : canStart ? "Start a voice call" : "Open a project to start a voice call";

  const onClick = () => {
    if (onCall) {
      setSheetOpen(true);
      return;
    }
    if (!projectId) return;
    const chat = chatId ? getChatFromCache(chatId) : undefined;
    const continueChatId = chatId && isVoiceChat({ title: chat?.title, messages: getMessagesFromCache(chatId) }) ? chatId : null;
    if (mobile) setSheetOpen(true);
    void start({ projectId, projectName: projectName || "this project", continueChatId });
  };

  return (
    <Tooltip content={label} side="top" delay={300} triggerClassName="inline-flex">
      <button
        type="button"
        onClick={onClick}
        disabled={!onCall && !canStart}
        aria-label={label}
        aria-pressed={onCall}
        data-testid="voice-mic-button"
        className={cn(
          COMPOSER_ROUND_BUTTON,
          onCall
            ? "text-primary-ink hover:bg-foreground/5"
            : "text-muted-foreground hover:bg-foreground/5 hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50",
        )}
      >
        <Mic className="h-4 w-4" aria-hidden />
        {onCall && <span className="absolute right-1 top-1 h-2 w-2 rounded-full bg-info" aria-hidden />}
      </button>
    </Tooltip>
  );
}
