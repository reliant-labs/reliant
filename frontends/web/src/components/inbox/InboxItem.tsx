// Copyright (c) 2025 Reliant Labs

/**
 * One Inbox row (WORKFLOW_UI.md §8.2). The SECTION a row sits in already says
 * what kind of item it is and what to do ("Questions · 3"), so the row does not
 * repeat it: it is the run's (or automation's) name as a link, a short detail
 * (the tool and its arguments, the question, the failure), the project when the
 * Inbox spans projects, how long it has waited, and the inline action.
 *
 * A row is one line by default. Anything taller — an answer form, a failure's
 * full reason — opens on demand, so ten waiting items fit on one screen. An
 * approval is the exception: it opens with its whole card (ApprovalCardView),
 * and Approve sits under it, so what is granted is read before it is approved.
 *
 * The actions reuse the chat's own pieces, through their store-free cores:
 * ApprovalActions for approve/deny, QuestionPrompt + answerQuestion for an
 * answer (TaskPrompt for a to-do the agent gave the user, ask_user task:
 * true, which is marked Done or Not done instead), and the shared resume (useResumeDaemon + formatResumeError) for
 * "Wake <machine>". The row never reads the open chat's store, because the
 * Inbox holds items from every chat at once.
 *
 * On the mobile surface (`/m/inbox`) the same rows render with touch-sized
 * controls (the `pointer: coarse` variants below), and every link to a run
 * opens it as the chat it is (`/m/chats/$chatId`): the desktop Runs area does
 * not exist on a phone. Destinations that are desktop-only (editing an
 * automation, a workflow's setup) say so instead of linking somewhere a phone
 * would be redirected away from.
 *
 * When an action loses the race to another surface — approved in the chat
 * view, or on another device — the server says so with FAILED_PRECONDITION
 * or NOT_FOUND. That is not an error: the row shows "Already handled" for two
 * seconds and then leaves (§8.3).
 */

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { AlertTriangle, Bell, CalendarX, CheckCircle2, ChevronDown, Cpu, FolderX, HardDrive, HelpCircle, KeyRound, ListTodo, Megaphone, MonitorPause, PauseCircle, Settings2, Shield, SquareTerminal, X } from "lucide-react";
import { toast } from "sonner";

import { ApprovalType } from "@/gen/reliant/v1/approval_pb";
import {
  InboxItemKind,
  type InboxAutomationDefinitionBroken,
  type InboxAutomationFailing,
  type InboxItem as InboxItemData,
  type InboxStorage as InboxStorageData,
} from "@/gen/reliant/v1/inbox_pb";
import { approveConnectionProposal, useInboxApprovalActions, usePendingApprovals } from "@/hooks/approval-queries";
import { answerQuestion } from "@/hooks/question-queries";
import { inboxServiceKeys } from "@/hooks/inbox-service-hooks_gen";
import { removeInboxItems } from "@/hooks/inbox-queries";
import { useResumeDaemon } from "@/hooks/useOnboardingQueries";
import { useDeleteTrigger, useSetTriggerEnabled, useTriggerById } from "@/hooks/trigger-queries";
import { TriggerHealthStatus } from "@/gen/reliant/v1/trigger_pb";
import ConfirmationDialog from "../forge-ui/confirmation_dialog";
import { automationHref, automationRedirectPath, workflowPageHref } from "@/lib/workflowsArea";
import { openAutomationDialog } from "../Automations/dialog/openAutomationDialog";
import { useGoToBilling } from "@/hooks/useGoToBilling";
import { isQuotaResumeError, resumeErrorMessage } from "@/lib/daemon-resume";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import { relativeTime as compactAge } from "../Mobile/relativeTime";
import { hasErrorReason } from "@/lib/errorReasons";
import { cn } from "@/lib/utils";
import { useSurface } from "@/lib/surfaceContext";
import { CardInset } from "../forge-ui/card";
import { ApprovalActions } from "../Chat/ApprovalActions";
import { ApprovalBatchConfirm } from "../Chat/ApprovalBatchConfirm";
import { WaitingCalls } from "../Chat/ApprovalCalls";
import { ApprovalCardView } from "../Chat/ApprovalCardView";
import { ConnectionProposalCard } from "../Chat/ConnectionProposalCard";
import { asConnectionProposal, proposalDenial } from "@/lib/connectionProposal";
import { parseApprovalCard, planApprovalBatch, type ApprovalBatchPlan } from "@/lib/approvalCard";
import { isStatusNoticeTitle } from "@/lib/statusNotice";
import { SafeMarkdown } from "../Chat/SafeMarkdown";
import { SecretRequestCard } from "../Chat/SecretRequestCard";
import { QuestionPrompt, type QuestionAnswer } from "../Chat/QuestionPrompt";
import { askUserQuestionItems, isTaskAskUserMetadata } from "../Chat/askUserUtils";
import { TaskPrompt } from "../Chat/TaskPrompt";
import { formatBytes } from "@/lib/formatBytes";
import { machineAlertDetail, machineAlertTitle } from "@/lib/machineAlerts";
import { consumerSummary, heavyRefused, pressuredVolume, reclaimSummary, volumeUsage } from "@/lib/machineDisk";
import { driverDisplayName } from "@/hooks/catalog-models";
import { isUnownedStorage, keepEverythingNote, StorageAction, totalHeldBytes } from "./StorageAction";
import { reclaimDetail, WorktreeReclaimAction } from "./WorktreeReclaimAction";
import { MarkedWorktreeAction, markedDetail, markedTitle } from "./MarkedWorktreeAction";
import { RecoveryAction } from "./RecoveryAction";
import { NoticeBody } from "./NoticeBody";
import { gtmReviewTitle } from "./gtmReview";
import { MlRemediationAction, mlRemediationDetail, mlRemediationSubject } from "./MlRemediationAction";
import { AdminActionApprovalInbox, adminApprovalDetail, adminApprovalSubject } from "./AdminActionApprovalInbox";
import { gtmPath, machineSettingsPath, mobileChatPath, mobileMachinePath, runPath, settingsPath } from "@/lib/paths";

/** How long "Already handled" shows before the row leaves. */
export const ALREADY_HANDLED_MS = 2000;

/** True for the kinds that block a live run (and count in the badge). */
export function isBlockingKind(kind: InboxItemKind): boolean {
  return (
    kind === InboxItemKind.APPROVAL ||
    kind === InboxItemKind.QUESTION ||
    kind === InboxItemKind.WAITING_FOR_MACHINE
  );
}

/** A question item that is a to-do the agent gave the user (ask_user task: true). */
export function isTaskItem(item: InboxItemData): boolean {
  return item.payload.case === "question" && isTaskAskUserMetadata(item.payload.value.metadata);
}

/** The server reports an item someone else already resolved this way. */
function isAlreadyResolvedError(error: unknown): boolean {
  if (!(error instanceof ConnectError)) return false;
  return error.code === Code.FailedPrecondition || error.code === Code.NotFound;
}

function errorText(error: unknown): string {
  if (error instanceof ConnectError) return error.rawMessage || error.message;
  return error instanceof Error ? error.message : String(error);
}

/** The machine's name for copy; a hostname, else a short id. */
export function machineName(daemonName: string, daemonId: string): string {
  return daemonName || (daemonId ? `machine ${daemonId.slice(0, 8)}` : "this machine");
}


/** "Failed 3 times in a row": one Inbox item counts the whole failure streak. */
export function failedTimesInARow(failures: number): string {
  return `Failed ${failures} times in a row.`;
}

