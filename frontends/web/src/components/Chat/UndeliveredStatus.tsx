// Copyright (c) 2025 Reliant Labs

/**
 * The status line under a chat member's message the agent never read: the run
 * ended first, or the chat's owner withdrew it (control-plane
 * docs/design/chat-collaboration.md §6.3). The member can send it again, as an
 * ordinary message with every check of one, or dismiss it. A refusal leaves
 * the message here and says why.
 */

import { useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { AlertCircle, Loader2, RotateCcw, X } from "lucide-react";

import { chatKeys } from "../../hooks/chat-queries";
import { sendWithDaemonWait } from "../../lib/daemon-retry";
import { memberRefusal } from "../../lib/memberReplies";
import { queryClient } from "../../lib/query-client";
import { useChatStore } from "../../store/chatStore";
import { routeOfResend } from "../../store/memberMailbox";
import { useThreadActivityStore } from "../../store/threadActivityStore";

export interface UndeliveredStatusProps {
  chatId: string;
  rowId: string;
}

export function UndeliveredStatus({ chatId, rowId }: UndeliveredStatusProps) {
  const [busy, setBusy] = useState<"resend" | "dismiss" | null>(null);
  const [error, setError] = useState("");
  const redirected = useThreadActivityStore((s) => routeOfResend(chatId, rowId, s.threads[chatId] ?? []).redirected);

  const run = async (what: "resend" | "dismiss") => {
    if (busy) return;
    setBusy(what);
    setError("");
    try {
      const store = useChatStore.getState();
      if (what === "resend") {
        // A machine still waking is waited for; every attempt is the one message.
        await sendWithDaemonWait({ action: () => store.resendUndelivered(chatId, rowId) });
      } else {
        await store.dismissUndelivered(chatId, rowId);
      }
    } catch (err) {
      setError(what === "resend" ? memberRefusal(err, "message").text : "This message could not be dismissed. Try again.");
      // The member's access may have gone: the chat says, and the view follows.
      if (err instanceof ConnectError && err.code === Code.NotFound) {
        void queryClient.invalidateQueries({ queryKey: chatKeys.detail(chatId) });
      }
    } finally {
      setBusy(null);
    }
  };

  return (
    <div data-testid="undelivered-status" className="mt-1 flex flex-col items-end gap-1 text-xs">
      <div className="flex items-center justify-end gap-2">
        <span
          role="status"
          title="The agent stopped before it read this message, or the chat's owner removed it."
          className="flex items-center gap-1 font-medium text-destructive-ink"
        >
          <AlertCircle className="h-3.5 w-3.5" aria-hidden="true" />
          Not delivered
        </span>
        <button
          type="button"
          onClick={() => void run("resend")}
          disabled={busy !== null}
          className="flex items-center gap-1 rounded px-1 font-medium text-primary-ink touch:min-h-[44px] touch:px-2 hover:underline disabled:cursor-default disabled:no-underline disabled:opacity-60"
        >
          {busy === "resend" ? (
            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
          ) : (
            <RotateCcw className="h-3 w-3" aria-hidden="true" />
          )}
          Send again
        </button>
        <button
          type="button"
          onClick={() => void run("dismiss")}
          disabled={busy !== null}
          className="flex items-center gap-1 rounded px-1 text-muted-foreground touch:min-h-[44px] touch:px-2 hover:text-foreground disabled:cursor-default disabled:opacity-60"
        >
          <X className="h-3 w-3" aria-hidden="true" />
          Dismiss
        </button>
      </div>
      {redirected && (
        <p data-testid="undelivered-redirect" className="text-muted-foreground">
          The agent it was for is not running. Sent again, it goes to the main conversation.
        </p>
      )}
      {error && (
        <p role="alert" data-testid="undelivered-error" className="text-destructive-ink">
          {error}
        </p>
      )}
    </div>
  );
}
