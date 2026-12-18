// Copyright (c) 2026 Reliant Labs

/**
 * The small pieces every Admin actions view shares: an action's policy as a
 * row of quiet tags (status colour only where it warns), a run's status as a
 * dot and a word, and the href set the views link with.
 */

import { cn } from "@/lib/utils";
import type { AdminActionView, AdminRunStatus } from "@/services/controlPlane/adminActions/adminActionsApi";

import { confirmPolicy } from "./adminActionForm";
import { RUN_STATUS_LABELS, RUN_STATUS_TONES, type StatusTone } from "./adminActionsModel";

/** Every link an Admin actions view makes. The pages build them from the console; the tests from strings. */
export interface AdminActionHrefs {
  /** The Admin actions list, the Actions tab. */
  list: () => string;
  /** The Runs tab. */
  runs: () => string;
  /** One action's page. */
  action: (procedure: string) => string;
}

function Tag({ children, tone = "neutral", testId }: { children: React.ReactNode; tone?: "neutral" | "danger" | "warning"; testId?: string }) {
  return (
    <span
      data-testid={testId}
      className={cn(
        "inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-meta",
        tone === "danger" && "border-danger-border text-danger-ink",
        tone === "warning" && "border-warning-border text-warning-ink",
        tone === "neutral" && "border-border text-ink-muted"
      )}
    >
      {children}
    </span>
  );
}

/** What running the action will ask for and do, as tags: the facts a person decides on before opening it. */
export function ActionPolicyTags({ action }: { action: AdminActionView }) {
  const policy = confirmPolicy(action);
  return (
    <span className="flex flex-wrap items-center gap-1.5" data-testid="admin-action-tags">
      {action.dangerous && (
        <Tag tone="danger" testId="admin-action-tag-dangerous">
          Dangerous
        </Tag>
      )}
      {!action.mutating && <Tag testId="admin-action-tag-read-only">Read-only</Tag>}
      {action.requiresApproval && (
        <Tag tone="warning" testId="admin-action-tag-approval">
          Needs {action.approvalsRequired > 1 ? `${action.approvalsRequired} approvals` : "approval"}
        </Tag>
      )}
      {policy.typed && <Tag testId="admin-action-tag-typed">Typed confirmation</Tag>}
      {action.supportsDryRun && <Tag testId="admin-action-tag-dry-run">Dry run</Tag>}
    </span>
  );
}

const DOT: Record<StatusTone, string> = {
  success: "bg-success",
  warning: "bg-warning",
  error: "bg-danger",
  info: "bg-info",
  neutral: "bg-ink-muted",
};

/** A run's status: an 8px dot and its word. */
export function RunStatus({ status }: { status: AdminRunStatus }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-ui text-ink" data-testid={`admin-run-status-${status}`}>
      <span aria-hidden="true" className={cn("h-2 w-2 shrink-0 rounded-full", DOT[RUN_STATUS_TONES[status]])} />
      {RUN_STATUS_LABELS[status]}
    </span>
  );
}