/**
 * A server error string ("daemon x is offline") shown on its own reads as a
 * sentence. A leading identifier ("default_repo is now required") is a name,
 * not a word: capitalising it would misspell it.
 */
export function sentenceCase(text: string): string {
  const first = text.split(/\s/, 1)[0] ?? "";
  if (/[_./:@]|[a-z][A-Z]/.test(first)) return text;
  return text.charAt(0).toUpperCase() + text.slice(1);
}

const AGE_UNITS: Record<string, [string, string]> = {
  m: ["minute", "minutes"],
  h: ["hour", "hours"],
  d: ["day", "days"],
  w: ["week", "weeks"],
};

/**
 * How long an item has waited: "1d" for the row and "1 day" for its
 * accessible name and tooltip, from one rounding, so what is shown and what
 * is announced never disagree (41 hours is "1d" and "1 day", not "2 days").
 */
export function waitedFor(iso: string): { short: string; long: string } {
  const short = compactAge(iso);
  const match = /^(\d+)([mhdw])$/.exec(short);
  if (!match) return { short, long: short === "now" ? "just now" : short };
  const count = Number(match[1]);
  const [one, many] = AGE_UNITS[match[2]];
  return { short, long: `${count} ${count === 1 ? one : many}` };
}

interface InboxItemProps {
  item: InboxItemData;
  /** Show the project beside the name: the Inbox is spanning projects. */
  showProject: boolean;
  /** Hide this row; the page owns the mutation and the Undo toast. */
  onDismiss: (item: InboxItemData) => void;
  /**
   * One approval of a batch (InboxApprovalBatch): the batch's row already
   * names the run, so this row is its detail and its own decision.
   */
  nested?: boolean;
  /** Why this approval of a batch is not in its Approve all, when it is not. */
  apartReason?: string;
}

export function InboxItem({ item, showProject, onDismiss, nested, apartReason }: InboxItemProps) {
  // What already happened to the item, once an action lost the race to it:
  // the server's sentence for an approval ("This request expired: …").
  const [handled, setHandled] = useState<string | null>(null);
  // An approval opens with its whole card showing: what it grants is read
  // before Approve is reachable, and Approve sits under it.
  const [expanded, setExpanded] = useState(item.payload.case === "approval" || item.payload.case === "secretRequest");
  const queryClient = useQueryClient();

  // "Already handled": show it, then take the row out (§8.3).
  useEffect(() => {
    if (handled === null) return;
    const timer = window.setTimeout(() => removeInboxItems([item.itemId], queryClient), ALREADY_HANDLED_MS);
    return () => window.clearTimeout(timer);
  }, [handled, item.itemId, queryClient]);

  const onRaceOrError = (verb: string) => (error: unknown) => {
    if (isAlreadyResolvedError(error)) {
      setHandled(hasErrorReason(error, "approval_not_pending") ? errorText(error) : "Already handled");
      return;
    }
    toast.error(`Could not ${verb}`, { description: errorText(error) });
  };

  const detail = rowDetail(item);
  const expandable = hasExpansion(item);
  // "2h" in the row (a dense list wants a narrow, fixed column); the long
  // form and the exact time are the tooltip and the accessible name.
  const { short: waited, long: waitedLong } = waitedFor(item.waitingSince);
  // An open approval shows its full card below; the one-line lead would only
  // repeat its first sentence, cut short. In a batch the lead is the row's
  // name (the batch row names the run), so it stays and the card omits it.
  const showDetail = detail && (nested || !(expanded && item.payload.case === "approval"));

  return (
    <li
      className="group/row relative px-3 py-2 transition-colors hover:bg-muted/40 focus-within:bg-muted/40"
      data-testid={`inbox-item-${item.itemId}`}
    >
      {/* One line on a desktop. On a narrow screen the controls wrap to a
          second line rather than squeezing the name to nothing: the subject
          block holds a minimum width, and the controls group moves as one. */}
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <div className={cn("flex min-w-0 flex-[1_1_16rem] items-center gap-2.5", nested && "pl-7 max-sm:pl-0")}>
          {!nested && (
            <span className="shrink-0 text-muted-foreground">
              <KindIcon kind={item.kind} task={isTaskItem(item)} />
            </span>
          )}
          <div className="flex min-w-0 flex-1 items-baseline gap-2">
            {!nested && <SubjectLink item={item} />}
            {showDetail && (
              <span
                className={cn("min-w-0 truncate text-xs", nested ? "text-foreground" : "text-muted-foreground")}
                title={detail.title}
              >
                {detail.node}
              </span>
            )}
          </div>
        </div>
        <div className="ml-auto flex min-h-7 shrink-0 items-center gap-2.5">
          {showProject && item.projectName && (
            <span className="max-w-36 truncate text-xs text-muted-foreground" title={item.projectName}>
              {item.projectName}
            </span>
          )}
          {handled ? (
            <span className="max-w-72 truncate text-xs text-muted-foreground" role="status" title={handled}>
              {handled}
            </span>
          ) : (
            <InlineAction
              item={item}
              expanded={expanded}
              onToggle={expandable ? () => setExpanded((open) => !open) : undefined}
            />
          )}
          <time
            dateTime={item.waitingSince}
            title={`Waiting for ${waitedLong} · since ${formatAbsoluteTime(item.waitingSince)}`}
            className="w-8 whitespace-nowrap text-right text-xs tabular-nums text-muted-foreground"
          >
            <span aria-hidden="true">{waited}</span>
            <span className="sr-only">waiting for {waitedLong}</span>
          </time>
          {!handled && <DismissButton label={`Dismiss ${subjectName(item)}`} onClick={() => onDismiss(item)} />}
        </div>
      </div>
      {item.payload.case === "recovery" && !handled && (
        <div className="mt-2 pl-7 max-sm:pl-0">
          <RecoveryAction key={item.payload.value.recoveryId} recovery={item.payload.value} />
        </div>
      )}
      {item.payload.case === "mlRemediation" && !handled && (
        <div className="mt-2 pl-7 max-sm:pl-0">
          <MlRemediationAction key={item.itemId} itemId={item.itemId} proposal={item.payload.value} />
        </div>
      )}
      {item.payload.case === "adminActionApproval" && !handled && (
        <div className="mt-2 pl-7 max-sm:pl-0">
          <AdminActionApprovalInbox key={item.itemId} itemId={item.itemId} approval={item.payload.value} waitingSince={item.waitingSince} />
        </div>
      )}
      {expanded && !handled && (
        <div className="mt-2 pl-7 max-sm:pl-0">
          <Expansion item={item} nested={nested} apartReason={apartReason} onRaceOrError={onRaceOrError} />
        </div>
      )}
    </li>
  );
}

/** Hide a row: shown when the row is hovered or focused, always on touch. */
function DismissButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={label}
      title="Dismiss"
      className={cn(
        "inline-flex h-6 w-6 items-center justify-center rounded text-muted-foreground transition",
        // A finger needs 44px; explicit px because rem renders at 87.5% here.
        "[@media(pointer:coarse)]:h-[44px] [@media(pointer:coarse)]:w-[44px]",
        "hover:bg-muted hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        // Hidden until the row is hovered or anything in it has focus;
        // always shown where there is no hover (touch).
        "opacity-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 focus-visible:opacity-100",
        "[@media(hover:none)]:opacity-100",
      )}
    >
      <X className="h-3.5 w-3.5" aria-hidden="true" />
    </button>
  );
}

