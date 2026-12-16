// Copyright (c) 2025 Reliant Labs

/**
 * DELETE A HOSTED APP from its page, cancel that, and see that it is coming
 * (control-plane docs/design/unified-shell-and-projects.md §11.3; what the
 * server does is services/forge/appDeletion.ts, the flow
 * hooks/forge-app-deletion-queries.ts).
 *
 *   DeleteAppSection     the Environments page's danger zone: "Delete app".
 *                        Shown only once GetAppDeletion answered with nothing
 *                        scheduled, so an older control plane, or an app the
 *                        control plane has no record of, shows no control the
 *                        server would refuse.
 *   AppDeletionBanner    while a deletion is scheduled: when, when the purge
 *                        may begin, whether it has, and "Cancel deletion".
 *
 * Both writes are an org owner's or admin's, confirmed with a code emailed to
 * them (BeginAppStepUp / CompleteAppStepUp). The control is disabled for a
 * known member (orgAuthority.ts), and the server's refusal is still shown in
 * words. A protected environment needs its own step-up as well, which lives
 * on the Secrets page ("Confirm to edit"): the dialog lists them and links
 * there, and the app's grant is remembered for its fifteen minutes, so coming
 * back to delete needs no second code for the app.
 */

import { useEffect, useId, useState } from "react";
import { AlertTriangle, Loader2, Lock, Mail, Trash2 } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card, { CardHeader } from "@/components/forge-ui/card";
import { FormField } from "@/components/forge-ui/form";
import Input from "@/components/forge-ui/input";
import Label from "@/components/forge-ui/label";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import { isSetFocus, useAppSet } from "@/hooks/appSet";
import { AppPickerField, useDefaultMember } from "../Console/consoleAppSet";
import {
  useAppDeletion,
  useAppDeletionFlow,
  useProtectedEnvironments,
  type AppDeletionAction,
  type AppDeletionFlow,
} from "@/hooks/forge-app-deletion-queries";
import {
  APP_DELETION_GRACE_DAYS,
  DELETE_APP_NEEDS_ADMIN,
  formatDeletionTime,
  type AppDeletion,
  type AppDeletionRefusal,
} from "@/services/forge/appDeletion";
import {
  STEP_UP_CODE_LENGTH,
  attemptsLeft,
  canSend,
  canSubmit,
  codeExpiresInMs,
  codeOf,
  formatCountdown,
  resendWaitMs,
  type StepUpState,
} from "@/services/forge/stepUp";

import { useObsReadOnly } from "../Observability/obsReadOnly";
import { useOrgAuthority } from "../orgAuthority";

/**
 * Where a protected environment's own step-up is: its Secrets page, in `app`'s
 * console (over a set of apps, the app being deleted, not the console's own).
 */
export type SecretsHref = (env: string, app: string) => string;

// ── The danger zone ─────────────────────────────────────────────────────────

export function DeleteAppSection({ project, secretsHref }: { project: string; secretsHref?: SecretsHref }) {
  // Over a set of apps (hooks/appSet.tsx) the dialog asks which (Console/consoleAppSet.tsx AppPickerField).
  const several = isSetFocus(useAppSet(), project);
  const deletion = useAppDeletion(project);
  const authority = useOrgAuthority();
  const lock = useObsReadOnly();
  const [open, setOpen] = useState(false);
  // Not answered, refused, or already scheduled (the banner says so): nothing here.
  if (!several && (!deletion.isSuccess || deletion.data !== null)) return null;
  const member = authority === "member";
  return (
    <Card padding="none" data-testid="delete-app-section">
      <div className="flex flex-wrap items-start gap-3 px-4 py-3">
        <CardHeader
          className="mb-0 min-w-0 flex-1"
          title="Delete app"
          description={
            <>
              Stops every environment of {several ? "the app you choose" : <span className="font-mono text-ink">{project}</span>} now, and purges it
              after {APP_DELETION_GRACE_DAYS} days. You can cancel until then.
            </>
          }
        />
        <Button
          variant="danger"
          size="sm"
          leftIcon={<Trash2 className="h-3.5 w-3.5" aria-hidden="true" />}
          onClick={() => setOpen(true)}
          disabled={member || lock.readOnly}
          title={lock.readOnly ? lock.reason : member ? DELETE_APP_NEEDS_ADMIN : undefined}
          data-testid="delete-app-open"
        >
          Delete app
        </Button>
      </div>
      {member && (
        <p className="border-t border-border/60 px-4 py-2.5 text-xs text-ink-muted" data-testid="delete-app-needs-admin">
          {DELETE_APP_NEEDS_ADMIN}
        </p>
      )}
      <DeleteAppDialog open={open} project={project} onClose={() => setOpen(false)} secretsHref={secretsHref} />
    </Card>
  );
}

