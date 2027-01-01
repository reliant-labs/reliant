// Copyright (c) 2025 Reliant Labs

/**
 * STOP / START / DELETE for a HOSTED environment, in the env page header.
 *
 * Only rendered for environments the control plane places (persistent,
 * preview): local and self-managed environments have nothing here for it to
 * stop.
 *
 * WHO MAY (orgAuthority.ts, D19): Stop and Start need deploy:write on the
 * environment, which a member may hold bound to it, so they are never
 * disabled on the role alone. Delete needs an org owner or admin, so the menu
 * item is disabled for a known member. Either way the server decides, and a
 * PermissionDenied is shown inline, in words. While the organization is
 * suspended nobody in it can stop or start, so neither shows.
 *
 * START is not confirmed — it only costs what the plan already allows — but it
 * can be REFUSED (billing), and that refusal is shown verbatim, inline, not as
 * a generic toast. STOP gets a confirm that says what keeps billing: storage
 * (D16). Both say what a stop does to a database's restore points: the backup
 * window runs on while it is stopped, and the clean-up runs at the start. DELETE (DeleteEnvironmentDialog.tsx) needs the environment name
 * typed, says what is deleted and what is kept, and asks whether to keep the
 * databases.
 *
 * WAKE NOW shows only while something is ASLEEP (scale-to-zero: the platform
 * scaled it to zero because nothing used it). It is not confirmed: a wake
 * changes no declared state and runs only what the environment was already
 * allowed to run, so a member may wake. It never lifts a higher hold (an
 * owner's stop, billing, an expired unclaimed preview): the control plane
 * refuses those, so the button is disabled and says which hold and what does
 * lift it, and a refusal that still comes back is shown verbatim, inline.
 * A sleeping DATABASE counts as asleep (a database sleeps on its own clock, so
 * it can be the only thing asleep): the wake covers it, and says it takes
 * about a minute.
 */

import { useState } from "react";
import { MoreHorizontal, Play, Square, Sunrise, Trash2 } from "lucide-react";

import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import Modal from "@/components/forge-ui/modal";
import Button from "@/components/forge-ui/button";
import { useCheckDeployCapacity } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { DeployCapacityCode } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { useSetEnvironmentRunState, useWakeEnvironment } from "@/hooks/forge-queries";
import { useOrgScope } from "@/lib/orgScope";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";

import { useObsReadOnly } from "../Observability/obsReadOnly";
import { DELETE_ENV_NEEDS_ADMIN, refusalText, useOrgAuthority, useStartNeedsEmail } from "../orgAuthority";
import { asleepWorkloads, databasesBeingWoken, environmentOrgSuspended, environmentStopped, wakeActionTitle, wakeBlockedReason, wakeOutcomeText } from "../runStateVocabulary";
import { DeleteEnvironmentDialog } from "./DeleteEnvironmentDialog";

export { DeleteEnvironmentDialog };

const stopNeeds = (envName: string) => `Stopping or starting ${envName} needs deploy:write on it.`;
const wakeNeeds = (envName: string) => `Waking ${envName} needs access to it.`;

