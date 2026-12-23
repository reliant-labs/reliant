// Copyright (c) 2026 Reliant Labs

/**
 * Which rows of a voice chat answer one relayed request.
 *
 * A request sent while the chat's agent is mid-turn waits in the thread's
 * mailbox and is saved only when the next turn begins: after the reply of the
 * turn that never saw it, and under an id of the server's own. So the request
 * carries a reference in its text, and only what follows its own row can
 * answer it. Requests that waited together are saved together and answered by
 * one turn or several, so a call is matched to the request it carries out by
 * its arguments first. When it cannot be told whose a call is, nobody is given
 * it: the voice is told "not confirmed", never another request's result.
 */

import { ContentBlockType, MessageRole, StreamingState, type ContentBlock, type Message } from "../../gen/reliant/v1/chat_pb";

export interface RelayedRequest {
  /** Names this request in its own text. */
  ref: string;
  tool: string;
  args: Record<string, unknown>;
}

/** Marks a message the voice call sent into its chat. */
export const RELAY_PREFIX = "Voice call request:";

/** The message that asks the delegate to make one call. */
export function relayMessage(tool: string, args: Record<string, unknown>, ref: string): string {
  return `${RELAY_PREFIX} call \`${tool}\` with ${JSON.stringify(args)} [ref ${ref}]`;
}

const REQUEST = /^Voice call request: call `(\w+)` with ([\s\S]*) \[ref ([\w-]+)\]$/;

/** The request a row holds, or null. */
export function requestOf(text: string): RelayedRequest | null {
  const m = REQUEST.exec(text);
  if (!m) return null;
  try {
    return { tool: m[1], args: JSON.parse(m[2]) as Record<string, unknown>, ref: m[3] };
  } catch {
    return null;
  }
}

export type RelayAnswer =
  /** The call was made and answered. */
  | { kind: "result"; toolCallId: string; block: ContentBlock }
  /** A turn that read the request ended without the call. */
  | { kind: "no_call"; reply: string };

const textOf = (m: Message) => m.contentBlocks.flatMap((b) => (b.type === ContentBlockType.TEXT && b.content ? [b.content] : [])).join(" ").trim();
const callsIn = (m: Message) => m.contentBlocks.filter((b) => b.type === ContentBlockType.TOOL_CALL);

/** Whether a call was made with the arguments a request gave (it may add ones of its own). */
function carriesOut(call: ContentBlock, request: RelayedRequest): boolean {
  let input: Record<string, unknown>;
  try {
    input = JSON.parse(call.input || "{}") as Record<string, unknown>;
  } catch {
    return false;
  }
  const plain = (v: unknown) => (typeof v === "string" ? v.trim() : JSON.stringify(v));
  return Object.entries(request.args).every(([k, v]) => plain(input[k]) === plain(v));
}

/**
 * The answer to request `ref` in `rows` (one thread, oldest first), or null
 * while there is none, or none that is surely its own.
 *
 * Reads the thread as it happened: requests wait to be read, a call carries
 * one of them out, and a reply with no call in it ends the agent's turn.
 */
export function relayAnswer(rows: readonly Message[], ref: string): RelayAnswer | null {
  let waiting: RelayedRequest[] = [];
  /** Calls that could be for more than one of the waiting requests. */
  let unclaimed: ContentBlock[] = [];
  let mine: ContentBlock | null = null;
  const claim = (request: RelayedRequest, call: ContentBlock) => {
    waiting = waiting.filter((r) => r !== request);
    if (request.ref === ref) mine = call;
  };

  for (const m of rows) {
    // Spoken turns, notes and warnings are not the agent's turn.
    if (m.displayStyle) continue;
    if (m.role === MessageRole.USER) {
      const request = requestOf(textOf(m));
      if (request) waiting.push(request);
      continue;
    }
    if (m.role !== MessageRole.ASSISTANT) continue;
    const calls = callsIn(m);
    for (const call of calls) {
      const asked = waiting.filter((r) => r.tool === call.toolName);
      // The agent may word an argument its own way: with one request waiting, the call is its.
      const exact = asked.filter((r) => carriesOut(call, r));
      const request = exact.length === 1 ? exact[0] : asked.length === 1 ? asked[0] : undefined;
      if (request) claim(request, call);
      else if (asked.length > 1) unclaimed.push(call);
    }
    if (mine) break;
    if (calls.length > 0 || m.streamingState === StreamingState.STREAMING || !textOf(m)) continue;

    // The turn is over: what is still waiting was not carried out, unless a call could have been for it.
    const left = waiting;
    for (const request of left) {
      const maybe = unclaimed.filter((c) => c.toolName === request.tool);
      const rivals = waiting.filter((r) => r.tool === request.tool);
      // The same thing asked for twice, and done as often: which call is whose makes no difference.
      const twins = left.filter((r) => r.tool === request.tool && JSON.stringify(r.args) === JSON.stringify(request.args));
      const theirs = maybe.filter((c) => carriesOut(c, request));
      if (maybe.length === 1 && rivals.length === 1) claim(request, maybe[0]);
      else if (twins.length > 1 && theirs.length >= twins.length) claim(request, theirs[twins.indexOf(request)]);
      else if (request.ref === ref) return maybe.length === 0 ? { kind: "no_call", reply: textOf(m) } : null;
    }
    if (mine) break;
    waiting = [];
    unclaimed = [];
  }
  if (!mine) return null;
  const { toolCallId } = mine as ContentBlock;
  const block = rows.flatMap((m) => m.contentBlocks).find((b) => b.type === ContentBlockType.TOOL_RESULT && b.toolCallId === toolCallId);
  return block && toolCallId ? { kind: "result", toolCallId, block } : null;
}
