// Copyright (c) 2026 Reliant Labs

/**
 * Grant to workflow…: let one workflow use a connection. Two steps, so the
 * admin grants exactly what they reviewed:
 *
 *   1. Pick the workflow: an account workflow (the admin's own saved ones in
 *      the connection's organization, and the ones teammates shared with it),
 *      or a project's workflow file (a project, and the file's path).
 *   2. Review: the definition the grant binds to (PreviewWorkflowDigest),
 *      with every step that names the connection and its hosts picked out.
 *      Grant sends the reviewed digest, and the server refuses when the
 *      workflow changed since (GRANT_DIGEST_CHANGED): the dialog then reads
 *      it again for another review.
 *
 * A grant binds one version: editing the workflow, or any workflow it runs,
 * needs a new grant. A workflow that already holds a grant has it replaced.
 */

import { useEffect, useId, useMemo, useState } from "react";
import { toast } from "sonner";

import {
  isGrantDigestChanged,
  ownerOrgIdOf,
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
import { WorkflowDigestReview } from "./WorkflowDigestReview";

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
  allowedHosts: readonly string[];
  /** A teammate's name by user id, for the workflows they shared. */
  memberName: (userId: string) => string | undefined;
}) {
  const ids = useId();
  const [step, setStep] = useState<Step>("pick");
  const [source, setSource] = useState<"account" | "project">("account");
  const [workflowId, setWorkflowId] = useState("");
  const [projectId, setProjectId] = useState("");
  const [path, setPath] = useState("");
  const [target, setTarget] = useState<WorkflowTarget | null>(null);
  const [changed, setChanged] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Reset on every open: a grant is one decision, not a draft.
  useEffect(() => {
    if (!open) return;
    setStep("pick");
    setSource("account");
    setWorkflowId("");
    setProjectId("");
    setPath("");
    setTarget(null);
    setChanged(false);
    setError(null);
  }, [open]);

  const { projects } = useProjects();
  const currentProjectId = useProjectStore((s) => s.currentProject?.id);
  const listProjectId = currentProjectId || projects[0]?.id;
  const account = useAccountWorkflowChoices(listProjectId, connection.orgId || undefined, open && source === "account");
  const projectFiles = useProjectWorkflowChoices(projectId || undefined, open && source === "project");
  const preview = useWorkflowDigestPreview(connection, step === "review" ? target : null);
  const grant = useGrantConnection();

  const picked = useMemo<WorkflowTarget | null>(() => {
    if (source === "account") return workflowId ? { source: "account", workflowId } : null;
    return projectId && path.trim() ? { source: "project", projectId, path: path.trim() } : null;
  }, [source, workflowId, projectId, path]);

  const review = () => {
    if (!picked) return;
    setTarget(picked);
    setChanged(false);
    setError(null);
    setStep("review");
  };

  const submit = () => {
    const digest = preview.data?.digest;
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
          toast.success(`${preview.data?.displayName || "The workflow"} may now use ${connectionName}`);
          onClose();
        },
        onError: (err) => {
          if (isGrantDigestChanged(err)) {
            setChanged(true);
            void preview.refetch();
            return;
          }
          setError(connectionErrorMessage(err));
        },
      },
    );
  };

  const canGrant = step === "review" && !!preview.data?.digest && !preview.data.unavailableReason && !preview.isFetching;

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
            <Button variant="primary" onClick={review} disabled={!picked}>
              Review
            </Button>
          </>
        ) : (
          <>
            <Button variant="ghost" onClick={() => setStep("pick")} disabled={grant.isPending}>
              Back
            </Button>
            <Button variant="primary" onClick={submit} disabled={!canGrant} loading={grant.isPending}>
              Grant
            </Button>
          </>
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
                    {choice.name}
                    {choice.ownerUserId ? ` (shared by ${memberName(choice.ownerUserId) ?? "a teammate"})` : ""}
                  </option>
                ))}
              </select>
              {!account.isLoading && account.choices.length === 0 && (
                <p className="text-meta text-muted-foreground">No saved workflows yet: save one in the workflow builder, or grant a project workflow.</p>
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
                      {p.name}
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
                      {choice.name}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1.5 sm:col-span-2">
                <label htmlFor={`${ids}-path`} className="text-ui text-foreground">
                  Path in the project
                </label>
                <input
                  id={`${ids}-path`}
                  className={`${fieldClass} font-mono`}
                  value={path}
                  onChange={(e) => setPath(e.target.value)}
                  placeholder=".reliant/workflows/crm-sync.yaml"
                  disabled={!projectId}
                  spellCheck={false}
                />
                <p className="text-meta text-muted-foreground">Relative to the project root. The review shows the file it found.</p>
              </div>
            </div>
          )}
        </div>
      ) : (
        <div className="space-y-3" data-testid="grant-review">
          {changed && (
            <p role="alert" className="rounded-md border border-border px-3 py-2 text-ui text-foreground" data-testid="grant-changed">
              The workflow changed while you were reviewing it. This is its new version: review it again before granting.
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
          />
        </div>
      )}
    </Modal>
  );
}
