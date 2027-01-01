/**
 * Which tool calls the simplified thread keeps on screen: the shared rule
 * (@reliantlabs/app-core/surfaced-tools) under web's policy, which draws every
 * kind.
 */

import { surfacedKind } from "@reliantlabs/app-core/surfaced-tools";
import { WEB_TRANSCRIPT_POLICY } from "@reliantlabs/app-core/transcript-policy";
import type { Approval } from "../../../gen/reliant/v1/approval_pb";
import type { ToolExecution, ToolResultsByCallId } from "../../../lib/messageProcessor";
import type { SurfacedExecutionPredicate } from "./simplifiedTurns";

/** What the decision reads of a call: a structural subset of ToolExecution. */
export interface SurfacedCandidate {
  call: Pick<ToolExecution["call"], "name" | "input">;
  result?: { content: string; is_error?: boolean };
  approval?: Pick<Approval, "status">;
}

export function isSurfacedExecution(candidate: SurfacedCandidate): boolean {
  return surfacedKind(candidate, WEB_TRANSCRIPT_POLICY.surfaced) !== null;
}

/**
 * isSurfacedExecution over calls read without results or approvals (the
 * timeline's segment reader): joins the chat's result index and approvals in
 * the same way ChatMessage does — the embedded approval first, then the list
 * by content block id.
 */
export function createSurfacedPredicate(
  results: ToolResultsByCallId,
  approvals: readonly Approval[],
): SurfacedExecutionPredicate {
  const approvalsByBlock = new Map<string, Approval>();
  for (const approval of approvals) {
    if (approval.entityId) approvalsByBlock.set(approval.entityId, approval);
  }
  return (execution) =>
    isSurfacedExecution({
      call: execution.call,
      result: execution.result ?? results[execution.call.id],
      approval:
        execution.approval ??
        (execution.call.content_block_id ? approvalsByBlock.get(execution.call.content_block_id) : undefined),
    });
}
