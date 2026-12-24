// Copyright (c) 2026 Reliant Labs

/**
 * The composer's mic: starts a voice call in the composer's chat, or, from a
 * new chat and from one whose agent has not run yet, in a new voice chat of
 * its project. A chat other people can read, or may be able to, asks first
 * (SharedCallNotice).
 * Hidden in the call's own composer
 * (its call bar has the controls), and when this app has no control plane:
 * there is no voice service to call. A machine that is asleep or offline does
 * not disable it: the call talks while the chat waits for its machine.
 */

import { useEffect, useRef, useState } from "react";
import { Mic } from "lucide-react";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { getChatFromCache } from "../../hooks/chat-queries";
import { getMessagesFromCache } from "../../hooks/message-queries";
import { WorkflowState } from "../../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../../gen/reliant/v1/common_pb";
import { cn } from "../../lib/utils";
import { useOpenCallChat } from "./callParts";
import { useComposerOnCall } from "./ComposerCallBar";
import { SharedCallNotice, type NoticeAudience } from "./SharedCallNotice";
import { fetchMicrophone, prepareMicrophone } from "./microphone";
import { isVoiceChat } from "./voiceChat";
import { callActive, chatAudience, useVoiceCallStore, voiceAvailable } from "./voiceCallStore";
import "./voiceCallRuntime";

export interface VoiceMicButtonProps {
  /** The chat the composer writes to; none in a new chat. */
  chatId?: string | null;
  projectId?: string | null;
  projectName?: string | null;
  /** General conversations have no ambient project. */
  general?: boolean;
}

/** How long the tap waits to learn who reads the chat. Past it the person is told it is not known, and decides. */
const AUDIENCE_WAIT_MS = 3_000;

export function VoiceMicButton({ chatId, projectId, projectName, general = false }: VoiceMicButtonProps) {
  const onCall = useVoiceCallStore((s) => callActive(s.phase));
  const here = useComposerOnCall(chatId);
  const start = useVoiceCallStore((s) => s.start);
  const openCallChat = useOpenCallChat();
  const [asking, setAsking] = useState(false);
  const [notice, setNotice] = useState<NoticeAudience | null>(null);
  /** The chat this composer writes to now; null once it is gone. */
  const composerOf = useRef<string | null>(null);
  useEffect(() => {
    composerOf.current = chatId ?? null;
    setAsking(false);
    setNotice(null);
    return () => {
      composerOf.current = null;
    };
  }, [chatId]);
  const canCall = voiceAvailable();
  useEffect(() => {
    if (!canCall || onCall) return;
    fetchMicrophone();
    // A finger gives no sign before it taps, and one that taps anything here may tap the mic next.
    if (!projectId || !window.matchMedia?.("(hover: none)").matches) return;
    window.addEventListener("pointerdown", prepareMicrophone, { capture: true, once: true });
    return () => window.removeEventListener("pointerdown", prepareMicrophone, { capture: true });
  }, [canCall, onCall, projectId]);
  if (here || !canCall) return null;

  const canStart = general || !!projectId;
  const label = onCall ? "Return to the call" : canStart ? "Start a voice call" : "Open a project to start a voice call";

  const chat = chatId ? getChatFromCache(chatId) : undefined;
  /** A chat whose agent has not run yet has nowhere to save what is said. */
  const inThisChat = !!chatId && chat?.workflowState !== WorkflowState.PENDING;

  const startCall = (at: { inChat: boolean }) => {
    if (!general && !projectId) return;
    setNotice(null);
    void start({
      projectId: general ? null : projectId ?? null,
      projectName: general ? null : projectName || "this project",
      continueChatId: at.inChat ? chatId : null,
      ordinary: general || (at.inChat && !!chatId && !isVoiceChat({ title: chat?.title, messages: getMessagesFromCache(chatId) })),
      originChatId: chatId ?? null,
    });
  };

  const onClick = async () => {
    if (onCall) {
      openCallChat();
      return;
    }
    if (!canStart || asking) return;
    if (!inThisChat || !chatId) return startCall({ inChat: false });
    if (chat?.visibility === ResourceVisibility.ORG) return setNotice("org");
    setAsking(true);
    const late = new Promise<"unknown">((resolve) => setTimeout(() => resolve("unknown"), AUDIENCE_WAIT_MS));
    const audience = await Promise.race([chatAudience(chatId).catch(() => "unknown" as const), late]);
    if (composerOf.current !== chatId) return; // the person went elsewhere meanwhile
    setAsking(false);
    if (audience) setNotice(audience);
    else startCall({ inChat: true });
  };

  const aboutToCall = () => {
    if (!onCall && projectId) prepareMicrophone();
  };

  return (
    <>
      <Tooltip content={label} side="top" delay={300} triggerClassName="inline-flex">
        <button
          type="button"
          onClick={() => void onClick()}
          onPointerEnter={aboutToCall}
          onPointerDown={aboutToCall}
          onFocus={aboutToCall}
          aria-busy={asking}
          disabled={!onCall && !canStart}
          aria-label={label}
          data-testid="voice-mic-button"
          className={cn(
            COMPOSER_ROUND_BUTTON,
            onCall
              ? "text-primary-ink hover:bg-foreground/5"
              : "text-muted-foreground hover:bg-foreground/5 hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50",
          )}
        >
          <Mic className={cn("h-4 w-4", asking && "animate-pulse")} aria-hidden />
          {onCall && <span className="absolute right-1 top-1 h-2 w-2 rounded-full bg-info" aria-hidden />}
        </button>
      </Tooltip>
      {notice && chatId && (
        <SharedCallNotice
          chatId={chatId}
          audience={notice}
          onStartHere={() => startCall({ inChat: true })}
          onStartPrivate={() => startCall({ inChat: false })}
          onCancel={() => setNotice(null)}
        />
      )}
    </>
  );
}
