import { useEffect, useMemo, memo } from "react";
import { ListTree, Loader2 } from "lucide-react";
import { QuietRow } from "./QuietRow";
import { ToolExecution, durableStatusToDisplayStatus, workflowLifecycleToDisplayStatus, type ToolResultData } from "./ToolExecution";
import { useSurface } from "../../lib/surfaceContext";
import { useToolGroupExpansion } from "./useToolGroupExpansion";
import { formatToolParams, type ToolInput, isSpawnTool } from "../../lib/toolFormatters";
import { toolActionVerb } from "../../lib/toolAction";
import type { ToolCallStatus } from "../../gen/reliant/v1/chat_pb";
import { useWorkflowExecutions } from "../../hooks/useWorkflowExecutions";
import { findWorkflowById } from "../../lib/workflowTree";
import { elidedBlockIdsOf, prefetchContentBlockBodies } from "../../hooks/content-block-bodies";

/**
 * The lead preview shares a single line with the trailing "and N other tools",
 * so it gets a hard cap rather than relying on CSS truncation — otherwise a
 * long command would push the count out of view.
 */
const LEAD_PREVIEW_MAX = 48;

function truncate(text: string, max: number): string {
  const oneLine = text.replace(/\s+/g, " ").trim();
  return oneLine.length > max ? `${oneLine.slice(0, max - 1)}…` : oneLine;
}
import { ApprovalStatus, type Approval } from "../../gen/reliant/v1/approval_pb";

// Mirrors the subset of lib/messageProcessor's ToolCallData this group reads.
// `input` is OPTIONAL there (undefined while the call is still streaming), and
// this file already branches on `lead.call.input === undefined` below — the
// type just disagreed with the code.
type ToolCallData = {
  id: string;
  name: string;
  input?: Record<string, unknown> | string;
  finished?: boolean;
  durableStatus?: ToolCallStatus;
  /** For a spawn call, the workflow it started (tool_calls.child_workflow_id). */
  childWorkflowId?: string;
  content_block_id?: string;
  /** `input` is a skeleton of an elided input (see messageProcessor's ToolCallData). */
  inputElided?: boolean;
  inputSize?: number;
};

interface ToolExecutionGroupProps {
  executions: Array<{
    call: ToolCallData;
    result?: ToolResultData;
    approval?: Approval;
    status?: "pending" | "preparing" | "requested" | "writing_input" | "executing" | "cancelling" | "cancelled" | "completed" | "backgrounded" | "denied" | "failed";
    onCancel?: (id: string) => void;
    onConvertToBackground?: (id: string) => void;
  }>;
  messageId?: string;
  chatId?: string;
  showRichContent?: boolean;
  onSelectThread?: (threadId: string | null) => void;
}