interface InboxApprovalBatchProps {
  /** The batch's approvals, two or more, all of one run. */
  items: InboxItemData[];
  showProject: boolean;
  /** Hide one approval of the batch. */
  onDismissRow: (item: InboxItemData) => void;
  /** Hide the whole batch. */
  onDismissAll: (items: InboxItemData[]) => void;
}

/** One approval of a batch, as planApprovalBatch reads it. */
interface BatchMember {
  id: string;
  title: string;
  itemId: string;
}

/**
 * Approvals one run raised together — one turn's activation changes, say — as
 * one Inbox row: the run, how many it asks for, and one decision for all of
 * them. Under it each approval keeps its own row, its card and its own
 * Approve / Deny, for reviewing them one by one.
 *
 * Approve all covers what planApprovalBatch puts together. When that includes
 * an activation card it first opens ApprovalBatchConfirm, which shows every
 * card's grant summary, and approves exactly what it showed. An activation
 * approval in the old plain-text form stays out, its row saying why.
 *
 * A batch is one chat's, so one BatchApprove (or BatchDeny) decides it. The
 * server skips any approval decided elsewhere in the meantime and refuses only
 * when none of the submitted ones was left, which reads here as "Already
 * handled" for those alone: an approval left out of the request (an
 * old-format activation) is still waiting, so its row stays.
 */