// ── The banner ──────────────────────────────────────────────────────────────

export function AppDeletionBanner({ project, secretsHref }: { project: string; secretsHref?: SecretsHref }) {
  // Over a set of apps (hooks/appSet.tsx): each member scheduled for deletion says so, as it does alone.
  const set = useAppSet();
  if (isSetFocus(set, project)) {
    return (
      <>
        {set.members.map((member) => (
          <OneAppDeletionBanner key={member.app} project={member.app} secretsHref={secretsHref} />
        ))}
      </>
    );
  }
  return <OneAppDeletionBanner project={project} secretsHref={secretsHref} />;
}

function OneAppDeletionBanner({ project, secretsHref }: { project: string; secretsHref?: SecretsHref }) {
  const deletion = useAppDeletion(project);
  const authority = useOrgAuthority();
  const lock = useObsReadOnly();
  const [open, setOpen] = useState(false);
  const scheduled = deletion.data;
  if (!scheduled) return null;
  const purging = !!scheduled.purgeStartedAt;
  const member = authority === "member";
  return (
    <Card padding="none" role="status" data-testid="app-deletion-banner" data-purging={purging ? "true" : "false"}>
      <div className="flex flex-wrap items-start gap-3 px-4 py-3">
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-danger-ink" aria-hidden="true" />
        <div className="min-w-0 flex-1 space-y-1">
          <p className="text-ui font-medium text-ink">
            {purging ? (
              <>
                <span className="font-mono">{project}</span> is being purged
              </>
            ) : (
              <>
                <span className="font-mono">{project}</span> is scheduled for deletion
              </>
            )}
          </p>
          <DeletionTimes deletion={scheduled} />
          <p className="text-xs text-ink-muted">
            {purging
              ? "Its environments, their data, releases, images, domains and secrets are being removed. A deletion can't be cancelled once its purge has started."
              : "Its environments are stopped, and deploys, promotions and new environments are refused. Cancelling keeps the app, but does not restart its environments: start each one from its page."}
          </p>
          {scheduled.secretDestroyPaused && (
            <p className="text-xs text-ink-muted" data-testid="app-deletion-secret-destroy-paused">
              The purge is waiting: destroying its secrets is paused by the platform, and resumes on its own.
            </p>
          )}
        </div>
        {!purging && (
          <Button
            variant="outline"
            size="sm"
            onClick={() => setOpen(true)}
            disabled={member || lock.readOnly}
            title={lock.readOnly ? lock.reason : member ? DELETE_APP_NEEDS_ADMIN : undefined}
            data-testid="app-deletion-cancel-open"
          >
            Cancel deletion
          </Button>
        )}
      </div>
      {!purging && (
        <CancelAppDeletionDialog open={open} project={project} onClose={() => setOpen(false)} secretsHref={secretsHref} />
      )}
    </Card>
  );
}

