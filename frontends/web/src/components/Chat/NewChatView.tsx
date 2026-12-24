import { logger } from "../../lib/logger";
import { useState, useEffect, useMemo, useRef, type ReactNode } from "react";
import { AddMachineSheet } from "../Machines/AddMachineSheet";
import { useChatStore } from "../../store/chatStore"; // For getState() only
import { useWorktreeStore } from "../../store/worktreeStore";
import { useProjectStore } from "../../store/projectStore";
import { useAttachmentStore } from "../../store/attachmentStore";
import { useWorkspaceStateStore } from "../../store/workspaceStateStore";
import { useApiKeySetupStore } from "../../store/apiKeySetupStore";
import { useModalStore } from "../../store/modalStore";
import { ConnectAiPrompt } from "../OnboardingFlow/PendingProviderBanner";
import { isMissingProviderKeyError, trackSendBlocked } from "../../lib/sendBlocked";
import { useChatParamsStore } from "../../store/chatParamsStore";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { useDaemonWait } from "@/hooks/useDaemonWait";
import { useBundledDaemonPending } from "@/hooks/useBundledDaemonPending";
import { useCapability } from "@/lib/surfaceContext";
import {
  DEFAULT_MACHINE,
  NO_MACHINE,
  NO_MACHINE_COMPOSER_HINT,
  defaultChatMachine,
  defaultMachineDaemon,
  hasMachine,
  startOptionsForMachine,
  type ChatMachineChoice,
} from "@/lib/chatMachine";
import { createProjectFromRepo, getCachedProjects, useProjectDaemonInstalls, useProjects, type Project } from "@/hooks/project-queries";
import { useProjectGroups } from "@/hooks/project-group-queries";
import {
  defaultChatScope,
  groupCheckoutLabel,
  groupMemberCheckout,
  groupMembers,
  listOfNames,
  memberCheckout,
  type ChatScope,
  type ScopeMember,
} from "@/lib/chatScope";
import type { ScopeGroup } from "@/lib/projectGroups";
import { useShellGroupId } from "@/lib/urlState/shellScopeStore";
import { followShellGroup, resetNewChatScope, setNewChatGroup, useNewChatGroupId } from "../../store/newChatScopeStore";
import {
  canChoose,
  canSetUpElsewhere,
  isSettingUpAnywhere,
  moveSourceDaemonIds,
  preferredDaemonIds,
  projectPlacement,
  setUpPathOn,
  startBlockedReason,
} from "@/lib/projectPlacement";
import { describeCloneError } from "../Projects/cloneTargets";
import { DetachOldMachineOffer, type OldMachine } from "../Projects/DetachOldMachineOffer";
import { NestedRepoStatus } from "../Projects/NestedRepoStatus";
import { StaysOnMachineList } from "../Projects/StaysOnMachineList";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectCheckoutState } from "@/gen/reliant/v1/filesystem_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import {
  choiceLeavesWorkspace,
  resolveChatMachine,
  startChoice,
  workspaceFilterMachine,
  workspaceMachine,
  workspacesOnMachine,
} from "@/lib/workspaceMachine";
import { daemonLabel } from "../Automations/daemonChoices";
import { DaemonWaitState } from "../DaemonWaitState";
import { NewChatScopeChip } from "./NewChatScopeChip";
import { ChatScopeStrip } from "./ChatScopeStrip";
import { isProjectNotOnChosenMachine, projectCheckoutMissing } from "@/lib/daemon-errors";
import { ProjectPlacementNotice } from "./ProjectPlacementNotice";
import { AttachProjectFolderDialog } from "../Projects/AttachProjectFolderDialog";
import { useCurrentMachineStore } from "../../store/currentMachineStore";
import { MachinePicker } from "./MachinePicker";
import { useMakeDefaultMachine } from "@/hooks/useMakeDefaultMachine";
import { capabilities } from "@/services/controlPlane/capabilities";
import { ChatInput, type ComposerPrefill } from "./ChatInput";
import { newChatAttachmentDraftId } from "./NewChatDraftBoundary";
import { ReliantIcon } from "../icons/ReliantIcon";
import { CreateWorktreeModal } from "../Worktrees/CreateWorktreeModal";
import { LoadMoreWorktreesRow } from "../Worktrees/LoadMoreWorktreesRow";
import { DiscoverWorktreesModal } from "../Worktrees/DiscoverWorktreesModal";
import {
  FolderGit2,
  ChevronDown,
  Check,
  Search,
  FolderPlus,
  CloudOff,
} from "lucide-react";
import { ResumeDaemonPill } from "./ResumeDaemonPill";
import { OomKillBanner } from "./OomKillBanner";
import { DiskPressureBanner } from "./DiskPressureBanner";
import { MachineHealthBanner } from "./MachineHealthBanner";
import { toast } from "sonner";
import { cn } from "../../lib/utils";
import Tooltip from "../forge-ui/tooltip";
import { trackEvent } from "../../lib/analytics";
import { PendingFirstMessage } from "./PendingFirstMessage";
import { useCurrentWorktree, useCachedWorktrees, getCachedWorktree } from "../../hooks/worktree-queries";
import { useNewChatMachineStore } from "../../store/newChatMachineStore";
import { navigateToNewChatUrl, patchNewChatUrl } from "../../lib/chatRoute";
import { openNewChat } from "../../store/openChat";
import { newChatAppFor, useNewChatAppStore } from "../../store/newChatAppStore";
import { NewChatAppTag } from "../Projects/ChatAppTag";
import {
  OPEN_CREATE_WORKTREE_EVENT,
  clearCreateWorktreeRequest,
  createWorktreeRequested,
} from "../Onboarding/checklistRequests";

// A group chat's members being cloned onto its machine: how often the start
// re-reads where they are, and how long it waits for them to land.
const MEMBER_SETUP_POLL_MS = 3_000;
const MEMBER_SETUP_TIMEOUT_MS = 15 * 60_000;

// Text handed back after a failed start goes through the composer's prefill.
// Its ids count up from here, so they can never equal a host's prefill id
// (hosts count up from 0) and be skipped as one already applied.
const RESTORED_PREFILL_BASE_ID = 1_000_000;

/**
 * Why a start failed on a project not checked out on the chat's machine,
 * once nothing more could be done from here (a group start clones what can
 * be cloned first, and starts again).
 */
function missingMemberMessage(options: {
  name: string;
  machine: string;
  state: ProjectCheckoutState | undefined;
  installError?: string;
  /** It is a repository, so it can be cloned. */
  canClone: boolean;
  /** Another machine of the user's that has it. */
  switchTo?: string;
  inGroup: boolean;
}): string {
  const { name, machine, state, canClone, switchTo, inGroup } = options;
  if (state === ProjectCheckoutState.CLONING) return `${name} is still being cloned onto ${machine}. Send again once it lands.`;
  if (state === ProjectCheckoutState.CLONE_FAILED) {
    const why = options.installError?.trim();
    return `Cloning ${name} onto ${machine} failed${why ? `: ${why}` : ""}. Send again to try once more.`;
  }
  if (!canClone) {
    const out = inGroup ? ` or take ${name} out of the group` : "";
    return switchTo
      ? `${name} is a folder on ${switchTo} with no repository to clone, so it can't be put on ${machine}. Start the chat on ${switchTo}${out}.`
      : `${name} is a folder on another machine with no repository to clone, so it can't be put on ${machine}. Connect the machine that holds it${out}.`;
  }
  return `${name} isn't set up on ${machine} yet. Send again once it is.`;
}

