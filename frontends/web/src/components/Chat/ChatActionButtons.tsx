import { useLayoutEffect, useRef } from "react";
import { ArrowUp, LoaderCircle } from "lucide-react";
import { cn } from "../../lib/utils";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "./composerControl";

/** Stop comes up where Done was, so for this long after a dictation a second tap on Done does not stop the agent. */
const AFTER_DICTATION_MS = 500;

interface ComposerActionSlotProps {
  onSend: () => void;
  onStop?: () => void;
  /** Queue the text into the running agent's mailbox. Absent: running means stop only. */
  onQueue?: () => void;
  isStreaming: boolean;
  /** Text, attachments or file references: something a send would carry. */
  hasContent: boolean;
  /** Typed text. Only text can be queued, so it alone arms the queue state. */
  hasText: boolean;
  /** Blocks send and queue (uploads pending, a send in flight). Stop is never blocked. */
  disabled: boolean;
  /** A send or queue waits for the last dictated words; another press does it at once. */
  waiting?: boolean;
  /** Speech is becoming text in the box: Stop is not there, so the one way to end anything is the mic's Done. */
  dictating?: boolean;
  /** Label of the key that sends, for the tooltip ("Enter", "⌘↵"). */
  sendKeyHint: string;
}

/**
 * The composer's one action slot (design doc §5.3), four states:
 *
 *   idle, empty            → Send, disabled
 *   idle, with content     → Send (filled)
 *   running, empty         → Stop
 *   running, with text     → ghost Stop, then Queue (filled)
 *
 * While a dictation is on there is no Stop: running is then Send, disabled,
 * when empty, and Queue alone with text.
 *
 * Running-with-text is the only state with two controls, and only while it
 * applies: queueing is a Reliant feature with its own visible state rather
 * than a hidden keyboard behavior.
 */
export function ComposerActionSlot({
  onSend,
  onStop,
  onQueue,
  isStreaming,
  hasContent,
  hasText,
  disabled,
  waiting = false,
  dictating = false,
  sendKeyHint,
}: ComposerActionSlotProps) {
  const dictatedUntil = useRef(-Infinity);
  useLayoutEffect(() => {
    if (!dictating) return;
    return () => {
      dictatedUntil.current = performance.now();
    };
  }, [dictating]);
  const icon = waiting ? <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden /> : <ArrowUp className="h-4 w-4" aria-hidden />;
  const WAITING = "Waiting for your last words. Press again to send now";
  const stop = (ghost: boolean) => (
    <Tooltip content="Stop the agent (Esc)" side="top" delay={300} triggerClassName="inline-flex">
      <button
        type="button"
        onClick={() => {
          if (performance.now() - dictatedUntil.current > AFTER_DICTATION_MS) onStop?.();
        }}
        aria-label="Stop the agent"
        data-testid="stop-button"
        className={cn(
          COMPOSER_ROUND_BUTTON,
          ghost
            ? "text-muted-foreground hover:bg-foreground/5 hover:text-foreground"
            : "bg-foreground text-background hover:bg-foreground/85",
        )}
      >
        <span className="h-2.5 w-2.5 rounded-[2px] bg-current" aria-hidden />
      </button>
    </Tooltip>
  );

  const canQueue = hasText && !!onQueue;
  if (isStreaming && !canQueue && !dictating) return stop(false);
  if (isStreaming && canQueue) {
    return (
      <div className="flex items-center gap-1">
        {!dictating && stop(true)}
        <Tooltip content={waiting ? WAITING : `Queue for the agent's next turn (${sendKeyHint})`} side="top" delay={300} triggerClassName="inline-flex">
          <button
            type="button"
            onClick={onQueue}
            disabled={disabled}
            aria-label={waiting ? WAITING : "Queue message for the agent's next turn"}
            data-testid="queue-send-button"
            className={cn(COMPOSER_ROUND_BUTTON, "bg-primary text-primary-foreground hover:bg-primary/90 disabled:opacity-50")}
          >
            {icon}
          </button>
        </Tooltip>
      </div>
    );
  }

  const canSend = hasContent && !disabled && !isStreaming;
  return (
    <Tooltip content={waiting ? WAITING : `Send message (${sendKeyHint})`} side="top" delay={300} triggerClassName="inline-flex">
      <button
        type="button"
        onClick={onSend}
        disabled={!canSend}
        aria-label={waiting ? WAITING : "Send message"}
        data-testid="send-button"
        className={cn(
          COMPOSER_ROUND_BUTTON,
          canSend
            ? "bg-primary text-primary-foreground hover:bg-primary/90"
            : "cursor-not-allowed bg-foreground/10 text-muted-foreground",
        )}
      >
        {icon}
      </button>
    </Tooltip>
  );
}