function DeletionTimes({ deletion }: { deletion: AppDeletion }) {
  const scheduledAt = formatDeletionTime(deletion.scheduledAt);
  const purgeAfter = formatDeletionTime(deletion.purgeAfter);
  const purgeStarted = formatDeletionTime(deletion.purgeStartedAt);
  const rows: { label: string; value: string; testId: string }[] = [];
  if (scheduledAt) rows.push({ label: "Scheduled", value: scheduledAt, testId: "app-deletion-scheduled-at" });
  if (purgeAfter) rows.push({ label: "Purged after", value: purgeAfter, testId: "app-deletion-purge-after" });
  if (purgeStarted) rows.push({ label: "Purge started", value: purgeStarted, testId: "app-deletion-purge-started" });
  if (rows.length === 0) return null;
  return (
    <dl className="flex flex-wrap gap-x-4 gap-y-0.5 text-xs">
      {rows.map((row) => (
        <div key={row.testId} className="flex gap-1.5">
          <dt className="text-ink-muted">{row.label}</dt>
          <dd className="tabular-nums text-ink" data-testid={row.testId}>
            {row.value}
          </dd>
        </div>
      ))}
    </dl>
  );
}

// ── The dialogs ─────────────────────────────────────────────────────────────

export function DeleteAppDialog({
  open,
  project: consoleApp,
  onClose,
  secretsHref,
}: {
  open: boolean;
  project: string;
  onClose: () => void;
  secretsHref?: SecretsHref;
}) {
  // Over a set of apps, the app is the one picked (AppPickerField); alone, the console's.
  const [picked, setPicked] = useState<string | null>(null);
  const fallback = useDefaultMember(consoleApp);
  const project = picked ?? fallback;
  const [typed, setTyped] = useState("");
  const flow = useAppDeletionFlow(project, "schedule", { onDone: () => close(true) });
  const busy = isBusy(flow.state);
  const matches = typed === project;
  const confirming = flow.state.phase === "closed" && flow.refusal === null;

  function close(force = false) {
    if (busy && !force) return;
    flow.reset();
    setTyped("");
    onClose();
  }

  return (
    <Modal open={open} onClose={() => close()} size="md" title={`Delete ${project}?`} closeOnOverlay={false}>
      <div className="space-y-4 text-sm text-ink" data-testid="delete-app-dialog" data-phase={flow.state.phase}>
        {confirming ? (
          <>
            <AppPickerField
              value={project}
              onChange={(app) => {
                setPicked(app);
                setTyped("");
              }}
            />
            <DeleteOutcome project={project} />
            <FormField className="forge-ui">
              <Label>Type {project} to confirm</Label>
              <Input
                value={typed}
                onChange={(event) => setTyped(event.target.value)}
                autoComplete="off"
                spellCheck={false}
                data-testid="delete-app-confirm-input"
              />
            </FormField>
            <GrantNote flow={flow} />
            <div className="flex justify-end gap-2 border-t border-border pt-4">
              <Button variant="outline" size="sm" onClick={() => close()}>
                Cancel
              </Button>
              <Button variant="danger" size="sm" disabled={!matches} onClick={flow.proceed} data-testid="delete-app-proceed">
                {flow.grantUntil !== null && flow.now < flow.grantUntil ? "Delete app" : "Send code"}
              </Button>
            </div>
          </>
        ) : (
          <CodeStep
            flow={flow}
            action="schedule"
            project={project}
            secretsHref={secretsHref}
            onClose={() => close()}
          />
        )}
      </div>
    </Modal>
  );
}

export function CancelAppDeletionDialog({
  open,
  project,
  onClose,
  secretsHref,
}: {
  open: boolean;
  project: string;
  onClose: () => void;
  secretsHref?: SecretsHref;
}) {
  const flow = useAppDeletionFlow(project, "cancel", { onDone: () => close(true) });
  const busy = isBusy(flow.state);
  const confirming = flow.state.phase === "closed" && flow.refusal === null;

  function close(force = false) {
    if (busy && !force) return;
    flow.reset();
    onClose();
  }

  return (
    <Modal open={open} onClose={() => close()} size="md" title={`Cancel the deletion of ${project}?`} closeOnOverlay={false}>
      <div className="space-y-4 text-sm text-ink" data-testid="cancel-app-deletion-dialog" data-phase={flow.state.phase}>
        {confirming ? (
          <>
            <div className="space-y-1.5 text-ink-muted" data-testid="cancel-app-deletion-outcome">
              <p>
                The scheduled deletion is cleared and nothing is purged.{" "}
                <span className="font-mono text-ink">{project}</span> keeps its environments, data, releases, domains and
                secrets.
              </p>
              <p>
                Cancelling does not restart the environments the deletion stopped. They stay stopped until someone starts
                each one from its page.
              </p>
            </div>
            <GrantNote flow={flow} />
            <div className="flex justify-end gap-2 border-t border-border pt-4">
              <Button variant="outline" size="sm" onClick={() => close()}>
                Keep it scheduled
              </Button>
              <Button variant="primary" size="sm" onClick={flow.proceed} data-testid="cancel-app-deletion-proceed">
                {flow.grantUntil !== null && flow.now < flow.grantUntil ? "Cancel deletion" : "Send code"}
              </Button>
            </div>
          </>
        ) : (
          <CodeStep flow={flow} action="cancel" project={project} secretsHref={secretsHref} onClose={() => close()} />
        )}
      </div>
    </Modal>
  );
}