export function InboxApprovalBatch({ items, showProject, onDismissRow, onDismissAll }: InboxApprovalBatchProps) {
  // The rows the server said were already decided: shown as such, then removed.
  const [handled, setHandled] = useState<string[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState<ApprovalBatchPlan<BatchMember> | null>(null);
  const queryClient = useQueryClient();
  const decide = useInboxApprovalActions();
  const first = items[0]!;
  const plan = useMemo(
    () =>
      planApprovalBatch(
        items.flatMap((item): BatchMember[] =>
          item.payload.case === "approval"
            ? [{ id: item.payload.value.approvalId, title: item.payload.value.title, itemId: item.itemId }]
            : [],
        ),
      ),
    [items],
  );
  const apartReason = useMemo(
    () => new Map(plan.apart.map(({ approval, reason }) => [approval.itemId, reason])),
    [plan],
  );

  useEffect(() => {
    if (!handled) return;
    const timer = window.setTimeout(() => {
      removeInboxItems(handled, queryClient);
      setHandled(null);
    }, ALREADY_HANDLED_MS);
    return () => window.clearTimeout(timer);
  }, [handled, queryClient]);

  const act = async (verb: "approve" | "deny", members: BatchMember[]) => {
    setBusy(true);
    try {
      const requestIds = members.map((m) => m.id);
      if (verb === "approve") await decide.approveMany(requestIds, { chatId: first.chatId });
      else await decide.denyMany(requestIds);
      removeInboxItems(
        members.map((m) => m.itemId),
        queryClient,
      );
    } catch (error) {
      if (isAlreadyResolvedError(error)) setHandled(members.map((m) => m.itemId));
      else toast.error(`Could not ${verb} them`, { description: errorText(error) });
    } finally {
      setBusy(false);
    }
  };

  const { short: waited, long: waitedLong } = waitedFor(first.waitingSince);
  const batchId = first.payload.case === "approval" ? first.payload.value.batchId : "";
  const count = plan.together.length;
  const apart = plan.apart.length;
  const waiting = handled ? items.filter((item) => !handled.includes(item.itemId)) : items;
  return (
    <li className="relative" data-testid={`inbox-approval-batch-${batchId}`}>
      <div className="group/row flex flex-wrap items-center gap-x-2.5 gap-y-1.5 px-3 py-2 transition-colors hover:bg-muted/40 focus-within:bg-muted/40">
        <div className="flex min-w-0 flex-[1_1_16rem] items-center gap-2.5">
          <span className="shrink-0 text-muted-foreground">
            <KindIcon kind={first.kind} />
          </span>
          <div className="flex min-w-0 flex-1 items-baseline gap-2">
            <SubjectLink item={first} />
            <span className="min-w-0 truncate text-xs text-muted-foreground">
              {items.length} approvals, asked together
              {apart > 0 && ` · ${apart} decided on ${apart === 1 ? "its" : "their"} own`}
            </span>
          </div>
        </div>
        <div className="ml-auto flex min-h-7 shrink-0 items-center gap-2.5">
          {showProject && first.projectName && (
            <span className="max-w-36 truncate text-xs text-muted-foreground" title={first.projectName}>
              {first.projectName}
            </span>
          )}
          {handled ? (
            <span className="text-xs text-muted-foreground" role="status">
              Already handled
            </span>
          ) : (
            count > 1 && (
              <div className="shrink-0">
                <ApprovalActions
                  compact
                  approveLabel={`Approve all ${count}`}
                  denyLabel={`Deny all ${count}`}
                  disabled={busy}
                  onApprove={() => {
                    if (plan.grants.length > 0) setConfirming(plan);
                    else void act("approve", plan.together);
                  }}
                  onDeny={() => void act("deny", plan.together)}
                />
              </div>
            )
          )}
          <time
            dateTime={first.waitingSince}
            title={`Waiting for ${waitedLong} · since ${formatAbsoluteTime(first.waitingSince)}`}
            className="w-8 whitespace-nowrap text-right text-xs tabular-nums text-muted-foreground"
          >
            <span aria-hidden="true">{waited}</span>
            <span className="sr-only">waiting for {waitedLong}</span>
          </time>
          {!handled && <DismissButton label={`Dismiss ${items.length} approvals for ${subjectName(first)}`} onClick={() => onDismissAll(items)} />}
        </div>
      </div>
      {waiting.length > 0 && (
        <ul aria-label={`Approvals for ${subjectName(first)}`} className="divide-y divide-border/60 border-t border-border/60">
          {waiting.map((item) => (
            <InboxItem
              key={item.itemId}
              item={item}
              showProject={false}
              onDismiss={onDismissRow}
              nested
              apartReason={apartReason.get(item.itemId)}
            />
          ))}
        </ul>
      )}
      <ApprovalBatchConfirm
        plan={confirming}
        onCancel={() => setConfirming(null)}
        onConfirm={(shown) => {
          setConfirming(null);
          void act("approve", shown.together);
        }}
      />
    </li>
  );
}

function KindIcon({ kind, task = false }: { kind: InboxItemKind; task?: boolean }) {
  const className = "h-4 w-4";
  switch (kind) {
    case InboxItemKind.APPROVAL:
      return <Shield className={className} aria-label="Approval" />;
    case InboxItemKind.SECRET_REQUEST:
      return <KeyRound className={className} aria-label="Secret request" />;
    case InboxItemKind.QUESTION:
      return task ? (
        <ListTodo className={className} aria-label="To-do" />
      ) : (
        <HelpCircle className={className} aria-label="Question" />
      );
    case InboxItemKind.WAITING_FOR_MACHINE:
      return <MonitorPause className={cn(className, "text-warning-ink")} aria-label="Waiting for machine" />;
    case InboxItemKind.AUTOMATION_FAILING:
      return <AlertTriangle className={cn(className, "text-destructive-ink")} aria-label="Automation failing" />;
    case InboxItemKind.AUTOMATION_LAUNCH_FAILED:
      return <CalendarX className={cn(className, "text-destructive")} aria-label="Automation could not start" />;
    case InboxItemKind.AUTOMATION_NEEDS_SETUP:
      return <Settings2 className={cn(className, "text-warning-ink")} aria-label="Automation needs setup" />;
    case InboxItemKind.AUTOMATION_DEFINITION_BROKEN:
      return <AlertTriangle className={cn(className, "text-destructive-ink")} aria-label="Workflow definition broken" />;
    case InboxItemKind.AUTOMATION_RUN_PAUSED:
      return <PauseCircle className={cn(className, "text-warning-ink")} aria-label="Automation run paused" />;
    case InboxItemKind.RECOVERY:
      return <HardDrive className={className} aria-label="Saved workspace recovery" />;
    case InboxItemKind.STORAGE:
      return <HardDrive className={cn(className, "text-warning-ink")} aria-label="Storage" />;
    case InboxItemKind.MACHINE_ALERT:
      return <AlertTriangle className={cn(className, "text-warning-ink")} aria-label="Machine problem" />;
    case InboxItemKind.WORKTREE_RECLAIM:
      return <FolderX className={cn(className, "text-warning-ink")} aria-label="Worktrees proposed for removal" />;
    case InboxItemKind.WORKTREE_MARKED:
      return <FolderX className={className} aria-label="Worktree marked to be reclaimed" />;
    case InboxItemKind.PERSONAL_FUNDING:
      return <HelpCircle className={cn(className, "text-warning-ink")} aria-label="Asks to use your own AI account" />;
    case InboxItemKind.ORG_PROVIDER_KEY_REJECTED:
      return <AlertTriangle className={cn(className, "text-destructive-ink")} aria-label="Organization AI key rejected" />;
    case InboxItemKind.AUTOMATION_NO_ORG_ACCOUNT:
      return <PauseCircle className={cn(className, "text-warning-ink")} aria-label="Automation paused: no organization AI account" />;
    case InboxItemKind.AUTOMATIONS_ON_PERSONAL_ACCOUNTS:
      return <HelpCircle className={className} aria-label="Automations on your own AI accounts" />;
    case InboxItemKind.NOTICE:
      return <Bell className={className} aria-label="Notice" />;
    case InboxItemKind.ML_REMEDIATION:
      return <Cpu className={cn(className, "text-warning-ink")} aria-label="ML remediation proposal" />;
    case InboxItemKind.ADMIN_ACTION_APPROVAL:
      return <SquareTerminal className={cn(className, "text-warning-ink")} aria-label="Admin action waiting for your approval" />;
    case InboxItemKind.GTM_REVIEW:
      return <Megaphone className={cn(className, "text-warning-ink")} aria-label="GTM work waiting for you" />;
    default:
      return <CheckCircle2 className={className} aria-hidden="true" />;
  }
}

/** The run's (or the automation's) display name. */
export function subjectName(item: InboxItemData): string {
  if (item.payload.case === "recovery") return item.payload.value.sourceWorktreeName || "Saved workspace recovery";
  if (item.payload.case === "storage") {
    if (isUnownedStorage(item.payload.value)) return "Workspaces with no machine";
    const what = item.payload.value.processes ? "processes" : "storage";
    return `${machineName(item.payload.value.daemonName, item.payload.value.daemonId)} ${what}`;
  }
  if (item.payload.case === "automationDefinitionBroken") {
    return item.payload.value.definition?.path || item.workflowName || "Workflow definition";
  }
  if (item.payload.case === "worktreeReclaim") {
    return `${machineName(item.payload.value.daemonName, item.payload.value.daemonId)} worktrees`;
  }
  if (item.payload.case === "machineAlert") {
    return machineName(item.payload.value.daemonName, item.payload.value.daemonId);
  }
  if (item.payload.case === "worktreeMarked") return item.payload.value.name || "Worktree";
  if (item.payload.case === "orgProviderKeyRejected") return item.payload.value.label || "Organization AI key";
  if (item.payload.case === "automationsOnPersonalAccounts") return "Automations on your own AI accounts";
  if (item.payload.case === "notice") return item.payload.value.title || "Notice";
  if (item.payload.case === "mlRemediation") return mlRemediationSubject(item.payload.value) || "ML remediation";
  if (item.payload.case === "adminActionApproval") return adminApprovalSubject(item.payload.value);
  if (item.payload.case === "gtmReview") return gtmReviewTitle(item.payload.value.count);
  const incidentKey = item.payload.case === "automationFailing" ? item.payload.value.incidentKey : "";
  return item.chatTitle || item.triggerName || incidentKey || "Untitled run";
}

const subjectClass =
  "min-w-0 max-w-[60%] shrink-0 truncate text-sm font-medium text-foreground hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-sm [@media(pointer:coarse)]:py-3";

/**
 * A link to a run. On the mobile surface a run opens as the chat it is: the
 * desktop Runs area is not on a phone, and a link into it is redirected to
 * the chat list, losing the run.
 */
function RunLink({
  chatId,
  className,
  title,
  children,
}: {
  chatId: string;
  className: string;
  title?: string;
  children: ReactNode;
}) {
  const mobile = useSurface() === "mobile";
  if (mobile) {
    return (
      <Link to={mobileChatPath(chatId)} className={className} title={title}>
        {children}
      </Link>
    );
  }
  return (
    <Link to={runPath(chatId)} className={className} title={title}>
      {children}
    </Link>
  );
}

/** Where a phone cannot follow (automation editing, workflow setup): say so rather than link. */
function OnDesktopNote({ children }: { children: ReactNode }) {
  return <span className="shrink-0 text-xs text-muted-foreground">{children}</span>;
}

/**
 * The name links to what the item is about: the run for anything that has one,
 * otherwise the automation.
 */
function SubjectLink({ item }: { item: InboxItemData }) {
  const name = subjectName(item);
  if (item.chatId) {
    return (
      <RunLink chatId={item.chatId} className={subjectClass} title={name}>
        {name}
      </RunLink>
    );
  }
  if (item.triggerId) return <AutomationSubjectLink triggerId={item.triggerId} name={name} />;
  // With no detail after it, the name has the whole line.
  return <span className={cn(subjectClass, !rowDetail(item) && "max-w-full")}>{name}</span>;
}

/**
 * An automation item names the trigger, and opens it on its workflow's page
 * (where every trigger is configured). The trigger is read from the list
 * cache for its workflow and project; until it has loaded, the link resolves
 * through the automation redirect, which looks it up.
 */
function AutomationSubjectLink({ triggerId, name }: { triggerId: string; name: string }) {
  const trigger = useTriggerById(triggerId);
  // Automations are configured on desktop only; on a phone the name is a label.
  const mobile = useSurface() === "mobile";
  if (mobile) return <span className={subjectClass} title={name}>{name}</span>;
  return (
    <a href={trigger ? automationHref(trigger) : automationRedirectPath(triggerId)} className={subjectClass} title={name}>
      {name}
    </a>
  );
}

/** "Open settings" for a declared trigger that can't start; a hand-made one opens on its workflow's page. */
function LaunchFailedAction({ triggerId }: { triggerId: string }) {
  const trigger = useTriggerById(triggerId);
  const mobile = useSurface() === "mobile";
  if (mobile) return <OnDesktopNote>Fix on desktop</OnDesktopNote>;
  if (trigger?.workflowTrigger) {
    return (
      <>
        <button
          type="button"
          className={actionButtonClass}
          onClick={() => openAutomationDialog({ workflowRef: trigger.workflow, projectId: trigger.projectId, mode: "settings", showOpenWorkflow: true })}
        >
          Open settings
        </button>
      </>
    );
  }
  return (
    <a href={trigger ? automationHref(trigger) : automationRedirectPath(triggerId)} className={actionButtonClass}>
      Open trigger
    </a>
  );
}

/** Attention describes the job's incident; health remains trigger diagnostics. */
export function automationFailureDetail(failure: InboxAutomationFailing): string {
  const labels: Record<string, string> = {
    unsuccessful: "Job unsuccessful",
    execution_error: "Execution failed",
    recovery_expired: "Recovery timed out",
  };
  const label = Object.hasOwn(labels, failure.failureClass) ? labels[failure.failureClass] : undefined;
  if (label) return [label, failure.detail].filter(Boolean).join(" · ");
  // Older servers and unknown future classes retain the existing diagnostic copy.
  const health = failure.health;
  const failures = health?.consecutiveFailures ?? 0;
  return [failures > 1 ? `${failures} in a row` : "", health?.lastFailureDetail ?? ""]
    .filter(Boolean)
    .join(" · ");
}

/** The one-line detail after the name, and its full text for the tooltip. */
function rowDetail(item: InboxItemData): { node: ReactNode; title: string } | null {
  const { payload } = item;
  switch (payload.case) {
    case "secretRequest": {
      const card = payload.value.card;
      if (!card) return null;
      const text = `${card.secretName} · sent to ${card.hosts.join(", ") || "no hosts"}`;
      return { node: text, title: text };
    }
    case "approval": {
      // The lead sentence; the rest of the card is the expansion.
      const lead = parseApprovalCard(payload.value.title).lead;
      return lead ? { node: lead, title: lead } : null;
    }
    case "question": {
      const prompt = payload.value.prompt;
      // A to-do shares the Questions section, so the row says what it is.
      if (isTaskItem(item)) {
        const lead = payload.value.async ? "To do, not blocking" : "To do";
        return {
          node: (
            <>
              <span className="text-muted-foreground">{lead} · </span>
              <SafeMarkdown text={prompt} inline />
            </>
          ),
          title: prompt ? `${lead}: ${prompt}` : lead,
        };
      }
      // An async question (ask_user without blocking: true): the agent kept working,
      // so it waits on the user without blocking a run.
      if (payload.value.async) {
        const title = prompt ? `${prompt} (not blocking: the agent kept working)` : "Not blocking: the agent kept working";
        return {
          node: (
            <>
              <span className="text-muted-foreground">Not blocking · </span>
              <SafeMarkdown text={prompt} inline />
            </>
          ),
          title,
        };
      }
      return prompt ? { node: <SafeMarkdown text={prompt} inline />, title: prompt } : null;
    }
    case "waitingForMachine": {
      const text = `${machineName(payload.value.daemonName, payload.value.daemonId)} is asleep`;
      return { node: text, title: text };
    }
    case "automationFailing": {
      const text = automationFailureDetail(payload.value);
      return text ? { node: text, title: text } : null;
    }
    case "recovery": {
      const text = `${payload.value.checkoutCount} repositories · ${payload.value.phase}${payload.value.lastError ? ` · Held: ${payload.value.lastError}` : ""}`;
      return { node: text, title: text };
    }
    case "storage": {
      const text = storageDetail(payload.value);
      return text ? { node: text, title: text } : null;
    }
    case "machineAlert": {
      const { endedAt, kind } = payload.value;
      const detail = machineAlertDetail(payload.value, Date.parse(item.waitingSince), endedAt ? Date.parse(endedAt) : null);
      const text = [machineAlertTitle(kind), detail].filter(Boolean).join(" · ");
      return { node: text, title: text };
    }
    case "worktreeReclaim": {
      const text = reclaimDetail(payload.value);
      return { node: text, title: text };
    }
    case "worktreeMarked": {
      const text = markedDetail(payload.value);
      return { node: text, title: markedTitle(payload.value) };
    }
    case "automationNeedsSetup": {
      const text = payload.value.issues.map((issue) => sentenceCase(issue.message)).join(" · ");
      return text ? { node: text, title: text } : null;
    }
    case "automationDefinitionBroken": {
      const text = definitionBrokenDetail(payload.value);
      return text ? { node: text, title: text } : null;
    }
    case "automationLaunchFailed": {
      const { reason, consecutiveFailures } = payload.value;
      const text = [consecutiveFailures > 1 ? `${consecutiveFailures} in a row` : "", reason ? sentenceCase(reason) : ""]
        .filter(Boolean)
        .join(" · ");
      return text ? { node: text, title: text } : null;
    }
    case "orgProviderKeyRejected": {
      const { provider, keyHint, reason } = payload.value;
      const text = [provider ? `${driverDisplayName(provider)} key` : "Key", keyHint ? `…${keyHint}` : "", reason ? `rejected: ${reason}` : "rejected by the provider"]
        .filter(Boolean)
        .join(" · ");
      return { node: text, title: `${text}. Members' chats route around it until an owner or admin rotates or removes it.` };
    }
    case "automationNoOrgAccount": {
      // What the pausing firing recorded names the model and who can fix it.
      const { detail, ownerUserId } = payload.value;
      const text = ownerUserId ? "Paused: no organization AI account can run it" : "Paused: no organization AI account can run your automation";
      return { node: text, title: detail || `${text}. An admin can add an organization API key or enable Reliant credits; its owner then resumes it.` };
    }
    case "automationsOnPersonalAccounts": {
      const n = payload.value.count;
      const text = `${n} ${n === 1 ? "automation still runs" : "automations still run"} on your own AI accounts; new automations here run on the organization's`;
      return { node: text, title: `${text}. Switch each to the organization's accounts in its settings.` };
    }
    case "notice": {
      // Who sent it: the run, or its workflow once the run is gone.
      const from = item.chatTitle || item.workflowName;
      return from ? { node: `from ${from}`, title: `Sent by ${from}` } : null;
    }
    case "adminActionApproval": {
      const text = adminApprovalDetail(payload.value);
      return text ? { node: text, title: text } : null;
    }
    case "mlRemediation": {
      const text = mlRemediationDetail(payload.value);
      return text ? { node: text, title: payload.value.reason ? `${text}. ${payload.value.reason}` : text } : null;
    }
    case "automationRunPaused": {
      // Why it paused; while it waits it holds its automation's slot.
      const reason = payload.value.reason;
      const text = reason ? `Paused: ${reason}` : "Paused";
      return { node: text, title: `${text} — later runs of this automation wait until it resumes or ends.` };
    }
    default:
      return null;
  }
}

/**
 * "build caches & docker: 38 of 40 GB used — Docker 18 GB · Build caches 15 GB
 * · builds paused · freed 3.2 GB automatically (Go build cache 3.2 GB) · 3
 * workspaces kept (8.4 GB)". Names the volume that is full: on a cloud
 * machine it is not the home volume, and "12 GB free of 157 GB" there said
 * nothing about why every build was failing.
 */
export function storageDetail(storage: InboxStorageData): string {
  if (storage.processes) return processesDetail(storage);
  const parts: string[] = [];
  const full = pressuredVolume(storage);
  if (full) {
    const using = consumerSummary(full, 2);
    parts.push(using ? `${volumeUsage(full)} — ${using}` : volumeUsage(full));
    if (heavyRefused(full)) parts.push("builds paused");
    const reclaimed = reclaimSummary(full);
    if (reclaimed) parts.push(reclaimed.charAt(0).toLowerCase() + reclaimed.slice(1));
  }
  if (storage.held.length > 0) {
    const size = totalHeldBytes(storage.held);
    const noun = storage.held.length === 1 ? "workspace" : "workspaces";
    parts.push(`${storage.held.length} ${noun} kept${size > 0 ? ` (${formatBytes(size)})` : ""}`);
    const byKeepSetting = keepEverythingNote(storage.held);
    if (byKeepSetting) parts.push(byKeepSetting);
  }
  if (isUnownedStorage(storage)) {
    // online: whether any machine is connected to be asked for the folders.
    if (!storage.online) parts.push("no machine connected to check");
    return parts.join(" · ");
  }
  if (!storage.online) parts.push("offline");
  return parts.join(" · ");
}

/**
 * "Does not parse: … · main 1a2b3c4 on cicd · refuses nightly, deploy": the
 * error first (it is what to fix), then where the broken version came from,
 * then what it stops.
 */
export function definitionBrokenDetail(broken: InboxAutomationDefinitionBroken): string {
  const def = broken.definition;
  const parts: string[] = [];
  if (def?.error) parts.push(sentenceCase(def.error));
  if (def?.commit || def?.branch) {
    const at = [def.branch || "detached HEAD", def.commit.slice(0, 7)].filter(Boolean).join(" ");
    parts.push(def.daemonName ? `${at} on ${def.daemonName}` : at);
  }
  if (def?.dirty) parts.push("uncommitted changes");
  const names = broken.automations.map((a) => a.triggerName).filter(Boolean);
  if (names.length > 0) parts.push(`refuses ${names.join(", ")}`);
  return parts.join(" · ");
}

/**
 * "7,120 of 7,650 processes (93%) · heavy background commands paused · Fix the
 * gate: `bash scripts/ci-gate.sh all` 4,950 · …". The machine is near its
 * process limit; the item names the largest process trees by the agent that
 * started each, so the person can stop the one at fault.
 */
export function processesDetail(storage: InboxStorageData): string {
  const procs = storage.processes;
  if (!procs) return "";
  const parts: string[] = [];
  const count = Number(procs.count);
  const limit = Number(procs.limit);
  parts.push(
    limit > 0
      ? `${count.toLocaleString("en-US")} of ${limit.toLocaleString("en-US")} processes (${Math.round((100 * count) / limit)}%)`
      : `${count.toLocaleString("en-US")} processes`,
  );
  if (procs.refusingHeavy) parts.push("heavy background commands paused");
  for (const tree of procs.top.slice(0, 3)) {
    const who = tree.chatTitle || (tree.chatId ? `agent ${tree.chatId.slice(0, 8)}` : "untracked");
    parts.push(`${who}: \`${tree.command}\` ${Number(tree.tasks).toLocaleString("en-US")}`);
  }
  if (!storage.online) parts.push("offline");
  return parts.join(" · ");
}

/**
 * A row opens downward only when its action needs more than a line: an
 * answer form, or an approval (which is decided under its full card).
 */
function hasExpansion(item: InboxItemData): boolean {
  if (item.payload.case === "approval" || item.payload.case === "secretRequest") return true;
  if (item.payload.case === "notice") return item.payload.value.bodyMd !== "" || item.payload.value.link !== "";
  return item.payload.case === "question" && askUserQuestionItems(item.payload.value.metadata) !== null;
}

const actionButtonClass =
  "inline-flex h-7 shrink-0 items-center gap-1 rounded-md border border-border px-2.5 text-xs font-medium text-foreground transition-colors hover:bg-muted/60 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 [@media(pointer:coarse)]:h-[44px] [@media(pointer:coarse)]:px-3.5 [@media(pointer:coarse)]:text-sm";

interface InlineActionProps {
  item: InboxItemData;
  expanded: boolean;
  onToggle?: () => void;
}

function InlineAction({ item, expanded, onToggle }: InlineActionProps) {
  const { payload } = item;
  const mobile = useSurface() === "mobile";
  if (item.kind === InboxItemKind.PERSONAL_FUNDING && item.chatId) {
    // Opening the chat opens its question (Chat/PersonalFundingPrompt).
    return (
      <RunLink chatId={item.chatId} className={actionButtonClass}>
        Review
      </RunLink>
    );
  }
  switch (payload.case) {
    case "approval":
    case "secretRequest":
      // Approve and Deny are in the expansion, under what is approved.
      return onToggle ? (
        <button type="button" className={actionButtonClass} aria-expanded={expanded} onClick={onToggle}>
          {expanded ? "Hide" : "Review"}
          <ChevronDown className={cn("h-3 w-3 transition-transform", expanded && "rotate-180")} aria-hidden="true" />
        </button>
      ) : null;
    case "question":
      if (onToggle) {
        return (
          <button type="button" className={actionButtonClass} aria-expanded={expanded} onClick={onToggle}>
            {isTaskItem(item) ? "Update" : "Answer"}
            <ChevronDown className={cn("h-3 w-3 transition-transform", expanded && "rotate-180")} aria-hidden="true" />
          </button>
        );
      }
      // Not an ask_user form (e.g. a workflow step question): its own UI in
      // the run answers it.
      return item.chatId ? (
        <RunLink chatId={item.chatId} className={actionButtonClass}>
          Open
        </RunLink>
      ) : null;
    case "waitingForMachine":
      return <WakeMachineAction daemonId={payload.value.daemonId} daemonName={payload.value.daemonName} />;
    case "automationFailing":
      // An incident survives trigger edits, deletion and pausing. Its action is
      // the owning run, not a trigger toggle that cannot resolve the episode.
      if (payload.value.incidentKey) {
        return payload.value.lastRunChatId ? (
          <RunLink chatId={payload.value.lastRunChatId} className={actionButtonClass}>
            Open run
          </RunLink>
        ) : null;
      }
      return (
        <FailingAutomationAction
          triggerId={item.triggerId}
          triggerName={item.triggerName}
          lastRunChatId={payload.value.lastRunChatId}
          broken={payload.value.health?.status === TriggerHealthStatus.BROKEN}
        />
      );
    case "automationLaunchFailed":
      return <LaunchFailedAction triggerId={item.triggerId} />;
    case "automationNeedsSetup":
      // The workflow page's automation is where "Finish setup" renders; the
      // item carries everything the link needs, so it needs no list lookup.
      // That page is desktop-only.
      if (mobile) return <OnDesktopNote>Finish on desktop</OnDesktopNote>;
      return (
        <a href={workflowPageHref(item.workflowName, item.projectId, { automation: true })} className={actionButtonClass}>
          Finish setup
        </a>
      );
    case "automationDefinitionBroken":
      // The fix is an edit to the file; its workflow page shows the error.
      if (mobile) return <OnDesktopNote>Fix on desktop</OnDesktopNote>;
      return (
        <a href={workflowPageHref(item.workflowName, item.projectId)} className={actionButtonClass}>
          Open workflow
        </a>
      );
    case "recovery":
    case "mlRemediation":
    case "adminActionApproval":
      // The full-width action lives below the row, not inside its nonwrapping controls.
      return null;
    case "storage":
      return (
        <StorageAction storage={payload.value} label={machineName(payload.value.daemonName, payload.value.daemonId)} />
      );
    case "machineAlert":
      return (
        <Link
          to={mobile ? mobileMachinePath(payload.value.daemonId) : machineSettingsPath(payload.value.daemonId)}
          className={actionButtonClass}
        >
          Open machine
        </Link>
      );
    case "worktreeReclaim":
      return (
        <WorktreeReclaimAction item={payload.value} label={machineName(payload.value.daemonName, payload.value.daemonId)} />
      );
    case "worktreeMarked":
      return <MarkedWorktreeAction item={payload.value} />;
    case "gtmReview":
      return (
        <Link to={gtmPath("review", { org: payload.value.orgId })} className={actionButtonClass}>
          Review
        </Link>
      );
    case "orgProviderKeyRejected":
      return (
        <a href={settingsPath("org-ai-accounts")} className={actionButtonClass}>
          Fix key
        </a>
      );
    case "automationNoOrgAccount":
      // An admin adds an org account; the owner opens their automation to
      // change its model or resume it.
      if (payload.value.ownerUserId) {
        return (
          <a href={settingsPath("org-ai-accounts")} className={actionButtonClass}>
            Add org account
          </a>
        );
      }
      return <LaunchFailedAction triggerId={item.triggerId} />;
    case "automationsOnPersonalAccounts": {
      const first = payload.value.triggerIds[0];
      return first ? (
        <a href={automationRedirectPath(first)} className={actionButtonClass}>
          Review
        </a>
      ) : null;
    }
    case "notice":
      // Read-only: the body opens below; the person dismisses it when done.
      return onToggle ? (
        <button type="button" className={actionButtonClass} aria-expanded={expanded} onClick={onToggle}>
          {expanded ? "Hide" : "Read"}
          <ChevronDown className={cn("h-3 w-3 transition-transform", expanded && "rotate-180")} aria-hidden="true" />
        </button>
      ) : null;
    case "automationRunPaused":
      return item.chatId ? (
        <RunLink chatId={item.chatId} className={actionButtonClass}>
          Open
        </RunLink>
      ) : null;
    default:
      return null;
  }
}

function Expansion({
  item,
  nested,
  apartReason,
  onRaceOrError,
}: {
  item: InboxItemData;
  nested?: boolean;
  apartReason?: string;
  onRaceOrError: (verb: string) => (error: unknown) => void;
}) {
  if (item.payload.case === "approval") {
    const title = item.payload.value.title;
    // In a batch every row is the same run: name each decision after its card.
    const subject = (nested && parseApprovalCard(title).lead) || subjectName(item);
    const isProposal = parseApprovalCard(title).connectionProposal;
    return (
      <CardInset padding="sm" className="space-y-3">
        {apartReason && <p className="text-xs text-warning-ink">{apartReason}</p>}
        {!isProposal && <ApprovalCardView title={title} hideLead={nested} />}
        {item.payload.value.approvalType === ApprovalType.WORKFLOW_STEP && (
          <WaitingCalls chatId={item.chatId} approvalId={item.payload.value.approvalId} />
        )}
        {isStatusNoticeTitle(title) ? (
          <StatusNoticeRowAction
            approvalId={item.payload.value.approvalId}
            itemId={item.itemId}
            chatId={item.chatId}
            subject={subject}
            onFailure={onRaceOrError}
          />
        ) : isProposal ? (
          <ProposalRowAction
            approvalId={item.payload.value.approvalId}
            itemId={item.itemId}
            chatId={item.chatId}
            title={title}
            hideLead={nested}
            subject={subject}
            onFailure={onRaceOrError}
          />
        ) : (
          <ApprovalRowAction
            approvalId={item.payload.value.approvalId}
            itemId={item.itemId}
            chatId={item.chatId}
            subject={subject}
            onFailure={onRaceOrError}
          />
        )}
      </CardInset>
    );
  }
  if (item.payload.case === "secretRequest") {
    const { card, approvalId } = item.payload.value;
    if (!card) return null;
    return (
      <CardInset padding="sm">
        <SecretRequestCard
          card={card}
          approvalId={approvalId}
          // The card says what happened; the row leaves after a moment.
          onDecided={() => window.setTimeout(() => removeInboxItems([item.itemId]), ALREADY_HANDLED_MS)}
        />
      </CardInset>
    );
  }
  if (item.payload.case === "notice") {
    const { bodyMd, link } = item.payload.value;
    return (
      <CardInset padding="sm" className="space-y-3">
        {bodyMd && <NoticeBody body={bodyMd} />}
        {link && <NoticeLink link={link} />}
      </CardInset>
    );
  }
  if (item.payload.case !== "question") return null;
  return (
    <QuestionAnswerForm
      chatId={item.chatId}
      itemId={item.itemId}
      questionId={item.payload.value.questionId}
      metadata={item.payload.value.metadata}
      onFailure={onRaceOrError(isTaskItem(item) ? "send the update" : "send the answer")}
    />
  );
}

/**
 * A notice's link: an https URL opens in a new tab with no opener; a path in
 * the app ("/gtm/…") opens here. The server accepts nothing else, and anything
 * else is not rendered as a link.
 */
function NoticeLink({ link }: { link: string }) {
  if (/^https:\/\//.test(link)) {
    return (
      <a href={link} target="_blank" rel="noopener noreferrer nofollow" className={actionButtonClass}>
        Open link
      </a>
    );
  }
  if (/^\/[^/\\]/.test(link)) {
    return (
      <a href={link} className={actionButtonClass}>
        Open
      </a>
    );
  }
  return null;
}

function ApprovalRowAction({
  approvalId,
  itemId,
  chatId,
  subject,
  onFailure,
}: {
  approvalId: string;
  itemId: string;
  /** The approval's chat: where a Forge Change card's grant is read from. */
  chatId: string;
  subject: string;
  onFailure: (verb: string) => (error: unknown) => void;
}) {
  const [busy, setBusy] = useState(false);
  const queryClient = useQueryClient();
  const decide = useInboxApprovalActions();
  const act = async (verb: "approve" | "deny") => {
    setBusy(true);
    try {
      if (verb === "approve") await decide.approve(approvalId, { chatId });
      else await decide.deny(approvalId);
      removeInboxItems([itemId], queryClient);
    } catch (error) {
      onFailure(verb)(error);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex justify-end">
      <ApprovalActions
        compact
        approveLabel="Approve"
        denyLabel="Deny"
        approveName={`Approve ${subject}`}
        denyName={`Deny ${subject}`}
        disabled={busy}
        onApprove={() => void act("approve")}
        onDeny={() => void act("deny")}
      />
    </div>
  );
}

/**
 * An agent's status page notice: approved only on its card in the chat, after
 * reading what it shows, so the row opens the chat. Declining needs no card.
 */
function StatusNoticeRowAction({
  approvalId,
  itemId,
  chatId,
  subject,
  onFailure,
}: {
  approvalId: string;
  itemId: string;
  chatId: string;
  subject: string;
  onFailure: (verb: string) => (error: unknown) => void;
}) {
  const [busy, setBusy] = useState(false);
  const queryClient = useQueryClient();
  const decide = useInboxApprovalActions();
  const deny = async () => {
    setBusy(true);
    try {
      await decide.deny(approvalId);
      removeInboxItems([itemId], queryClient);
    } catch (error) {
      onFailure("deny")(error);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex flex-wrap items-center justify-end gap-2">
      <p className="mr-auto text-xs text-muted-foreground">Read it and decide on its card in the chat.</p>
      <button type="button" className={actionButtonClass} aria-label={`Deny ${subject}`} disabled={busy} onClick={() => void deny()}>
        Deny
      </button>
      <RunLink chatId={chatId} className={actionButtonClass}>
        Open chat
      </RunLink>
    </div>
  );
}

/**
 * An agent's connection proposal, decided here with the chat's own card
 * (ConnectionProposalCard): making the connection approves it. The Inbox item
 * carries only the title, so the proposal is read from the chat's approvals;
 * when it cannot be read, the row offers the chat and Decline.
 */
function ProposalRowAction({
  approvalId,
  itemId,
  chatId,
  title,
  hideLead,
  subject,
  onFailure,
}: {
  approvalId: string;
  itemId: string;
  chatId: string;
  title: string;
  hideLead?: boolean;
  subject: string;
  onFailure: (verb: string) => (error: unknown) => void;
}) {
  const [busy, setBusy] = useState(false);
  const queryClient = useQueryClient();
  const decide = useInboxApprovalActions();
  const approvals = usePendingApprovals(chatId);
  const approval = approvals.data?.approvals.find((a) => a.id === approvalId);
  const proposal = approval && asConnectionProposal(approval);
  const act = async (verb: "approve" | "deny", run: () => Promise<void>) => {
    setBusy(true);
    try {
      await run();
      removeInboxItems([itemId], queryClient);
    } catch (error) {
      onFailure(verb)(error);
    } finally {
      setBusy(false);
    }
  };
  const decline = () =>
    void act("deny", () => decide.deny(approvalId, { denialReason: proposalDenial(approvalId).denialReason }));

  if (proposal) {
    return (
      <ConnectionProposalCard
        approval={proposal}
        hideLead={hideLead}
        disabled={busy}
        onConnected={(connectionId) => void act("approve", () => approveConnectionProposal(approvalId, connectionId))}
        onDecline={decline}
      />
    );
  }
  return (
    <>
      <ApprovalCardView title={title} hideLead={hideLead} />
      <div className="flex flex-wrap items-center justify-end gap-2">
        <p className="mr-auto text-xs text-muted-foreground">
          {approvals.isPending ? "Loading…" : "Reliant could not load this request here. Connect it from its chat."}
        </p>
        <button
          type="button"
          disabled={busy}
          onClick={decline}
          aria-label={`Decline ${subject}`}
          className="h-7 rounded-md border border-border bg-background px-2.5 text-xs font-medium text-destructive-ink hover:bg-foreground/5 disabled:opacity-50"
        >
          Decline
        </button>
        <RunLink chatId={chatId} className={actionButtonClass}>
          Open chat
        </RunLink>
      </div>
    </>
  );
}

function QuestionAnswerForm({
  chatId,
  itemId,
  questionId,
  metadata,
  onFailure,
}: {
  chatId: string;
  itemId: string;
  questionId: string;
  metadata?: string;
  onFailure: (error: unknown) => void;
}) {
  const questions = useMemo(() => askUserQuestionItems(metadata), [metadata]);
  const task = useMemo(() => isTaskAskUserMetadata(metadata), [metadata]);
  // QuestionPrompt locks itself after submit; a remount (new key) re-arms it
  // if the reply failed for a reason worth retrying.
  const [attempt, setAttempt] = useState(0);
  if (!questions) return null;

  const onSubmit = async (answers: { answers: QuestionAnswer[] }) => {
    try {
      await answerQuestion(chatId, questionId, answers);
      removeInboxItems([itemId]);
    } catch (error) {
      onFailure(error);
      setAttempt((n) => n + 1);
    }
  };

  return (
    <CardInset padding={task ? "sm" : "none"}>
      {task ? (
        <TaskPrompt
          key={attempt}
          inline
          tasks={questions.map((q) => q.question)}
          onSubmit={(answers) => void onSubmit(answers)}
        />
      ) : (
        <QuestionPrompt key={attempt} inline questions={questions} onSubmit={(answers) => void onSubmit(answers)} />
      )}
    </CardInset>
  );
}

/**
 * "Wake <machine>": the same resume ResumeDaemonPill calls, with the same copy
 * when it is refused. A quota refusal opens the global upgrade modal from the
 * hook; any other refusal shows inline with a way to Billing.
 */
export function WakeMachineAction({
  daemonId,
  daemonName,
  label,
}: {
  daemonId: string;
  daemonName: string;
  label?: string;
}) {
  const goToBilling = useGoToBilling("inbox");
  // The error itself, not its message: its reason decides whether Billing is
  // the fix (lib/daemon-resume); the copy is shared.
  const [error, setError] = useState<unknown>(null);
  const resume = useResumeDaemon({
    onError: (err) => setError(err ?? new Error("Failed to resume environment")),
  });
  const busy = resume.isPending && resume.variables === daemonId;
  const name = machineName(daemonName, daemonId);

  if (!daemonId) return null;

  return (
    <span className="flex shrink-0 items-center gap-2">
      {error != null && (
        <span className="max-w-64 truncate text-xs text-destructive-ink" role="alert" title={resumeErrorMessage(error)}>
          {resumeErrorMessage(error)}
          {isQuotaResumeError(error) ? (
            <button type="button" onClick={goToBilling} className="ml-1.5 font-medium underline-offset-2 hover:underline">
              Billing
            </button>
          ) : null}
        </span>
      )}
      <button
        type="button"
        disabled={busy}
        onClick={() => {
          setError(null);
          resume.mutate(daemonId);
        }}
        className={actionButtonClass}
      >
        {busy ? "Waking…" : (label ?? `Wake ${name}`)}
      </button>
    </span>
  );
}

/**
 * Pause for a failing automation, after Open last run. A BROKEN one (its
 * workflow changed so that it cannot fire: gone, unparseable, the trigger
 * renamed) has no run worth opening; it gets Remove beside Pause, since
 * fixing the workflow file is the only other way out.
 */
function FailingAutomationAction({
  triggerId,
  triggerName,
  lastRunChatId,
  broken,
}: {
  triggerId: string;
  triggerName: string;
  lastRunChatId?: string;
  broken: boolean;
}) {
  const setEnabled = useSetTriggerEnabled();
  const remove = useDeleteTrigger();
  const queryClient = useQueryClient();
  const [confirmingRemove, setConfirmingRemove] = useState(false);
  const name = triggerName || "this automation";
  return (
    <span className="flex shrink-0 items-center gap-1.5">
      {broken && (
        <>
          <button type="button" className={actionButtonClass} disabled={remove.isPending} onClick={() => setConfirmingRemove(true)}>
            Remove
          </button>
          <ConfirmationDialog
            open={confirmingRemove}
            title={`Remove ${name}?`}
            description="It stops listening for this trigger. The workflow and the chats it already started are kept."
            confirmLabel="Remove trigger"
            loading={remove.isPending}
            onConfirm={() =>
              remove.mutate(
                { id: triggerId },
                {
                  onSuccess: () => {
                    setConfirmingRemove(false);
                    toast.success(`Removed ${name}`);
                    void queryClient.invalidateQueries({ queryKey: inboxServiceKeys.all });
                  },
                  onError: (error) => {
                    setConfirmingRemove(false);
                    toast.error(`Could not remove ${name}`, { description: errorText(error) });
                  },
                },
              )
            }
            onCancel={() => setConfirmingRemove(false)}
          />
        </>
      )}
      {!broken && lastRunChatId && (
        <RunLink chatId={lastRunChatId} className={actionButtonClass}>
          Open last run
        </RunLink>
      )}
      <button
        type="button"
        className={actionButtonClass}
        disabled={setEnabled.isPending}
        onClick={() =>
          setEnabled.mutate(
            { id: triggerId, enabled: false },
            {
              onSuccess: () => {
                toast.success("Automation paused");
                // A paused automation is no longer listed as failing.
                void queryClient.invalidateQueries({ queryKey: inboxServiceKeys.all });
              },
              onError: (error) => toast.error("Could not pause the automation", { description: errorText(error) }),
            },
          )
        }
      >
        Pause
      </button>
    </span>
  );
}
