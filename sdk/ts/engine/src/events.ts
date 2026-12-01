// A run's events (dev-docs/design/reliant-engine.md §3.4): one append-only log
// per run, each event with a dense, monotonic `seq`. The same event arrives on
// the stream (runs.events) and in a webhook (verifyWebhook), in the same shape.

import type { RunEvent as RunEventPb } from "./gen/reliant/engine/v1/run_pb.js";
import { int64ToNumber, toDate, type JsonObject } from "./convert.js";

/**
 * The closed, versioned event set (v1). It grows within v1: a reader ignores a
 * type it does not know.
 */
export type RunEventType =
  | "run.started"
  | "run.paused"
  | "run.resumed"
  | "run.completed"
  | "run.failed"
  | "run.canceled"
  | "node.started"
  | "node.completed"
  | "node.failed"
  | "approval.requested"
  | "approval.decided"
  | "question.asked"
  | "question.answered"
  | "message.delta"
  | "message.completed"
  | "tool.called"
  | "budget.exceeded";

/** The types that end a run: the stream closes after one. */
export const TERMINAL_EVENT_TYPES: readonly RunEventType[] = ["run.completed", "run.failed", "run.canceled"];

/** One event of a run's log. */
export interface RunEvent {
  /** The run the event belongs to. */
  runId: string;
  /** Its position in the run's log: 1, 2, 3, ... with no gaps. Resume after it. */
  seq: number;
  /** One of {@link RunEventType}, or a type newer than this SDK. */
  type: RunEventType | (string & {});
  /** The version of the payload's shape for this type. */
  version: number;
  /** The (sub)workflow that wrote it: the run itself, or a workflow it started. */
  workflowId: string;
  /** The event's body: ids and statuses, never message content or credentials. */
  payload: JsonObject;
  /** When it happened. */
  occurredAt: Date | undefined;
}

interface RunPayload extends JsonObject {
  workflow_name: string;
  status: string;
}
interface NodePayload extends JsonObject {
  node_id: string;
  node_type: string;
  status: string;
}
interface ApprovalPayload extends JsonObject {
  approval_id: string;
  approval_type: string;
  title: string;
  status: string;
  thread_id: string;
}
interface QuestionPayload extends JsonObject {
  question_id: string;
  status: string;
  thread_id: string;
  node_id: string;
}

/**
 * The payload fields each type carries at version 1
 * (dev-docs/design/run-event-log.md). Fields may be added within a version;
 * read them, never assume the object holds only these.
 */
export interface RunEventPayloads {
  "run.started": RunPayload;
  "run.paused": RunPayload;
  "run.resumed": RunPayload;
  "run.completed": RunPayload & { outcome?: string };
  "run.failed": RunPayload & { outcome?: string };
  "run.canceled": RunPayload;
  "node.started": NodePayload;
  "node.completed": NodePayload & { duration_ms?: number; skipped?: boolean };
  "node.failed": NodePayload & { error_message?: string };
  "approval.requested": ApprovalPayload;
  "approval.decided": ApprovalPayload;
  "question.asked": QuestionPayload;
  "question.answered": QuestionPayload & { withdrawn_reason?: string };
  "message.delta": JsonObject;
  "message.completed": JsonObject & { message_id: string; role: string; node_id: string };
  "tool.called": JsonObject & { tool_call_id: string; tool_name: string; node_id: string };
  "budget.exceeded": JsonObject & { reason: string; error_id: string };
}

/**
 * Narrows `event` to `type`, with that type's payload fields typed:
 *
 *     if (isRunEvent(ev, "approval.requested")) ev.payload.approval_id;
 */
export function isRunEvent<K extends RunEventType>(
  event: RunEvent,
  type: K,
): event is RunEvent & { type: K; payload: RunEventPayloads[K] } {
  return event.type === type;
}

/** Whether `event` ends its run. */
export function isTerminal(event: RunEvent): boolean {
  return (TERMINAL_EVENT_TYPES as readonly string[]).includes(event.type);
}

export function runEventFromProto(e: RunEventPb): RunEvent {
  return {
    runId: e.runId,
    seq: int64ToNumber(e.seq),
    type: e.type,
    version: e.version,
    workflowId: e.workflowId,
    // protobuf-es hands a google.protobuf.Struct field over as JSON already.
    payload: e.payload ?? {},
    occurredAt: toDate(e.occurTime),
  };
}
