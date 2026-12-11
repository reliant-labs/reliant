// Copyright (c) 2025 Reliant Labs

/**
 * One press from the authoring card: approving the agent's create / edit /
 * write of a workflow that declares secrets also approves the credential
 * requests the save files. The approve records an intent for the tool call;
 * a SecretRequestCard raised for that tool call consumes it once (per
 * request) and decides "approve" on the person's behalf. Intents live in
 * sessionStorage for 15 minutes; control-plane still decides who may approve.
 */

const STORAGE_KEY = "reliant.secretRequestIntents";
export const INTENT_TTL_MS = 15 * 60 * 1000;

/** Tools whose save files credential requests for the workflow's secrets. */
const WORKFLOW_SAVE_TOOLS = new Set(["create_workflow", "edit_workflow", "write_workflow"]);

interface IntentStore {
  /** toolCallId → when the person approved it (ms). */
  intents: Record<string, number>;
  /** request ids already acted on. */
  consumed: Record<string, number>;
}

function storage(): Storage | null {
  try {
    return typeof window !== "undefined" ? window.sessionStorage : null;
  } catch {
    return null;
  }
}

function read(now: number): IntentStore {
  const empty: IntentStore = { intents: {}, consumed: {} };
  const raw = storage()?.getItem(STORAGE_KEY);
  if (!raw) return empty;
  try {
    const parsed = JSON.parse(raw) as Partial<IntentStore>;
    const live = (m: Record<string, number> | undefined) =>
      Object.fromEntries(Object.entries(m ?? {}).filter(([, at]) => typeof at === "number" && now - at < INTENT_TTL_MS));
    return { intents: live(parsed.intents), consumed: live(parsed.consumed) };
  } catch {
    return empty;
  }
}

function write(store: IntentStore): void {
  try {
    storage()?.setItem(STORAGE_KEY, JSON.stringify(store));
  } catch {
    // Storage full or blocked: the card stays for a manual decision.
  }
}

/** True for a tool whose approval should carry over to its secret requests. */
export function isWorkflowSaveTool(toolName: string): boolean {
  return WORKFLOW_SAVE_TOOLS.has(toolName);
}

/** Record that the person approved this tool call. */
export function recordSecretRequestIntent(toolCallId: string, now: number = Date.now()): void {
  if (!toolCallId) return;
  const store = read(now);
  store.intents[toolCallId] = now;
  write(store);
}

/**
 * Claim the intent for one request: true at most once per request id, and
 * only while an intent for its tool call is live.
 */
export function consumeSecretRequestIntent(toolCallId: string, requestId: string, now: number = Date.now()): boolean {
  if (!toolCallId || !requestId) return false;
  const store = read(now);
  if (!(toolCallId in store.intents) || requestId in store.consumed) return false;
  store.consumed[requestId] = now;
  write(store);
  return true;
}
