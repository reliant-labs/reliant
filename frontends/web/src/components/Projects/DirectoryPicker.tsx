import { useState, useEffect } from "react";
import { keepPreviousData } from "@tanstack/react-query";
import {
  Folder,
  FolderPlus,
  File,
  ChevronRight,
  Loader2,
  AlertCircle,
  AlertTriangle,
  Eye,
  EyeOff,
  ArrowUp,
  X,
} from "lucide-react";
import Modal from "../forge-ui/modal";
import type { DirectoryEntry } from "../../gen/reliant/v1/filesystem_pb";
import {
  useCreateDirectory,
  useListDirectory,
} from "../../hooks/file-system-service-hooks_gen";
import { useDaemonStatus } from "../../hooks/useDaemonStatus";
import { defaultMachineDaemon } from "../../lib/chatMachine";
import { canUseNativeFolderDialog, fetchLocalDaemonId, useLocalDaemonId } from "../../lib/localMachine";
import { machineDisplayName } from "../../lib/machineName";
import { toast } from "../../lib/toast-manager";
import { cn } from "../../lib/utils";
import { describeMachineFolderError, retryWhileRecovering } from "./machineFolderErrors";
import { MachineSelect } from "./MachineSelect";
import {
  containsSeparator,
  dirname,
  isPathRoot,
  joinPath,
  pathColonWarning,
  pathCrumbs,
} from "../../lib/pathUtils";

interface DirectoryPickerProps {
  isOpen: boolean;
  onClose: () => void;
  /**
   * The folder chosen, and the machine it is on: the machine picked in the
   * picker, else `daemonId`; undefined only when neither named one (the
   * server then used the user's default machine).
   */
  onSelect: (path: string, daemonId: string | undefined) => void;
  /**
   * The machine to browse when the picker opens. Unset: the user's default
   * machine, as the server resolves it.
   */
  daemonId?: string;
  /** Offer the in-picker machine selector (default). False pins the picker to `daemonId`. */
  machineSelectable?: boolean;
  /** Told when the user switches machine in the picker. */
  onDaemonChange?: (daemonId: string) => void;
  /** The confirm button's label. */
  selectLabel?: string;
  closeOnSelect?: boolean;
}

const NO_ENTRIES: DirectoryEntry[] = [];