function isBusy(state: StepUpState): boolean {
  return state.phase === "sending" || state.phase === "verifying" || state.phase === "retrying";
}

/** What deleting does, now and after the grace window: the server's own rules. */
function DeleteOutcome({ project }: { project: string }) {
  return (
    <>
      <div className="space-y-1.5" data-testid="delete-app-now">
        <p className="font-medium">Now</p>
        <ul className="list-disc space-y-1 pl-5 text-ink-muted">
          <li>
            Every environment of <span className="font-mono text-ink">{project}</span> stops, and its compute charges end
          </li>
          <li>Deploys, promotions and new environments for it are refused</li>
        </ul>
      </div>
      <div className="space-y-1.5" data-testid="delete-app-purged">
        <p className="font-medium">After {APP_DELETION_GRACE_DAYS} days, purged</p>
        <ul className="list-disc space-y-1 pl-5 text-ink-muted">
          <li>Every environment and its data</li>
          <li>Kept (retained) databases</li>
          <li>Release history and its images</li>
          <li>Custom domains and their certificates</li>
          <li>Secrets</li>
          <li>
            The app itself, which frees the name <span className="font-mono text-ink">{project}</span>
          </li>
        </ul>
      </div>
      <div className="space-y-1.5" data-testid="delete-app-kept">
        <p className="font-medium">Kept</p>
        <ul className="list-disc space-y-1 pl-5 text-ink-muted">
          <li>Activity, audit and spend history</li>
        </ul>
      </div>
      <p className="text-xs text-ink-muted">
        Until the purge starts you can cancel the deletion. Cancelling does not restart the stopped environments.
      </p>
      <Inset icon={Mail} testId="delete-app-code-note">
        To confirm it&apos;s you, we email a one-time code to the address on your account.
      </Inset>
    </>
  );
}

/** A grant from a few minutes ago still holds: no new code is needed. */
function GrantNote({ flow }: { flow: AppDeletionFlow }) {
  if (flow.grantUntil === null || flow.now >= flow.grantUntil) return null;
  return (
    <p className="text-xs text-ink-muted" data-testid="app-step-up-live">
      You confirmed with a code a moment ago. It is good for another{" "}
      <span className="tabular-nums text-ink">{formatCountdown(flow.grantUntil - flow.now)}</span>, so no new code is needed.
    </p>
  );
}

/**
 * The code, then the write, then (when the server refuses) what to do. The
 * Projects page's bulk delete runs one per app (`cancelLabel` "Skip app").
 */
