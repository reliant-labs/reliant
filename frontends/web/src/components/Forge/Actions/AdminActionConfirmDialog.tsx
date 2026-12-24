// Copyright (c) 2026 Reliant Labs

/**
 * The last step before an action runs: what will run where, and the answers
 * the control plane will check (the AccessReasonDialog pattern, for a write).
 *
 * It names the environment in the title and on the button, so confirming is
 * a deliberate act about THAT environment. A typed confirmation (the action
 * asks for it, or it is dangerous, which forces it) is the environment's name
 * typed exactly; a reason is asked for unless the action makes it optional,
 * and is kept on the run (teammates see it in the runs list and the audit
 * log, never in a platform event).
 */

import { useId, useState } from "react";
import { TriangleAlert } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Label from "@/components/forge-ui/label";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsApi";

import { ADMIN_REASON_MAX, canConfirm, confirmPolicy } from "./adminActionForm";

export interface ConfirmAnswers {
  reason: string;
  /** The typed environment name, "" when the action asks for a click. */
  confirmEnv: string;
}

export function AdminActionConfirmDialog({
  open,
  action,
  env,
  dryRun,
  requestJson,
  pending,
  onConfirm,
  onCancel,
  count,
  initialReason = "",
}: {
  open: boolean;
  action: AdminActionView;
  env: string;
  dryRun: boolean;
  /** The exact body that will be sent, shown for review. */
  requestJson: string;
  pending: boolean;
  onConfirm: (answers: ConfirmAnswers) => void;
  onCancel: () => void;
  /** A batch: how many rows it runs on (`requestJson` is then its first request). */
  count?: number;
  /** The reason given for the same batch's dry run, to start from. */
  initialReason?: string;
}) {
  const policy = confirmPolicy(action);
  const [reason, setReason] = useState(initialReason);
  const [typed, setTyped] = useState("");
  const reasonId = useId();
  const typedId = useId();
  const ready = canConfirm(policy, env, typed, reason) && !pending;
  const submit = () => {
    if (ready) onConfirm({ reason: reason.trim(), confirmEnv: policy.typed ? typed.trim() : "" });
  };
  const verb = dryRun ? "Dry run" : action.requiresApproval ? "Request approval for" : "Run";
  const rows = count !== undefined ? ` on ${count.toLocaleString("en-US")} ${count === 1 ? "row" : "rows"}` : "";
  const title = count !== undefined ? `${verb} ${action.label}${rows} in ${env}?` : `${verb} ${action.label} on ${env}?`;
  return (
    <Modal
      open={open}
      onClose={onCancel}
      title={title}
      description={
        action.requiresApproval && !dryRun
          ? `It runs once ${action.approvalsRequired > 1 ? `${action.approvalsRequired} approvers agree` : "an approver agrees"}. Your reason goes with the request.`
          : "The control plane checks your grant and role, records the run with your reason, then calls the app."
      }
      size="md"
      footer={
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="ghost" className="min-h-[44px] min-w-[44px] sm:min-h-0 sm:min-w-0" onClick={onCancel} data-testid="admin-action-confirm-cancel">
            Cancel
          </Button>
          <Button
            variant={action.dangerous && !dryRun ? "danger" : "primary"}
            className="min-h-[44px] min-w-[44px] sm:min-h-0 sm:min-w-0"
            onClick={submit}
            disabled={!ready}
            loading={pending}
            data-testid="admin-action-confirm-run"
          >
            {count !== undefined
              ? dryRun
                ? `Dry run${rows}`
                : action.requiresApproval
                  ? "Request approval"
                  : `Run${rows}`
              : dryRun
                ? `Dry run on ${env}`
                : action.requiresApproval
                  ? "Request approval"
                  : `Run on ${env}`}
          </Button>
        </div>
      }
    >
      <form
        className="space-y-4"
        data-testid="admin-action-confirm-dialog"
        onSubmit={(event) => {
          event.preventDefault();
          submit();
        }}
      >
        {action.dangerous && !dryRun && (
          <p className="flex items-start gap-2 text-ui text-danger-ink" data-testid="admin-action-confirm-dangerous">
            <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <span>This action is marked dangerous: it may not be undoable.</span>
          </p>
        )}
        <details className="text-meta text-ink-muted">
          <summary className="cursor-pointer text-ui text-ink">{count !== undefined && count > 1 ? `The first request, of ${count.toLocaleString("en-US")}` : "The request"}</summary>
          <pre className="mt-2 max-h-48 overflow-auto rounded-md border border-border bg-surface-sunken px-3 py-2 font-mono text-code text-ink" data-testid="admin-action-confirm-request">
            {prettyJson(requestJson)}
          </pre>
        </details>
        <div className="space-y-1.5">
          <Label htmlFor={reasonId}>{policy.reasonRequired ? "Why are you running it?" : "Why are you running it? (optional)"}</Label>
          <Textarea
            id={reasonId}
            autoFocus={!policy.typed}
            value={reason}
            maxLength={ADMIN_REASON_MAX}
            placeholder="Customer asked for a refund in #4412"
            onChange={(event) => setReason(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) submit();
            }}
            data-testid="admin-action-confirm-reason"
          />
          <p className="text-meta text-ink-muted">Teammates see it on the run and in the audit log.</p>
        </div>
        {policy.typed && (
          <div className="space-y-1.5">
            <Label htmlFor={typedId}>
              Type <span className="font-mono text-ink">{env}</span> to confirm
            </Label>
            <Input
              id={typedId}
              autoFocus
              autoComplete="off"
              spellCheck={false}
              value={typed}
              invalid={typed.length > 0 && typed.trim() !== env}
              onChange={(event) => setTyped(event.target.value)}
              data-testid="admin-action-confirm-typed"
            />
          </div>
        )}
      </form>
    </Modal>
  );
}

function prettyJson(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}