export function EnvLifecycleControls({
  environmentId,
  envName,
  project = "",
  status,
  onDeleted,
  onManageDomains,
}: {
  environmentId: string;
  envName: string;
  /** The forge project (app) the environment belongs to. */
  project?: string;
  /** Opens the Domains page: a bound domain is unbound there, never by the delete. */
  onManageDomains?: () => void;
  status: CloudEnvStatus | undefined;
  onDeleted?: () => void;
}) {
  const setRunState = useSetEnvironmentRunState(environmentId);
  const wake = useWakeEnvironment(environmentId);
  const [stopOpen, setStopOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);

  const workloads = status?.workloads ?? [];
  const stopped = environmentStopped(workloads);
  const orgSuspended = environmentOrgSuspended(workloads);
  // A database an app is already waking is still reported asleep: nothing left to wake.
  const waking = databasesBeingWoken(workloads);
  const asleep = asleepWorkloads(workloads).some((w) => w.tier !== "database" || !waking.has(w.name ?? ""));
  const wakeBlocked = asleep ? wakeBlockedReason(workloads) : null;
  const hasDatabase = workloads.some((w) => w.tier === "database");
  const startError = setRunState.isError && setRunState.variables === "running" ? setRunState.error : null;
  const startNeedsBilling = useStartNeedsBilling(environmentId, workloads, stopOpen);
  const lock = useObsReadOnly();
  const authority = useOrgAuthority();
  const canDelete = authority !== "member";

  // The demo console: the controls show, off, saying why (obsReadOnly.tsx); no danger menu.
  if (lock.readOnly) {
    return (
      <div className="flex items-center gap-2" data-testid="env-lifecycle-controls">
        {asleep && (
          <Button variant="outline" size="sm" leftIcon={<Sunrise className="h-3.5 w-3.5" />} disabled title={lock.reason} data-testid="env-action-wake">
            Wake now
          </Button>
        )}
        <Button variant="outline" size="sm" leftIcon={stopped ? <Play className="h-3.5 w-3.5" /> : <Square className="h-3.5 w-3.5" />} disabled title={lock.reason}>
          {stopped ? "Start environment" : "Stop environment"}
        </Button>
      </div>
    );
  }

  return (
    <div className="flex flex-col items-end gap-2" data-testid="env-lifecycle-controls">
      <div className="flex items-center gap-2">
        {asleep && (
          // A disabled button has no hover in some browsers, so the reason is
          // also the accessible description, and is said in words below it.
          <Button
            variant="outline"
            size="sm"
            leftIcon={<Sunrise className="h-3.5 w-3.5" />}
            loading={wake.isPending}
            disabled={wake.isPending || wakeBlocked !== null}
            title={wakeBlocked ?? wakeActionTitle(envName, workloads)}
            onClick={() => wake.mutate()}
            data-testid="env-action-wake"
          >
            Wake now
          </Button>
        )}
        {orgSuspended ? null : stopped ? (
          <Button
            variant="outline"
            size="sm"
            leftIcon={<Play className="h-3.5 w-3.5" />}
            loading={setRunState.isPending}
            disabled={setRunState.isPending}
            onClick={() => setRunState.mutate("running")}
            data-testid="env-action-start"
          >
            Start environment
          </Button>
        ) : (
          <Button
            variant="outline"
            size="sm"
            leftIcon={<Square className="h-3.5 w-3.5" />}
            disabled={workloads.length === 0}
            onClick={() => {
              setRunState.reset();
              setStopOpen(true);
            }}
            data-testid="env-action-stop"
          >
            Stop environment
          </Button>
        )}
        <DropdownMenu
          align="right"
          label="More actions"
          trigger={(props) => (
            <button
              type="button"
              {...props}
              className="inline-flex h-8 w-8 items-center justify-center rounded-md border border-border text-ink-muted hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              data-testid="env-danger-menu"
              aria-label="More actions"
            >
              <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
            </button>
          )}
          groups={[
            {
              items: [
                {
                  label: "Delete environment…",
                  icon: <Trash2 className="h-3.5 w-3.5" />,
                  variant: "danger",
                  testId: "env-action-delete",
                  disabled: !canDelete,
                  hint: canDelete ? undefined : <span title={DELETE_ENV_NEEDS_ADMIN}>Owner or admin</span>,
                  onClick: () => setDeleteOpen(true),
                },
              ],
            },
          ]}
        />
      </div>

      {stopped && !orgSuspended && hasDatabase && (
        <p className="max-w-md text-right text-xs text-ink-muted" data-testid="env-start-restore-points">
          Starting {envName} deletes its database&apos;s restore points that are older than the backup window (7 days
          unless you set another). After a long stop, few from before it are left.
        </p>
      )}

      {startError && (
        <p
          role="alert"
          className="max-w-md text-right text-xs text-ink"
          data-testid="env-start-refused"
        >
          Couldn&apos;t start {envName}: {refusalText(startError, stopNeeds(envName))}
        </p>
      )}

      {wakeBlocked && (
        <p className="max-w-md text-right text-xs text-ink-muted" data-testid="env-wake-blocked">
          Wake now is off: {wakeBlocked}
        </p>
      )}
      {wake.isError && (
        <p role="alert" className="max-w-md text-right text-xs text-ink" data-testid="env-wake-refused">
          Couldn&apos;t wake {envName}: {refusalText(wake.error, wakeNeeds(envName))}
        </p>
      )}
      {wake.isSuccess && (
        <p role="status" className="max-w-md text-right text-xs text-ink-muted" data-testid="env-wake-requested">
          {wakeOutcomeText(envName, wake.data)}
        </p>
      )}

      <StopEnvironmentDialog
        isOpen={stopOpen}
        envName={envName}
        startNeedsBilling={startNeedsBilling}
        hasDatabase={hasDatabase}
        pending={setRunState.isPending}
        error={
          setRunState.isError && setRunState.variables === "suspended"
            ? refusalText(setRunState.error, stopNeeds(envName))
            : null
        }
        onClose={() => setStopOpen(false)}
        onConfirm={() => setRunState.mutate("suspended", { onSuccess: () => setStopOpen(false) })}
      />
      <DeleteEnvironmentDialog
        isOpen={deleteOpen}
        environmentId={environmentId}
        envName={envName}
        workloads={workloads.map((workload) => workload.name ?? "").filter((name) => name !== "")}
        urls={[...new Set(workloads.map((workload) => workload.url ?? "").filter((url) => url !== ""))].sort()}
        onManageDomains={onManageDomains}
        databases={
          // Known only when every workload states its tier: an unstated one
          // may be a database, and "no database to keep" must never be a guess.
          status && workloads.every((workload) => !!workload.tier)
            ? workloads.filter((workload) => workload.tier === "database").map((workload) => workload.name ?? "")
            : null
        }
        project={project}
        onClose={() => setDeleteOpen(false)}
        onDeleted={onDeleted}
      />
    </div>
  );
}

