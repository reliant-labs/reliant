// Copyright (c) 2026 Reliant Labs

/**
 * New project: a name (optional) and Enter. Reliant picks the folder, says
 * which before anything is made, and lets the person change it. It never takes
 * over a folder that is already there: a taken name gets a number.
 *
 * With no machine there is nowhere to put a folder, so this leads with
 * connecting one. It never makes a project with no checkout on the person's
 * behalf: that kind can never hold files.
 */

import { useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";

import Button from "../forge-ui/button";
import Input from "../forge-ui/input";
import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { useListDirectory } from "@/hooks/file-system-service-hooks_gen";
import { useListProjectDaemons } from "@/hooks/project-service-hooks_gen";
import { useProjects } from "@/hooks/project-queries";
import { useDebounce } from "@/hooks/useDebounce";
import { useMachineOrgs } from "@/hooks/useMachineOrgs";
import { defaultMachineDaemon } from "@/lib/chatMachine";
import { CLOUD_PROJECT_ROOT } from "@/lib/cloudProjectPath";
import { useLocalDaemonId } from "@/lib/localMachine";
import { machineDisplayName } from "@/lib/machineName";
import { newChatPath } from "@/lib/paths";
import { basename, collapseHomePath, dirname, isAbsolutePath, isWindowsPath, joinPath, pathColonWarning } from "@/lib/pathUtils";
import { useCurrentMachineStore } from "@/store/currentMachineStore";

import { DirectoryPicker } from "./DirectoryPicker";
import { describeMachineFolderError, retryWhileRecovering } from "./machineFolderErrors";
import { MachineSelect } from "./MachineSelect";
import {
  expandHome,
  isMissingFolderError,
  listedNames,
  newFolderName,
  projectsFolderIn,
  takenNames,
} from "./newProjectPath";
import { isCloudDaemon } from "./picker/format";
import { pickerButton } from "./picker/buttonStyles";
import {
  CHAT_WITHOUT_PROJECT_COPY,
  CHAT_WITHOUT_PROJECT_LABEL,
  CONNECT_MACHINE_LABEL,
  NO_CHECKOUT_PROJECT_COPY,
  NO_CHECKOUT_PROJECT_LABEL,
} from "./projectCopy";
import type { NewFolderRequest } from "./useAddProject";

/** How often a machine that did not answer is asked again: it may be waking. */
const RETRY_LISTING_MS = 4000;

const listingOptions = (enabled: boolean) => ({
  enabled,
  staleTime: 0,
  retry: retryWhileRecovering,
  retryDelay: 1000,
  refetchInterval: (query: { state: { error: unknown } }) =>
    query.state.error && !isMissingFolderError(query.state.error) ? RETRY_LISTING_MS : (false as const),
});

/**
 * A query with no data forgets its error while it asks again; keep showing it
 * until there is an answer, so the warning stands still between retries.
 */
function useStandingError(query: { error: unknown; data: unknown }, key: string): unknown {
  const last = useRef<{ key: string; error: unknown } | undefined>(undefined);
  if (query.error) last.current = { key, error: query.error };
  else if (query.data !== undefined || last.current?.key !== key) last.current = undefined;
  return last.current?.error ?? null;
}

/** Why nothing can be made on this machine right now, in the person's words. */
function machineProblem(machine: DaemonInfo, name: string, hasOthers: boolean): string | null {
  const other = hasOthers ? " Or choose another machine." : "";
  switch (machine.status) {
    case DaemonStatus.DISCONNECTED:
      return `${name} is offline. Turn it on, or wait for it to reconnect.${other}`;
    case DaemonStatus.FAILED:
      return `${name} failed to start, so it can't take a project. Check it in Machines.${other}`;
    default:
      return null;
  }
}

interface NewProjectProps {
  daemons: DaemonInfo[];
  /** The machine list has not answered yet. */
  loading: boolean;
  initialName: string;
  connectHref: string;
  onCreate: (request: NewFolderRequest) => Promise<void>;
  onConnect: (name: string) => void;
  onChat: () => void;
  onChatOnlyProject: (name: string) => void;
}

/** The New project step: the form, or connecting a machine when there is none to make a folder on. */
export function NewProject({ daemons, loading, initialName, connectHref, onCreate, onConnect, onChat, onChatOnlyProject }: NewProjectProps) {
  const machineOrgs = useMachineOrgs();
  const machines = machineOrgs.inActiveOrg(daemons);
  if (loading) {
    return (
      <p className="text-ui text-ink-muted" role="status">
        Checking your machines…
      </p>
    );
  }
  if (machines.length === 0) {
    return (
      <NewProjectNeedsMachine
        connectHref={connectHref}
        initialName={initialName}
        onConnect={onConnect}
        onChat={onChat}
        onChatOnlyProject={onChatOnlyProject}
      />
    );
  }
  return <NewProjectForm daemons={machines} initialName={initialName} onCreate={onCreate} />;
}

function NewProjectForm({
  daemons,
  initialName,
  onCreate,
}: {
  /** The machines of the active org; at least one. */
  daemons: DaemonInfo[];
  initialName: string;
  onCreate: (request: NewFolderRequest) => Promise<void>;
}) {
  const localDaemonId = useLocalDaemonId();
  // Latched on open: a machine changing state must not move the folder to
  // another disk under the person.
  const [chosenId, setChosenId] = useState(() => {
    const current = useCurrentMachineStore.getState().daemonId;
    return daemons.some((d) => d.daemonId === current) ? current! : defaultMachineDaemon(daemons)!.daemonId;
  });
  // A machine that leaves the list stays the chosen one, as it was last seen:
  // the folder below is on its disk, so only the person moves to another.
  const listed = daemons.find((d) => d.daemonId === chosenId);
  const lastSeen = useRef(listed);
  if (listed) lastSeen.current = listed;
  const machine = listed ?? lastSeen.current!;
  const gone = !listed;
  const daemonId = machine.daemonId;
  const machineName = machineDisplayName(machine);
  const cloud = isCloudDaemon(machine.daemonType);
  const offline = gone || machine.status === DaemonStatus.DISCONNECTED || machine.status === DaemonStatus.FAILED;
  const starting = machine.status === DaemonStatus.SUSPENDED || machine.status === DaemonStatus.PENDING;

  const [name, setName] = useState(initialName);
  const [editingPath, setEditingPath] = useState(false);
  const [browsing, setBrowsing] = useState(false);
  // The folder browsed to, and a full path typed; either is on `daemonId`.
  const [chosenParent, setChosenParent] = useState<string | null>(null);
  const [typedPath, setTypedPath] = useState<string | null>(null);
  // Paths the server refused, so the next try takes another name.
  const [refused, setRefused] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submitting = useRef(false);

  const home = useListDirectory({ path: "", daemonId }, listingOptions(!offline && !cloud));
  const homeError = useStandingError(home, daemonId);
  // Only this machine's answer names its home folder (see listedNames).
  const homeAnswer = !cloud && home.data?.daemonId === daemonId ? home.data : undefined;
  const homePath = homeAnswer?.path;
  const defaultParent = cloud ? CLOUD_PROJECT_ROOT : projectsFolderIn(homePath);
  const homeUnreadable =
    !cloud &&
    !starting &&
    (homeError
      ? !(homeError instanceof ConnectError && homeError.code === Code.Unavailable)
      : !!homeAnswer && !defaultParent);

  const typed = typedPath === null ? null : expandHome(typedPath.trim(), cloud ? "/home/workspace" : homePath);
  // A Windows path means nothing on a Linux machine, and the other way round.
  const convention = cloud ? CLOUD_PROJECT_ROOT : homePath;
  const pathInvalid =
    typed !== null &&
    (!isAbsolutePath(typed) ||
      ["", ".", ".."].includes(basename(typed)) ||
      (!!convention && isWindowsPath(typed) !== isWindowsPath(convention)));
  // Without a trailing separator, so it is the same string as the folder's own.
  const custom = typed === null || pathInvalid ? typed : joinPath(dirname(typed), basename(typed));
  const parent = custom === null ? (chosenParent ?? defaultParent) : pathInvalid ? null : dirname(custom);
  const listedParent = useDebounce(parent, custom === null ? 0 : 300);
  const listing = useListDirectory(
    { path: listedParent ?? "", daemonId },
    listingOptions(!offline && !!listedParent),
  );

  const { projects } = useProjects();
  const checkouts = useListProjectDaemons({});
  const listingError = useStandingError(listing, `${daemonId}\n${listedParent ?? ""}`);
  let entries: string[] = [];
  let listingFailure: unknown = null;
  if (listing.data) {
    try {
      entries = listedNames(listing.data, daemonId);
    } catch (err) {
      listingFailure = err;
    }
  }
  if (listingError && !isMissingFolderError(listingError)) listingFailure = listingError;
  if (!cloud && home.data && !homeAnswer) {
    try {
      listedNames(home.data, daemonId);
    } catch (err) {
      listingFailure = err;
    }
  }

  const taken = takenNames(parent ?? "", listedParent === parent ? entries : [], [
    ...projects.map((p) => p.path),
    ...(checkouts.data?.projectDaemons ?? []).filter((row) => row.daemonId === daemonId).map((row) => row.path),
    ...refused,
  ]);
  const folder = newFolderName(name, taken, projects.map((p) => p.name));
  const path = custom ?? (parent ? joinPath(parent, folder) : null);
  const pathTaken = custom !== null && !pathInvalid && taken.has(basename(custom).toLowerCase());

  const unreachable = !offline && (listingFailure ?? (cloud ? null : homeError));
  const problem =
    (gone
      ? `${machineName} is no longer in your machines. Choose another machine for this project.`
      : machineProblem(machine, machineName, daemons.length > 1)) ??
    (unreachable && !homeUnreadable
      ? starting
        ? `${machineName} is waking up. You can create the project once it answers.`
        : describeMachineFolderError(unreachable, machineName)
      : null);
  const pathProblem = pathInvalid
    ? `Enter a full folder path on ${machineName}.`
    : pathTaken
      ? "That folder already exists. Choose another, or use Open a folder to work in it."
      : null;
  const colonWarning = path && !pathInvalid ? pathColonWarning(path) : null;
  const canCreate = !problem && !pathProblem && !!path && !busy;

  const submit = async () => {
    if (!canCreate || !path || submitting.current) return;
    submitting.current = true;
    setBusy(true);
    setError("");
    try {
      await onCreate(
        custom !== null
          ? { name, daemonId, path: custom }
          : { name, daemonId, parent: parent ?? "", avoid: refused },
      );
    } catch (err) {
      if (custom === null && err instanceof ConnectError && err.code === Code.FailedPrecondition) {
        setRefused((paths) => [...paths, path]);
      }
      setError(describeMachineFolderError(err, machineName));
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  };

  // Another machine is another filesystem: its own folders apply.
  const switchMachine = (next: string) => {
    setChosenId(next);
    setChosenParent(null);
    setTypedPath(null);
    setEditingPath(false);
    setBrowsing(false);
    setRefused([]);
    setError("");
  };

  const showPathInput = editingPath || (homeUnreadable && !chosenParent);

  return (
    <>
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
        data-testid="new-project-form"
      >
        <label className="flex flex-col gap-1 text-ui text-ink">
          Name (optional)
          <Input
            placeholder={folder}
            value={name}
            onChange={(event) => {
              setName(event.target.value);
              setError("");
            }}
            autoComplete="off"
            autoFocus
            data-testid="new-project-name"
          />
        </label>

        {(gone || daemons.length > 1) && (
          <MachineSelect
            id="new-project-machine"
            machines={daemons}
            value={gone ? null : daemonId}
            onChange={switchMachine}
            localDaemonId={localDaemonId}
          />
        )}

        {homeUnreadable && !chosenParent && custom === null && (
          <p className="text-ui text-ink" role="alert">
            Reliant couldn&apos;t read the home folder on {machineName}. Choose a folder for the project.
          </p>
        )}

        <div className="flex flex-wrap items-baseline gap-x-2 text-meta text-ink-muted">
          <p className="min-w-0 break-all" aria-live="polite" data-testid="new-project-location">
            {path && !pathInvalid && !gone ? (
              <>
                Will be created in <span className="font-mono">{collapseHomePath(path)}</span>
              </>
            ) : homeUnreadable || custom !== null || offline || problem ? null : (
              "Finding a folder…"
            )}
          </p>
          {!showPathInput && (
            <button
              type="button"
              className={pickerButton("ghost", "sm")}
              onClick={() => setEditingPath(true)}
              aria-label="Change folder"
              data-testid="new-project-change"
            >
              Change
            </button>
          )}
        </div>

        {showPathInput && (
          <div className="flex items-center gap-2">
            <Input
              aria-label="Folder path"
              placeholder="Full folder path"
              className="min-w-0 flex-1 font-mono"
              value={typedPath ?? path ?? ""}
              onChange={(event) => {
                setTypedPath(event.target.value);
                setError("");
              }}
              spellCheck={false}
              autoComplete="off"
              data-testid="new-project-path"
            />
            <Button variant="secondary" size="sm" onClick={() => setBrowsing(true)} disabled={offline}>
              Browse…
            </Button>
          </div>
        )}

        {(problem || pathProblem || error) && (
          <p className="text-ui text-ink" role="alert" data-testid="new-project-problem">
            {problem || pathProblem || error}
          </p>
        )}
        {colonWarning && (
          <p className="text-ui text-warning-ink" role="status" data-testid="new-project-colon">
            {colonWarning}
          </p>
        )}

        <div className="flex justify-end">
          <Button type="submit" variant="primary" size="sm" disabled={!canCreate} data-testid="new-project-create">
            {busy ? "Creating…" : "Create project"}
          </Button>
        </div>
      </form>

      {/* Outside the form: React bubbles the picker's own form submit through its portal. */}
      <DirectoryPicker
        isOpen={browsing && !gone}
        daemonId={daemonId}
        machineSelectable={false}
        selectLabel="Create it in here"
        onClose={() => setBrowsing(false)}
        onSelect={(selected) => {
          setChosenParent(selected);
          setTypedPath(null);
          setEditingPath(false);
          setError("");
        }}
      />
    </>
  );
}

function NewProjectNeedsMachine({
  connectHref,
  initialName,
  onConnect,
  onChat,
  onChatOnlyProject,
}: Pick<NewProjectProps, "connectHref" | "initialName" | "onConnect" | "onChat" | "onChatOnlyProject">) {
  const [name, setName] = useState(initialName);
  return (
    <div className="flex flex-col gap-3" data-testid="new-project-needs-machine">
      <p className="text-ui text-ink-muted">
        A project&apos;s files live on a machine: your own computer, or a cloud machine Reliant runs for you. Connect
        one, then create your project.
      </p>
      <label className="flex flex-col gap-1 text-ui text-ink">
        Name (optional)
        <Input value={name} onChange={(event) => setName(event.target.value)} autoComplete="off" autoFocus data-testid="new-project-name" />
      </label>
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="primary" size="sm" href={connectHref} onClick={() => onConnect(name)} data-testid="new-project-connect-machine">
          {CONNECT_MACHINE_LABEL}
        </Button>
        <Link
          to={newChatPath()}
          search={{ general: 1 }}
          onClick={onChat}
          className="rounded-md px-2 py-1 text-ui text-primary-ink hover:bg-foreground/5"
          data-testid="new-project-chat"
        >
          {CHAT_WITHOUT_PROJECT_LABEL}
        </Link>
      </div>
      <p className="text-meta text-ink-muted">{CHAT_WITHOUT_PROJECT_COPY}</p>
      <div className="flex flex-col items-start gap-1 border-t border-border pt-3">
        <button
          type="button"
          className={pickerButton("ghost", "sm")}
          onClick={() => onChatOnlyProject(name)}
          data-testid="add-project-no-checkout"
        >
          {NO_CHECKOUT_PROJECT_LABEL}
        </button>
        <p className="text-meta text-ink-muted">{NO_CHECKOUT_PROJECT_COPY}</p>
      </div>
    </div>
  );
}
