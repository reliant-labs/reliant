// Copyright (c) 2026 Reliant Labs

/**
 * DELETE SEVERAL ROWS of the Projects page at once: the selected projects and
 * app-only apps (which rows qualify, and the words: services/projects/bulkDelete.ts).
 *
 *   confirm   what is deleted, by kind, what can be undone for 7 days, and
 *             the count (or "delete") typed to confirm;
 *   running   projects go out DeleteProject by DeleteProject, at most
 *             PROJECT_DELETE_CONCURRENCY at a time. Two or more apps share
 *             ONE emailed code (the batch step-up, BeginAppsStepUp; up to
 *             APP_BATCH_MAX apps a code), then go out ScheduleAppDeletion by
 *             ScheduleAppDeletion under it, APP_DELETE_CONCURRENCY at a time.
 *             A control plane without the batch step-up (Unimplemented) gets
 *             the per-app flow instead: one code per app, one app after
 *             another, an app grant still live in this tab writing at once.
 *             Either way a refusal (a protected environment, the grant
 *             running out, not an admin) is that app's failure, and the rest
 *             go on;
 *   done      "52 deleted, 1 failed: <reason>", each row's result, and Retry
 *             for what failed or was skipped.
 *
 * Nothing is refreshed per item: the catalog, project, tag and group reads
 * (and, after an app, its deletion reads) are invalidated once, when the run
 * ends.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, AppWindow, Check, Circle, FolderGit2, Loader2, Mail, MinusCircle } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { FormField } from "@/components/forge-ui/form";
import Input from "@/components/forge-ui/input";
import Label from "@/components/forge-ui/label";
import Modal from "@/components/forge-ui/modal";
import {
  invalidateAfterAppDeletionWrite,
  useAppBatchDeletionFlow,
  useAppDeletionFlow,
  useScheduleAppDeletionInBatch,
} from "@/hooks/forge-app-deletion-queries";
import { projectGroupServiceKeys } from "@/hooks/project-group-service-hooks_gen";
import { projectServiceKeys } from "@/hooks/project-service-hooks_gen";
import { cn } from "@/lib/utils";
import { DELETE_APP_NEEDS_ADMIN } from "@/services/forge/appDeletion";
import {
  APP_DELETE_CONCURRENCY,
  PROJECT_DELETE_CONCURRENCY,
  appRefusalReason,
  batchBeginReason,
  batchDeleteReason,
  batchesOf,
  bulkSummary,
  bulkTally,
  confirmationAccepted,
  failureReason,
  forEachBounded,
  restoreNote,
  retryTargets,
  type BulkOutcome,
  type BulkTarget,
} from "@/services/projects/bulkDelete";
import { useProjectStore } from "@/store/projectStore";

import { CodeStep } from "../Forge/Overview/AppDeletion";

type Phase = "confirm" | "running" | "done";

export interface BulkDeleteDialogProps {
  open: boolean;
  /** The rows to delete: only ones the person may (bulkSelectionOf's `deletable`). */
  targets: BulkTarget[];
  onClose: () => void;
  /** A run ended: the keys it deleted, for the page to drop from its selection. */
  onFinished?: (deletedKeys: string[]) => void;
}

const STOPPED = "Stopped before its code was entered.";
const SKIPPED = "Skipped: no code entered.";
const NO_CODES = "Confirmation codes can't be sent right now.";

/**
 * Whether this tab learnt the control plane has no batch step-up (an older
 * one answered Unimplemented): later batches go straight to a code per app.
 * A reload asks again.
 */
let batchStepUpMissing = false;

/** For tests: forget what the control plane answered. */
export function forgetBatchStepUpSupport(): void {
  batchStepUpMissing = false;
}

function countLabel(projects: number, apps: number): string {
  const parts: string[] = [];
  if (projects > 0) parts.push(`${projects} ${projects === 1 ? "project" : "projects"}`);
  if (apps > 0) parts.push(`${apps} ${apps === 1 ? "app" : "apps"}`);
  return parts.join(" and ");
}

