// Copyright (c) 2026 Reliant Labs

/**
 * Grant to workflow…: let one workflow use a connection. Two steps, so the
 * admin grants exactly what they reviewed:
 *
 *   1. Pick the workflow: an account workflow (the admin's own saved ones in
 *      the connection's organization, and the ones teammates shared with it),
 *      or a project's workflow file (a project, and the file ListWorkflows
 *      reports for it). An account workflow is first previewed with no
 *      project. When that shows it runs other workflows (`unfrozen_catalog`,
 *      or sub-workflows: runsOtherWorkflows), the project it runs in is asked
 *      for ("Runs in project", the active project at first) and required: the
 *      workflows it runs resolve in that project's catalog, as a run there
 *      would, so the admin picks it rather than inheriting whichever project
 *      happens to be open. A workflow that runs none is previewed and granted
 *      with no project, so an admin with no project can still grant it.
 *   2. Review: the definition the grant binds to (PreviewWorkflowDigest),
 *      with every step that names the connection and its hosts picked out.
 *      Grant sends the digest the admin reviewed (the first one the preview
 *      showed), and the server refuses when the workflow changed since
 *      (`connection_grant_digest_changed`): the dialog then reads it again,
 *      and a version that differs from the one reviewed must be reviewed
 *      again before Grant comes back. Grant stays off while the preview is
 *      loading, failed, or the connection's allowed hosts are not known. A
 *      grant always names the reviewed digest: the server refuses one that
 *      does not (`connection_grant_review_required`), and then the review is
 *      read again.
 *
 * A grant binds one version: editing the workflow, or any workflow it runs,
 * needs a new grant. A workflow that already holds a grant has it replaced.
 */

import { useEffect, useId, useMemo, useState } from "react";
import { toast } from "sonner";

import {
  isReviewRequired,
  isReviewedDigestChanged,
  ownerOrgIdOf,
  runsOtherWorkflows,
  useAccountWorkflowChoices,
  useGrantConnection,
  useProjectWorkflowChoices,
  useWorkflowDigestPreview,
  workflowPrincipalOf,
  type WorkflowTarget,
} from "@/hooks/connection-access-queries";
import { connectionErrorMessage, type Connection } from "@/hooks/connection-queries";
import { useProjects } from "@/hooks/project-queries";
import { useProjectStore } from "@/store/projectStore";
import Button from "../../forge-ui/button";
import Modal from "../../forge-ui/modal";
import {
  collapsedDefinitionsMessage,
  refusedStepsMessage,
  Reveal,
  revealHiddenText,
  ReviewFooter,
  useDefinitionsOpen,
  useReviewedDigest,
  WorkflowDigestReview,
} from "./WorkflowDigestReview";

type Step = "pick" | "review";

const fieldClass =
  "h-9 w-full min-w-0 rounded-md border border-border bg-background px-2 text-ui text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60";

