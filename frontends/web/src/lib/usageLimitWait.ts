// Copyright (c) 2025 Reliant Labs

/**
 * What the chat says while its run is held until a provider's usage limit
 * resets (ChatActivity.WAITING_FOR_USAGE_LIMIT): "Waiting for Anthropic usage
 * limit · resumes 3:42 PM (in 1h 12m)".
 *
 * The server holds the run on a durable timer and retries by itself, so this is
 * a status line with a countdown, not a failure. When the provider named no
 * reset (`probing`), the time is only the next probe, and the line says so
 * instead of promising a time.
 *
 * Pure: no React, no RPCs.
 */

import { UsageLimitWaitReason, type Chat } from "@/gen/reliant/v1/chat_pb";

export interface UsageLimitWait {
  /** Who imposed the limit; empty when unknown. */
  provider: string;
  /** When the run retries, epoch ms. */
  resumesAt: number;
  /** The provider named no reset: resumesAt is the next probe, not a promise. */
  probing: boolean;
  /** Why it waits, when the server names it with a code (Chat.usage_limit_wait_reason). */
  reason?: UsageLimitWaitReason;
}

/** The wait a chat carries, or undefined when it is not waiting on one. */
export function usageLimitWaitOf(
  chat: Pick<Chat, "usageLimitResumesAt" | "usageLimitProvider" | "usageLimitProbing" | "usageLimitWaitReason"> | undefined,
): UsageLimitWait | undefined {
  const at = chat?.usageLimitResumesAt ? Date.parse(chat.usageLimitResumesAt) : NaN;
  if (!chat || !Number.isFinite(at)) return undefined;
  return { provider: chat.usageLimitProvider ?? "", resumesAt: at, probing: chat.usageLimitProbing, reason: chat.usageLimitWaitReason };
}

/** "1h 12m", "12m 5s", "40s". Whole seconds under a minute, minutes above. */
export function formatCountdown(ms: number): string {
  const total = Math.max(0, Math.round(ms / 1000));
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = total % 60;
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return minutes >= 10 ? `${minutes}m` : `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}

/** "3:42 PM", with the weekday once it is not today. */
export function formatResumeTime(at: number, now: number): string {
  const when = new Date(at);
  const time = when.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  return when.toDateString() === new Date(now).toDateString()
    ? time
    : `${when.toLocaleDateString([], { weekday: "short" })} ${time}`;
}

/** The headline: who the run is waiting on. */
export function usageLimitHeadline(wait: UsageLimitWait): string {
  // An older server holds a member's turn for the org's accounts: say so,
  // not a provider's limit (its provider names the hold's reason in brackets).
  if (wait.reason === UsageLimitWaitReason.COLLABORATOR_ORG_ACCOUNTS) {
    return "A collaborator's message is waiting for the organization's AI accounts";
  }
  return wait.provider ? `Waiting for ${wait.provider} usage limit` : "Waiting for usage limit";
}

/**
 * What a chat member at reply or manage reads while the owner's run waits
 * (chat-collaboration.md §5.3): the reason when an older server names it with
 * a code, else a line that does not guess at it. The run may be waiting on a
 * limit that resets or on the owner's answer about which account pays, which
 * the member is not shown. Never a time: a reset is the owner's provider limit.
 */
export function memberWaitLine(reason: UsageLimitWaitReason | undefined): string {
  return reason === UsageLimitWaitReason.COLLABORATOR_ORG_ACCOUNTS
    ? "Waiting for the organization's AI accounts."
    : "The agent is waiting for an AI account and will carry on when one is available. The chat's owner may need to act.";
}

/** The tail: when it carries on, with the live countdown. */
export function usageLimitResumeLine(wait: UsageLimitWait, now: number): string {
  const remaining = wait.resumesAt - now;
  if (remaining <= 0) return wait.probing ? "retrying now" : "resuming now";
  const when = formatResumeTime(wait.resumesAt, now);
  const countdown = formatCountdown(remaining);
  return wait.probing
    ? `no reset time given · trying again ${when} (in ${countdown})`
    : `resumes ${when} (in ${countdown})`;
}
