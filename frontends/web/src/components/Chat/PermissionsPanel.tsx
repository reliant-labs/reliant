import { useCallback, useMemo, useState } from 'react';
import { Shield } from 'lucide-react';
import { ApprovalActions } from './ApprovalActions';
import { ApprovalBatchConfirm } from './ApprovalBatchConfirm';
import { ApprovalCalls } from './ApprovalCalls';
import { ApprovalCardView } from './ApprovalCardView';
import { ApprovalOptionActions } from './ApprovalOptionActions';
import { ConnectionProposalCard } from './ConnectionProposalCard';
import { SecretRequestCard } from './SecretRequestCard';
import { StatusNoticeCard } from './StatusNoticeCard';
import { asConnectionProposal, proposalDenial } from '../../lib/connectionProposal';
import { useActiveChatId } from '../../store/chatStoreHooks';
import {
  usePendingApprovals,
  useApproveToolRequest,
  useDenyToolRequest,
  useBatchApproveInChat,
  useBatchDenyInChat,
  type Approval,
} from '../../hooks/approval-queries';
import {
  groupApprovalChoices,
  hasOptions,
  parseApprovalCard,
  planApprovalBatch,
  type ApprovalBatchPlan,
  type ApprovalChoice,
} from '../../lib/approvalCard';
import { cn } from '../../lib/utils';
import { useSurface } from '../../lib/surfaceContext';

interface PermissionsPanelProps {
  chatId?: string; // Allow passing chatId for command center mode
}

/**
 * The open chat's pending approvals, above the composer. Every approval is
 * listed with its own Approve / Deny. A run that asks for several at once
 * (one turn's activation changes, say) can be decided with "Approve all N":
 * when the batch includes an activation card, which grants an automation
 * standing power, Approve all first opens a confirmation that shows every
 * card's grant summary (ApprovalBatchConfirm). An activation approval in the
 * old plain-text form has no such summary, so it stays out of the batch and
 * says why (planApprovalBatch).
 *
 * An integration tool's approval carries options in place of Approve / Deny
 * (Google's "Allow once" / "Always allow" / "Don't allow", Reliant's own
 * confirmation): its card offers them (ApprovalOptionActions) and answers
 * with the chosen value. Approve all takes such approvals only when they share
 * one allow choice, and answers them with it.
 */
