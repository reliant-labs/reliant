// Copyright (c) 2026 Reliant Labs

/**
 * What the call UI says when a call cannot start or the server ended it, and
 * the one action it offers. Pure, so every code is tested without the UI.
 */

import { isElectron } from "../../lib/constants";
import { settingsPath } from "../../lib/paths";
import type { MicProblem } from "./audio";
import type { SessionEndReason, SessionErrorCode } from "./voiceProtocol";
import type { VoiceState } from "./voiceSession";

export type ProblemAction =
  | { kind: "link"; label: string; href: string }
  | { kind: "retry"; label: string };

export interface CallProblem {
  /** One short line. */
  title: string;
  /** What to do about it, when there is something. */
  detail?: string;
  action?: ProblemAction;
}

/**
 * Where the person adds credit: Settings › Billing, where the app's other
 * "Add credits" links go (this app has no /billing/plans page).
 */
export const TOP_UP_PATH = settingsPath("billing");

/** Where the person's own AI provider accounts are: Settings › Personal accounts. */
export const PROVIDERS_PATH = settingsPath("ai");

export interface ProblemContext {
  /** Running in the desktop app. */
  electron: boolean;
  /** macOS (System Settings names the microphone permission). */
  mac: boolean;
}

function micHelp(problem: MicProblem, ctx: ProblemContext): CallProblem {
  if (problem === "denied") {
    return {
      title: "Reliant can't use your microphone.",
      detail: ctx.electron
        ? ctx.mac
          ? "Allow Reliant in System Settings → Privacy & Security → Microphone, then try again."
          : "Allow microphone access for Reliant in your system's privacy settings, then try again."
        : "Allow the microphone for this site (the icon at the left of the address bar, or the browser's site settings), then try again.",
      action: { kind: "retry", label: "Try again" },
    };
  }
  if (problem === "missing") {
    return { title: "No microphone was found.", detail: "Connect one, then try again.", action: { kind: "retry", label: "Try again" } };
  }
  return { title: "The microphone could not be opened.", detail: "Close other apps using it, then try again.", action: { kind: "retry", label: "Try again" } };
}

const here = (): ProblemContext => ({ electron: isElectron(), mac: /mac/i.test(navigator.platform || navigator.userAgent) });

/** Why the microphone could not be opened, and what to do about it. */
export const micProblemNotice = (problem: MicProblem): CallProblem => micHelp(problem, here());

/** `title`, with what to do about it when it is a matter of billing. */
export const stopNotice = (title: string, code?: SessionErrorCode | SessionEndReason): CallProblem => ({ title, ...(code ? billingHint(code) : {}) });

/** The hint for a billing stop, shared by a refused start and a call the server ended. */
function billingHint(code: SessionErrorCode | SessionEndReason): Pick<CallProblem, "detail" | "action"> {
  switch (code) {
    case "credit_exhausted":
      return { detail: "Add credit to keep talking.", action: { kind: "link", label: "Add credit", href: TOP_UP_PATH } };
    case "spend_cap_reached":
      return { detail: "Your organization's spend cap is reached; an org admin can raise the cap." };
    case "no_billing_org":
      return { detail: "Voice is billed to an organization. Set up billing first.", action: { kind: "link", label: "Set up billing", href: TOP_UP_PATH } };
    default:
      return {};
  }
}

const UNHEARD_SINCE_DROP = "Nothing you said after the connection dropped was heard.";

type ProblemState = Pick<VoiceState, "status" | "error" | "errorCode" | "micProblem" | "ended" | "lost" | "unheard" | "liveAt">;

/**
 * The problem to show for a call's state, or null when there is none.
 *
 * A concurrent_limit refusal is never this app's own call: the call store
 * places one call at a time and a second start while one is live does
 * nothing, so the live call is in another tab or on another device.
 */
export function callProblem(voice: ProblemState, ctx: ProblemContext): CallProblem | null {
  const problem = problemFor(voice, ctx);
  // It said to go ahead: never leave them thinking it was heard.
  if (!problem || voice.status !== "error" || !voice.unheard) return problem;
  const unheard = voice.liveAt === null ? "The call did not start, so nothing you said was heard." : UNHEARD_SINCE_DROP;
  return { ...problem, detail: [unheard, problem.detail].filter(Boolean).join(" ") };
}

function problemFor(voice: ProblemState, ctx: ProblemContext): CallProblem | null {
  if (voice.ended) {
    const { reason, message } = voice.ended;
    if (reason === "max_duration") return { title: message || "The call reached its time limit.", detail: "Start a new call to keep going." };
    if (reason === "metering_lost") return { title: message || "The call ended: its usage could not be recorded.", action: { kind: "retry", label: "Call again" } };
    if (reason === "recognition_lost") return { title: message || "The call ended: speech recognition stopped working.", action: { kind: "retry", label: "Call again" } };
    if (reason === "provider_unavailable") return { title: message || "The call ended: the AI provider stopped answering.", action: { kind: "retry", label: "Call again" } };
    if (reason === "provider_limited" || reason === "provider_signed_out" || reason === "provider_refused") {
      return { title: message || "The call ended: your AI provider could not answer.", action: { kind: "link", label: "Open Personal accounts", href: PROVIDERS_PATH } };
    }
    return { title: message || "The call ended.", ...billingHint(reason) };
  }
  if (voice.lost) return { title: "The call dropped.", detail: voice.unheard ? `${UNHEARD_SINCE_DROP} What was said before is in the chat.` : "What was said is in the chat.", action: { kind: "retry", label: "Call again" } };
  if (voice.status !== "error") return null;
  if (voice.micProblem) return micHelp(voice.micProblem, ctx);
  const title = voice.error || "The call could not start.";
  switch (voice.errorCode) {
    case "credit_exhausted":
    case "spend_cap_reached":
    case "no_billing_org":
      return { title, ...billingHint(voice.errorCode) };
    case "concurrent_limit":
      return { title: "A call is already live.", detail: "End the call in your other tab or device, then try again.", action: { kind: "retry", label: "Try again" } };
    case "unavailable":
      return { title, detail: "Voice is briefly unavailable.", action: { kind: "retry", label: "Retry" } };
    default:
      return { title, action: { kind: "retry", label: "Try again" } };
  }
}

/** "1:05" for 65 seconds. */
export function formatClock(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** Seconds left before the server's time limit (it counts from the last connection), shown only in the last two minutes; null otherwise. */
export function remainingNearLimit(voice: Pick<VoiceState, "connectedAt" | "maxSessionSeconds">, nowMs: number, windowSeconds = 120): number | null {
  if (voice.connectedAt === null || !voice.maxSessionSeconds) return null;
  const left = voice.maxSessionSeconds - (nowMs - voice.connectedAt) / 1000;
  return left <= windowSeconds ? Math.max(0, Math.ceil(left)) : null;
}
