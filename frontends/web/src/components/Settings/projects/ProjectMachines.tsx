import { useState } from "react";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { useListProjectDaemons, useDetachProjectFromDaemon, usePullProjectOnDaemon } from "@/hooks/project-service-hooks_gen";
import { createProjectFromRepo, type Project } from "@/hooks/project-queries";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { moveSourceDaemonIds, nestedRepoInstalls } from "@/lib/projectPlacement";
import { daemonStatusLabel } from "@/components/Automations/daemonChoices";
import { machineDisplayName } from "@/lib/machineName";
import { AttachProjectFolderDialog } from "@/components/Projects/AttachProjectFolderDialog";
import { MachineSelect } from "@/components/Projects/MachineSelect";
import { describeMachineFolderError } from "@/components/Projects/machineFolderErrors";
import { DetachOldMachineOffer, type OldMachine } from "@/components/Projects/DetachOldMachineOffer";
import { NestedRepoStatus } from "@/components/Projects/NestedRepoStatus";
import { StaysOnMachineList } from "@/components/Projects/StaysOnMachineList";
import Modal from "@/components/forge-ui/modal";

/**
 * Machine rows are the checkout paths; the project's original path isn't a target on another disk.
 * Remove and reclone (which delete the checkout) are not offered here: making them safe against a
 * workspace created while the machine is still deleting needs a teardown protocol (an owner design
 * decision, its own issue). Detach keeps the files.
 */
