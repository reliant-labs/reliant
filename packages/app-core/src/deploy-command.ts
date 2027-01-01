/**
 * Whether a shell call put an app live: `forge env deploy <env>` or
 * `forge env promote --to <env>` that succeeded, or was queued on billing.
 */
import { isShellTool } from "./tool-formatters";

/** Flags of `forge env deploy|promote` that take a value as the next word. */
const VALUE_FLAGS = new Set(["--target", "-t", "--release", "--version", "--to", "--from", "--project", "--dir", "-C", "--config", "--timeout"]);

/**
 * The environment a shell command deployed to, when it is a forge deploy:
 * `forge env deploy <env>` (with or without the `reliant` launcher), or
 * `forge env promote --to <env>`. Null for anything else.
 *
 * Read from the command an agent ran rather than from its output: the output
 * is forge's prose and free to change, while the command line is the
 * documented interface. What the deploy PRODUCED — its URLs, its health — is
 * then read from the control plane, never parsed out of a log.
 */
export function deployedEnvOf(command: string): string | null {
  // Each `&&`/`;`/`|` segment is its own command; the last deploy in the line wins.
  let found: string | null = null;
  for (const segment of command.split(/&&|\|\||;|\||\n/)) {
    const words = segment.trim().split(/\s+/);
    const at = words.findIndex((word, i) => word === "forge" && words[i + 1] === "env" && (words[i + 2] === "deploy" || words[i + 2] === "promote"));
    if (at < 0) continue;
    const verb = words[at + 2];
    const rest = words.slice(at + 3);
    const env = verb === "promote" ? flagValue(rest, "--to") : firstPositional(rest);
    if (env) found = env;
  }
  return found;
}

function flagValue(words: string[], flag: string): string | null {
  for (let i = 0; i < words.length; i++) {
    if (words[i] === flag) return clean(words[i + 1]);
    if (words[i].startsWith(`${flag}=`)) return clean(words[i].slice(flag.length + 1));
  }
  return null;
}

function firstPositional(words: string[]): string | null {
  for (let i = 0; i < words.length; i++) {
    const word = words[i];
    if (word.startsWith("-")) {
      if (!word.includes("=") && VALUE_FLAGS.has(word)) i++;
      continue;
    }
    return clean(word);
  }
  return null;
}

function clean(word: string | undefined): string | null {
  const value = (word ?? "").replace(/^['"]|['"]$/g, "");
  return /^[A-Za-z0-9][\w.-]*$/.test(value) ? value : null;
}

/** forge's exit status for a deploy queued on billing: it goes out once billing is set up. */
const EXIT_QUEUED = 7;

export interface ShellDeploy {
  env: string;
  queued: boolean;
}

/**
 * The deploy a finished shell call made, or null. Only a call that succeeded
 * (or was queued on billing) made one: a failed deploy produced nothing to
 * link to, and a backgrounded one has not finished.
 */
export function deployOfShellCall(
  input: Record<string, unknown> | string | undefined,
  result: { content: string; is_error?: boolean } | undefined,
): ShellDeploy | null {
  if (!result || result.is_error) return null;
  const command = commandOf(input);
  const env = command ? deployedEnvOf(command) : null;
  if (!env) return null;
  const exit = exitCodeOf(result.content);
  if (exit === "background") return null;
  if (exit === EXIT_QUEUED) return { env, queued: true };
  if (exit !== 0 && exit !== null) return null;
  return { env, queued: false };
}

/** The command line, from an input object or its JSON — nested once, as older calls recorded it. */
function commandOf(input: Record<string, unknown> | string | undefined): string {
  if (!input) return "";
  if (typeof input === "object") return typeof input.command === "string" ? commandOf(input.command) : "";
  if (!input.trim().startsWith("{")) return input;
  try {
    const parsed = JSON.parse(input) as { command?: unknown };
    return typeof parsed.command === "string" ? parsed.command : input;
  } catch {
    return input;
  }
}

/** The structured shell result's exit code; null for a plain-text result, which carries none. */
function exitCodeOf(content: string): number | null | "background" {
  if (!content.startsWith("{")) return null;
  try {
    const parsed = JSON.parse(content) as { exit_code?: unknown; backgrounded?: unknown };
    if (parsed.backgrounded) return "background";
    return typeof parsed.exit_code === "number" ? parsed.exit_code : null;
  } catch {
    return null;
  }
}

/** The deploy a tool call made, or null: only a shell call deploys. */
export function deployOfToolCall(
  name: string,
  input: Record<string, unknown> | string | undefined,
  result: { content: string; is_error?: boolean } | undefined,
): ShellDeploy | null {
  return isShellTool(name) ? deployOfShellCall(input, result) : null;
}
