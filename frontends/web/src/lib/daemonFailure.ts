// Copyright (c) 2026 Reliant Labs

/**
 * A command the machine RAN and that failed, told apart from a machine that
 * did not answer.
 *
 * Both used to read "its daemon could not be asked" / "Your daemon isn't
 * answering": a new user whose 1.9.0 machine could not render a project that
 * pins a newer forge was told their machine was unreachable, while the
 * machine had answered with exactly what was wrong. The server now stamps a
 * forge failure with a reason (handlers/forge command_failure.go):
 *
 *   forge_command_failed   forge ran and failed; the message is the machine's
 *                          own account, forge's stderr included.
 *   machine_forge_too_old  …because the machine's forge is older than the
 *                          project's forge.yaml pins and the pinned forge
 *                          could not be fetched. Updating Reliant fixes it.
 *                          An ErrorInfo detail names both versions and the
 *                          machine.
 *
 * Branch on the reason only (lib/errorReasons.ts): a server that predates it
 * leaves these errors as they were.
 */

import { ConnectError } from "@connectrpc/connect";

import { errorInfoMetadata } from "./clientVersion";
import { hasErrorReason } from "./errorReasons";

/** The ErrorInfo reason the server's machine_forge_too_old carries. */
const MACHINE_FORGE_TOO_OLD_INFO = "MACHINE_FORGE_TOO_OLD";

export type DaemonCommandFailure =
  | {
      kind: "machine-forge-too-old";
      /** The machine's forge ("v1.0.17"), when the server read it. */
      machineForge?: string;
      /** What the project's forge.yaml pins ("v1.29.1"). */
      projectForge?: string;
      /** The machine that answered, to look its build and platform up. */
      daemonId?: string;
      /** The machine's own account, sanitised. */
      detail: string;
    }
  | { kind: "failed"; detail: string };

/** The failure a machine reported, or null for any other error (an outage, a refusal). */
export function daemonCommandFailure(error: unknown): DaemonCommandFailure | null {
  if (hasErrorReason(error, "machine_forge_too_old")) {
    const info = errorInfoMetadata(error, MACHINE_FORGE_TOO_OLD_INFO) ?? {};
    return {
      kind: "machine-forge-too-old",
      machineForge: info.machine_forge_version || undefined,
      projectForge: info.project_forge_version || undefined,
      daemonId: info.daemon_id || undefined,
      detail: sanitizeDaemonMessage(messageOf(error)),
    };
  }
  if (hasErrorReason(error, "forge_command_failed")) {
    return { kind: "failed", detail: sanitizeDaemonMessage(messageOf(error)) };
  }
  return null;
}

function messageOf(error: unknown): string {
  if (error instanceof ConnectError) return error.rawMessage;
  return error instanceof Error ? error.message : String(error ?? "");
}

/** The most of a machine's message that is shown; forge's stderr can be long. */
export const MAX_DAEMON_MESSAGE = 4000;

const REDACTED = "[redacted]";

/**
 * A machine's message made safe to put on screen: terminal escapes and
 * control characters out, anything that looks like a credential replaced,
 * and the length capped. The daemon already withholds stderr on the secret
 * path; this is the second line, for a token that reached a log line anyway.
 */
export function sanitizeDaemonMessage(raw: string): string {
  let text = raw
    // ANSI CSI and OSC sequences (colour, cursor, hyperlinks).
    // eslint-disable-next-line no-control-regex
    .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, "")
    // eslint-disable-next-line no-control-regex
    .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)/g, "")
    // Every other control character but newline and tab.
    // eslint-disable-next-line no-control-regex
    .replace(/[\u0000-\u0008\u000b-\u001f\u007f]/g, "");
  text = text
    // Credentials in a URL: https://user:token@host
    .replace(/([a-z][a-z0-9+.-]*:\/\/)[^\s/@:]+:[^\s/@]+@/gi, `$1${REDACTED}@`)
    // Authorization headers.
    .replace(/\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}/gi, `$1 ${REDACTED}`)
    // key=value and key: value, including quoted keys; unclosed values consume the rest.
    .replace(
      /((["']?)\b(?:[A-Za-z0-9_]*_)?(?:token|secret|password|passwd|api[_-]?key|access[_-]?key|private[_-]?key)\2\s*[=:]\s*)(?:"(?:\\[\s\S]|[^"\\])*(?:"|\\?$)|'(?:\\[\s\S]|[^'\\])*(?:'|\\?$)|[^\s"',;}\]]+)/gi,
      `$1${REDACTED}`,
    )
    // Well-known token shapes: GitHub, OpenAI/Anthropic-style, Slack, AWS, Reliant access tokens.
    .replace(
      /\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{20,}|xox[abpr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|rlat_[A-Za-z0-9_-]{8,})\b/g,
      REDACTED,
    )
    .replace(/\n{3,}/g, "\n\n")
    .trim();
  if (text.length > MAX_DAEMON_MESSAGE) {
    text = `${text.slice(0, MAX_DAEMON_MESSAGE)}\n… (cut at ${MAX_DAEMON_MESSAGE} characters)`;
  }
  return text;
}