export function PermissionsPanel({ chatId: propsChatId }: PermissionsPanelProps = {}) {
  const activeChatId = useActiveChatId();
  const chatId = propsChatId || activeChatId;
  const surface = useSurface();

  const pendingApprovalsQuery = usePendingApprovals(chatId ?? undefined);
  // The `?? []` fallback would otherwise mint a new array on every render while
  // the query is still loading, re-creating both approve/deny callbacks.
  const pendingApprovals = useMemo(
    () => pendingApprovalsQuery.data?.approvals ?? [],
    [pendingApprovalsQuery.data],
  );
  const plan = useMemo(() => planApprovalBatch(pendingApprovals), [pendingApprovals]);
  const apartReason = useMemo(
    () => new Map(plan.apart.map(({ approval, reason }) => [approval.id, reason])),
    [plan],
  );
  const [confirming, setConfirming] = useState<ApprovalBatchPlan<Approval> | null>(null);
  const approveOne = useApproveToolRequest(chatId ?? undefined);
  const denyOne = useDenyToolRequest(chatId ?? undefined);
  const batchApproveMutation = useBatchApproveInChat(chatId ?? undefined);
  const batchDenyMutation = useBatchDenyInChat(chatId ?? undefined);

  // Detect platform for keyboard shortcut hint
  const isMac = typeof window !== 'undefined' &&
    (window.navigator.platform.toUpperCase().includes('MAC') ||
     window.navigator.userAgent.toUpperCase().includes('MAC'));
  const shortcutKey = isMac ? '⌘' : 'Ctrl';

  // The approvals with options are answered with the batch's common allow
  // value; the rest exactly as before, with no value.
  const approveTogether = useCallback((shown: ApprovalBatchPlan<Approval>) => {
    if (!chatId || shown.together.length === 0) return;
    const withOptions = shown.together.filter(hasOptions);
    const plain = shown.together.filter((a) => !hasOptions(a));
    if (plain.length > 0) {
      batchApproveMutation.mutate({ requestIds: plain.map((a) => a.id) });
    }
    if (withOptions.length > 0) {
      batchApproveMutation.mutate({ requestIds: withOptions.map((a) => a.id), actionTaken: shown.allowValue });
    }
  }, [chatId, batchApproveMutation]);

  // A batch that grants standing power is approved from its confirmation,
  // which shows each card's grant summary; a routine one at once.
  const handleApproveAll = useCallback(() => {
    if (plan.grants.length > 0) setConfirming(plan);
    else approveTogether(plan);
  }, [plan, approveTogether]);

  const handleDenyAll = useCallback(() => {
    if (chatId && plan.together.length > 0) {
      batchDenyMutation.mutate({ requestIds: plan.together.map((a) => a.id) });
    }
  }, [chatId, plan, batchDenyMutation]);

  // Only show permissions panel if there are pending approvals
  // The backend determines whether approvals are created based on workflow params
  if (!chatId || pendingApprovals.length === 0) {
    return null;
  }

  // The ⌘↵ shortcut does what Approve all does (through the same
  // confirmation): show it on the batch button when there is one, else on
  // the only approval it would approve.
  const batch = plan.together.length > 1;
  const count = plan.together.length;

  return (
    <div className="flex w-full flex-col items-end" data-testid="permissions-panel">
      <ul
        className={cn(
          "mb-2 w-full divide-y divide-border-subtle overflow-auto rounded-xl border border-border bg-background",
          // A status notice is read whole before its button: an ordinary one
          // fits without scrolling, a phone's included.
          pendingApprovals.some((a) => a.statusNotice) ? "max-h-[70dvh]" : "max-h-96",
        )}
        aria-label="Pending approvals"
      >
        {pendingApprovals.map((approval) => {
          // An agent's connection proposal is approved by making the
          // connection from its card (ConnectionProposalCard).
          // A secret request is decided at control-plane by the person
          // (SecretRequestCard), never by Approve all.
          if (approval.secretRequest) {
            return (
              <li key={approval.id} className="p-4" data-testid={`approval-${approval.id}`}>
                <SecretRequestCard card={approval.secretRequest} approvalId={approval.id} />
              </li>
            );
          }
          // A status notice is approved on its own card, with the grant the
          // click asks for (StatusNoticeCard).
          if (approval.statusNotice) {
            return (
              <li key={approval.id} className="p-4" data-testid={`approval-${approval.id}`}>
                <StatusNoticeCard chatId={chatId} approvalId={approval.id} title={approval.title} card={approval.statusNotice} />
              </li>
            );
          }
          const proposal = asConnectionProposal(approval);
          if (proposal) {
            return (
              <li key={approval.id} className="p-4" data-testid={`approval-${approval.id}`}>
                <ConnectionProposalCard
                  approval={proposal}
                  onConnected={(connectionId) => approveOne.mutate({ requestId: approval.id, connectionId })}
                  onDecline={() => denyOne.mutate(proposalDenial(approval.id))}
                />
              </li>
            );
          }
          return (
            <ApprovalItem
              key={approval.id}
              chatId={chatId}
              approval={approval}
              apartReason={apartReason.get(approval.id)}
              shortcutKey={!batch && plan.together[0]?.id === approval.id ? shortcutKey : undefined}
              onApprove={(option) =>
                approveOne.mutate(option ? { requestId: approval.id, actionTaken: option.value } : { requestId: approval.id })
              }
              onDeny={(option) =>
                denyOne.mutate(option ? { requestId: approval.id, actionTaken: option.value } : { requestId: approval.id })
              }
            />
          );
        })}
      </ul>
      {batch && (
        <div
          className={cn(
            "mb-3 flex items-center gap-3 rounded-xl border border-border bg-background px-4 py-3",
            surface === "desktop" ? "inline-flex" : "w-full flex-wrap"
          )}
          data-testid="permissions-popup"
        >
          <div className="flex items-center gap-2">
            <Shield className="size-4 text-muted-foreground" aria-hidden="true" />
            <span className="text-ui font-medium text-foreground">
              {count} requests
              {plan.apart.length > 0 && (
                <span className="font-normal text-muted-foreground">
                  {` · ${plan.apart.length} decided on ${plan.apart.length === 1 ? "its" : "their"} own`}
                </span>
              )}
            </span>
          </div>

          <ApprovalActions
            onApprove={handleApproveAll}
            onDeny={handleDenyAll}
            shortcutKey={shortcutKey}
            approveLabel={`Approve all ${count}`}
            denyLabel={`Deny all ${count}`}
          />
        </div>
      )}
      <ApprovalBatchConfirm
        plan={confirming}
        onCancel={() => setConfirming(null)}
        onConfirm={(shown) => {
          setConfirming(null);
          approveTogether(shown);
        }}
      />
    </div>
  );
}

function ApprovalItem({
  chatId,
  approval,
  apartReason,
  shortcutKey,
  onApprove,
  onDeny,
}: {
  chatId: string;
  approval: Approval;
  /** Why this approval is not in Approve all, when it is not. */
  apartReason?: string;
  shortcutKey?: string;
  /** Approve, with the chosen option when the approval has options. */
  onApprove: (option?: ApprovalChoice) => void;
  /** Deny, with the chosen option when the approval has options and one was chosen. */
  onDeny: (option?: ApprovalChoice) => void;
}) {
  const surface = useSurface();
  const card = parseApprovalCard(approval.title);
  const subject = card.lead || "this request";
  const choices = groupApprovalChoices(approval.options);
  return (
    <li className="space-y-3 p-4" data-testid={`approval-${approval.id}`}>
      {card.grantsPower && (
        <p className="text-ui font-medium text-warning-ink">Grants an automation standing power: read it before you approve.</p>
      )}
      {apartReason && <p className="text-ui text-warning-ink">{apartReason}</p>}
      <ApprovalCardView title={approval.title} bodyMarkdown={approval.bodyMarkdown} callArguments={approval.callArguments} />
      <ApprovalCalls chatId={chatId} approval={approval} />
      <div className={cn("flex", surface === "desktop" ? "justify-end" : "w-full")}>
        {choices ? (
          <ApprovalOptionActions
            groups={choices}
            compact={surface === "desktop"}
            onAllow={onApprove}
            onDeny={onDeny}
            shortcutKey={shortcutKey}
            subject={subject}
          />
        ) : (
          <ApprovalActions
            compact={surface === "desktop"}
            onApprove={() => onApprove()}
            onDeny={() => onDeny()}
            shortcutKey={shortcutKey}
            approveName={`Approve: ${subject}`}
            denyName={`Deny: ${subject}`}
          />
        )}
      </div>
    </li>
  );
}