function ToolExecutionGroupComponent({
  executions,
  messageId,
  chatId,
  showRichContent = false,
  onSelectThread,
}: ToolExecutionGroupProps) {
  const hasPendingApprovals = useMemo(() => {
    return executions.some(execution => execution.approval?.status === ApprovalStatus.PENDING);
  }, [executions]);

  const surface = useSurface();

  // Async spawn returns its tool result the moment the child agent is
  // dispatched, so a spawn call's own status/result reads "completed" while
  // the agent it started keeps running for minutes. For a dispatched spawn
  // entry, the child workflow is the authority on whether it's still running.
  const { allWorkflows } = useWorkflowExecutions(chatId || null);

  const summary = useMemo(() => {
    let completed = 0;
    let errors = 0;
    let running = 0;
    let cancelled = 0;

    executions.forEach(({ call, result, status }) => {
      const isSpawn = isSpawnTool(call.name);
      const effectiveStatus =
        isSpawn && call.childWorkflowId
          ? (() => {
              const workflow = findWorkflowById(allWorkflows, call.childWorkflowId);
              return workflowLifecycleToDisplayStatus(
                workflow?.state,
                workflow?.stopReason,
                workflow?.outcome,
              ) ?? "executing";
            })()
          : status || durableStatusToDisplayStatus(call.durableStatus);

      if (effectiveStatus === "failed" || (!isSpawn && result?.is_error)) {
        errors += 1;
      } else if (effectiveStatus === "completed" || (!isSpawn && result)) {
        completed += 1;
      } else if (effectiveStatus === "cancelled") {
        cancelled += 1;
      } else {
        // Pending/preparing/executing states, with no durable status either.
        running += 1;
      }
    });

    const names = executions.map(({ call }) => call.name);
    return {
      total: executions.length,
      completed,
      errors,
      running,
      cancelled,
      names,
    };
  }, [executions, allWorkflows]);

  // Lead with a concrete call so the collapsed row says what happened rather
  // than how many times it happened, and preview its argument the same way an
  // expanded row would — `bash(Run the tests)` beats a bare `bash`. A spawn in
  // the group always takes the lead: delegating to a sub-agent is the most
  // notable thing in any group that contains one.
  const headerLabel = useMemo(() => {
    const lead =
      executions.find(({ call }) => isSpawnTool(call.name)) ??
      executions[0];
    if (!lead) return "tool";

    const rawName = lead.call.name;
    const name = rawName.startsWith("mcp__") ? rawName.split("__").pop() || rawName : rawName;

    // Same formatter the individual rows use, so the preview text matches what
    // you see after expanding (for bash this is the model's description). A
    // call whose input has not streamed in yet has nothing to preview, so the
    // row shows the bare name until it arrives.
    const formatted =
      lead.call.input === undefined
        ? undefined
        : formatToolParams(rawName, lead.call.input as ToolInput, { inputSize: lead.call.inputSize });
    const preview = formatted?.summary?.trim();
    // Say what the lead call did ("Edited src/cart/totals.ts"), as its row
    // does; a tool with no plain-words verb keeps its name(preview) form. A
    // shell call's description is already an action ("Run cart tests").
    const leadDone = lead.result !== undefined || lead.status === "completed" || lead.status === "failed";
    const verb = toolActionVerb(rawName, leadDone ? "done" : "live", lead.call.input);
    const isDescribedShell =
      verb !== null && typeof formatted?.structured?.description === "string" && !!preview;
    const head = isDescribedShell
      ? truncate(preview, LEAD_PREVIEW_MAX)
      : verb
        ? preview
          ? `${verb} ${truncate(preview, LEAD_PREVIEW_MAX)}`
          : verb
        : preview
          ? `${name}(${truncate(preview, LEAD_PREVIEW_MAX)})`
          : name;

    const rest = executions.length - 1;
    if (rest <= 0) return head;
    return `${head} and ${rest} other ${rest === 1 ? "tool" : "tools"}`;
  }, [executions]);

  // Open while its calls run (what the agent is doing now), closed once they
  // settle, including failures. The user's toggle wins either way.
  const { expanded, toggle } = useToolGroupExpansion({
    live: summary.running > 0,
    pendingApproval: hasPendingApprovals,
    collapseAll: surface !== "desktop",
  });

  // An open group reads the bodies its rows were sent without in one batch
  // (see TurnWorkFold).
  const elidedKey = useMemo(() => elidedBlockIdsOf(executions).join(","), [executions]);
  useEffect(() => {
    if (!expanded || !chatId || elidedKey === "") return;
    prefetchContentBlockBodies(chatId, elidedKey.split(","));
  }, [expanded, chatId, elidedKey]);

  // One quiet row for the group, like a tool's own row: what the lead call
  // did, how many more, and the group's state in its icon.
  return (
    <QuietRow
      as="button"
      icon={
        summary.running > 0 ? (
          <Loader2 className="size-3.5 animate-spin text-primary-ink" />
        ) : (
          <ListTree className="size-4" />
        )
      }
      expanded={expanded}
      onToggle={toggle}
      ariaLabel={[
        headerLabel,
        summary.running > 0 && `${summary.running} running`,
        summary.errors > 0 && `${summary.errors} failed`,
        summary.cancelled > 0 && `${summary.cancelled} cancelled`,
      ].filter(Boolean).join(", ")}
      trailing={
        <span className="flex items-center gap-1.5 text-meta tabular-nums text-muted-foreground">
          {summary.running > 0 && <span>{summary.running} running</span>}
          {summary.errors > 0 && <span>{summary.errors} failed</span>}
          {summary.cancelled > 0 && <span>{summary.cancelled} cancelled</span>}
          {summary.completed > 0 && <span className="sr-only">{summary.completed} done</span>}
        </span>
      }
      detail={
        <div className="flex flex-col gap-0.5">
          {executions.map((execution) => (
            <ToolExecution
              key={`${messageId || "msg"}-group-exec-${execution.call.id}`}
              toolCall={execution.call}
              toolResult={execution.result}
              status={execution.status}
              onCancel={execution.onCancel}
              onConvertToBackground={execution.onConvertToBackground}
              approval={execution.approval}
              chatId={chatId}
              showRichContent={showRichContent}
              onSelectThread={onSelectThread}
            />
          ))}
        </div>
      }
    >
      <span className="truncate">{headerLabel}</span>
    </QuietRow>
  );
}

export const ToolExecutionGroup = memo(ToolExecutionGroupComponent);
