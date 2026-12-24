// Copyright (c) 2026 Reliant Labs

/**
 * The Send feedback window (Help › Send feedback; on a phone, the drawer's
 * own row): one field, a note on what else is sent, the support address, and
 * Send. The owner's design (feedback A): writing, sending, not sent, sent.
 *
 *   Send feedback                                               ×
 *   What would you like us to know?
 *   [                                                          ]
 *   We also send your name and email, the app version (web 1.83.0) and the
 *   kind of page you are on (Chat). We do not send your chats, code or file
 *   names.
 *   Urgent problem? Email support@reliantlabs.io            [Send Ctrl+↵]
 *
 * Mounted once, at the root (routes.tsx); feedbackStore opens it and keeps
 * the text between openings. Enter is a new line; Ctrl+Enter (⌘+Enter on a
 * Mac) sends. The app version and the kind of page are captured when it
 * opens, and the note names exactly what is sent.
 */

import { useEffect, useId, useRef, useState } from "react";
import { useRouterState } from "@tanstack/react-router";
import { CircleCheck, X } from "lucide-react";
import { useShallow } from "zustand/react/shallow";

import AlertBanner from "@/components/forge-ui/alert_banner";
import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { FeedbackApp } from "@/gen/controlplane/services/user/v1/user_pb";
import { useAuthIdentity, type AuthIdentity } from "@/lib/auth/use-auth";
import { clientIdentity } from "@/lib/clientVersion";
import { detectIsMac } from "@/lib/keyboard/platform";
import { cn } from "@/lib/utils";

import { FEEDBACK_PAGE_NAMES, feedbackPageOf } from "./feedbackPage";
import {
  MAX_FEEDBACK_LENGTH,
  canSendFeedback,
  closeFeedback,
  feedbackLength,
  feedbackMessage,
  sendFeedback,
  setFeedbackText,
  useFeedbackStore,
  type FeedbackContext,
} from "./feedbackStore";

export const SUPPORT_EMAIL = "support@reliantlabs.io";

/** What is sent with the message, and how the note names it. */
interface Captured extends FeedbackContext {
  /** "web 1.83.0", or "web, version unknown" when the build does not know it. */
  versionLabel: string;
  pageName: string;
}

/** The app, its version and the kind of page, as they are when the window opens. */
export function captureFeedbackContext(pathname: string): Captured {
  const client = clientIdentity();
  const appVersion = client.version === "unknown" ? "" : client.version;
  const page = feedbackPageOf(pathname);
  return {
    app: client.kind === "desktop" ? FeedbackApp.DESKTOP : FeedbackApp.WEB,
    appVersion,
    page,
    versionLabel: appVersion ? `${client.kind} ${appVersion}` : `${client.kind}, version unknown`,
    pageName: FEEDBACK_PAGE_NAMES[page],
  };
}

/** The address a reply goes to: none for a temporary account, unknown for a machine credential. */
function replyAddress(identity: AuthIdentity | null): { kind: "email"; email: string } | { kind: "anonymous" } | { kind: "unknown" } {
  if (identity?.isAnonymous) return { kind: "anonymous" };
  // An API-key session's address is a placeholder (apikey@localhost), not a person's.
  if (identity && !identity.isApiKey && identity.email) return { kind: "email", email: identity.email };
  return { kind: "unknown" };
}