export function CodeStep({
  flow,
  action,
  project,
  secretsHref,
  onClose,
  cancelLabel = "Cancel",
  subject,
}: {
  flow: AppDeletionFlow;
  action: AppDeletionAction;
  project: string;
  secretsHref?: SecretsHref;
  onClose: () => void;
  /** The close button's label while the code is open. */
  cancelLabel?: string;
  /** What the code is for, in words ("these 12 apps"); the project's name by default. */
  subject?: React.ReactNode;
}) {
  const { state, now } = flow;
  const codeId = useId();
  const [code, setCode] = useState("");
  const current = codeOf(state);
  const busy = isBusy(state);
  const verb = action === "schedule" ? "Delete app" : "Cancel deletion";

  // A new code clears the field: the old one no longer works.
  const sentAt = current?.sentAt ?? null;
  useEffect(() => setCode(""), [sentAt]);

  if (state.phase === "closed" && flow.refusal) {
    return <Refusal flow={flow} refusal={flow.refusal} action={action} project={project} secretsHref={secretsHref} onClose={onClose} />;
  }

  return (
    <div className="space-y-4" data-testid="app-step-up">
      <Lead state={state} action={action} project={project} now={now} subject={subject} />

      {(state.phase === "entering" || state.phase === "verifying") && (
        <form
          className="space-y-2"
          id={`${codeId}-form`}
          onSubmit={(event) => {
            event.preventDefault();
            flow.submit(code);
          }}
        >
          <label htmlFor={codeId} className="block text-sm font-medium text-ink">
            Code
          </label>
          <Input
            id={codeId}
            value={code}
            onChange={(event) => setCode(event.target.value)}
            disabled={state.phase === "verifying"}
            autoFocus
            autoComplete="one-time-code"
            spellCheck={false}
            autoCapitalize="characters"
            maxLength={STEP_UP_CODE_LENGTH + 6}
            placeholder={"X".repeat(STEP_UP_CODE_LENGTH)}
            className="font-mono"
            aria-invalid={state.phase === "entering" && state.notice === "invalid"}
            data-testid="app-step-up-code"
          />
          <p className="text-xs text-ink-muted">
            {STEP_UP_CODE_LENGTH} characters. Case, spaces and dashes don&apos;t matter.
          </p>
        </form>
      )}

      <Notice state={state} />

      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-border pt-4">
        {(state.phase === "entering" || state.phase === "verifying") && (
          <ResendButton state={state} now={now} onSend={flow.send} />
        )}
        <span className="flex-1" />
        {state.phase !== "retrying" && (
          <Button variant="outline" size="sm" onClick={onClose} disabled={busy} data-testid="app-step-up-close">
            {state.phase === "failed" ? "Close" : cancelLabel}
          </Button>
        )}
        {(state.phase === "intro" || state.phase === "sending") && (
          <Button variant="primary" size="sm" onClick={flow.send} loading={state.phase === "sending"} disabled={busy} data-testid="app-step-up-send">
            {state.phase === "sending" ? "Sending…" : "Send code"}
          </Button>
        )}
        {(state.phase === "entering" || state.phase === "verifying") && (
          <Button
            type="submit"
            form={`${codeId}-form`}
            variant={action === "schedule" ? "danger" : "primary"}
            size="sm"
            loading={state.phase === "verifying"}
            disabled={busy || !canSubmit(state, code)}
            data-testid="app-step-up-confirm"
          >
            {verb}
          </Button>
        )}
        {(state.phase === "exhausted" || state.phase === "expired") && (
          <Button variant="primary" size="sm" onClick={flow.send} disabled={!canSend(state, now)} data-testid="app-step-up-send">
            <span className="tabular-nums">
              {resendWaitMs(current, now) > 0 ? `Send a new code in ${formatCountdown(resendWaitMs(current, now))}` : "Send a new code"}
            </span>
          </Button>
        )}
      </div>
    </div>
  );
}