interface NewChatViewProps {
  tabId: string;
  onNavigateToWorktrees?: () => void;
  isFocused?: boolean; // NEW: Whether this pane has focus
  onChatCreated?: (chatId: string) => void; // Optional: Callback when chat is created (for command center)
  /**
   * Shown below the workspace controls, by a host whose chat is about one
   * thing (the workflow editor) and has something specific to suggest. Told
   * whether the chat will run with no machine.
   */
  emptyState?: (context: { noMachine: boolean }) => ReactNode;
  composerPrefill?: ComposerPrefill;
  /**
   * The home host's additions to the welcome block, for a pane with no host
   * empty state: a heading under the mark, and a panel under the workspace
   * controls (the app shell puts the project's apps there — Apps/HomeNewChat).
   */
  heading?: ReactNode;
  welcomePanel?: ReactNode;
  /**
   * Show the scope chip and the scope line (the chat window's global New
   * chat starts on a project or a project group, and lets the user change
   * it: Chat/NewChatScopeChip, lib/chatScope.ts). Off for a host whose chat
   * belongs to one project already, like the workflow editor's.
   */
  showProjectChip?: boolean;
  /**
   * Show, and send, the app the chat is about when a screen started it from
   * one (newChatAppStore): the app console's "Start a chat here", Ask
   * Reliant. Off for a host whose chat is about something else already.
   */
  showAppTag?: boolean;
}

interface ScopeData {
  /** The person's groups; undefined until read. */
  groups: ScopeGroup[] | undefined;
  /** Whether the server answers groups at all. */
  groupsAvailable: boolean;
  projects: Project[];
}
const NO_SCOPE_DATA: ScopeData = { groups: undefined, groupsAvailable: false, projects: [] };

/**
 * The reads the scope chip needs (the person's groups and projects), mounted
 * only where the chip is: a host without it (the workflow editor) asks
 * nothing of either service.
 */
function NewChatScopeReads({ onData }: { onData: (data: ScopeData) => void }) {
  const { groups, available } = useProjectGroups();
  const { projects } = useProjects();
  useEffect(() => onData({ groups, groupsAvailable: available, projects }), [groups, available, projects, onData]);
  return null;
}

