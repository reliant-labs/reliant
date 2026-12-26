// Copyright (c) 2026 Reliant Labs

/**
 * Call again: a phone chat's composer calls in that chat (its transcript and
 * its sub-agents). Every other call starts from Phone (components/Phone): a
 * chat begun by typing never becomes a call. A phone chat other people can
 * read, or may be able to, asks first (SharedCallNotice).
 *
 * Hidden in the call's own composer (its call bar has the controls), when this
 * app has no control plane (there is no voice service to call), and when the
 * server says this person is not offered voice. A machine
 * that is asleep or offline does not disable it: the call talks while the chat
 * waits for its machine.
 */

import { useEffect, useRef, useState } from "react";
import { Phone } from "lucide-react";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { useChat } from "../../hooks/chat-queries";
import { useVoiceLimitStore } from "../../store/voiceLimitStore";
import { WorkflowState } from "../../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../../gen/reliant/v1/common_pb";
import { cn } from "../../lib/utils";
import { useOpenCallChat } from "./callParts";
import Button from "../forge-ui/button";
import { useComposerOnCall } from "./ComposerCallBar";
import { useOnCallScreen } from "./callScreenContext";
import { SharedCallNotice, type NoticeAudience } from "./SharedCallNotice";
import { fetchMicrophone, prepareMicrophone } from "./microphone";
import { callActive, chatAudience, holdEndedNotice, useVoiceCallStore, voiceAvailable } from "./voiceCallStore";
import "./voiceCallRuntime";

export interface VoiceMicButtonProps {
  /** The chat the composer writes to; none in a new chat. */
  chatId?: string | null;
  /** The chat's project; none in a general one. */
  projectId?: string | null;
  projectName?: string | null;
  /** The call screen's own, with its words; the composer's round one steps aside for it. */
  labelled?: boolean;
}

/** How long the tap waits to learn who reads the chat. Past it the person is told it is not known, and decides. */
const AUDIENCE_WAIT_MS = 3_000;

export function VoiceMicButton({ chatId, projectId, projectName, labelled = false }: VoiceMicButtonProps) {
  const onCall = useVoiceCallStore((s) => callActive(s.phase));
  const here = useComposerOnCall(chatId);
  const onScreen = useOnCallScreen();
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
  // The call screen's button is gone once "Call ended" is, and the press with it.
  const answering = labelled && (asking || notice !== null);
  useEffect(() => (answering ? holdEndedNotice() : undefined), [answering]);
  const { data: chat } = useChat(chatId ?? undefined);
  const refused = useVoiceLimitStore((s) => s.reason !== "");
  const canCall = !!chat?.phoneChat && voiceAvailable() && !refused;
  useEffect(() => {
    if (canCall && !onCall) fetchMicrophone();
  }, [canCall, onCall]);
  if (here || !canCall || (onScreen && !labelled)) return null;

  /** An agent that has not run yet has nowhere to save what is said. */
  const inThisChat = chat?.workflowState !== WorkflowState.PENDING;
  const label = onCall ? "Return to the call" : inThisChat ? "Call again" : "Start a call in a new chat";

  const startCall = (at: { inChat: boolean }) => {
    setNotice(null);
    void start({
      projectId: projectId ?? null,
      projectName: projectId ? projectName || "this project" : null,
      continueChatId: at.inChat ? chatId : null,
      originChatId: chatId ?? null,
    });
  };

  const onClick = async () => {
    if (onCall) {
      openCallChat();
      return;
    }
    if (asking) return;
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
    if (!onCall) prepareMicrophone();
  };

  const press = { onClick: () => void onClick(), onPointerEnter: aboutToCall, onPointerDown: aboutToCall, onFocus: aboutToCall, "aria-busy": asking, "data-testid": "voice-mic-button" };
  return (
    <>
      {labelled ? (
        <Button {...press} variant="primary" className="touch:min-h-[44px]" leftIcon={<Phone className={cn(asking && "animate-pulse")} aria-hidden />}>
          {label}
        </Button>
      ) : (
      <Tooltip content={label} side="top" delay={300} triggerClassName="inline-flex">
        <button
          type="button"
          {...press}
          aria-label={label}
          className={cn(
            COMPOSER_ROUND_BUTTON,
            onCall
              ? "text-primary-ink hover:bg-foreground/5"
              : "text-muted-foreground hover:bg-foreground/5 hover:text-foreground",
          )}
        >
          <Phone className={cn("h-4 w-4", asking && "animate-pulse")} aria-hidden />
          {onCall && <span className="absolute right-1 top-1 h-2 w-2 rounded-full bg-info" aria-hidden />}
        </button>
      </Tooltip>
      )}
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