/** The sentence at the top of the code step, for its phase. */
function Lead({
  state,
  action,
  project,
  now,
  subject,
}: {
  state: StepUpState;
  action: AppDeletionAction;
  project: string;
  now: number;
  subject?: React.ReactNode;
}) {
  const code = codeOf(state);
  const name = subject ?? <span className="font-mono text-ink">{project}</span>;
  if (state.phase === "failed") {
    return (
      <Inset icon={Lock} testId="app-step-up-failed">
        {state.reason === "forbidden" ? (
          <>{DELETE_APP_NEEDS_ADMIN} No code was sent, and nothing changed.</>
        ) : (
          <>
            This deployment can&apos;t send confirmation codes right now, so {name}{" "}
            {action === "schedule" ? "can't be deleted" : "can't have its deletion cancelled"} here. Nothing changed.
          </>
        )}
      </Inset>
    );
  }
  if (state.phase === "retrying") {
    return (
      <p className="flex items-center gap-2 text-sm text-ink" data-testid="app-step-up-acting">
        <Loader2 className="h-4 w-4 animate-spin text-ink-muted" aria-hidden="true" />
        {action === "schedule" ? "Confirmed. Scheduling the deletion…" : "Confirmed. Cancelling the deletion…"}
      </p>
    );
  }
  if (state.phase === "intro" || (state.phase === "sending" && !code)) {
    return (
      <Inset icon={Lock} testId="app-step-up-intro">
        {action === "schedule" ? "Deleting" : "Cancelling the deletion of"} {name} needs a one-time code, sent to the email on your account. Nothing changes until you enter it.
      </Inset>
    );
  }
  if (!code) return null;
  const expiresIn = codeExpiresInMs(code, now);
  const live = state.phase !== "expired" && state.phase !== "exhausted";
  return (
    <Inset icon={Mail} testId="app-step-up-sent">
      {code.sentTo ? (
        <>
          Sent to <span className="font-mono text-ink">{code.sentTo}</span>.
        </>
      ) : (
        <>A code was sent to the email on your account a moment ago.</>
      )}{" "}
      {live && expiresIn !== null && (
        <>
          It expires in <span className="tabular-nums text-ink">{formatCountdown(expiresIn)}</span>.
        </>
      )}
    </Inset>
  );
}

/** At most one line about the last action on the code. */
function Notice({ state }: { state: StepUpState }) {
  if (state.phase === "intro" && state.notice === "send-failed") {
    return <ErrorLine testId="app-step-up-send-failed">The code could not be sent. Try again.</ErrorLine>;
  }
  if (state.phase === "exhausted") {
    return (
      <ErrorLine testId="app-step-up-exhausted">
        This code has been tried 5 times and can no longer be used. Send a new code to try again.
      </ErrorLine>
    );
  }
  if (state.phase === "expired") {
    return <ErrorLine testId="app-step-up-expired">This code has expired. Send a new code to try again.</ErrorLine>;
  }
  if (state.phase !== "entering" || !state.notice) return null;
  const left = attemptsLeft(state.code);
  const remaining = `${left} ${left === 1 ? "attempt" : "attempts"} left on this code.`;
  switch (state.notice) {
    case "invalid":
      return <ErrorLine testId="app-step-up-invalid">That code was not accepted. {remaining}</ErrorLine>;
    case "network":
      return (
        <ErrorLine testId="app-step-up-network">The code could not be checked: the connection failed. {remaining}</ErrorLine>
      );
    case "send-failed":
      return (
        <ErrorLine testId="app-step-up-send-failed">A new code could not be sent. The one you already have still works.</ErrorLine>
      );
    case "rate-limited":
      // Not an error: the code from a moment ago is in the inbox and good.
      return (
        <p className="text-xs text-ink-muted" data-testid="app-step-up-rate-limited">
          A code was sent less than a minute ago, so no new one was sent. Use the code from that email, or wait a minute and
          send a new one.
        </p>
      );
  }
}

function ResendButton({ state, now, onSend }: { state: StepUpState; now: number; onSend: () => void }) {
  const wait = resendWaitMs(codeOf(state), now);
  return (
    <button
      type="button"
      onClick={onSend}
      disabled={!canSend(state, now)}
      data-testid="app-step-up-resend"
      className="rounded-md px-1 py-1.5 text-xs text-ink-muted transition-colors hover:text-ink disabled:cursor-not-allowed disabled:opacity-60"
    >
      {wait > 0 ? (
        <>
          Send a new code in <span className="tabular-nums">{formatCountdown(wait)}</span>
        </>
      ) : (
        "Send a new code"
      )}
    </button>
  );
}