export function ProjectMachines({ project }: { project: Project }) {
  const { daemons } = useDaemonStatus();
  const rows = useListProjectDaemons({}, {
    refetchInterval: (query) => query.state.data?.projectDaemons.some((row) => row.installState === ProjectInstallState.INSTALLING) ? 5000 : false,
  });
  const detach = useDetachProjectFromDaemon({ meta: { silenceErrorToast: true } });
  const pull = usePullProjectOnDaemon({ meta: { silenceErrorToast: true } });
  const [attaching, setAttaching] = useState(false);
  const [cloning, setCloning] = useState(false);
  const [target, setTarget] = useState<string | null>(null);
  const [path, setPath] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  // A clone queued from here, and the machines the project was on then: once
  // it lands, detaching those is offered (never done for the user).
  const [movedOnto, setMovedOnto] = useState<{ targetId: string; oldMachines: OldMachine[] } | null>(null);
  const installs = (rows.data?.projectDaemons ?? []).filter((row) => row.projectId === project.id);
  const available = daemons.filter((daemon) => !installs.some((row) => row.daemonId === daemon.daemonId));
  const nameOf = (daemonId: string) => {
    const row = installs.find((r) => r.daemonId === daemonId);
    const daemon = daemons.find((d) => d.daemonId === daemonId);
    return row?.daemonName || machineDisplayName(daemon ?? { daemonId });
  };
  const isOnline = (daemonId: string) => {
    const status = daemons.find((d) => d.daemonId === daemonId)?.status;
    return status === DaemonStatus.ACTIVE || status === DaemonStatus.IDLE;
  };
  const sourcesFor = (targetId: string | null) => moveSourceDaemonIds(
    installs.map((row) => ({ project_id: row.projectId, daemon_id: row.daemonId, install_state: row.installState })),
    project.id,
    targetId ?? undefined,
    isOnline,
  );
  const cloneSource = sourcesFor(target)[0];
  const movedTarget = movedOnto ? installs.find((row) => row.daemonId === movedOnto.targetId) : undefined;
  const run = async (action: () => Promise<unknown>, success: string, machine: string) => {
    setBusy(true); setError(null); setNotice(null);
    try { await action(); setNotice(success); }
    catch (err) { setError(describeMachineFolderError(err, machine)); }
    finally { setBusy(false); }
  };
  const button = "rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50";
  return (
    <section aria-label={`${project.name} machines`} className="rounded-lg border border-border bg-background p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold">{project.name} · Agent sandboxes</h3>
        <div className="flex gap-2">
          {!project.no_checkout && <button className={button} onClick={() => setAttaching(true)}>Add machine · use a folder</button>}
          {project.remote_url && <button className={button} onClick={() => { setCloning(true); setTarget(available[0]?.daemonId ?? null); setPath(""); }}>Clone onto a machine…</button>}
        </div>
      </div>
      {rows.isLoading && <p role="status" className="text-sm text-muted-foreground">Loading machines…</p>}
      {rows.error && <p role="alert">Could not load machines. <button onClick={() => void rows.refetch()}>Try again</button></p>}
      {!rows.isLoading && !rows.error && installs.length === 0 && (
        <p className="text-sm text-muted-foreground">
          {project.no_checkout
            ? "This project has no checkout: it lives in Reliant only, and its chats run with no machine."
            : "No recorded machines. Add a machine to choose its folder."}
        </p>
      )}
      {installs.map((row) => {
        const daemon = daemons.find((d) => d.daemonId === row.daemonId);
        const name = row.daemonName || machineDisplayName(daemon ?? { daemonId: row.daemonId });
        const installing = row.installState === ProjectInstallState.INSTALLING;
        return <div key={row.daemonId} className="border-t border-border/60 pt-3 space-y-1">
          <p className="text-sm font-medium">{name} <span className="font-normal text-muted-foreground">· {daemon ? daemonStatusLabel(daemon.status) : "status unknown"} · {installing ? "Installing" : row.installState === ProjectInstallState.FAILED ? "Failed" : "Installed"}</span></p>
          <p className="break-all font-mono text-xs text-muted-foreground">{row.path}</p>
          <p className="text-xs text-muted-foreground">Last verified: {row.verifiedAt ? new Date(row.verifiedAt).toLocaleString() : "Not yet verified"}</p>
          {row.installError && <p role="alert" className="text-sm text-destructive-ink">{row.installError}</p>}
          <NestedRepoStatus repos={nestedRepoInstalls(row.nestedRepos)} />
          <div className="flex flex-wrap gap-2 pt-1">
            {project.remote_url && <button className={button} disabled={busy || installing} onClick={() => void run(() => pull.mutateAsync({ projectId: project.id, daemonId: row.daemonId }), `Pulled on ${name}`, name)}>Pull</button>}
            <button className={button} disabled={busy || installing || installs.length <= 1} title={installs.length <= 1 ? "The project's only machine cannot be detached" : "Keeps files on disk"} onClick={() => void run(() => detach.mutateAsync({ projectId: project.id, daemonId: row.daemonId }), `Detached from ${name}; files kept`, name)}>Detach (keep files)</button>
          </div>
        </div>;
      })}
      {movedOnto && (
        <DetachOldMachineOffer
          projectId={project.id}
          projectName={project.name}
          targetName={nameOf(movedOnto.targetId)}
          targetInstalled={movedTarget?.installState === ProjectInstallState.INSTALLED}
          oldMachines={movedOnto.oldMachines}
        />
      )}
      {notice && <p role="status" className="text-sm text-success-ink">{notice}</p>}
      {error && <p role="alert" className="text-sm text-destructive-ink">{error}</p>}
      {attaching && <AttachProjectFolderDialog open project={project} onClose={() => setAttaching(false)} />}
      {cloning && <Modal open onClose={() => { if (!busy) setCloning(false); }} title={`Clone ${project.name} onto a machine`}>
        <div className="space-y-3">
          <MachineSelect machines={available} value={target} onChange={setTarget} />
          {!available.length && <p>Every machine already has this project.</p>}
          <label className="block text-sm">Destination folder (optional)
            <input aria-label="Clone destination folder" className="mt-1 w-full rounded-md border border-input bg-background p-2" value={path} onChange={(event) => setPath(event.target.value)} placeholder="Machine's default projects directory" />
          </label>
          <p className="text-xs text-muted-foreground">An offline machine clones when it is ready.</p>
          {target && cloneSource && <StaysOnMachineList projectId={project.id} daemonId={cloneSource} machineName={nameOf(cloneSource)} />}
          {error && <p role="alert" className="text-destructive-ink">{error}</p>}
          <button className={button} disabled={!target || busy} onClick={() => void run(async () => {
            const oldMachines = sourcesFor(target).map((daemonId) => ({ daemonId, name: nameOf(daemonId) }));
            await createProjectFromRepo({ cloneUrl: project.remote_url!, daemonId: target!, name: project.name, ...(path.trim() ? { path: path.trim() } : {}) }); setCloning(false);
            setMovedOnto({ targetId: target!, oldMachines });
          }, "Clone queued", "the selected machine")}>Queue clone</button>
        </div>
      </Modal>}
    </section>
  );
}