export function FeedbackDialog() {
  const { open, openings, text, phase, failure, returnFocus } = useFeedbackStore(
    useShallow((s) => ({ open: s.open, openings: s.openings, text: s.text, phase: s.phase, failure: s.failure, returnFocus: s.returnFocus })),
  );
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const identity = useAuthIdentity();
  const reply = replyAddress(identity);

  // Captured once per opening, during the render that opens it, so the first
  // paint already names the page it was opened on.
  const [captured, setCaptured] = useState<{ openings: number; context: Captured } | null>(null);
  let context = captured?.context ?? null;
  if (open && captured?.openings !== openings) {
    context = captureFeedbackContext(pathname);
    setCaptured({ openings, context });
  }

  const fieldId = useId();
  const noteId = useId();
  const alertId = useId();
  const lengthId = useId();
  const sendRef = useRef<HTMLButtonElement>(null);
  const doneRef = useRef<HTMLButtonElement>(null);

  // Not sent: focus goes to Try again (the alert is read out). Sent: to Close.
  useEffect(() => {
    if (!open) return;
    if (phase === "failed") sendRef.current?.focus();
    if (phase === "sent") doneRef.current?.focus();
  }, [open, phase]);

  if (!context) return null;
  const ctx = context;

  const sending = phase === "sending";
  const sent = phase === "sent";
  const length = feedbackLength(feedbackMessage(text));
  const tooLong = length > MAX_FEEDBACK_LENGTH;
  const send = () => void sendFeedback(ctx);
  const shortcut = detectIsMac() ? "⌘↵" : "Ctrl+↵";

  const note =
    reply.kind === "anonymous"
      ? `We also send the app version (${ctx.versionLabel}) and the kind of page you are on (${ctx.pageName}). Your temporary account has no email address, so none is sent. We do not send your chats, code or file names.`
      : `We also send your name and email, the app version (${ctx.versionLabel}) and the kind of page you are on (${ctx.pageName}). We do not send your chats, code or file names.`;

  const supportLink = (
    <a href={`mailto:${SUPPORT_EMAIL}`} className="font-medium text-primary-ink underline underline-offset-2" data-testid="feedback-support-email">
      {SUPPORT_EMAIL}
    </a>
  );

  const close = (
    <button
      type="button"
      onClick={closeFeedback}
      aria-label="Close"
      data-testid="feedback-close"
      className="touch-target inline-flex items-center justify-center rounded-md p-1 text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <X className="size-5" aria-hidden="true" />
    </button>
  );

  return (
    <Modal
      open={open}
      onClose={closeFeedback}
      title={sent ? "Feedback sent" : "Send feedback"}
      size="md"
      hideCloseButton
      headerActions={close}
      fallbackFocus={returnFocus ?? undefined}
      // On a phone the card sits at the bottom, by the thumb and just above the keyboard.
      overlayClassName="max-sm:items-end"
      className="border border-border"
      footer={
        sent ? (
          <Button ref={doneRef} variant="outline" onClick={closeFeedback} className="max-sm:w-full" data-testid="feedback-done">
            Close
          </Button>
        ) : (
          <div className="flex w-full items-center gap-3 max-sm:flex-col max-sm:items-stretch">
            <p className="mr-auto text-meta text-muted-foreground max-sm:mr-0">Urgent problem? Email {supportLink}</p>
            <Button
              ref={sendRef}
              onClick={send}
              disabled={!canSendFeedback(text) || sending}
              loading={sending}
              // A slot for the spinner, so "Sending…" stays beside it (the mockup's).
              leftIcon={sending ? <span /> : undefined}
              className="max-sm:w-full aria-busy:opacity-75"
              data-testid="feedback-send"
            >
              {sending ? (
                "Sending…"
              ) : phase === "failed" ? (
                "Try again"
              ) : (
                <>
                  Send
                  {/* The shortcut is for a keyboard; a phone has none. */}
                  <span className="ml-1.5 text-meta font-normal opacity-80 max-sm:hidden" aria-hidden="true">
                    {shortcut}
                  </span>
                </>
              )}
            </Button>
          </div>
        )
      }
    >
      {/* Read out as the window moves: sending, then sent (not sent is the alert below). */}
      <p role="status" className="sr-only" data-testid="feedback-status">
        {sending ? "Sending your feedback." : sent ? "Feedback sent. Thank you." : ""}
      </p>
      {sent ? (
        <div className="flex gap-3 py-1" data-testid="feedback-sent">
          <CircleCheck className="mt-0.5 size-5 shrink-0 text-success" aria-hidden="true" />
          <div className="min-w-0 text-ui text-foreground">
            <p>Thank you. Your message was sent to our team.</p>
            <p className="mt-1 text-muted-foreground" data-testid="feedback-reply">
              {reply.kind === "email" ? (
                <>If we reply, it will be by email to {reply.email}.</>
              ) : reply.kind === "anonymous" ? (
                <>Your temporary account has no email address, so we can&apos;t reply. For an answer, email {supportLink}.</>
              ) : (
                <>If we reply, it will be by email to the address on your account.</>
              )}
            </p>
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          <div>
            <label htmlFor={fieldId} className="mb-2 block text-ui font-medium text-foreground">
              What would you like us to know?
            </label>
            <textarea
              id={fieldId}
              value={text}
              onChange={(e) => setFeedbackText(e.target.value)}
              onKeyDown={(e) => {
                // Enter is a new line; Ctrl/Cmd+Enter sends (not mid-composition in an IME).
                if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  send();
                }
              }}
              readOnly={sending}
              aria-describedby={[phase === "failed" ? alertId : null, tooLong ? lengthId : null, noteId].filter(Boolean).join(" ")}
              aria-invalid={tooLong || undefined}
              rows={4}
              className={cn(
                "block min-h-[104px] w-full resize-y rounded-md border bg-background px-3 py-2 text-ui text-foreground transition-colors",
                "focus:border-transparent focus:outline-none focus:ring-2 focus:ring-ring",
                // Sending: dimmed and quiet, the text still in view.
                "read-only:border-border read-only:opacity-60 read-only:focus:ring-0",
                tooLong ? "border-destructive" : "border-border",
              )}
              data-testid="feedback-message"
            />
            {tooLong && (
              <p id={lengthId} className="mt-2 text-meta text-destructive" data-testid="feedback-too-long">
                This is {length - MAX_FEEDBACK_LENGTH} {length - MAX_FEEDBACK_LENGTH === 1 ? "character" : "characters"} over the{" "}
                {MAX_FEEDBACK_LENGTH.toLocaleString("en-US")} a message can have.
              </p>
            )}
          </div>
          {phase === "failed" && (
            <AlertBanner
              id={alertId}
              variant="error"
              title="Your message was not sent"
              data-testid="feedback-not-sent"
              className="p-3"
              message={
                <span className="text-foreground">
                  {failure === "limit"
                    ? "You have sent a lot of feedback recently. Try again later, or use the email address below."
                    : "It is still here. Try again, or use the email address below."}
                </span>
              }
            />
          )}
          <p id={noteId} className="text-meta text-muted-foreground" data-testid="feedback-note">
            {note}
          </p>
        </div>
      )}
    </Modal>
  );
}