/**
 * Whether starting this environment again would be refused for want of billing:
 * the control plane's own answer, from the gate a start goes through. A claimed
 * app runs without billing until it is stopped. False while it is not known.
 */
function useStartNeedsBilling(environmentId: string, workloads: CloudEnvStatus["workloads"], ask: boolean): boolean {
  const { orgId } = useOrgScope();
  const databases = workloads.filter((w) => w.tier === "database").length;
  const servers = workloads.filter((w) => w.tier !== "database" && w.tier !== "static").length;
  const capacity = useCheckDeployCapacity(
    { environmentId, orgId: orgId ?? undefined, demand: { workloads: servers, databases } },
    { enabled: ask && !!orgId && servers + databases > 0, retry: false }
  );
  return capacity.data?.code === DeployCapacityCode.NO_COMPUTE_PLAN;
}

export function StopEnvironmentDialog({
  isOpen,
  envName,
  startNeedsBilling = false,
  hasDatabase = false,
  pending,
  error,
  onClose,
  onConfirm,
}: {
  isOpen: boolean;
  envName: string;
  /** Starting it again needs billing the organization has not set up. */
  startNeedsBilling?: boolean;
  /** The environment has a managed database, whose restore points a long stop costs. */
  hasDatabase?: boolean;
  pending: boolean;
  error: string | null;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const startNeedsEmail = useStartNeedsEmail();
  return (
    <Modal open={isOpen} onClose={onClose} size="sm" title={`Stop ${envName}?`}>
      <div className="space-y-4" data-testid="stop-environment-dialog">
        <p className="text-sm text-ink">
          Compute stops: workloads scale to zero, databases hibernate and static sites are unpublished. Data, URLs,
          secrets and domains are kept.{!startNeedsBilling && " Start brings it back."}
        </p>
        {startNeedsEmail && (
          <p className="text-sm text-warning-ink" data-testid="stop-needs-email">
            {startNeedsEmail}
          </p>
        )}
        {startNeedsBilling && (
          <p
            className="rounded-md border border-warning-border bg-warning-surface px-3 py-2 text-sm text-ink"
            data-testid="stop-environment-needs-billing"
          >
            This organization has no Reliant Cloud billing. Once stopped, its servers and databases stay off until billing
            is set up.
          </p>
        )}
        {/* D16: Stop is not zero cost. No API reports one environment's
            storage cost on its own (GetProjectCost files database volumes
            under "databases" together with database compute), so this says
            so instead of showing a derived number. Not said to an organization
            without billing, which the note above just told it has none. */}
        {!startNeedsBilling && (
          <p className="text-sm text-ink-muted" data-testid="stop-environment-storage-note">
            Storage keeps billing while it is stopped: database volumes and the site&apos;s files are kept. Reliant
            can&apos;t show that amount for one environment yet. Deleting the environment without keeping its data stops
            its charges.
          </p>
        )}
        {hasDatabase && (
          <p className="text-sm text-ink-muted" data-testid="stop-environment-restore-points-note">
            The database&apos;s backup window (7 days unless you set another) runs on while it is stopped. Restore points
            older than that are deleted when you start it again, so after a long stop few from before it are left. If you
            may need an earlier state, restore it before you stop.
          </p>
        )}
        {error && (
          <p role="alert" className="text-xs text-ink" data-testid="stop-environment-error">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button variant="outline" size="sm" onClick={onClose} disabled={pending}>
            Cancel
          </Button>
          <Button
            variant="primary"
            size="sm"
            onClick={onConfirm}
            loading={pending}
            disabled={pending}
            data-testid="stop-environment-confirm"
          >
            Stop environment
          </Button>
        </div>
      </div>
    </Modal>
  );
}