export function BulkDeleteDialog({ open, targets, onClose, onFinished }: BulkDeleteDialogProps) {
  const queryClient = useQueryClient();
  const deleteProject = useProjectStore((state) => state.deleteProject);
  const beginProjectDeletionBatch = useProjectStore((state) => state.beginProjectDeletionBatch);
  const [phase, setPhase] = useState<Phase>("confirm");
  const [typed, setTyped] = useState("");
  const [outcomes, setOutcomes] = useState<Record<string, BulkOutcome>>({});
  const [appQueue, setAppQueue] = useState<BulkTarget[]>([]);
  // The apps waiting on a batch step-up, a group per code.
  const [appGroups, setAppGroups] = useState<BulkTarget[][]>([]);
  const [appTotal, setAppTotal] = useState(0);
  const [projectsRunning, setProjectsRunning] = useState(false);
  const [appBusy, setAppBusy] = useState(false);
  // The batch every write since the last open belongs to; a reopen starts another.
  const run = useRef(0);

  const projects = useMemo(() => targets.filter((t) => t.kind === "project"), [targets]);
  const apps = useMemo(() => targets.filter((t) => t.kind === "app"), [targets]);

  // Every open starts at the confirmation.
  useEffect(() => {
    if (!open) return;
    run.current += 1;
    setPhase("confirm");
    setTyped("");
    setOutcomes({});
    setAppQueue([]);
    setAppGroups([]);
    setAppTotal(0);
    setProjectsRunning(false);
    setAppBusy(false);
  }, [open]);

  const record = useCallback((key: string, outcome: BulkOutcome) => {
    setOutcomes((prev) => ({ ...prev, [key]: outcome }));
  }, []);

  const start = useCallback(
    (batch: BulkTarget[]) => {
      const id = run.current;
      const batchProjects = batch.filter((t) => t.kind === "project");
      const batchApps = batch.filter((t) => t.kind === "app");
      setOutcomes((prev) => {
        const next = { ...prev };
        for (const t of batch) next[t.key] = { status: "pending" };
        return next;
      });
      // One app keeps the per-app flow: it may hold a live grant already.
      const batched = batchApps.length > 1 && !batchStepUpMissing;
      setAppGroups(batched ? batchesOf(batchApps) : []);
      setAppQueue(batched ? [] : batchApps);
      setAppTotal(batchApps.length);
      setProjectsRunning(batchProjects.length > 0);
      setPhase("running");
      if (batchProjects.length === 0) return;
      const finishBatch = beginProjectDeletionBatch(batchProjects.map((t) => t.id));
      void forEachBounded(batchProjects, PROJECT_DELETE_CONCURRENCY, async (t) => {
        if (id !== run.current) return;
        record(t.key, { status: "running" });
        try {
          await deleteProject(t.id, { quiet: true, deferReplacement: true });
          record(t.key, { status: "deleted" });
        } catch (err) {
          record(t.key, { status: "failed", reason: failureReason(err) });
        }
      }).then(async () => {
        await finishBatch();
        if (id === run.current) setProjectsRunning(false);
      });
    },
    [deleteProject, beginProjectDeletionBatch, record],
  );

  // The run ends when every project has answered and no app is waiting: refresh once.
  useEffect(() => {
    if (phase !== "running" || projectsRunning || appQueue.length > 0 || appGroups.length > 0) return;
    setPhase("done");
    const done = targets.filter((t) => outcomes[t.key]?.status === "deleted");
    void queryClient.invalidateQueries({ queryKey: projectServiceKeys.all });
    void queryClient.invalidateQueries({ queryKey: projectGroupServiceKeys.all });
    if (done.some((t) => t.kind === "app")) invalidateAfterAppDeletionWrite(queryClient);
    onFinished?.(done.map((t) => t.key));
  }, [phase, projectsRunning, appQueue.length, appGroups.length, targets, outcomes, queryClient, onFinished]);

  const onAppResult = useCallback(
    (key: string, outcome: BulkOutcome) => {
      record(key, outcome);
      setAppBusy(false);
      setAppQueue((queue) => (queue[0]?.key === key ? queue.slice(1) : queue));
    },
    [record],
  );

  const stopApps = useCallback(() => {
    setOutcomes((prev) => {
      const next = { ...prev };
      for (const t of [...appQueue, ...appGroups.flat()]) next[t.key] = { status: "skipped", reason: STOPPED };
      return next;
    });
    setAppQueue([]);
    setAppGroups([]);
    setAppBusy(false);
  }, [appQueue, appGroups]);

  const onGroupDone = useCallback(() => {
    setAppBusy(false);
    setAppGroups((groups) => groups.slice(1));
  }, []);

  // An older control plane: every app still waiting asks for its own code.
  const onBatchUnsupported = useCallback(() => {
    batchStepUpMissing = true;
    setAppBusy(false);
    setAppQueue((queue) => [...queue, ...appGroups.flat()]);
    setAppGroups([]);
  }, [appGroups]);

  const busy = projectsRunning || appBusy;
  const close = () => {
    if (busy) return;
    if (phase === "running") stopApps();
    onClose();
  };

  const accepted = confirmationAccepted(typed, targets.length);
  const retry = retryTargets(targets, outcomes);
  const current = appQueue[0];
  const group = appGroups[0];
  const appsWaiting = appQueue.length > 0 || appGroups.length > 0;
  const title =
    phase === "confirm" ? `Delete ${countLabel(projects.length, apps.length)}?` : phase === "running" ? "Deleting…" : "Delete finished";

  return (
    <Modal open={open} onClose={close} size="md" title={title} closeOnOverlay={false}>
      <div className="space-y-4 text-ui text-foreground" data-testid="bulk-delete-dialog" data-phase={phase}>
        {phase === "confirm" ? (
          <Confirm
            projects={projects}
            apps={apps}
            typed={typed}
            onType={setTyped}
            accepted={accepted}
            onCancel={close}
            onConfirm={() => start(targets)}
          />
        ) : (
          <>
            <p role="status" aria-live="polite" className="text-ui font-medium" data-testid="bulk-delete-summary">
              {bulkSummary(targets, outcomes)}
            </p>
            {group && (
              <BatchAppsStep
                key={`${run.current}:${group[0].key}`}
                targets={group}
                onResult={record}
                onBusy={setAppBusy}
                onUnsupported={onBatchUnsupported}
                onDone={onGroupDone}
              />
            )}
            {!group && current && (
              <BatchAppStep
                key={`${run.current}:${current.key}`}
                target={current}
                index={appTotal - appQueue.length + 1}
                total={appTotal}
                onResult={onAppResult}
                onBusy={setAppBusy}
              />
            )}
            <Results targets={targets} outcomes={outcomes} />
            <div className="flex flex-wrap justify-end gap-2 border-t border-border pt-4">
              {phase === "running" && appsWaiting && (
                <Button variant="ghost" size="sm" onClick={stopApps} disabled={appBusy} data-testid="bulk-delete-stop">
                  Stop deleting apps
                </Button>
              )}
              {phase === "done" && retry.length > 0 && (
                <Button variant="outline" size="sm" onClick={() => start(retry)} data-testid="bulk-delete-retry">
                  Retry {retry.length} failed
                </Button>
              )}
              <Button variant={phase === "done" ? "primary" : "outline"} size="sm" onClick={close} disabled={busy} data-testid="bulk-delete-close">
                {phase === "done" ? "Done" : "Close"}
              </Button>
            </div>
          </>
        )}
      </div>
    </Modal>
  );
}

