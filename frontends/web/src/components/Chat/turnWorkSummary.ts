/**
 * Action-first labels for a simplified-thread fold, with elapsed time and
 * the count suffix kept separate from the headline.
 *
 * Pure. Spawn status needs the child workflow tree (a hook), so the component
 * resolves it and hands it in as `spawnStatus`; everything else reads the
 * executions themselves, with the same status semantics as
 * ToolExecutionGroup's summary.
 */

export { formatTurnWorkElapsed, formatTurnWorkHeadline, formatTurnWorkCounts } from "@reliantlabs/app-core/turn-work";
import { summarizeSteps, toolStepState } from "@reliantlabs/app-core/turn-work";
import type { TurnWorkCounts } from "@reliantlabs/app-core/turn-work";
import { WEB_TRANSCRIPT_POLICY } from "@reliantlabs/app-core/transcript-policy";
export type { TurnWorkCountKey, TurnWorkCounts } from "@reliantlabs/app-core/turn-work";
import { ToolCallStatus } from "../../gen/reliant/v1/chat_pb";
import { isSpawnTool } from "../../lib/toolFormatters";
import { activityStepLabel } from "@reliantlabs/app-core/activity-step-label";

/** What a fold reads of one tool call (a structural subset of ToolCallData). */
export interface TurnWorkCall {
  id: string;
  name: string;
  input?: Record<string, unknown> | string;
  durableStatus?: ToolCallStatus;
  /** When the call finished, from the tool_calls row; ends the turn's elapsed time. */
  durableCompletedAt?: string;
  childWorkflowId?: string;
  /** Set when `input` is a skeleton (a stub read): the stored input's byte length. */
  inputSize?: number;
}

export interface TurnWorkExecution {
  call: TurnWorkCall;
  result?: { is_error?: boolean };
  approval?: unknown;
  /** Live status from the tool-call state store (same vocabulary as ToolExecution). */
  status?: string;
}

export interface TurnWorkSummary {
  total: number;
  running: number;
  failed: number;
  /** Spawned agents whose child workflow is still going. */
  spawnsRunning: number;
  counts: TurnWorkCounts;
  /**
   * The step the live line names: the latest running call ("Reading
   * ChatInput.tsx"), or, when none is running, the latest call ("Read
   * ChatInput.tsx").
   */
  current?: string;
}

export interface SummarizeTurnWorkOptions {
  /**
   * A dispatched spawn's effective status, from its child workflow. Return
   * undefined for "unknown yet" (treated as running, as ToolExecutionGroup does).
   */
  spawnStatus?: (call: TurnWorkCall) => string | undefined;
  /** Max characters of a call's argument preview in `current`. Default 48. */
  maxLabelLength?: number;
}

const DEFAULT_LABEL_MAX = 48;

function durableToStatus(status: ToolCallStatus | undefined): string | undefined {
  switch (status) {
    case ToolCallStatus.PENDING:
      return "pending";
    case ToolCallStatus.EXECUTING:
      return "executing";
    case ToolCallStatus.COMPLETED:
      return "completed";
    case ToolCallStatus.FAILED:
      return "failed";
    case ToolCallStatus.CANCELLED:
      return "cancelled";
    case ToolCallStatus.BACKGROUNDED:
      return "backgrounded";
    default:
      return undefined;
  }
}

function stepLabel(call: TurnWorkCall, max: number, phase: "live" | "done"): string {
  return activityStepLabel(call.name, call.input, phase, max, call.inputSize);
}

export function summarizeTurnWork(
  executions: ReadonlyArray<TurnWorkExecution>,
  opts: SummarizeTurnWorkOptions = {},
): TurnWorkSummary {
  const max = opts.maxLabelLength ?? DEFAULT_LABEL_MAX;
  const steps = executions.map(({ call, result, status }) => {
    const dispatched = isSpawnTool(call.name) && !!call.childWorkflowId;
    const effective = dispatched
      ? (opts.spawnStatus?.(call) ?? "executing")
      : (status ?? durableToStatus(call.durableStatus));
    return { name: call.name, state: toolStepState({ name: call.name, status: effective, result, dispatched }) };
  });
  const { current, ...summary } = summarizeSteps(steps, { policy: WEB_TRANSCRIPT_POLICY });
  return {
    ...summary,
    // The latest running call, or between calls the latest finished one.
    current: current ? stepLabel(executions[current.index].call, max, current.phase) : undefined,
  };
}