export function NewChatView({
  tabId: _tabId,
  isFocused = true, // Default to focused
  onChatCreated,
  emptyState,
  composerPrefill,
  heading,
  welcomePanel,
  showProjectChip = false,
  showAppTag = false,
}: NewChatViewProps) {
  const [isCreating, setIsCreating] = useState(false);
  // The message being sent while StartChat is in flight (PendingFirstMessage).
  const [pendingFirst, setPendingFirst] = useState<{
    content: string;
    attachmentCount: number;
  } | null>(null);
  // A failed start hands its text back to the composer through `prefill`.
  const [restoredPrefill, setRestoredPrefill] = useState<ComposerPrefill | null>(null);
  // A new prefill from the host supersedes text handed back earlier.
  useEffect(() => {
    setRestoredPrefill(null);
  }, [composerPrefill?.id]);
  const [showAddMachine, setShowAddMachine] = useState(false);
  const [showCreateWorktreeModal, setShowCreateWorktreeModal] = useState(false);
  const [showDiscoverWorktreeModal, setShowDiscoverWorktreeModal] = useState(false);
  const [showWorkspaceDropdown, setShowWorkspaceDropdown] = useState(false);
  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState<
    string | undefined
  >(undefined);
  const chatInputRef = useRef<HTMLTextAreaElement>(null);
  const workspaceDropdownRef = useRef<HTMLDivElement>(null);

  const currentWorktree = useCurrentWorktree();
  const currentProject = useProjectStore((state) => state.currentProject);
  // The workspaces the app already holds (main, the selection, whatever a
  // picker has paged in); opening the picker loads the list itself.
  const worktrees = useCachedWorktrees(currentProject?.id);
  const switchWorktreeContext = useWorktreeStore(
    (state) => state.switchWorktreeContext
  );
  const ensureApiKeyOrShowModal = useApiKeySetupStore(
    (state) => state.ensureApiKeyOrShowModal
  );
  const {
    activeDaemon,
    daemons,
    loading: daemonLoading,
    answered: daemonsAnswered,
    refresh: refreshDaemons,
  } = useDaemonStatus();
  const daemonConnected = Boolean(activeDaemon);

  // Where the chat runs (NO_MACHINE_CHATS.md §2.1). Null until the user picks:
  // the default is the user's machine whenever they have one, and No machine
  // only when they have none at all. A machine that is starting, asleep or
  // reconnecting still counts — the composer waits for it — and the desktop
  // app's own daemon gets the moments it needs to register before an empty
  // list means "none".
  const canPickMachine = useCapability("chatDaemonSelection");
  const [machineChoice, setMachineChoice] = useState<ChatMachineChoice | null>(null);
  const [attachDaemonId, setAttachDaemonId] = useState<string | null>(null);
  const awaitingBundledDaemon = useBundledDaemonPending(hasMachine(daemons));
  // The machine a new chat lands on is the one the project is installed on
  // (research/CHAT_MACHINE_PLACEMENT.md), so the picker names that one.
  // While a clone onto one of them is landing, the rows are re-read so the
  // machine turns ready (and the composer opens) without a reload.
  const [installsPollMs, setInstallsPollMs] = useState<number | false>(false);
  const installs = useProjectDaemonInstalls(true, installsPollMs);
  const installRows = installs.data ?? [];

  // What the chat starts on: one project or one group (lib/chatScope.ts).
  // The default follows the shell's scope (a group when the shell is on one,
  // else the current project); a pick in the scope chip holds until the
  // shell moves (store/newChatScopeStore). Only where the scope chip is: a
  // host without it owns the chat's project.
  const showScope = showProjectChip;
  const shellGroupId = useShellGroupId();
  const [scopeData, setScopeData] = useState<ScopeData>(NO_SCOPE_DATA);
  const { groups, groupsAvailable, projects: allProjects } = showScope ? scopeData : NO_SCOPE_DATA;
  // A project shared to read cannot hold a chat; a group never widens access.
  const workableProjects = useMemo(() => allProjects.filter((p) => !p.viewer_access), [allProjects]);
  const shellDefault = defaultChatScope({ shellGroupId, groups, projectId: currentProject?.id });
  const shellDefaultGroupId = shellDefault?.kind === "group" ? shellDefault.groupId : null;
  useEffect(() => {
    if (showScope) followShellGroup(shellDefaultGroupId);
  }, [showScope, shellDefaultGroupId]);
  const draftGroupId = useNewChatGroupId();
  const draftGroup = draftGroupId ? groups?.find((g) => g.id === draftGroupId) : undefined;
  // A group the list no longer holds (deleted, another org's) is not offered.
  const scopeGroupId = showScope && draftGroupId && (groups === undefined || draftGroup) ? draftGroupId : null;
  const scope: ChatScope | null = scopeGroupId
    ? { kind: "group", groupId: scopeGroupId }
    : currentProject
      ? { kind: "project", projectId: currentProject.id }
      : null;
  const onGroup = scope?.kind === "group";
  const groupProjects = useMemo(() => (draftGroup ? groupMembers(draftGroup, workableProjects) : []), [draftGroup, workableProjects]);
  // Which of the user's machines have this project (lib/projectPlacement.ts):
  // the picker offers those, and sets the project up on any other first.
  const placement = projectPlacement(installRows, currentProject?.id);
  const settingUpAnywhere = isSettingUpAnywhere(installRows, currentProject?.id);
  useEffect(() => {
    setInstallsPollMs(settingUpAnywhere ? 3_000 : false);
  }, [settingUpAnywhere]);
  const { makeDefault } = useMakeDefaultMachine();
  // Until the registry has answered, nothing is known about the user's
  // machines — including when the first read failed (a tab waking with a dead
  // connection). An empty list then is not "no machine", and No machine is a
  // one-way choice.
  // A project with no checkout lives in Reliant only: its chats run with no
  // machine, and the server refuses any other.
  const projectNoCheckout = !onGroup && Boolean(currentProject?.no_checkout);
  const defaultMachine = defaultChatMachine({
    daemons,
    loading: !daemonsAnswered,
    awaitingBundledDaemon,
    noCheckout: projectNoCheckout,
  });
  // A different project is a different set of checkouts: its new chat starts
  // from the default machine again, unless the user picked a machine first
  // and the new project is on it (or being set up there) — the project
  // picker offers exactly those for a picked machine (NewChatProjectChip).
  const [machineChoiceProjectId, setMachineChoiceProjectId] = useState(currentProject?.id);
  if (machineChoiceProjectId !== currentProject?.id) {
    setMachineChoiceProjectId(currentProject?.id);
    const keep =
      machineChoice !== null &&
      machineChoice !== DEFAULT_MACHINE &&
      machineChoice !== NO_MACHINE &&
      placement.known &&
      canChoose(placement, machineChoice);
    if (!keep) setMachineChoice(null);
  }
  const requestedMachine = useNewChatMachineStore((state) => state.pending);
  // The app this chat starts from, for this project only (newChatAppStore).
  const appTag = useNewChatAppStore((state) => state.tag);
  const appName = showAppTag ? newChatAppFor(appTag, currentProject?.id) : undefined;
  // A branch workspace is a checkout on one machine, so selecting one selects
  // its machine (lib/workspaceMachine.ts); the server refuses anything else.
  const machineIds = new Set(daemons.map((d) => d.daemonId));
  const selectedWorkspace = selectedWorkspaceId
    ? (worktrees.find((w) => w.id === selectedWorkspaceId) ?? getCachedWorktree(selectedWorkspaceId))
    : undefined;
  const effectiveChoice = projectNoCheckout ? NO_MACHINE : canPickMachine ? machineChoice : null;
  const resolvedMachine = resolveChatMachine({
    choice: effectiveChoice,
    fallback: defaultMachine ?? DEFAULT_MACHINE,
    workspaceDaemonId: onGroup ? undefined : workspaceMachine(selectedWorkspace, machineIds),
  });
  const machine = resolvedMachine.value;
  const noMachine = machine === NO_MACHINE;
  // The machine the workspace list is narrowed to, and that a workspace made
  // or adopted from here goes on; undefined leaves both to the server.
  const workspaceMachineId = workspaceFilterMachine(effectiveChoice, resolvedMachine);
  // A chat on a machine still waits for one to be connected, as before.
  const machineReady = noMachine || daemonConnected;

  // The machine "default" names: where the project is (or is landing), by
  // the server's own default order (lib/chatMachine defaultMachineDaemon).
  // On a group, its first member (the server's primary) anchors the default.
  const anchorProjectId = onGroup ? groupProjects[0]?.id : currentProject?.id;
  const defaultDaemon = defaultMachineDaemon(daemons, preferredDaemonIds(installRows, anchorProjectId));
  const machineName = (daemonId: string) =>
    daemonLabel(daemons.find((d) => d.daemonId === daemonId), daemonId);
  // The machine the chat will run on, when it is one: the pick, else what the
  // default resolves to. A workspace's machine has the project by definition.
  const runsOnDaemonId = noMachine
    ? undefined
    : machine === DEFAULT_MACHINE
      ? defaultDaemon?.daemonId
      : machine;
  useEffect(() => {
    if (isFocused) useCurrentMachineStore.getState().setCurrentMachine(runsOnDaemonId ?? null);
  }, [isFocused, runsOnDaemonId]);

  // A group's members on the chat's machine: each checked out, or cloned
  // there before the chat starts. One that cannot be (a plain folder
  // elsewhere), or no machine at all, holds the composer.
  const groupMembersOnMachine: ScopeMember[] = onGroup
    ? groupProjects.map((p) => ({ ...p, checkout: groupMemberCheckout(installRows, p, runsOnDaemonId) }))
    : [];
  const groupLabel = onGroup ? groupCheckoutLabel(groupMembersOnMachine) : null;
  const groupBlock = onGroup
    ? groupProjects.length > 11
      ? "A group chat supports at most 11 projects; choose a smaller group."
      : noMachine
      ? "A group chat needs a machine: its projects are checked out side by side on one."
      : // Until the list answers, nothing is known to hold it.
        draftGroup && groupLabel?.blocked
          ? `${draftGroup?.name ?? "This group"}: ${groupLabel.text}.`
          : null
    : null;
  // The members being cloned onto the machine on the way to a group chat's start.
  const [settingUpMembers, setSettingUpMembers] = useState<string[] | null>(null);

  // Never a send that fails: a machine the project is not set up on (or is
  // still landing on) holds the composer, and says what to do.
  const placementBlock =
    !onGroup && canPickMachine && currentProject && runsOnDaemonId && !resolvedMachine.lockedBy
      ? startBlockedReason({
          placement,
          daemonId: runsOnDaemonId,
          projectName: currentProject.name,
          machineName: machineName(runsOnDaemonId),
          canClone: canSetUpElsewhere(currentProject),
        })
      : null;
  const placementSettingUp = Boolean(runsOnDaemonId) && placement.stateOn(runsOnDaemonId ?? "") === "setting_up";

  // Set the project up on a machine that lacks it: the same clone "Clone it
  // onto <machine>" runs (CreateProjectFromRepo), into the project's path when
  // that machine can have it (setUpPathOn). A plain folder has nothing to
  // clone from, so it is only explained.
  const platformOf = (daemonId: string) => daemons.find((d) => d.daemonId === daemonId)?.platform;
  // A machine holding the project may be outside the listed ones (another
  // org's); its install row still carries the server's name for it.
  const holderName = (daemonId: string) =>
    daemons.some((d) => d.daemonId === daemonId)
      ? machineName(daemonId)
      : (installRows.find((row) => row.daemon_id === daemonId && row.daemon_name)?.daemon_name ?? machineName(daemonId));
  const isOnline = (daemonId: string) => {
    const status = daemons.find((d) => d.daemonId === daemonId)?.status;
    return status === DaemonStatus.ACTIVE || status === DaemonStatus.IDLE;
  };
  // A set-up started here, and the machines the project was on then: once
  // the clone lands, the user is offered (never sent) a detach of those.
  const [movedOnto, setMovedOnto] = useState<{
    projectId: string;
    targetId: string;
    oldMachines: OldMachine[];
  } | null>(null);
  const setUpProjectOn =
    currentProject && canSetUpElsewhere(currentProject)
      ? async (daemonId: string) => {
          const path = setUpPathOn({
            installs: installRows,
            projectId: currentProject.id,
            path: currentProject.path,
            daemonId,
            platformOf,
          });
          const oldMachines = moveSourceDaemonIds(installRows, currentProject.id, daemonId, isOnline).map((id) => ({
            daemonId: id,
            name: holderName(id),
          }));
          await createProjectFromRepo({
            cloneUrl: currentProject.remote_url ?? "",
            daemonId,
            name: currentProject.name,
            ...(path ? { path } : {}),
          });
          setMovedOnto({ projectId: currentProject.id, targetId: daemonId, oldMachines });
        }
      : undefined;
  // What a set-up leaves behind, read from the machine the project is on now
  // (an online one first), shown in the picker before a set-up is chosen.
  const moveSourceId = currentProject ? moveSourceDaemonIds(installRows, currentProject.id, undefined, isOnline)[0] : undefined;
  const setUpNote =
    currentProject && setUpProjectOn && moveSourceId ? (
      <StaysOnMachineList projectId={currentProject.id} daemonId={moveSourceId} machineName={holderName(moveSourceId)} />
    ) : undefined;
  // The chosen machine's checkout, for its nested repositories' progress.
  const runsOnInstall = runsOnDaemonId
    ? installRows.find((row) => row.project_id === currentProject?.id && row.daemon_id === runsOnDaemonId)
    : undefined;
  const moveOffer = movedOnto && currentProject && movedOnto.projectId === currentProject.id ? movedOnto : null;
  // "Add to <machine>" (ProjectPlacementNotice, and the failed send's toast):
  // the set-up above, then the machine pinned as the user's pick, since the
  // default would otherwise move to a machine that already has the project.
  // The composer opens on its own once the clone lands (the rows poll).
  const addProjectTo = setUpProjectOn
    ? async (daemonId: string) => {
        try {
          await setUpProjectOn(daemonId);
        } catch (err) {
          throw new Error(describeCloneError(err, machineName(daemonId)));
        }
        handleMachineChange(daemonId);
      }
    : undefined;
  // A machine of the user's that has the project, to run the chat there instead.
  const readyElsewhereId =
    runsOnDaemonId && placementBlock
      ? daemons.find((d) => d.daemonId !== runsOnDaemonId && placement.stateOn(d.daemonId) === "ready")?.daemonId
      : undefined;

  const daemonWait = useDaemonWait({
    waiting: !machineReady && !daemonLoading,
    onRetry: refreshDaemons,
  });

  // Find the main worktree for this project
  const mainWorktree = worktrees.find((w) => w.is_main === true);

  // Filter out the main worktree and archived ones from the dropdown list, and
  // the workspaces on a machine other than the chosen one.
  const nonMainWorktrees = workspacesOnMachine(
    worktrees.filter((w) => !w.is_main && !w.deleted_at),
    workspaceMachineId,
  );
  // With several machines and none chosen, each workspace says where it is.
  const showWorkspaceMachines = daemons.length > 1 && !workspaceMachineId;

  // Focus the composer on entry, but don't pull focus out of a control the
  // person reached while it was mounting (that would dismiss the switcher).
  useEffect(() => {
    if (!isFocused) return;
    const initialFocus = document.activeElement;
    const timer = setTimeout(() => {
      const active = document.activeElement;
      if (active !== document.body && active !== initialFocus) return;
      if (active?.closest('[role="dialog"]')) return;
      chatInputRef.current?.focus();
    }, 100);
    return () => clearTimeout(timer);
  }, [isFocused]);

  // NOTE: We intentionally do NOT clear tempNewChatParams on mount.
  // ChatInput's workflow-change effect handles clearing when the workflow changes.
  // Clearing here would wipe user-set params (e.g. model) when NewChatView
  // remounts between chat creation attempts.

  // Check for API key and show setup modal if not configured
  useEffect(() => {
    ensureApiKeyOrShowModal();
  }, [ensureApiKeyOrShowModal]);

  // Close workspace dropdown when clicking outside
  useEffect(() => {
    const handleClickOutside = (event: MouseEvent) => {
      if (
        workspaceDropdownRef.current &&
        !workspaceDropdownRef.current.contains(event.target as Node)
      ) {
        setShowWorkspaceDropdown(false);
      }
    };
    if (showWorkspaceDropdown) {
      document.addEventListener("mousedown", handleClickOutside);
      return () =>
        document.removeEventListener("mousedown", handleClickOutside);
    }
  }, [showWorkspaceDropdown]);

  // Sync selected workspace with currentWorktree from the store
  useEffect(() => {
    const activeWorktrees = worktrees.filter((w) => !w.deleted_at);
    const selectedStillValid =
      selectedWorkspaceId &&
      activeWorktrees.some((w) => w.id === selectedWorkspaceId);

    if (selectedWorkspaceId && !selectedStillValid) {
      const newSelection =
        currentWorktree?.id || mainWorktree?.id || activeWorktrees[0]?.id;
      logger.info(
        "[NewChatView] Selected workspace no longer valid, resetting",
        {
          previousId: selectedWorkspaceId,
          newId: newSelection,
          reason: "workspace_archived_or_deleted",
        }
      );
      setSelectedWorkspaceId(newSelection);
      return;
    }

    // Sync with global currentWorktree when it changes
    const bestWorkspace =
      currentWorktree?.id || mainWorktree?.id || activeWorktrees[0]?.id;

    if (!selectedWorkspaceId || (currentWorktree?.id && selectedWorkspaceId !== currentWorktree.id)) {
      if (bestWorkspace) {
        setSelectedWorkspaceId(bestWorkspace);
      }
    }
  }, [currentWorktree?.id, mainWorktree?.id, worktrees, selectedWorkspaceId]);

  // A group chat's members not on its machine are cloned there first, then
  // the start waits for every one to land (AttachProjectToChat's rule: each
  // project must be checked out on the chat's machine). A clone that fails,
  // or that has not landed in MEMBER_SETUP_TIMEOUT_MS, fails the start with
  // the message handed back. `members` defaults to the ones the picker found
  // missing; a start the server refused for one it thought was there sets
  // that one up the same way (memberToSetUp).
  const setUpGroupMembers = async (daemonId: string, members: ReadonlyArray<ScopeMember> = groupMembersOnMachine) => {
    const pending = members.filter((m) => m.checkout === "will_clone" || m.checkout === "cloning");
    if (pending.length === 0) return;
    setSettingUpMembers(pending.map((m) => m.name));
    const target = machineName(daemonId);
    for (const member of pending) {
      if (member.checkout !== "will_clone") continue;
      const path = setUpPathOn({
        installs: installRows,
        projectId: member.id,
        path: workableProjects.find((p) => p.id === member.id)?.path,
        daemonId,
        platformOf,
      });
      try {
        await createProjectFromRepo({ cloneUrl: member.remote_url ?? "", daemonId, name: member.name, ...(path ? { path } : {}) });
      } catch (err) {
        throw new Error(`Couldn't clone ${member.name} onto ${target}: ${describeCloneError(err, target)}`);
      }
    }
    const deadline = Date.now() + MEMBER_SETUP_TIMEOUT_MS;
    for (;;) {
      const rows = (await installs.refetch()).data ?? [];
      const rowOf = (projectId: string) => rows.find((r) => r.project_id === projectId && r.daemon_id === daemonId);
      const failed = pending.find((m) => rowOf(m.id)?.install_state === ProjectInstallState.FAILED);
      if (failed) {
        const why = rowOf(failed.id)?.install_error?.trim();
        throw new Error(`Couldn't clone ${failed.name} onto ${target}${why ? `: ${why}` : "."}`);
      }
      if (pending.every((m) => rowOf(m.id)?.install_state === ProjectInstallState.INSTALLED)) return;
      if (Date.now() > deadline) {
        throw new Error(`${listOfNames(pending.map((m) => m.name))} ${pending.length === 1 ? "is" : "are"} still being cloned onto ${target}. Send again once ${pending.length === 1 ? "it lands" : "they land"}.`);
      }
      await new Promise((resolve) => setTimeout(resolve, MEMBER_SETUP_POLL_MS));
    }
  };

  // A group start the server refused because a member is not checked out on
  // the chat's machine, when the picker's record said otherwise (stale, or
  // the project missing from it): the member to set up there before the
  // start is sent again. Null when there is nothing to set up: a plain
  // folder (no repository to clone), a refusal about anything else, or a
  // member set up once already in this start (`tried`), so a start never
  // loops. The primary's refusal (daemonchoice: "project is not installed on
  // that daemon") names no project; it is the group's first member, as the
  // server picks it.
  const memberToSetUp = (
    error: unknown,
    daemonId: string,
    tried: ReadonlySet<string>,
  ): { daemonId: string; member: ScopeMember } | null => {
    const missing = projectCheckoutMissing(error);
    const projectId = missing?.projectId ?? (isProjectNotOnChosenMachine(error) ? groupProjects[0]?.id : undefined);
    const project = projectId ? groupProjects.find((p) => p.id === projectId) : undefined;
    if (!project || tried.has(project.id)) return null;
    const target = missing?.daemonId || daemonId;
    if (missing?.state === ProjectCheckoutState.CLONING) return { daemonId: target, member: { ...project, checkout: "cloning" } };
    const remote = project.remote_url || missing?.remoteUrl;
    if (!remote) return null;
    return { daemonId: target, member: { ...project, remote_url: remote, checkout: "will_clone" } };
  };

  // The scope chip's picks. A group is the draft's until the shell moves. A
  // project opens its new chat on the machine the picker named: one that is
  // not there yet ("Will be cloned") is cloned there first, and the chat
  // waits on that machine for it (the composer holds until the clone lands).
  // A machine the person picked stays picked.
  const explicitMachine = canPickMachine && effectiveChoice && effectiveChoice !== NO_MACHINE ? effectiveChoice : null;
  const pickGroup = (groupId: string) => setNewChatGroup(groupId);
  const pickProject = (project: Project) => {
    setNewChatGroup(null);
    if (project.id === currentProject?.id) return;
    const checkout = memberCheckout(installRows, project, runsOnDaemonId);
    const target = runsOnDaemonId;
    if (!target || (checkout !== "will_clone" && checkout !== "cloning")) {
      void openNewChat({ projectId: project.id, ...(explicitMachine ? { daemonId: explicitMachine } : {}) });
      return;
    }
    if (checkout === "cloning") {
      void openNewChat({ projectId: project.id, daemonId: target });
      return;
    }
    const targetName = machineName(target);
    const path = setUpPathOn({ installs: installRows, projectId: project.id, path: project.path, daemonId: target, platformOf });
    createProjectFromRepo({ cloneUrl: project.remote_url ?? "", daemonId: target, name: project.name, ...(path ? { path } : {}) })
      .then(() => openNewChat({ projectId: project.id, daemonId: target }))
      .catch((err: unknown) => {
        toast.error(`Couldn't set up ${project.name} on ${targetName}`, { description: describeCloneError(err, targetName) });
      });
  };

  const handleCreateAndSend = async (
    content: string,
    attachmentIds?: string[],
    workflow?: string | null,
    workflowParams?: Record<string, unknown>
  ) => {
    if (!machineReady) {
      trackSendBlocked("no_machine");
      toast.error("No machine connected", {
        description: "Start a machine to begin chatting, or continue without a machine.",
      });
      return;
    }
    if (placementBlock) {
      trackSendBlocked("project_not_on_machine");
      toast.error("Not set up on that machine yet", { description: placementBlock });
      return;
    }
    if (groupBlock) {
      // More projects than a group chat takes is not something missing.
      if (groupProjects.length <= 11) trackSendBlocked(noMachine ? "no_machine" : "project_not_on_machine");
      toast.error("Can't start this group chat here", { description: groupBlock });
      return;
    }
    if ((!content.trim() && !attachmentIds?.length) || isCreating) return;

    setIsCreating(true);
    // The composer has already cleared; until the chat exists, this is the
    // only place the message is on screen.
    setPendingFirst({ content, attachmentCount: attachmentIds?.length ?? 0 });
    try {
      // A chat with no machine runs in the project's main checkout: a branch
      // workspace is a checkout on one machine. A group chat runs in its
      // primary's main checkout, and the server picks the primary.
      const chatWorktreeId = onGroup ? undefined : noMachine ? mainWorktree?.id : selectedWorkspaceId || mainWorktree?.id;
      const machineStart = startOptionsForMachine(startChoice(resolvedMachine));
      const startNoMachine = machineStart.no_machine;
      // A group chat names the machine its members were checked against
      // (and are cloned onto), so it lands where they are.
      const daemonId = onGroup ? (machineStart.daemon_id ?? runsOnDaemonId) : machineStart.daemon_id;
      if (onGroup && runsOnDaemonId) {
        await setUpGroupMembers(runsOnDaemonId);
      }

      if (!chatWorktreeId && !onGroup) {
        const error = `Cannot create chat: No worktree found. worktrees.length=${worktrees.length}, mainWorktree=${mainWorktree?.id}`;
        console.error(error);
        throw new Error(error);
      }

      const start = () =>
        useChatStore
          .getState()
          .startChat(chatWorktreeId, content, attachmentIds, workflowParams, workflow, undefined, {
            daemonId,
            noMachine: startNoMachine,
          }, { appName, ...(scopeGroupId ? { projectGroupId: scopeGroupId } : {}) });
      // A group start is one step: a member the server found missing from
      // the chat's machine is cloned there, and the start sent again (under
      // the same message id: a refused start made nothing), never bounced.
      const setUpDuringStart = new Set<string>();
      let chat: Awaited<ReturnType<typeof start>>;
      for (;;) {
        try {
          chat = await start();
          break;
        } catch (error) {
          const next = onGroup && daemonId ? memberToSetUp(error, daemonId, setUpDuringStart) : null;
          if (!next) throw error;
          logger.info("[NewChatView] Group member missing from the chat's machine; setting it up, then starting again", {
            projectId: next.member.id,
            daemonId: next.daemonId,
            checkout: next.member.checkout,
          });
          setUpDuringStart.add(next.member.id);
          await setUpGroupMembers(next.daemonId, [next.member]);
        }
      }
      // The tag was for this chat; the next new chat is about no app.
      if (appName) useNewChatAppStore.getState().clear();
      // The group went with this chat; the next new chat starts from the shell's scope.
      if (scopeGroupId) resetNewChatScope();

      trackEvent('chat_created', {
        has_attachments: Boolean(attachmentIds?.length),
        workflow: workflow ?? 'default',
        no_machine: noMachine,
      });

      useChatParamsStore.getState().transferTempToChat(chat.id);
      useChatStore.getState().selectChat(chat);

      if (onChatCreated) {
        onChatCreated(chat.id);
      }

      const projectId = useProjectStore.getState().currentProject?.id;
      if (projectId) {
        useAttachmentStore.getState().clearAttachments(newChatAttachmentDraftId(projectId));
        useWorkspaceStateStore.getState().clearNewChatDraft(projectId);
      }
    } catch (error) {
      console.error("Failed to create chat:", error);
      // A group member not on the chat's machine (the record the picker read was stale): say which, and where.
      const missing = projectCheckoutMissing(error);
      // The chat's own project not on its machine: the record the composer
      // checks was stale. Re-read it (the placement note then holds the
      // composer, with its action) and offer the same add from the toast.
      const primaryMissing =
        !onGroup &&
        Boolean(currentProject) &&
        (missing ? missing.projectId === currentProject?.id : isProjectNotOnChosenMachine(error));
      const missingOn = (primaryMissing && (missing?.daemonId || runsOnDaemonId)) || undefined;
      // A clone already landing there needs no second one.
      const canAddOn = missingOn && missing?.state !== ProjectCheckoutState.CLONING ? missingOn : undefined;
      if (primaryMissing) void installs.refetch();
      if (primaryMissing || missing) trackSendBlocked("project_not_on_machine");
      const missingAttached =
        missing && (onGroup || missing.projectId !== currentProject?.id)
          ? getCachedProjects().find((p) => p.id === missing.projectId)
          : undefined;
      // A group member the start could not set up (memberToSetUp): what
      // stands in the way, and a machine of the user's that has it, to start
      // the chat there instead.
      const switchTo =
        missingAttached && onGroup
          ? missing?.availableDaemonIds.find((id) => id !== missing.daemonId && daemons.some((d) => d.daemonId === id))
          : undefined;
      const errorMessage = missingAttached
        ? missingMemberMessage({
            name: missingAttached.name,
            machine: machineName(missing?.daemonId ?? ""),
            state: missing?.state,
            installError: missing?.installError,
            canClone: Boolean(missingAttached.remote_url || missing?.remoteUrl),
            switchTo: switchTo ? machineName(switchTo) : undefined,
            inGroup: onGroup,
          })
        : primaryMissing && currentProject
          ? `${currentProject.name} isn't on ${missingOn ? machineName(missingOn) : "that machine"}.`
          : error instanceof Error
          ? error.message
          : "An unexpected error occurred";
      // Hand the text back: the composer cleared it on send, and a chat that
      // was never created has no transcript to recover it from. Attachments
      // cannot be handed back from here (the composer released them), so say so.
      setRestoredPrefill((previous) => ({
        text: content,
        id: (previous?.id ?? RESTORED_PREFILL_BASE_ID) + 1,
      }));
      toast.error("Couldn't start the chat", {
        description: attachmentIds?.length
          ? `${errorMessage} Your message is back in the box; attach your files again before sending.`
          : `${errorMessage} Your message is back in the box.`,
        ...(switchTo
          ? { action: { label: `Switch to ${machineName(switchTo)}`, onClick: () => handleMachineChange(switchTo) } }
          : canAddOn && addProjectTo
          ? {
              action: {
                label: `Add to ${machineName(canAddOn)}`,
                onClick: () => {
                  addProjectTo(canAddOn).catch((err: unknown) => {
                    toast.error(`Couldn't add ${currentProject?.name ?? "the project"} to ${machineName(canAddOn)}`, {
                      description: err instanceof Error ? err.message : undefined,
                    });
                  });
                },
              },
            }
          : {}),
      });
      // Refused for want of an AI: the way out is the setup dialog, over the
      // text just handed back.
      if (isMissingProviderKeyError(errorMessage)) useModalStore.getState().openModal("api-key-setup");
      throw error;
    } finally {
      setIsCreating(false);
      setPendingFirst(null);
      setSettingUpMembers(null);
    }
  };

  // The Setup Guide's "Create a workspace": a request made while this view is
  // mounted arrives as the event; one made from another page is waiting when
  // the guide brings the person here, until the modal closes (checklistRequests.ts).
  useEffect(() => {
    const handler = () => {
      clearCreateWorktreeRequest();
      setShowCreateWorktreeModal(true);
    };
    window.addEventListener(OPEN_CREATE_WORKTREE_EVENT, handler);
    if (createWorktreeRequested()) setShowCreateWorktreeModal(true);
    return () => window.removeEventListener(OPEN_CREATE_WORKTREE_EVENT, handler);
  }, []);
  const closeCreateWorktreeModal = () => {
    clearCreateWorktreeRequest();
    setShowCreateWorktreeModal(false);
  };

  const handleWorktreeCreated = async (worktreeId: string) => {
    setShowWorkspaceDropdown(false);
    // Switch the global context too. Setting local state alone loses the
    // selection: the sync effect below sees an id that isn't the current
    // worktree and snaps the toggle back.
    await handleWorkspaceSelect(worktreeId);
  };

  // importWorktree refreshes the workspace lists itself.
  const handleWorktreesImported = (_importedWorktreeIds?: string[]) => {};

  const handleWorkspaceSelect = async (worktreeId: string | null) => {
    // Read from the cache rather than the render closure: a workspace created
    // moments ago is already cached but not yet in this render's list.
    if (worktreeId && currentProject) {
      const worktree = getCachedWorktree(worktreeId);
      if (worktree) {
        await switchWorktreeContext(currentProject.id, worktree);
        setSelectedWorkspaceId(worktreeId);
      }
    } else if (currentProject && mainWorktree) {
      await switchWorktreeContext(currentProject.id, mainWorktree);
      setSelectedWorkspaceId(mainWorktree.id);
    }
    setShowWorkspaceDropdown(false);
  };

  // Choosing a machine that does not hold the selected workspace falls back to
  // the main checkout, which every machine has.
  const handleMachineChange = (next: ChatMachineChoice) => {
    setMachineChoice(next);
    // On `/new`, the URL keeps the pick across a refresh (lib/chatRoute.ts).
    patchNewChatUrl({ machine: next || undefined });
    if (choiceLeavesWorkspace(next, resolvedMachine.lockedBy)) {
      void handleWorkspaceSelect(mainWorktree?.id ?? null);
    }
  };

  // The screen that opened this view named the machine the chat is for (Add
  // project's folder or clone, newChatMachineStore): taken once its project
  // is current, after the project-switch reset, and applied as the user's own
  // pick. Like a pick in the picker, it leaves a branch workspace that lives
  // on another machine for the main one, but only once the workspace
  // selection has settled: the open chat's workspace (and so its machine's
  // lock) is selected after this view mounts.
  const [machineRequest, setMachineRequest] = useState<string | null>(null);
  useEffect(() => {
    if (!currentProject?.id || requestedMachine?.projectId !== currentProject.id) return;
    const daemonId = useNewChatMachineStore.getState().take(currentProject.id);
    if (!daemonId) return;
    setMachineChoice(daemonId);
    setMachineRequest(daemonId);
  }, [currentProject?.id, requestedMachine]);
  const leaveForMain = useRef(() => {});
  leaveForMain.current = () => void handleWorkspaceSelect(mainWorktree?.id ?? null);
  useEffect(() => {
    if (!machineRequest || selectedWorkspaceId === undefined) return;
    if (choiceLeavesWorkspace(machineRequest, resolvedMachine.lockedBy)) leaveForMain.current();
    setMachineRequest(null);
  }, [machineRequest, selectedWorkspaceId, resolvedMachine.lockedBy]);

  // Get display name for selected workspace
  const selectedWorkspaceName = selectedWorkspaceId
    ? worktrees.find((w) => w.id === selectedWorkspaceId)?.branch ||
      worktrees.find((w) => w.id === selectedWorkspaceId)?.name ||
      (currentWorktree?.id === selectedWorkspaceId
        ? currentWorktree.branch || currentWorktree.name
        : null) ||
      "Select workspace"
    : currentProject?.default_branch || "main";

  // The composer's scope line (Chat/ChatScopeStrip) and its placeholder.
  const scopeMachineName = runsOnDaemonId && !noMachine ? machineName(runsOnDaemonId) : undefined;
  const scopeHeader = !showScope ? undefined : onGroup ? (
    groupProjects.length > 0 ? (
      <ChatScopeStrip
        variant="new-group"
        names={groupProjects.map((p) => p.name)}
        machineName={scopeMachineName}
        cloneNames={groupMembersOnMachine.filter((m) => m.checkout === "will_clone" || m.checkout === "cloning").map((m) => m.name)}
      />
    ) : undefined
  ) : currentProject ? (
    <ChatScopeStrip
      variant="new-project"
      name={currentProject.name}
      machineName={scopeMachineName}
      groupsAvailable={(groups?.length ?? 0) > 0}
    />
  ) : undefined;
  const scopePlaceholder = !showScope
    ? undefined
    : onGroup
      ? draftGroup
        ? `Describe a change across ${draftGroup.name}…`
        : undefined
      : currentProject
        ? `Describe a change in ${currentProject.name}…`
        : undefined;

  return (
    <div className="flex flex-col h-full min-h-0 bg-background">
      {showScope && <NewChatScopeReads onData={setScopeData} />}
      {/* Welcome Content */}
      <div className={cn("relative flex-1 min-h-0 overflow-y-auto", emptyState ? "px-4" : "px-8")}>
        <div className="pointer-events-none absolute inset-0 bg-[radial-gradient(circle_at_50%_38%,hsl(var(--muted)_/_0.16),transparent_62%)]" />

        {/* While the chat is being created, the message the user just sent
            takes the welcome block's place, sitting where the transcript will
            put it, above the composer. */}
        {pendingFirst ? (
          <div className="relative z-10 mx-auto flex min-h-full w-full max-w-5xl flex-col justify-end py-6">
            <PendingFirstMessage
              content={pendingFirst.content}
              attachmentCount={pendingFirst.attachmentCount}
            />
            {settingUpMembers && runsOnDaemonId && (
              <p role="status" data-testid="new-chat-members-setting-up" className="mt-2 text-center text-xs text-muted-foreground">
                Cloning {listOfNames(settingUpMembers)} onto {machineName(runsOnDaemonId)}, then starting the chat…
              </p>
            )}
          </div>
        ) : (
        /* Without a host empty state the welcome block is all there is, so
            it centres in the space above the composer instead of pinning to
            the top of an otherwise empty pane. */
        <div
          className={cn(
            "relative z-10 min-h-full w-full max-w-5xl mx-auto",
            emptyState ? "grid grid-rows-[auto_1fr]" : "flex flex-col justify-center",
          )}
        >
          <div className={cn("flex items-center justify-center", emptyState ? "pt-4" : "py-8")}>
            <div className="w-full max-w-xl mx-auto flex flex-col items-center text-center gap-3">
              <ResumeDaemonPill placement="inline" />

              {/* A host with its own empty state is a panel with its own
                  header, and needs the room. */}
              {!emptyState && (
                <div className="inline-flex h-10 w-10 items-center justify-center">
                  <ReliantIcon className="h-10 w-10" />
                </div>
              )}
              {!emptyState && heading}

              {/* Workspace controls */}
              <div
                className="w-full flex flex-wrap items-center justify-center gap-3"
                data-onboarding="workspace-buttons"
              >
                {/* What the chat starts on: one project or one group. The
                    global New chat picks it from the shell's scope; change it
                    here. */}
                {showScope && (
                  <NewChatScopeChip
                    scope={scope}
                    groups={groups}
                    projects={workableProjects}
                    installs={installRows}
                    machine={runsOnDaemonId ? { daemonId: runsOnDaemonId, name: machineName(runsOnDaemonId) } : undefined}
                    noMachine={noMachine}
                    onPickGroup={pickGroup}
                    onPickProject={pickProject}
                    canCreateGroups={groupsAvailable}
                    disabled={isCreating}
                  />
                )}

                {/* The app the chat is about, when it was started from one. */}
                {appName && (
                  <NewChatAppTag name={appName} disabled={isCreating} onRemove={() => {
                      useNewChatAppStore.getState().clear();
                      patchNewChatUrl({ app: undefined });
                    }} />
                )}

                {canPickMachine && !projectNoCheckout && (
                  <MachinePicker
                    value={machine}
                    onChange={handleMachineChange}
                    daemons={daemons}
                    defaultDaemon={defaultDaemon}
                    onMakeDefault={makeDefault}
                    project={
                      currentProject && !onGroup
                        ? {
                            name: currentProject.name,
                            placement,
                            onSetUp: setUpProjectOn,
                            onUseFolder: setAttachDaemonId,
                            describeError: describeCloneError,
                            setUpNote,
                          }
                        : undefined
                    }
                    disabled={isCreating}
                  />
                )}

                {/* Workspaces are checkouts on a machine; a chat with no
                    machine has none to pick, and a group chat runs in its
                    primary's main checkout, which the server picks. */}
                {!noMachine && !onGroup && (
                <>
                {/* Workspace Selector */}
                <div className="relative" ref={workspaceDropdownRef}>
                  <Tooltip
                    content="Workspaces are isolated copies of the project, powered by git worktrees — run several agents in parallel without conflicts."
                    side="top"
                  >
                    <button
                      onClick={() => setShowWorkspaceDropdown(!showWorkspaceDropdown)}
                      className="flex items-center gap-2 px-5 py-2.5 text-sm font-medium text-foreground bg-muted/40 border border-border/70 rounded-lg hover:border-border hover:bg-muted/60 transition-colors"
                    >
                      <FolderGit2 className="w-4 h-4" />
                      <span className="max-w-[180px] truncate">{selectedWorkspaceName}</span>
                      <ChevronDown className="w-3.5 h-3.5 opacity-60" />
                    </button>
                  </Tooltip>

                  {showWorkspaceDropdown && (
                    <div className="absolute top-full left-0 mt-1 border border-border/50 rounded-md elevation-4 z-[1000] min-w-60 bg-[var(--chat-dropdown-bg)] overflow-hidden">
                      <div className="overflow-y-auto max-h-60">
                        {/* Main workspace */}
                        <button
                          onClick={() => handleWorkspaceSelect(mainWorktree?.id ?? null)}
                          className={cn(
                            "w-full px-3 py-2 text-left text-xs transition-colors border-b hover:bg-muted",
                            selectedWorkspaceId === mainWorktree?.id && "bg-muted"
                          )}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div>
                              <div className="font-medium">
                                {mainWorktree?.branch || currentProject?.default_branch || "main"}
                              </div>
                              <div className="text-xs opacity-60">Main workspace</div>
                            </div>
                            {selectedWorkspaceId === mainWorktree?.id && (
                              <Check className="w-3 h-3 text-primary-ink flex-shrink-0" />
                            )}
                          </div>
                        </button>

                        {/* Other workspaces */}
                        {nonMainWorktrees.map((worktree) => (
                          <button
                            key={worktree.id}
                            onClick={() => handleWorkspaceSelect(worktree.id)}
                            className={cn(
                              "w-full px-3 py-2 text-left text-xs transition-colors border-b hover:bg-muted",
                              selectedWorkspaceId === worktree.id && "bg-muted"
                            )}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <div className="min-w-0">
                                <div className="font-medium truncate">{worktree.branch || worktree.name}</div>
                                {showWorkspaceMachines && worktree.daemon_id && (
                                  <div className="text-xs text-muted-foreground truncate">
                                    On {machineName(worktree.daemon_id)}
                                  </div>
                                )}
                              </div>
                              {selectedWorkspaceId === worktree.id && (
                                <Check className="w-3 h-3 text-primary-ink flex-shrink-0" />
                              )}
                            </div>
                          </button>
                        ))}

                        {nonMainWorktrees.length === 0 && (
                          <div className="px-3 py-2 text-xs text-muted-foreground border-b">
                            {workspaceMachineId && daemons.length > 1
                              ? `No other workspaces on ${machineName(workspaceMachineId)}`
                              : "No additional workspaces"}
                          </div>
                        )}
                        <LoadMoreWorktreesRow projectId={currentProject?.id} />
                      </div>

                      <div className="sticky bottom-0 bg-[var(--chat-dropdown-bg)] border-t border-border/50">
                        {/* Discover workspaces */}
                        <button
                          onClick={() => {
                            setShowDiscoverWorktreeModal(true);
                            setShowWorkspaceDropdown(false);
                          }}
                          className="w-full px-3 py-2 text-xs text-center border-b"
                        >
                          <div className="flex items-center justify-center gap-2 text-primary-ink">
                            <Search className="w-3 h-3" />
                            <span className="font-medium">Discover workspace</span>
                          </div>
                        </button>

                        {/* Create new */}
                        <button
                          onClick={() => {
                            setShowCreateWorktreeModal(true);
                            setShowWorkspaceDropdown(false);
                          }}
                          className="w-full px-3 py-2 text-xs text-center"
                        >
                          <div className="flex items-center justify-center gap-2 text-primary-ink">
                            <FolderPlus className="w-3.5 h-3.5 shrink-0 -translate-y-px" />
                            <span className="font-medium leading-none">New workspace</span>
                          </div>
                        </button>
                      </div>
                    </div>
                  )}
                </div>

                {/* Quick create workspace */}
                <Tooltip
                  content="Create an isolated copy of your codebase (a git worktree) so another agent can work in parallel without conflicts."
                  side="top"
                >
                  <button
                    onClick={() => setShowCreateWorktreeModal(true)}
                    className="flex items-center gap-2 px-5 py-2.5 text-sm font-medium text-foreground bg-muted/40 border border-border/70 rounded-lg hover:border-border hover:bg-muted/60 transition-colors"
                  >
                    <FolderPlus className="w-4 h-4 shrink-0" />
                    {/* Keep the selectors' text-sm line height, even on a wrapped row. */}
                    <span>New workspace</span>
                  </button>
                </Tooltip>
                </>
                )}
              </div>

              {/* Why the machine moved with the workspace. */}
              {canPickMachine && resolvedMachine.lockedBy && daemons.length > 1 && (
                <p role="note" data-testid="new-chat-workspace-machine-note" className="text-xs text-muted-foreground">
                  Runs on {machineName(resolvedMachine.lockedBy)}, where this workspace lives.
                </p>
              )}

              {/* Why the composer is holding: the project is not on the
                  chosen machine yet. Its action adds it there. */}
              {placementBlock && currentProject && runsOnDaemonId && (
                <ProjectPlacementNotice
                  projectName={currentProject.name}
                  machineName={machineName(runsOnDaemonId)}
                  state={placementSettingUp ? "setting_up" : placement.stateOn(runsOnDaemonId) === "failed" ? "failed" : "absent"}
                  reason={placementBlock}
                  onAdd={addProjectTo ? () => addProjectTo(runsOnDaemonId) : undefined}
                  switchTo={
                    readyElsewhereId
                      ? { name: machineName(readyElsewhereId), onSwitch: () => handleMachineChange(readyElsewhereId) }
                      : undefined
                  }
                  onUseFolder={() => setAttachDaemonId(runsOnDaemonId)}
                >
                  <NestedRepoStatus repos={runsOnInstall?.nested_repos} />
                </ProjectPlacementNotice>
              )}

              {/* Why a group chat cannot start here (a member that cannot
                  be put on the machine, or no machine). */}
              {groupBlock && (
                <p role="note" data-testid="new-chat-group-block" className="text-xs text-muted-foreground">
                  {groupBlock}
                </p>
              )}

              {/* The set-up started here landed: offer to detach the machine
                  it came from. An offer only, never done for the user. */}
              {moveOffer && currentProject && (
                <div className="w-full max-w-md text-left">
                  <DetachOldMachineOffer
                    projectId={currentProject.id}
                    projectName={currentProject.name}
                    targetName={machineName(moveOffer.targetId)}
                    targetInstalled={placement.stateOn(moveOffer.targetId) === "ready"}
                    oldMachines={moveOffer.oldMachines}
                  />
                </div>
              )}

              <button type="button" onClick={() => navigateToNewChatUrl({ general: "1" })} disabled={isCreating} className="rounded-md px-3 py-2 text-ui text-primary-ink hover:bg-foreground/5 disabled:opacity-60">
                Chat without a project
              </button>
              {!emptyState && welcomePanel && <div className="w-full pt-3">{welcomePanel}</div>}
            </div>
          </div>

          {emptyState && (
            <div className="w-full py-3">{emptyState({ noMachine })}</div>
          )}

        </div>
        )}
      </div>

      {/* OOM banner — machine ran out of memory recently (cloud daemons) */}
      <OomKillBanner />
      <MachineHealthBanner />
      <DiskPressureBanner />

      {/* Message Input - Collapsible when not focused */}
      {/* A machine that is BOOTING is not the same as one that was never
          started, but this banner used to say "No machine connected" for both
          — telling a user to go start a machine that was 15 seconds from
          ready. The shared wait state distinguishes them. */}
      {!machineReady && !daemonLoading && daemonWait.state && (
        <>
          <DaemonWaitState
            state={daemonWait.state}
            variant="inline"
            onRetry={
              capabilities.cloudDaemons
                ? daemonWait.retryNow
                : () => setShowAddMachine(true)
            }
          />
          {/* The machine is unavailable; the chat does not have to wait for it. */}
          {canPickMachine && (
            <div className="flex-shrink-0 px-4 pb-1 text-center text-xs text-muted-foreground">
              <button
                type="button"
                onClick={() => setMachineChoice(NO_MACHINE)}
                data-testid="new-chat-continue-without-machine"
                className="font-medium text-primary-ink hover:underline"
              >
                Continue without machine
              </button>{" "}
              — web &amp; integrations only
            </div>
          )}
        </>
      )}
      <ConnectAiPrompt hidden={isCreating} />
      {noMachine && (
        <p
          role="note"
          data-testid="new-chat-no-machine-hint"
          className="flex flex-shrink-0 items-center justify-center gap-1.5 px-4 pb-1.5 text-xs text-muted-foreground"
        >
          <CloudOff className="h-3 w-3" aria-hidden="true" />
          {NO_MACHINE_COMPOSER_HINT}
        </p>
      )}
      {isFocused ? (
        <div className="flex-shrink-0">
          <ChatInput
            ref={chatInputRef}
            onSend={handleCreateAndSend}
            // The project's new-chat draft, like the text beside it, so both survive a reload.
            attachmentDraftId={currentProject ? newChatAttachmentDraftId(currentProject.id) : undefined}
            disabled={isCreating || !machineReady || Boolean(placementBlock) || Boolean(groupBlock)}
            worktreeId={selectedWorkspaceId || mainWorktree?.id}
            prefill={restoredPrefill ?? composerPrefill}
            header={scopeHeader}
            placeholder={scopePlaceholder}
          />
        </div>
      ) : (
        <div className="p-2 border-t border-border bg-muted/20 text-center text-sm text-muted-foreground flex-shrink-0">
          Click to focus and start a new chat
        </div>
      )}

      {/* Workspace Modals */}
      {currentProject && (
        <>
          <CreateWorktreeModal
            isOpen={showCreateWorktreeModal}
            onClose={closeCreateWorktreeModal}
            onWorktreeCreated={handleWorktreeCreated}
            projectId={currentProject.id}
            daemonId={workspaceMachineId}
          />
          <DiscoverWorktreesModal
            isOpen={showDiscoverWorktreeModal}
            onClose={() => setShowDiscoverWorktreeModal(false)}
            onWorktreesImported={handleWorktreesImported}
            projectId={currentProject.id}
            daemonId={workspaceMachineId}
          />
        </>
      )}

      {attachDaemonId && currentProject && (
        <AttachProjectFolderDialog open project={currentProject} daemonId={attachDaemonId} lockMachine
          onClose={() => setAttachDaemonId(null)}
          onAttached={({ daemonId }) => handleMachineChange(daemonId)} />
      )}
      {showAddMachine && (
        <AddMachineSheet open onClose={() => setShowAddMachine(false)} onReady={() => refreshDaemons()} />
      )}
    </div>
  );
}