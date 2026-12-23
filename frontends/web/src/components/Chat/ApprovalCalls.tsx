// Copyright (c) 2026 Reliant Labs

/**
 * What a "Approve tool execution?" approval would run.
 *
 * An agent in manual mode stops before each batch of tool calls at an approval
 * step whose title says only that (builtin agent.yaml `approval`): the calls
 * are in the message its thread ends with, and a sub-agent's thread is not on
 * screen. So the card reads that message and shows every waiting call with
 * its whole input. An approval that describes itself (a tool's own card, a
 * workflow's own question with no calls waiting) shows nothing here.
 */

import { useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApprovalService, ApprovalType, type Approval } from "../../gen/reliant/v1/approval_pb";
import { ContentBlockType, DisplayStyle, MessageRole } from "../../gen/reliant/v1/chat_pb";
import type { Message } from "../../types/chat";
import * as chatActions from "../../hooks/chat-actions";
import { fetchContentBlockBodies } from "../../hooks/content-block-bodies";
import { toolBaseName } from "../../lib/toolAction";
import { reliantClient } from "../../lib/reliantClient";

/** Enough of a thread's end to hold the message the run stopped at, with a call's spoken turns saved after it. */
const RECENT = 50;

export interface WaitingCall {
  id: string;
  name: string;
  /** The call's arguments as JSON, whole. */
  input: string;
  /** The block to read the input from, when the transcript left it out. */
  elidedBlockId?: string;
}

/**
 * The calls a thread stopped at: those of the agent's last message, when none
 * has a result yet. A voice call's spoken turns are not the agent's messages.
 */
export function waitingCalls(messages: readonly Pick<Message, "role" | "seq" | "contentBlocks" | "displayStyle">[]): WaitingCall[] {
  const ordered = [...messages].sort((a, b) => Number((a.seq ?? 0n) - (b.seq ?? 0n)));
  const answered = new Set(
    ordered.flatMap((m) => (m.contentBlocks ?? []).flatMap((b) => (b.type === ContentBlockType.TOOL_RESULT && b.toolCallId ? [b.toolCallId] : []))),
  );
  const last = [...ordered].reverse().find((m) => m.role === MessageRole.ASSISTANT && m.displayStyle !== DisplayStyle.TRANSCRIPT);
  const calls = (last?.contentBlocks ?? []).flatMap((b) =>
    b.type === ContentBlockType.TOOL_CALL && b.toolCallId
      ? [{ id: b.toolCallId, name: b.toolName ?? "", input: b.input ?? "", ...(b.bodyElided ? { elidedBlockId: b.id } : {}) }]
      : [],
  );
  return calls.some((c) => answered.has(c.id)) ? [] : calls;
}

async function readWaitingCalls(chatId: string, threadId: string): Promise<WaitingCall[]> {
  const { messages } = await chatActions.listMessages(chatId, { threadId, recent: RECENT });
  const calls = waitingCalls(messages);
  const elided = calls.flatMap((c) => (c.elidedBlockId ? [c.elidedBlockId] : []));
  if (elided.length === 0) return calls;
  const { bodies } = await fetchContentBlockBodies(chatId, elided, { full: true });
  return calls.map((c) => {
    if (!c.elidedBlockId) return c;
    const input = bodies[c.elidedBlockId]?.input;
    if (input === undefined) throw new Error("a waiting call's input could not be read");
    return { ...c, input };
  });
}

/** A call's input as text: a command as typed, then every other argument by name. */
export function callText(input: string): string {
  let args: unknown;
  try {
    args = JSON.parse(input || "{}");
  } catch {
    return input;
  }
  if (!args || typeof args !== "object" || Array.isArray(args)) return input;
  const { command, ...rest } = args as Record<string, unknown>;
  const lines = Object.entries(rest).map(([key, value]) => `${key}: ${typeof value === "string" ? value : JSON.stringify(value)}`);
  if (typeof command === "string") lines.unshift(command);
  else if (command !== undefined) lines.unshift(`command: ${JSON.stringify(command)}`);
  return lines.join("\n");
}

/** Whether the approval leaves what it is about to the calls waiting on it. */
function leavesItToTheCalls(a: Approval): boolean {
  return a.approvalType === ApprovalType.WORKFLOW_STEP && !a.bodyMarkdown && !a.callArguments;
}

/** An Inbox row carries no thread, so its approval is read from the chat's list. */
async function readThreadOf(chatId: string, approvalId: string): Promise<string | undefined> {
  const { approvals } = await reliantClient.service(ApprovalService).listApprovalsByChat({ chatId });
  return approvals.find((a) => a.id === approvalId)?.threadId;
}

export function ApprovalCalls({ chatId, approval }: { chatId: string; approval: Approval }) {
  return leavesItToTheCalls(approval) ? <WaitingCalls chatId={chatId} approvalId={approval.id} threadId={approval.threadId} /> : null;
}

/**
 * The calls of one approval. Without a thread it is looked up; one that cannot
 * be found is said, since the title alone does not tell what would run.
 */
export function WaitingCalls({ chatId, approvalId, threadId }: { chatId: string; approvalId: string; threadId?: string }) {
  // Keyed by the approval: the message it stopped at was saved before it, and does not change while it waits.
  const calls = useQuery({
    queryKey: ["approval-calls", chatId, approvalId, threadId],
    queryFn: async () => {
      const thread = threadId || (await readThreadOf(chatId, approvalId));
      return thread ? readWaitingCalls(chatId, thread) : null;
    },
    staleTime: Infinity,
    retry: 2,
  });
  if (calls.isPending) return <p className="text-ui text-muted-foreground">Loading what this would run…</p>;
  if (!calls.data) {
    return (
      <p className="text-ui text-warning-ink" data-testid="approval-calls-unknown">
        You can&apos;t see what this would run: Reliant could not load it. Open the agent&apos;s thread to check before you approve.
      </p>
    );
  }
  if (calls.data.length === 0) return null;
  return (
    <ul className="space-y-2" data-testid="approval-calls">
      {calls.data.map((call) => (
        <li key={call.id} className="min-w-0">
          <p className="text-meta text-muted-foreground">{toolBaseName(call.name)}</p>
          <CallInput text={callText(call.input) || "(no arguments)"} />
        </li>
      ))}
    </ul>
  );
}

/** The input in a box that scrolls, and says so: a phone draws no scrollbar, and a cut-off command reads as a whole one. */
function CallInput({ text }: { text: string }) {
  const box = useRef<HTMLPreElement>(null);
  const [cut, setCut] = useState(false);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const measure = () => setCut(el.scrollHeight > el.clientHeight + 1);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [text]);
  return (
    <>
      <pre
        ref={box}
        tabIndex={cut ? 0 : undefined}
        className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border/60 bg-background px-3 py-2 font-mono text-code text-foreground [overflow-wrap:anywhere] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {text}
      </pre>
      {cut && <p className="mt-1 text-meta text-warning-ink">There is more than fits here. Scroll to read all of it.</p>}
    </>
  );
}
