/**
 * The Send feedback window's state (Help › Send feedback; FeedbackDialog).
 *
 * In memory only, never in storage: what someone typed survives closing the
 * window (Escape, the X, a click outside) and opening it again, and nothing
 * else. A reload starts empty, and so does every account change, sign-out
 * included (lib/auth/accountScopedState: the reset runs in the same step as
 * the change, so one person's draft never reaches the next account).
 *
 * The message itself is never logged, traced or sent anywhere but the rpc:
 * the only product event is the fact that feedback was sent
 * (`feedback_sent`, no props), and session replay masks every field and all
 * text whenever it records (lib/telemetry.ts), as for every other input.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { create } from "zustand";

import type { FeedbackApp, FeedbackPage } from "@/gen/controlplane/services/user/v1/user_pb";
import { trackEvent } from "@/lib/analytics";
import { onAccountChange } from "@/lib/auth/accountScopedState";
import { toast } from "@/lib/toast-manager";
import { feedbackService } from "@/services/controlPlane/feedback";

/** The server's limit, in characters once trimmed (control-plane internal/feedback MaxMessageLen). */
export const MAX_FEEDBACK_LENGTH = 5000;

/** The product event a sent message records: that it was sent, nothing about it. */
export const FEEDBACK_SENT_EVENT = "feedback_sent";

/** The notice shown when a send the window was closed on fails. */
export const FEEDBACK_NOT_SENT_NOTICE = "feedback-not-sent";

/** Where the window is: writing (also after an edit), sending, not sent, or sent. */
export type FeedbackPhase = "writing" | "sending" | "failed" | "sent";

/** Why it was not sent: over the rate limit, or anything else. */
export type FeedbackFailure = "error" | "limit";

/** What travels with the message besides its text, captured when the window opens. */
export interface FeedbackContext {
  app: FeedbackApp;
  /** "" when the build does not know its version. */
  appVersion: string;
  page: FeedbackPage;
}

interface FeedbackState {
  open: boolean;
  /** Counts the window's openings: it captures the app version and page once per opening. */
  openings: number;
  text: string;
  phase: FeedbackPhase;
  failure: FeedbackFailure | null;
  /** Puts focus back where the window was opened from, when the control itself is gone. */
  returnFocus: (() => void) | null;
}

const initial: FeedbackState = { open: false, openings: 0, text: "", phase: "writing", failure: null, returnFocus: null };

export const useFeedbackStore = create<FeedbackState>(() => initial);

/**
 * The client id of the last attempt that did not end in success, and the
 * message it carried. Outside the rendered state: nothing shows it.
 */
let attempt: { clientId: string; message: string } | null = null;

/** Bumped on every account change: a send that answers after one is ignored. */
let account = 0;

/** The message as the server will count it: trimmed. */
export function feedbackMessage(text: string): string {
  return text.trim();
}

/** Characters, as the server counts them (code points, not UTF-16 units). */
export function feedbackLength(message: string): number {
  return [...message].length;
}

/** Whether `text` can be sent: something besides space, and within the limit. */
export function canSendFeedback(text: string): boolean {
  const message = feedbackMessage(text);
  return message !== "" && feedbackLength(message) <= MAX_FEEDBACK_LENGTH;
}

/** Opens the window, with the text kept from last time. */
export function openFeedback(options: { returnFocus?: () => void } = {}): void {
  toast.dismiss(FEEDBACK_NOT_SENT_NOTICE);
  useFeedbackStore.setState((s) => ({ open: true, openings: s.openings + 1, returnFocus: options.returnFocus ?? null }));
}

/** Closes the window. The text stays; a send in flight carries on. */
export function closeFeedback(): void {
  // "Feedback sent" lasts until it is closed: the next opening starts a new message.
  useFeedbackStore.setState((s) => ({ open: false, phase: s.phase === "sent" ? "writing" : s.phase }));
}

export function setFeedbackText(text: string): void {
  useFeedbackStore.setState({ text });
}

/**
 * Sends what is in the field. One send at a time: while one is in flight
 * this does nothing, whoever calls it (the button, Ctrl+Enter, Try again).
 */
export async function sendFeedback(context: FeedbackContext): Promise<void> {
  const state = useFeedbackStore.getState();
  if (state.phase === "sending" || !canSendFeedback(state.text)) return;
  const message = feedbackMessage(state.text);

  // The client id is made once per message, so Try again can never store it
  // twice: the server answers a client id it has already stored with
  // success, storing nothing new. That is also why an EDITED message gets a
  // new id. A failure is not proof that nothing was stored (the reply can be
  // lost after the row is written); if the edit went out under the old id
  // and the first attempt had in fact been stored, the server would answer
  // success and keep only the old text, and the edit would be lost with no
  // sign of it. A new id stores the edited text whatever happened before; at
  // worst the team gets the earlier version too, which loses nothing.
  // Whitespace at either end is not an edit: the server trims it off.
  const clientId = attempt && attempt.message === message ? attempt.clientId : crypto.randomUUID();
  attempt = { clientId, message };
  const sentFor = account;
  useFeedbackStore.setState({ phase: "sending", failure: null });

  try {
    await feedbackService.sendFeedback({ clientId, message, app: context.app, appVersion: context.appVersion, page: context.page });
  } catch (err) {
    if (sentFor !== account) return;
    const failure: FeedbackFailure = err instanceof ConnectError && err.code === Code.ResourceExhausted ? "limit" : "error";
    useFeedbackStore.setState({ phase: "failed", failure });
    if (!useFeedbackStore.getState().open) showNotSentNotice(failure);
    return;
  }
  if (sentFor !== account) return;
  attempt = null;
  // Open, it shows "Feedback sent" until closed; closed, the next opening starts empty.
  useFeedbackStore.setState((s) => ({ text: "", failure: null, phase: s.open ? "sent" : "writing" }));
  trackEvent(FEEDBACK_SENT_EVENT, {});
}

/** The notice for a send that failed after the window was closed: it leads back to the text. */
function showNotSentNotice(failure: FeedbackFailure): void {
  toast.notify("Your feedback was not sent", {
    id: FEEDBACK_NOT_SENT_NOTICE,
    description:
      failure === "limit"
        ? "You have sent a lot of feedback recently. Your message is still in the Send feedback window."
        : "Your message is still in the Send feedback window.",
    // It stays until it is used or dismissed: the message is waiting.
    duration: Infinity,
    action: { label: "Open", onClick: () => openFeedback() },
  });
}

/** Back to nothing: no text, no attempt, no window, no notice. */
function resetFeedback(): void {
  account += 1;
  attempt = null;
  toast.dismiss(FEEDBACK_NOT_SENT_NOTICE);
  useFeedbackStore.setState(initial);
}

onAccountChange(resetFeedback);