export function GrantWorkflowDialog({
  open,
  onClose,
  connection,
  connectionName,
  allowedHosts,
  memberName,
}: {
  open: boolean;
  onClose: () => void;
  connection: Connection;
  connectionName: string;
  /** The connection's allowed hosts; null while unknown (Grant stays off). */
  allowedHosts: readonly string[] | null;
  /** A teammate's name by user id, for the workflows they shared. */
  memberName: (userId: string) => string | undefined;
}) {
  const ids = useId();
  const { projects } = useProjects();
  const currentProjectId = useProjectStore((s) => s.currentProject?.id);
  const [step, setStep] = useState<Step>("pick");
  const [source, setSource] = useState<"account" | "project">("account");
  const [workflowId, setWorkflowId] = useState("");
  const [projectId, setProjectId] = useState("");
  const [path, setPath] = useState("");
  const [runProjectId, setRunProjectId] = useState("");
  const [target, setTarget] = useState<WorkflowTarget | null>(null);
  const [refused, setRefused] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Reset on every open: a grant is one decision, not a draft.
  useEffect(() => {
    if (!open) return;
    setStep("pick");
    setSource("account");
    setWorkflowId("");
    setProjectId("");
    setPath("");
    setRunProjectId(currentProjectId ?? "");
    setTarget(null);
    setRefused(false);
    setError(null);
    // currentProjectId is read once per open: the run's project is the admin's choice after that.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const listProjectId = currentProjectId || projects[0]?.id;
  const account = useAccountWorkflowChoices(listProjectId, connection.orgId || undefined, open && source === "account");
  const projectFiles = useProjectWorkflowChoices(projectId || undefined, open && source === "project");
  // An account workflow read with no project: whether it runs others, and so needs the project it runs in.
  const probe = useWorkflowDigestPreview(connection, open && source === "account" && workflowId ? { source: "account", workflowId } : null);
  const needsRunProject = probe.isSuccess && runsOtherWorkflows(probe.data);
  const probing = source === "account" && !!workflowId && probe.isLoading;
  const preview = useWorkflowDigestPreview(connection, step === "review" ? target : null);
  const review = useReviewedDigest(preview.data?.digest, target ? JSON.stringify(target) : "");
  const definitionsOpen = useDefinitionsOpen(preview.data?.definitions);
  const grant = useGrantConnection();

  const picked = useMemo<WorkflowTarget | null>(() => {
    if (source === "account") {
      if (!workflowId || probing) return null;
      // The project it runs in is the hint its sub-workflows resolve in; one that runs none needs none.
      if (!needsRunProject) return { source: "account", workflowId };
      return runProjectId ? { source: "account", workflowId, projectId: runProjectId } : null;
    }
    return projectId && path ? { source: "project", projectId, path } : null;
  }, [source, workflowId, projectId, path, runProjectId, probing, needsRunProject]);
  const projectName = (id: string | undefined) => projects.find((p) => p.id === id)?.name ?? "this project";

  const startReview = () => {
    if (!picked) return;
    setTarget(picked);
    setRefused(false);
    setError(null);
    setStep("review");
  };

  const submit = () => {
    const digest = review.reviewed;
    if (!target || !digest) return;
    setError(null);
    grant.mutate(
      {
        connectionId: connection.id,
        ownerOrgId: ownerOrgIdOf(connection),
        workflow: workflowPrincipalOf(target),
        reviewedDigest: digest,
      },
      {
        onSuccess: () => {
          toast.success(`${revealHiddenText(preview.data?.displayName || "The workflow")} may now use ${connectionName}`);
          onClose();
        },
        onError: (err) => {
          if (isReviewedDigestChanged(err) || isReviewRequired(err)) {
            // Read it again: a new version is a new review (review.changed).
            setRefused(true);
            void preview.refetch();
            return;
          }
          setError(connectionErrorMessage(err));
        },
      },
    );
  };

  const canGrant =
    step === "review" &&
    preview.isSuccess &&
    !preview.isError &&
    !preview.isFetching &&
    !!preview.data.digest &&
    !preview.data.unavailableReason &&
    !review.changed &&
    !refused &&
    allowedHosts !== null;

  return (
    <Modal
      open={open}
      onClose={onClose}
      size="lg"
      title={`Grant ${connectionName} to a workflow`}
      description={
        step === "pick"
          ? "The grant binds the workflow's current version. Editing it, or any workflow it runs, needs a new grant."
          : "This is the exact version the grant binds to. Check every step that uses the connection before granting."
      }
      footer={
        step === "pick" ? (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" onClick={startReview} disabled={!picked}>
              Review
            </Button>
          </>
        ) : (
          <ReviewFooter
            warning={preview.isSuccess ? refusedStepsMessage(preview.data.references, allowedHosts, connectionName) : null}
            note={preview.isSuccess ? collapsedDefinitionsMessage(definitionsOpen.collapsed) : null}
          >
            <Button variant="ghost" onClick={() => setStep("pick")} disabled={grant.isPending}>
              Back
            </Button>
            <Button variant="primary" onClick={submit} disabled={!canGrant} loading={grant.isPending}>
              Grant
            </Button>
          </ReviewFooter>
        )
      }
    >
      {step === "pick" ? (
        <div className="space-y-4" data-testid="grant-pick">
          <fieldset className="space-y-2">
            <legend className="text-ui font-medium text-foreground">Workflow</legend>
            <div className="flex flex-wrap gap-x-5 gap-y-1 text-ui text-foreground">
              <label className="flex items-center gap-2">
                <input type="radio" name={`${ids}-source`} checked={source === "account"} onChange={() => setSource("account")} />
                Account workflow
              </label>
              <label className="flex items-center gap-2">
                <input type="radio" name={`${ids}-source`} checked={source === "project"} onChange={() => setSource("project")} />
                Project workflow
              </label>
            </div>
          </fieldset>

          {source === "account" ? (
            <div className="space-y-1.5">
              <label htmlFor={`${ids}-workflow`} className="text-ui text-foreground">
                Saved workflow
              </label>
              <select
                id={`${ids}-workflow`}
                className={fieldClass}
                value={workflowId}
                onChange={(e) => setWorkflowId(e.target.value)}
                disabled={account.isLoading}
              >
                <option value="">{account.isLoading ? "Loading workflows…" : "Choose a workflow"}</option>
                {account.choices.map((choice) => (
                  <option key={choice.workflowId} value={choice.workflowId}>
                    {revealHiddenText(choice.name)}
                    {choice.ownerUserId ? ` (shared by ${memberName(choice.ownerUserId) ?? "a teammate"})` : ""}
                  </option>
                ))}
              </select>
              {!account.isLoading && account.choices.length === 0 && (
                <p className="text-meta text-muted-foreground">No saved workflows yet: save one in the workflow builder, or grant a project workflow.</p>
              )}
              {/* Saved workflows are listed through a project (ListWorkflows); with none, only the shared ones can be. */}
              {projects.length === 0 && (
                <p className="text-meta text-muted-foreground" data-testid="grant-no-project-list">
                  You have no project, so only workflows shared with the organization are listed.
                </p>
              )}
              {probing && (
                <p className="text-meta text-muted-foreground" role="status">
                  Checking whether it runs other workflows…
                </p>
              )}
              {needsRunProject && (
                <>
                  <label htmlFor={`${ids}-run-project`} className="block pt-2 text-ui text-foreground">
                    Runs in project
                  </label>
                  <select id={`${ids}-run-project`} className={fieldClass} value={runProjectId} onChange={(e) => setRunProjectId(e.target.value)}>
                    <option value="">Choose a project</option>
                    {projects.map((p) => (
                      <option key={p.id} value={p.id}>
                        {revealHiddenText(p.name)}
                      </option>
                    ))}
                  </select>
                  <p className="text-meta text-muted-foreground" data-testid="grant-run-project-hint">
                    {projects.length > 0
                      ? "It runs other workflows: they are read from this project, as a run there reads them, and the grant covers those versions."
                      : "It runs other workflows, which are fixed only inside a project. Create a project to grant it."}
                  </p>
                </>
              )}
            </div>
          ) : (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <label htmlFor={`${ids}-project`} className="text-ui text-foreground">
                  Project
                </label>
                <select
                  id={`${ids}-project`}
                  className={fieldClass}
                  value={projectId}
                  onChange={(e) => {
                    setProjectId(e.target.value);
                    setPath("");
                  }}
                >
                  <option value="">Choose a project</option>
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {revealHiddenText(p.name)}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1.5">
                <label htmlFor={`${ids}-file`} className="text-ui text-foreground">
                  Workflow file
                </label>
                <select
                  id={`${ids}-file`}
                  className={fieldClass}
                  value={projectFiles.choices.some((c) => c.path === path) ? path : ""}
                  onChange={(e) => setPath(e.target.value)}
                  disabled={!projectId || projectFiles.isLoading}
                >
                  <option value="">{projectFiles.isLoading ? "Loading…" : "Choose a workflow"}</option>
                  {projectFiles.choices.map((choice) => (
                    <option key={choice.path} value={choice.path}>
                      {revealHiddenText(choice.name)}
                    </option>
                  ))}
                </select>
              </div>
              {path && (
                <p className="text-meta text-muted-foreground sm:col-span-2" data-testid="grant-path">
                  File:{" "}
                  <code className="font-mono text-foreground">
                    <Reveal text={path} />
                  </code>
                </p>
              )}
              {projectId && !projectFiles.isLoading && projectFiles.choices.length === 0 && (
                <p className="text-meta text-muted-foreground sm:col-span-2">This project has no workflow files to grant.</p>
              )}
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-3" data-testid="grant-review">
          {(review.changed || refused) && (
            <div role="alert" className="space-y-2 rounded-md border border-warning-border px-3 py-2 text-ui text-foreground" data-testid="grant-changed">
              <p>
                {review.changed
                  ? "The workflow changed while you were reviewing it. Below is its new version: review it again before granting."
                  : "The workflow changed while you were reviewing it, so it was not granted. Read it again before granting."}
              </p>
              <Button
                variant="outline"
                size="sm"
                disabled={preview.isFetching || !preview.isSuccess}
                onClick={() => {
                  if (review.changed) review.accept();
                  else void preview.refetch();
                  setRefused(false);
                }}
              >
                {review.changed ? "I have reviewed the new version" : "Read it again"}
              </Button>
            </div>
          )}
          {target?.source === "account" && target.projectId && (
            <p className="text-meta text-muted-foreground" data-testid="grant-run-project">
              Sub-workflows resolved from project{" "}
              <span className="font-medium text-foreground">
                <Reveal text={projectName(target.projectId)} />
              </span>
            </p>
          )}
          {error && (
            <p role="alert" className="text-ui text-destructive-ink">
              Could not grant: {error}
            </p>
          )}
          <WorkflowDigestReview
            preview={preview.data}
            isLoading={preview.isLoading}
            error={preview.error}
            connectionName={connectionName}
            allowedHosts={allowedHosts}
            definitionsOpen={definitionsOpen}
          />
        </div>
      )}
    </Modal>
  );
}