/** The code was good, and the server still refused: why, and what now. */
function Refusal({
  flow,
  refusal,
  action,
  project,
  secretsHref,
  onClose,
}: {
  flow: AppDeletionFlow;
  refusal: AppDeletionRefusal;
  action: AppDeletionAction;
  project: string;
  secretsHref?: SecretsHref;
  onClose: () => void;
}) {
  const grantLive = flow.grantUntil !== null && flow.now < flow.grantUntil;
  return (
    <div className="space-y-4" data-testid="app-deletion-refusal" data-kind={refusal.kind}>
      {refusal.kind === "environment-step-up" ? (
        <ProtectedEnvironments project={project} action={action} secretsHref={secretsHref} onNavigate={onClose} />
      ) : refusal.kind === "app-step-up" ? (
        <ErrorLine testId="app-deletion-grant-expired">
          Your confirmation ran out before this could be done. Nothing changed. Send a new code to try again.
        </ErrorLine>
      ) : (
        <ErrorLine testId="app-deletion-error">{refusal.text}</ErrorLine>
      )}
      {refusal.kind === "environment-step-up" && grantLive && flow.grantUntil !== null && (
        <p className="text-xs text-ink-muted">
          Your code for <span className="font-mono text-ink">{project}</span> is good for another{" "}
          <span className="tabular-nums text-ink">{formatCountdown(flow.grantUntil - flow.now)}</span>: come back within that
          and no new one is needed for the app.
        </p>
      )}
      <div className="flex justify-end gap-2 border-t border-border pt-4">
        <Button variant="outline" size="sm" onClick={onClose} data-testid="app-deletion-refusal-close">
          Close
        </Button>
        {!(refusal.kind === "message" && refusal.forbidden) && (
          <Button variant="primary" size="sm" onClick={flow.proceed} data-testid="app-deletion-retry">
            {grantLive ? "Try again" : "Send a new code"}
          </Button>
        )}
      </div>
    </div>
  );
}

/** Each protected environment needs its own step-up: the Secrets page's "Confirm to edit". */
function ProtectedEnvironments({
  project,
  action,
  secretsHref,
  onNavigate,
}: {
  project: string;
  action: AppDeletionAction;
  secretsHref?: SecretsHref;
  onNavigate: () => void;
}) {
  const protectedEnvs = useProtectedEnvironments(project, true);
  const names = protectedEnvs.data ?? [];
  return (
    <div className="space-y-2" data-testid="app-deletion-protected">
      <ErrorLine testId="app-deletion-protected-lead">
        {project} has protected environments. Each needs its own confirmation code before the app&apos;s deletion can be{" "}
        {action === "schedule" ? "scheduled" : "cancelled"}. Nothing changed.
      </ErrorLine>
      {names.length > 0 && (
        <ul className="space-y-1 pl-5" data-testid="app-deletion-protected-envs">
          {names.map((name) => (
            <li key={name} className="flex items-center gap-2 text-sm">
              <span className="font-mono text-ink">{name}</span>
              {secretsHref && (
                <Link
                  href={secretsHref(name, project)}
                  onClick={onNavigate}
                  className="text-xs text-primary-ink underline-offset-2 hover:underline"
                  data-testid={`app-deletion-protected-secrets-${name}`}
                >
                  Open its Secrets
                </Link>
              )}
            </li>
          ))}
        </ul>
      )}
      <p className="text-xs text-ink-muted">
        On each one&apos;s Secrets page, choose <span className="text-ink">Confirm to edit</span> and enter the code it emails
        you. Each confirmation lasts 15 minutes. Then try again here.
      </p>
    </div>
  );
}

function Inset({ icon: Icon, testId, children }: { icon: typeof Lock; testId: string; children: React.ReactNode }) {
  // An inset on the modal surface: bg-surface-sunken + border-border/60, never bg-muted.
  return (
    <div data-testid={testId} className="flex gap-2.5 rounded-md border border-border/60 bg-surface-sunken px-3 py-2.5">
      <Icon className="mt-0.5 h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
      <p className="text-xs leading-relaxed text-ink-muted">{children}</p>
    </div>
  );
}

function ErrorLine({ testId, children }: { testId: string; children: React.ReactNode }) {
  return (
    <p role="alert" data-testid={testId} className="flex gap-2 text-xs leading-relaxed text-danger-ink">
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span>{children}</span>
    </p>
  );
}
