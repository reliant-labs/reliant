// Copyright (c) 2026 Reliant Labs

/**
 * The composer's mic: starts a voice call in the composer's project. From a
 * voice chat it continues that chat (its transcript and its sub-agents);
 * anywhere else it starts a new voice chat. Hidden in the call's own composer
 * (its call bar has the controls), and when this app has no control plane:
 * there is no voice service to call. A machine that is asleep or offline does
 * not disable it: the call talks while the chat waits for its machine.
 */

import { Mic } from "lucide-react";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { getChatFromCache } from "../../hooks/chat-queries";
import { getMessagesFromCache } from "../../hooks/message-queries";
import { cn } from "../../lib/utils";
import { useOpenCallChat } from "./callParts";
import { useComposerOnCall } from "./ComposerCallBar";
import { isVoiceChat } from "./voiceChat";
import { callActive, useVoiceCallStore, voiceAvailable } from "./voiceCallStore";
import "./voiceCallRuntime";

export interface VoiceMicButtonProps {
  /** The chat the composer writes to; none in a new chat. */
  chatId?: string | null;
  projectId?: string | null;
  projectName?: string | null;
}

export function VoiceMicButton({ chatId, projectId, projectName }: VoiceMicButtonProps) {
  const onCall = useVoiceCallStore((s) => callActive(s.phase));
  const here = useComposerOnCall(chatId);
  const start = useVoiceCallStore((s) => s.start);
  const openCallChat = useOpenCallChat();
  if (here || !voiceAvailable()) return null;

  const label = onCall ? "Return to the call" : projectId ? "Start a voice call" : "Open a project to start a voice call";

  const onClick = () => {
    if (onCall) {
      openCallChat();
      return;
    }
    if (!projectId) return;
    const chat = chatId ? getChatFromCache(chatId) : undefined;
    const continueChatId = chatId && isVoiceChat({ title: chat?.title, messages: getMessagesFromCache(chatId) }) ? chatId : null;
    void start({ projectId, projectName: projectName || "this project", continueChatId, originChatId: chatId ?? null });
  };

  return (
    <Tooltip content={label} side="top" delay={300} triggerClassName="inline-flex">
      <button
        type="button"
        onClick={onClick}
        disabled={!onCall && !projectId}
        aria-label={label}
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