export function DirectoryPicker({
  isOpen,
  onClose,
  onSelect,
  daemonId,
  machineSelectable = true,
  onDaemonChange,
  selectLabel = "Use this folder",
  closeOnSelect = true,
}: DirectoryPickerProps) {
  const { daemons } = useDaemonStatus();
  // The picker can stay mounted while closed; registration may finish later.
  const localDaemonId = useLocalDaemonId(isOpen);
  // The machine being browsed: what the user picked here, else what the
  // caller opened the picker on. Reset to the caller's on every open.
  const [chosenDaemonId, setChosenDaemonId] = useState<string | undefined>(daemonId);
  // What the selector shows when nothing names a machine: the one default
  // resolution lands on, which is the machine the server lists.
  const shownDaemonId = chosenDaemonId ?? defaultMachineDaemon(daemons)?.daemonId ?? null;
  const shownDaemon = daemons.find((d) => d.daemonId === shownDaemonId);
  const machineName = shownDaemon ? machineDisplayName(shownDaemon) : "your machine";
  // The directory asked for; "" is the machine's home directory.
  const [requestedPath, setRequestedPath] = useState("");
  // The last directory that listed, so a failed navigation still leaves the
  // breadcrumbs and "Up" to get back with.
  const [lastListedPath, setLastListedPath] = useState("");
  const [showHidden, setShowHidden] = useState(false);
  // "New folder" inline-create state.
  const [isCreatingFolder, setIsCreatingFolder] = useState(false);
  const [newFolderName, setNewFolderName] = useState("");
  const [createError, setCreateError] = useState<string | null>(null);
  // A path typed (or pasted) instead of browsed to: the machine lists it, so
  // a Windows path works as well as a POSIX one.
  const [typedPath, setTypedPath] = useState("");

  // Re-read on every open and every visit (`staleTime: 0`), showing the
  // cached listing meanwhile. While a new directory loads, the one being left
  // stays on screen.
  // Keyed by machine as well as path, so another machine's listing is never
  // shown as this one's.
  const listing = useListDirectory(
    chosenDaemonId ? { path: requestedPath, daemonId: chosenDaemonId } : { path: requestedPath },
    {
      enabled: isOpen,
      staleTime: 0,
      retry: retryWhileRecovering,
      retryDelay: 1000,
      placeholderData: keepPreviousData,
    },
  );
  // A successful create invalidates every FileSystemService read, which
  // refetches this listing, so the new folder appears and is selectable.
  const createDirectory = useCreateDirectory({ meta: { silenceErrorToast: true } });

  // The machine the listing on screen came from. Right after a switch the
  // placeholder is still the OLD machine's folder; it must not be shown or
  // chosen as the new machine's, so it counts as no listing at all.
  // null: nothing listed since the picker opened.
  const [listedDaemonId, setListedDaemonId] = useState<string | undefined | null>(null);
  // A listing asked of a named machine counts only when the server says it
  // listed that machine. A server older than the request's daemonId ignores
  // it and lists the default machine, echoing nothing: showing that listing
  // under the chosen machine's name, or making a folder in it, would act on
  // the wrong disk.
  const listingIsOfChosenMachine = !chosenDaemonId || listing.data?.daemonId === chosenDaemonId;
  const serverIgnoresMachine =
    !!chosenDaemonId && !!listing.data && !listing.isPlaceholderData && !listingIsOfChosenMachine;
  useEffect(() => {
    if (listing.data && !listing.isPlaceholderData && listingIsOfChosenMachine) {
      setLastListedPath(listing.data.path);
      setListedDaemonId(chosenDaemonId);
    }
    // chosenDaemonId is read with the data it produced.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [listing.data, listing.isPlaceholderData]);
  const otherMachinesListing = listing.isPlaceholderData && listedDaemonId !== chosenDaemonId;
  const data = otherMachinesListing || !listingIsOfChosenMachine ? undefined : listing.data;

  const resolvedPath = data?.path ?? lastListedPath;
  const entries = data?.entries ?? NO_ENTRIES;
  const isLoading = listing.isFetching && (listing.isPlaceholderData || !data);
  const error = listing.error
    ? describeMachineFolderError(listing.error, machineName) || "Failed to list directory"
    : serverIgnoresMachine
      ? `This Reliant server cannot browse ${machineName} yet: it would show another machine's folders. Update the server, or add the project from the machine itself.`
      : null;
  const isSubmittingFolder = createDirectory.isPending;

  // Start at the home directory on open
  useEffect(() => {
    if (isOpen) {
      setChosenDaemonId(daemonId);
      setListedDaemonId(null);
      setLastListedPath("");
      setRequestedPath("");
      setShowHidden(false);
      setIsCreatingFolder(false);
      setNewFolderName("");
      setCreateError(null);
      setTypedPath("");
    }
    // Only on open: a new daemonId while open is the caller following the
    // user's own switch (onDaemonChange), already applied.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isOpen]);

  // Another machine is another filesystem: start again at its home folder.
  const switchMachine = (next: string) => {
    if (!next || next === chosenDaemonId) return;
    setChosenDaemonId(next);
    setLastListedPath("");
    setTypedPath("");
    navigateTo("");
    onDaemonChange?.(next);
  };

  const navigateTo = (path: string) => {
    setIsCreatingFolder(false);
    setNewFolderName("");
    setCreateError(null);
    setRequestedPath(path);
  };

  const handleCreateFolder = async () => {
    const name = newFolderName.trim();
    if (!name) {
      setCreateError("Folder name is required");
      return;
    }
    if (containsSeparator(name) || name === "." || name === "..") {
      setCreateError("Enter a single folder name (no slashes)");
      return;
    }
    // Only into a folder this machine listed: a server that ignores the
    // machine would make it on another disk.
    if (!resolvedPath || serverIgnoresMachine) {
      setCreateError("Open a directory first");
      return;
    }
    // joinPath keeps the daemon's own separator style, so a Windows daemon
    // gets `C:\a\new` rather than the mixed `C:\a/new` a template literal
    // would have produced.
    const targetPath = joinPath(resolvedPath, name);
    setCreateError(null);
    try {
      const created = await createDirectory.mutateAsync(
        chosenDaemonId ? { path: targetPath, daemonId: chosenDaemonId } : { path: targetPath },
      );
      if (chosenDaemonId && created?.daemonId !== chosenDaemonId) {
        setCreateError(`This Reliant server cannot create folders on ${machineName} yet. Update the server.`);
        return;
      }
      setIsCreatingFolder(false);
      setNewFolderName("");
    } catch (err) {
      setCreateError(describeMachineFolderError(err, machineName) || "Failed to create folder");
    }
  };

  // "Up" stops at the root of whatever volume we're on: `/` on POSIX, `C:\`
  // or `\\server\share\` on Windows. Windows has no single filesystem root
  // above the drives, so the drive IS the top as far as this picker goes.
  const isAtRoot = !!resolvedPath && isPathRoot(resolvedPath);

  const navigateUp = () => {
    if (!resolvedPath || isAtRoot) return;
    navigateTo(dirname(resolvedPath));
  };

  // The machine the folder is on: the one browsed, named even when the
  // picker opened on the default (the selector already showed it).
  const selectedDaemonId = chosenDaemonId ?? shownDaemonId ?? undefined;

  const handleSelect = () => {
    onSelect(resolvedPath, selectedDaemonId);
    if (closeOnSelect) onClose();
  };

  // The desktop app's own dialog, when the machine browsed is this computer
  // (lib/localMachine): a path from it is a path on that machine's disk.
  const nativeDialog = canUseNativeFolderDialog(selectedDaemonId, localDaemonId);
  const chooseWithSystemDialog = async () => {
    // A cached render is not authority after an account/server change. Check
    // again before opening, and discard a result if identity changed meanwhile.
    if (!canUseNativeFolderDialog(selectedDaemonId, await fetchLocalDaemonId())) return;
    let path: string | null = null;
    try {
      path = await window.electronAPI!.selectDirectory();
    } catch (err) {
      toast.error(err);
      return;
    }
    if (!path || !canUseNativeFolderDialog(selectedDaemonId, await fetchLocalDaemonId())) return;
    onSelect(path, selectedDaemonId);
    // That dialog had no room for the warning the picker shows.
    const warning = pathColonWarning(path);
    if (warning) toast.warning(warning);
    if (closeOnSelect) onClose();
  };

  // Breadcrumbs, root first. The root crumb is the volume root as the daemon
  // reports it, which is why it is derived rather than hardcoded to "/": on
  // Windows the top of the tree is `C:\`, and a "/" button there would
  // navigate to a path that does not exist.
  const crumbs = pathCrumbs(resolvedPath);
  const colonWarning = pathColonWarning(resolvedPath);

  // Filter entries based on showHidden toggle, and sort: directories first, then alphabetically
  const filteredEntries = entries
    .filter((entry) => showHidden || !entry.isHidden)
    .sort((a, b) => {
      if (a.isDirectory && !b.isDirectory) return -1;
      if (!a.isDirectory && b.isDirectory) return 1;
      return a.name.localeCompare(b.name);
    });

  return (
    <Modal
      open={isOpen}
      onClose={onClose}
      title={shownDaemon ? `Choose a folder on ${machineName}` : "Choose a folder"}
      size="lg"
    >
      <div className="flex flex-col gap-4">
        {/* Which machine's disk this is. Every machine is offered, offline
            ones too: browsing one says it is offline, in words. */}
        {machineSelectable && daemons.length > 0 && (
          <MachineSelect
            id="directory-picker-machine"
            label="Machine"
            machines={daemons}
            value={shownDaemonId}
            onChange={switchMachine}
            localDaemonId={localDaemonId}
          />
        )}

        {/* Go to a typed path */}
        <form
          className="flex items-center gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            const path = typedPath.trim();
            if (path) navigateTo(path);
          }}
        >
          <label className="sr-only" htmlFor="directory-picker-path">
            Folder path
          </label>
          <input
            id="directory-picker-path"
            type="text"
            value={typedPath}
            onChange={(event) => setTypedPath(event.target.value)}
            placeholder="Type a folder path, or browse below"
            spellCheck={false}
            autoComplete="off"
            data-testid="directory-picker-path"
            className="h-8 min-w-0 flex-1 rounded-md border border-input bg-background px-2.5 font-mono text-xs text-foreground placeholder:font-sans placeholder:text-muted-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
          <button
            type="submit"
            disabled={!typedPath.trim()}
            className="flex h-8 items-center rounded-md px-2.5 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40"
          >
            Go
          </button>
        </form>

        {/* Breadcrumb navigation */}
        <div className="flex items-center gap-1 text-sm font-mono overflow-x-auto pb-1 min-h-[32px]">
          {crumbs.map((crumb, index) => {
            const isLast = index === crumbs.length - 1;
            return (
              <span key={crumb.path} className="flex items-center gap-1 flex-shrink-0">
                {index > 0 && (
                  <ChevronRight className="w-3 h-3 text-muted-foreground/50" />
                )}
                <button
                  onClick={() => navigateTo(crumb.path)}
                  className={cn(
                    "px-1.5 py-0.5 rounded transition-colors",
                    isLast
                      ? "text-foreground font-medium"
                      : "text-muted-foreground hover:bg-muted hover:text-foreground",
                  )}
                >
                  {crumb.name}
                </button>
              </span>
            );
          })}
        </div>

        {/* Toolbar */}
        <div className="flex items-center justify-between">
          <button
            onClick={navigateUp}
            disabled={!resolvedPath || isAtRoot}
            className="flex h-8 items-center gap-1.5 rounded-md px-2.5 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40"
          >
            <ArrowUp className="w-3.5 h-3.5" />
            Up
          </button>
          <div className="flex items-center gap-1">
            <button
              onClick={() => {
                setCreateError(null);
                setNewFolderName("");
                setIsCreatingFolder((v) => !v);
              }}
              disabled={!resolvedPath || serverIgnoresMachine}
              className="flex h-8 items-center gap-1.5 rounded-md px-2.5 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40"
              title="Create a new folder here"
            >
              <FolderPlus className="w-3.5 h-3.5" />
              New folder
            </button>
            <button
              onClick={() => setShowHidden(!showHidden)}
              className="flex h-8 items-center gap-1.5 rounded-md px-2.5 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
              title={showHidden ? "Hide hidden files" : "Show hidden files"}
            >
              {showHidden ? (
                <EyeOff className="w-3.5 h-3.5" />
              ) : (
                <Eye className="w-3.5 h-3.5" />
              )}
              {showHidden ? "Hide hidden" : "Show hidden"}
            </button>
          </div>
        </div>

        {/* Inline "New folder" creator */}
        {isCreatingFolder && !serverIgnoresMachine && (
          <div className="flex flex-col gap-2 rounded-md border border-border/60 bg-background p-3">
            <div className="flex items-center gap-2">
              <FolderPlus className="w-4 h-4 text-primary-ink flex-shrink-0" />
              <input
                autoFocus
                type="text"
                value={newFolderName}
                onChange={(e) => setNewFolderName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void handleCreateFolder();
                  } else if (e.key === "Escape") {
                    e.preventDefault();
                    setIsCreatingFolder(false);
                    setNewFolderName("");
                    setCreateError(null);
                  }
                }}
                placeholder="New folder name"
                disabled={isSubmittingFolder}
                className="h-8 min-w-0 flex-1 rounded-md border border-input bg-card px-2.5 text-sm font-mono focus:outline-none focus:ring-2 focus:ring-ring focus:border-primary disabled:opacity-60"
              />
              <button
                type="button"
                onClick={() => void handleCreateFolder()}
                disabled={isSubmittingFolder || !newFolderName.trim()}
                className="flex h-8 items-center gap-1.5 rounded-md bg-primary px-3 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90 disabled:cursor-not-allowed disabled:opacity-50"
              >
                {isSubmittingFolder && (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                )}
                Create
              </button>
              <button
                type="button"
                onClick={() => {
                  setIsCreatingFolder(false);
                  setNewFolderName("");
                  setCreateError(null);
                }}
                disabled={isSubmittingFolder}
                className="rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-40"
                aria-label="Cancel new folder"
                title="Cancel"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            </div>
            {createError && (
              <span className="text-xs text-destructive-ink">{createError}</span>
            )}
          </div>
        )}

        {/* Error state */}
        {error && (
          <div className="rounded-md border border-destructive/30 bg-destructive/10 p-3 text-destructive-ink" role="alert">
            <div className="flex items-start gap-2">
              <AlertCircle className="w-4 h-4 flex-shrink-0 mt-0.5" />
              <span className="text-sm">{error}</span>
            </div>
          </div>
        )}

        {/* Directory listing */}
        <div className="min-h-[300px] max-h-[400px] overflow-y-auto rounded-md border border-border/60 bg-background">
          {isLoading ? (
            <div className="flex items-center justify-center py-12">
              <Loader2 className="w-5 h-5 animate-spin text-muted-foreground" />
              <span className="ml-2 text-sm text-muted-foreground">
                Loading...
              </span>
            </div>
          ) : filteredEntries.length === 0 && !error ? (
            <div className="flex items-center justify-center py-12 text-sm text-muted-foreground">
              Empty directory
            </div>
          ) : (
            <div className="divide-y divide-border/50">
              {filteredEntries.map((entry) => (
                <button
                  key={entry.path}
                  onClick={() => {
                    if (entry.isDirectory) {
                      navigateTo(entry.path);
                    }
                  }}
                  disabled={!entry.isDirectory}
                  className={`w-full flex items-center gap-3 px-4 py-2.5 text-left text-sm transition-colors ${
                    entry.isDirectory
                      ? "cursor-pointer text-foreground hover:bg-muted"
                      : "cursor-default text-muted-foreground/50"
                  }`}
                >
                  {entry.isDirectory ? (
                    <Folder className="w-4 h-4 text-primary-ink flex-shrink-0" />
                  ) : (
                    <File className="w-4 h-4 text-muted-foreground/40 flex-shrink-0" />
                  )}
                  <span
                    className={`font-mono truncate ${
                      entry.isHidden ? "opacity-60" : ""
                    }`}
                  >
                    {entry.name}
                  </span>
                  {entry.isSymlink && (
                    <span className="text-xs text-muted-foreground/50 flex-shrink-0">
                      symlink
                    </span>
                  )}
                  {entry.isDirectory && (
                    <ChevronRight className="w-3.5 h-3.5 text-muted-foreground/40 ml-auto flex-shrink-0" />
                  )}
                </button>
              ))}
            </div>
          )}
        </div>

        {/* Current selection display */}
        {resolvedPath && (
          <div className="truncate rounded-md border border-border/60 bg-background px-3 py-2 font-mono text-sm text-muted-foreground" title={resolvedPath}>
            {resolvedPath}
          </div>
        )}
        {colonWarning && (
          <div
            role="status"
            className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning-ink"
          >
            <AlertTriangle className="mt-0.5 h-4 w-4 flex-shrink-0" aria-hidden="true" />
            <span>{colonWarning}</span>
          </div>
        )}

        {/* Actions */}
        <div className="flex justify-end gap-2 pt-1">
          {nativeDialog && (
            <button
              type="button"
              onClick={() => void chooseWithSystemDialog()}
              data-testid="directory-picker-system-dialog"
              className="mr-auto inline-flex h-9 items-center justify-center gap-2 rounded-md px-3 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              Use system dialog…
            </button>
          )}
          <button
            type="button"
            onClick={onClose}
            className="inline-flex h-9 items-center justify-center gap-2 rounded-md border border-input bg-card px-4 text-sm font-medium text-foreground transition-colors hover:bg-muted focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
          >
            Cancel
          </button>
          <button
            type="button"
            onClick={handleSelect}
            disabled={!resolvedPath || listing.isFetching || !!error || otherMachinesListing}
            className="inline-flex h-9 items-center justify-center gap-2 rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground shadow-sm transition-colors hover:bg-primary/90 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:opacity-50 disabled:cursor-not-allowed"
          >
            {selectLabel}
          </button>
        </div>
      </div>
    </Modal>
  );
}