function Confirm({
  projects,
  apps,
  typed,
  onType,
  accepted,
  onCancel,
  onConfirm,
}: {
  projects: BulkTarget[];
  apps: BulkTarget[];
  typed: string;
  onType: (value: string) => void;
  accepted: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const count = projects.length + apps.length;
  return (
    <form
      className="space-y-4"
      onSubmit={(event) => {
        event.preventDefault();
        if (accepted) onConfirm();
      }}
    >
      <div className="space-y-1.5 text-muted-foreground" data-testid="bulk-delete-restore">
        {restoreNote(projects.length, apps.length).map((line) => (
          <p key={line}>{line}</p>
        ))}
      </div>
      {projects.length > 0 && <TargetList label="Projects" icon={FolderGit2} targets={projects} testId="bulk-delete-projects" />}
      {apps.length > 0 && <TargetList label="Apps" icon={AppWindow} targets={apps} testId="bulk-delete-apps" />}
      {apps.length > 0 && (
        <div className="flex gap-2.5 rounded-md border border-border/60 bg-background px-3 py-2.5" data-testid="bulk-delete-codes-note">
          <Mail className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <p className="text-meta text-muted-foreground">
            <CodesNote apps={apps.length} /> An app with a protected environment also needs that environment confirmed on its
            Secrets page; it is reported, not skipped.
          </p>
        </div>
      )}
      <FormField>
        <Label>
          Type <span className="font-mono">{count}</span> or <span className="font-mono">delete</span> to confirm
        </Label>
        <Input
          value={typed}
          onChange={(event) => onType(event.target.value)}
          autoComplete="off"
          spellCheck={false}
          data-testid="bulk-delete-confirm-input"
        />
      </FormField>
      <div className="flex justify-end gap-2 border-t border-border pt-4">
        <Button type="button" variant="outline" size="sm" onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" variant="danger" size="sm" disabled={!accepted} data-testid="bulk-delete-proceed">
          Delete {count}
        </Button>
      </div>
    </form>
  );
}

function TargetList({ label, icon: Icon, targets, testId }: { label: string; icon: typeof FolderGit2; targets: BulkTarget[]; testId: string }) {
  return (
    <div className="space-y-1.5">
      <p className="text-ui font-medium">
        {label} <span className="text-meta tabular-nums text-muted-foreground">{targets.length}</span>
      </p>
      <ul className="max-h-40 overflow-y-auto rounded-md border border-border/60 bg-background px-3 py-1.5" data-testid={testId}>
        {targets.map((t) => (
          <li key={t.key} className="flex items-center gap-2 py-0.5">
            <Icon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="truncate">{t.name}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** How many codes the apps will take, as this tab knows the control plane. */
function CodesNote({ apps }: { apps: number }) {
  if (apps === 1) return <>The app needs a confirmation code, emailed to you; none if you confirmed it in the last 15 minutes.</>;
  if (batchStepUpMissing) {
    return (
      <>
        Each app needs its own confirmation code, emailed to you as its turn comes: {apps} codes, one app at a time. An app you
        confirmed in the last 15 minutes needs none.
      </>
    );
  }
  const codes = batchesOf(Array.from({ length: apps })).length;
  return (
    <>
      {codes === 1 ? `One confirmation code, emailed to you, covers all ${apps} apps.` : `${codes} confirmation codes, emailed to you, cover the ${apps} apps (up to 100 apps a code).`}
    </>
  );
}

/**
 * Apps sharing one code: the batch step-up (useAppBatchDeletionFlow), asked
 * for at once, then every app's deletion under it, APP_DELETE_CONCURRENCY at
 * a time, each reported as it answers. Begin refusing the whole batch fails
 * every app with why; Unimplemented hands the apps back to the per-app flow.
 */
function BatchAppsStep({
  targets,
  onResult,
  onBusy,
  onUnsupported,
  onDone,
}: {
  targets: BulkTarget[];
  onResult: (key: string, outcome: BulkOutcome) => void;
  onBusy: (busy: boolean) => void;
  onUnsupported: () => void;
  onDone: () => void;
}) {
  const scheduleInBatch = useScheduleAppDeletionInBatch();
  const projects = useMemo(() => targets.map((t) => t.id), [targets]);
  const finished = useRef(false);
  const finish = useCallback(
    (outcome?: (t: BulkTarget) => BulkOutcome) => {
      if (finished.current) return;
      finished.current = true;
      if (outcome) for (const t of targets) onResult(t.key, outcome(t));
      onDone();
    },
    [targets, onResult, onDone],
  );
  const onVerified = useCallback(
    async (batchId: string) => {
      for (const t of targets) onResult(t.key, { status: "running" });
      await forEachBounded(targets, APP_DELETE_CONCURRENCY, async (t) => {
        try {
          await scheduleInBatch(t.id, batchId);
          onResult(t.key, { status: "deleted" });
        } catch (err) {
          onResult(t.key, { status: "failed", reason: batchDeleteReason(err) });
        }
      });
      finish();
    },
    [targets, onResult, scheduleInBatch, finish],
  );
  const onRefused = useCallback((err: unknown) => finish(() => ({ status: "failed", reason: batchBeginReason(err) })), [finish]);
  const onMissing = useCallback(() => {
    if (finished.current) return;
    finished.current = true;
    onUnsupported();
  }, [onUnsupported]);
  const flow = useAppBatchDeletionFlow(projects, { onVerified, onUnsupported: onMissing, onRefused });
  const { state, proceed, send, now, waitUntil } = flow;

  const started = useRef(false);
  useEffect(() => {
    if (started.current) return;
    started.current = true;
    proceed();
  }, [proceed]);
  // The code is asked for once, at the start; a resend is the person's.
  const sent = useRef(false);
  useEffect(() => {
    if (state.phase !== "intro" || state.notice !== null || sent.current) return;
    sent.current = true;
    send();
  }, [state, send]);
  useEffect(() => {
    if (state.phase === "failed") finish(() => ({ status: "failed", reason: state.reason === "forbidden" ? DELETE_APP_NEEDS_ADMIN : NO_CODES }));
  }, [state, finish]);

  const busy = state.phase === "sending" || state.phase === "verifying" || state.phase === "retrying";
  useEffect(() => onBusy(busy), [busy, onBusy]);

  const subject = `these ${targets.length} apps`;
  return (
    <section className="space-y-3 rounded-md border border-border/60 bg-background px-3 py-3" aria-label="Confirm deleting the apps" data-testid="bulk-delete-batch-step">
      <p className="text-ui font-medium">One code for {targets.length} apps</p>
      {waitUntil !== null && now < waitUntil && (
        <p className="text-meta text-muted-foreground" data-testid="bulk-delete-batch-wait">
          A code went out less than a minute ago, for other apps. This one is asked for in {Math.ceil((waitUntil - now) / 1000)}s.
        </p>
      )}
      <CodeStep
        flow={flow}
        action="schedule"
        project={projects[0] ?? ""}
        subject={subject}
        onClose={() => finish(() => ({ status: "skipped", reason: SKIPPED }))}
        cancelLabel="Skip apps"
      />
    </section>
  );
}

/**
 * One app's turn: its deletion flow (hooks/forge-app-deletion-queries.ts),
 * started at once. A live grant writes straight away; otherwise its code is
 * sent and the code step shows. Its end, whatever it is, is reported once.
 */
function BatchAppStep({
  target,
  index,
  total,
  onResult,
  onBusy,
}: {
  target: BulkTarget;
  index: number;
  total: number;
  onResult: (key: string, outcome: BulkOutcome) => void;
  onBusy: (busy: boolean) => void;
}) {
  const reported = useRef(false);
  const report = useCallback(
    (outcome: BulkOutcome) => {
      if (reported.current) return;
      reported.current = true;
      onResult(target.key, outcome);
    },
    [onResult, target.key],
  );
  const onDone = useCallback(() => report({ status: "deleted" }), [report]);
  const flow = useAppDeletionFlow(target.id, "schedule", { onDone, invalidate: false });
  const { state, refusal, proceed, send } = flow;

  const started = useRef(false);
  useEffect(() => {
    if (started.current) return;
    started.current = true;
    proceed();
  }, [proceed]);

  // The code is sent once, as the app's turn comes; a resend is the person's.
  const sent = useRef(false);
  useEffect(() => {
    if (state.phase !== "intro" || state.notice !== null || sent.current) return;
    sent.current = true;
    send();
  }, [state, send]);

  useEffect(() => {
    if (state.phase === "closed" && refusal) report({ status: "failed", reason: appRefusalReason(refusal) });
    else if (state.phase === "failed") {
      report({
        status: "failed",
        reason: state.reason === "forbidden" ? DELETE_APP_NEEDS_ADMIN : "Confirmation codes can't be sent right now.",
      });
    }
  }, [state, refusal, report]);

  const busy = state.phase === "sending" || state.phase === "verifying" || state.phase === "retrying";
  useEffect(() => onBusy(busy), [busy, onBusy]);

  return (
    <section className="space-y-3 rounded-md border border-border/60 bg-background px-3 py-3" aria-label={`Confirm deleting ${target.name}`} data-testid="bulk-delete-app-step" data-app={target.id}>
      <p className="text-ui font-medium">
        App {index} of {total}: <span className="font-mono">{target.name}</span>
      </p>
      <CodeStep flow={flow} action="schedule" project={target.id} onClose={() => report({ status: "skipped", reason: SKIPPED })} cancelLabel="Skip app" />
    </section>
  );
}

function Results({ targets, outcomes }: { targets: BulkTarget[]; outcomes: Readonly<Record<string, BulkOutcome>> }) {
  const tally = bulkTally(targets, outcomes);
  // Failures first, so a long batch's problems are not below the fold.
  const ordered = useMemo(() => {
    const rank = (t: BulkTarget) => {
      const s = outcomes[t.key]?.status;
      return s === "failed" ? 0 : s === "skipped" ? 1 : 2;
    };
    return [...targets].sort((a, b) => rank(a) - rank(b));
  }, [targets, outcomes]);
  if (targets.length === 0) return null;
  return (
    <ul
      className="max-h-64 divide-y divide-border-subtle overflow-y-auto rounded-md border border-border/60 bg-background"
      data-testid="bulk-delete-results"
      aria-label={`${tally.deleted} of ${targets.length} deleted`}
    >
      {ordered.map((t) => (
        <ResultRow key={t.key} target={t} outcome={outcomes[t.key] ?? { status: "pending" }} />
      ))}
    </ul>
  );
}

function ResultRow({ target, outcome }: { target: BulkTarget; outcome: BulkOutcome }) {
  return (
    <li className="flex items-start gap-2 px-3 py-1.5" data-testid="bulk-delete-result" data-key={target.key} data-status={outcome.status}>
      <OutcomeIcon outcome={outcome} />
      <div className="min-w-0 flex-1">
        <p className="flex items-center gap-1.5">
          <span className="truncate">{target.name}</span>
          <span className="text-meta text-muted-foreground">{target.kind === "app" ? "app" : "project"}</span>
        </p>
        {(outcome.status === "failed" || outcome.status === "skipped") && (
          <p className={cn("text-meta", outcome.status === "failed" ? "text-destructive" : "text-muted-foreground")}>{outcome.reason}</p>
        )}
      </div>
    </li>
  );
}

function OutcomeIcon({ outcome }: { outcome: BulkOutcome }) {
  const cls = "mt-0.5 h-3.5 w-3.5 shrink-0";
  switch (outcome.status) {
    case "deleted":
      return <Check className={cn(cls, "text-success")} aria-label="Deleted" />;
    case "failed":
      return <AlertTriangle className={cn(cls, "text-destructive")} aria-label="Failed" />;
    case "skipped":
      return <MinusCircle className={cn(cls, "text-muted-foreground")} aria-label="Skipped" />;
    case "running":
      return <Loader2 className={cn(cls, "animate-spin text-muted-foreground")} aria-label="Deleting" />;
    case "pending":
      return <Circle className={cn(cls, "text-muted-foreground")} aria-label="Waiting" />;
  }
}
