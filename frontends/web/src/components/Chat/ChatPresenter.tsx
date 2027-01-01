/**
 * ChatPresenter - Pure rendering component
 *
 * Receives all data as props and renders the chat interface.
 * No store subscriptions, no business logic - just pure rendering.
 */

import { useRef, useState, memo, useMemo, useEffect, useCallback, lazy, Suspense } from "react";
import { useCurrentMachineStore } from "../../store/currentMachineStore";
import { GripHorizontal, GripVertical } from "lucide-react";
import { ChatInputWrapper } from "./ChatInputWrapper";
import { GeneralChatComposer } from "./GeneralChatComposer";
import { ViewerNotice } from "../Sharing/ViewerNotice";
import { isReplyingMember } from "../../lib/chatAccess";
import { ChatThinkingIndicator } from "./ChatThinkingIndicator";
import { ChatMachineNoticeLine } from "./ChatMachineNotice";
import { QueuedForMachineNote } from "./QueuedForMachineNote";
import { MemberWaitNote, UsageLimitWaitNote } from "./UsageLimitWaitNote";
import { WaitingNote } from "./WaitingNote";
import { PersonalFundingPrompt } from "./PersonalFundingPrompt";
import { usageLimitWaitOf } from "@/lib/usageLimitWait";
import { ChatMessagesContainer } from "./ChatMessagesContainer";
import { ScrollToBottomButton } from "./ScrollToBottomButton";
import { SelectionReplyMenu } from "./SelectionReplyMenu";
import { ThreadLoadError } from "./ThreadLoadError";
import { TimelineCatchingUpIndicator, TimelineCatchUpOverlay, TimelineCatchUpStatus } from "./TimelineCatchUpOverlay";
import { useDelayedVisibility } from "../../hooks/useDelayedVisibility";
import {
  CATCH_UP_EXIT_MS,
  CATCH_UP_SHOW_DELAY_MS,
  isTimelineCatchingUp,
  timelineCatchUpCovers,
} from "../../lib/timelineCatchUp";
import { useTimelineSync } from "../../store/chatStoreHooks";
import { useChatOpenEnd } from "../../lib/chatOpenInteraction";
import { PermissionsPanelWrapper } from "./PermissionsPanelWrapper";
import { PermissionsPanel } from "./PermissionsPanel";
import { ChatHeader } from "./ChatHeader";
import { ResumeDaemonPill } from "./ResumeDaemonPill";
import { ComposerStatusSlot, RecoveryBanner, StatusSlotItem } from "./ComposerStatusSlot";
import { OomKillBanner } from "./OomKillBanner";
import { DiskPressureBanner } from "./DiskPressureBanner";
import { MachineHealthBanner } from "./MachineHealthBanner";
import { OrgMovedBanner } from "./OrgMovedBanner";
import { ComposerWakeStatus } from "./ComposerWakeStatus";
import { ContinueWithoutMachineButton, NoMachineComposerHint } from "./NoMachine";
import { MoveChatToMachineButton } from "./MoveChatToMachineButton";
import { continueBranchPoint } from "../../lib/chatMachine";
import { BackgroundWorkPill } from "./BackgroundWorkPill";
import { QueuedMessages } from "./QueuedMessages";
import type { WorkflowExecution } from "./ExecutionSidebar/types";
import { InterleavedTimeline } from "./thread-views";
import { WorkflowViewerPanel } from "../workflow/WorkflowViewerPanel";

import type { Message } from "../../api/client";
import type { Approval } from "../../gen/reliant/v1/approval_pb";
import type {
  ErrorUpdate,
  InfoUpdate,
  RunOutputUpdate,
  ConnectionStatus,
} from "../../types/streaming";
import { settingsSync, SETTINGS_KEYS } from "../../services/settingsSync";
import { useWorkspaceStateStore } from "../../store/workspaceStateStore";
import { useViewerStore } from "../../store/viewerStore";
import { ChatActivity, MessageRole } from "../../gen/reliant/v1/chat_pb";
import { useCapability } from "../../lib/surfaceContext";
import { useThreadMessages } from "../../hooks/message-queries";
import { useChat } from "../../hooks/chat-queries";
import { useMemberMailbox } from "../../hooks/member-mailbox";
import { useQueuedAgentMessages } from "../../hooks/queued-agent-messages";
import { isUnadoptedAutomation } from "../../lib/sidebarChatList";
import { unansweredMessage } from "../../lib/awaitingReply";
import { usePendingQuestions } from "../../hooks/question-queries";
import { questionForThread } from "../../lib/pendingQuestions";
import { chatMachineNotice, resolveChatMachine } from "../../lib/chatMachineNotice";
import { installedDaemonIds } from "../../lib/chatMachine";
import { useProjectDaemonInstalls } from "../../hooks/project-queries";
import { useWakingMachines } from "../../lib/machineWake";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { useChatActivity } from "../../store/activityStore";
import { TakeOverRunBar, useAdoptOnSend } from "./TakeOverRunBar";
import { FLOATING_BAR_SURFACE, FLOATING_BOTTOM_EDGE, TranscriptInsets, useFloatingChrome } from "./floatingChrome";
import { cn } from "../../lib/utils";
import { useLiveTurns, useToolUses, withLiveTurns, withToolUses } from "../Voice/liveTranscript";
import { withoutCallPlumbing } from "../Voice/callTimeline";
import { useComposerOnCall } from "../Voice/ComposerCallBar";
import { CallButtons, CallCardsAway, CallEmpty, CallQuestions, CallStage, useCallScreen } from "../Voice/CallScreen";
import { useVoiceCallStore } from "../Voice/voiceCallStore";
import { CallScreenContext } from "../Voice/callScreenContext";

// A member's composer is loaded when a member opens a chat they may reply in,
// never for the owner's own chats (the common case).
const MemberComposer = lazy(() => import("./MemberComposer").then((m) => ({ default: m.MemberComposer })));

interface ChatPresenterProps {
  // Message data
  messages: Message[];
  approvals: Approval[];
  errorEvents: ErrorUpdate[];
  infoEvents: InfoUpdate[];
  runOutputs: RunOutputUpdate[];

  // Chat state
  chatId: string | null;
  isChatBusy: boolean;
  pendingApprovals: Approval[];
  /** Connection of the selected chat's detail stream, not the user-wide feed. */
  connectionStatus: string;

  // Chat metadata
  worktreeId?: string | null;
  projectId?: string | null;
  needsRecovery?: boolean; // True when Temporal workflow was lost and user needs to send message to continue
  
  // Recovery callback - called when user confirms they want to restart the conversation
  onRestartConversation?: () => void;

  // Callbacks
  onSendMessage: (
    content: string,
    attachmentIds?: string[],
    workflow?: string | null,
    workflowParams?: Record<string, unknown>,
    targetThread?: string | null,
    selectedPresets?: Record<string, string | null>
  ) => Promise<void>;
  onStopStreaming: () => Promise<void>;

  // UI state
  isFocused?: boolean;
  paneId?: string;

  // Workflow execution sidebar/timeline metadata
  workflowExecution?: WorkflowExecution;
  workflowExecutions?: WorkflowExecution[];

  // Scroll-back paging (the initial message snapshot is bounded, so older
  // history is fetched on demand when the user scrolls to the top)
  onLoadOlderMessages?: () => void;
  isLoadingOlderMessages?: boolean;
  hasOlderMessages?: boolean;

  /** The host shows the chat's title itself; see ChatHeader.hideTitle. */
  hideChatTitle?: boolean;
  /**
   * The host renders the whole chat header itself (the mobile top bar and
   * Chat sheet), so no ChatHeader row mounts here at all.
   */
  hideHeader?: boolean;
  /**
   * Controlled thread selection, for a host whose own chrome picks the thread
   * (the mobile top bar and Chat sheet). Omit both to keep it local.
   * `onSelectThread` must be stable (a state setter): the reset-on-chat-change
   * effect depends on it.
   */
  selectedThreadId?: string | null;
  onSelectThread?: (threadId: string | null) => void;
}

export const ChatPresenter = memo(function ChatPresenter({
  messages,
  approvals,
  errorEvents,
  infoEvents,
  runOutputs,
  chatId,
  isChatBusy,
  pendingApprovals,
  connectionStatus,
  worktreeId,
  projectId,
  needsRecovery,
  onRestartConversation,
  onSendMessage,
  onStopStreaming,
  isFocused = true,
  paneId,
  workflowExecution,
  workflowExecutions,
  onLoadOlderMessages,
  isLoadingOlderMessages,
  hasOlderMessages,
  hideChatTitle,
  hideHeader,
  selectedThreadId: controlledThreadId,
  onSelectThread,
}: ChatPresenterProps) {
  const chatInputRef = useRef<HTMLTextAreaElement>(null);

  // The workflow viewer (side/inline panel, its mouse-drag resize handles,
  // and the execution-detail chrome it exposes) is desktop-only: it can't
  // fit an iPhone viewport even at its resize floor, and its handles have no
  // touch equivalent. chatExecutionSidebar is false for both mobile and
  // embed, so this single flag decides whether any of that state, effects,
  // or markup mount at all — never render-and-hide.
  const showDesktopChrome = useCapability("chatExecutionSidebar");
  // The mobile chat screen floats its chrome over the transcript (§4.3): the
  // band from the status slot down to the composer is lifted out of the
  // column, measured, and reserved as the transcript's bottom inset. Docked
  // everywhere else.
  const floatingChrome = useFloatingChrome();

  // Thread selection state (lifted up to share between header and timeline).
  // Controlled when the host owns the thread picker (mobile top bar).
  const [localThreadId, setLocalThreadId] = useState<string | null>(null);
  // Where the top bar lets the timeline render the prompt scrolled away from.
  const [pinnedPromptSlot, setPinnedPromptSlot] = useState<HTMLElement | null>(null);
  const selectedThreadId = controlledThreadId !== undefined ? controlledThreadId : localThreadId;
  const setSelectedThreadId = onSelectThread ?? setLocalThreadId;

  // Background-work pill reveals a running command in the Commands tab, which
  // already accepts a processId to preselect.
  const openCommandsViewer = useViewerStore((state) => state.openCommandsViewer);
  const handleSelectBackgroundCommand = useCallback(
    (processId: string) => {
      if (!projectId) return;
      openCommandsViewer(projectId, worktreeId ?? undefined, processId);
    },
    [openCommandsViewer, projectId, worktreeId],
  );

  // The queued mailbox is read HERE rather than inside the composer so the
  // attention band above the input has one owner and one order: what you
  // already sent and can still take back sits above the ambient readout of
  // what is running. Rendered from the composer, the strip could only ever
  // appear below the background-work pill, since the pill is a sibling the
  // composer is mounted after.
  //
  // The mailbox is the one the composer queues INTO, so both must derive the
  // target thread the same way: a selected side thread, else the chat's main
  // thread.
  const chatForQueue = useChat(chatId || undefined).data;
  const queueThreadId =
    selectedThreadId && selectedThreadId !== chatId
      ? selectedThreadId
      : chatForQueue?.workflowId;

  // The SAME "the agent is actually working" signal the composer computes, and
  // deliberately not isChatBusy — which is RUNNING *or* AWAITING_INPUT, so it
  // is still true while a question waits on the user. Two things read this and
  // both would be wrong under isChatBusy: the mailbox poll (an agent parked on
  // a question drains nothing, so polling it is pure noise), and the
  // "Interrupt & send now" button, which must not be offered when there is no
  // work in flight to stop.
  //
  // "A question waits on the user" is about the thread IN VIEW, the same one
  // the composer answers: a spawned agent parked on its own question does not
  // stop the main thread from working, and its question surfaces in the
  // background-work pill instead.
  const { data: pendingQuestions } = usePendingQuestions(chatId || undefined);
  const pendingQuestion = questionForThread(
    pendingQuestions?.questions,
    chatId || undefined,
    selectedThreadId,
    chatForQueue?.workflowId,
  );
  const hasPendingQuestion = !!pendingQuestion;
  const isAgentWorking = isChatBusy && !hasPendingQuestion;

  // The run is held until its machine comes up (research/QUEUE_UNTIL_DAEMON.md).
  // Read from the activity store, which streams activity changes, and not
  // from the chat query: that is a snapshot from its last fetch and does not
  // follow the run into (or out of) the wait. WAITING_FOR_DAEMON is also not
  // "running", so isChatBusy is false throughout it — everything that should
  // still speak for a held run (the footer, the queued strip) takes this too.
  const chatActivity = useChatActivity(chatId || "");
  const waitingOnMachine = chatActivity === ChatActivity.WAITING_FOR_DAEMON;
  // The run that held the user's message ended because its machine never
  // came up (failed to start, removed, or still down after hours). Nothing is
  // running, but the message is still queued for the machine: the server
  // sends it when the machine connects. The composer, the queued strip and
  // the footer speak for it as they do for a held run.
  const queuedForMachine = chatActivity === ChatActivity.QUEUED_FOR_MACHINE;
  const heldForMachine = waitingOnMachine || queuedForMachine;

  // A held run drains its mailbox on its first turn, so the strip keeps
  // polling while it waits; only interrupting needs work in flight.
  const {
    messages: queuedMessages,
    refresh: refreshQueuedMessages,
    forget: forgetQueuedMessage,
  } = useQueuedAgentMessages(
    chatId || undefined,
    // This strip is the owner's. A member's own queued messages are shown in
    // the transcript (useMemberMailbox), and anyone else has none.
    chatForQueue?.viewerAccess ? undefined : queueThreadId,
    isAgentWorking || waitingOnMachine,
  );

  // Workspace state store for persisting workflow viewer state
  const getWorkflowViewerOpen = useWorkspaceStateStore((state) => state.getWorkflowViewerOpen);
  const setWorkflowViewerOpen = useWorkspaceStateStore((state) => state.setWorkflowViewerOpen);
  const getWorkflowViewerMode = useWorkspaceStateStore((state) => state.getWorkflowViewerMode);
  const setWorkflowViewerModeStore = useWorkspaceStateStore((state) => state.setWorkflowViewerMode);

  // Workflow viewer mode: 'inline' (above chat) or 'side' (beside chat)
  // Initialize from settings immediately. Skipped entirely off desktop —
  // the value is never read once showDesktopChrome is false, and reading
  // it anyway would just be dead code exercising settingsSync for nothing.
  const [workflowViewerMode, setWorkflowViewerMode] = useState<'inline' | 'side'>(() => {
    if (!showDesktopChrome) return 'side';
    const stored = settingsSync.getSetting(SETTINGS_KEYS.WORKFLOW_VIEWER_DEFAULT_MODE, 'side');
    return (stored === 'inline' || stored === 'side') ? stored : 'side';
  });
  const workflowViewerModeRef = useRef(workflowViewerMode);
  
  // Workflow viewer open state - load from persisted state
  const [isWorkflowViewerOpen, setIsWorkflowViewerOpen] = useState(false);
  
  const [sidePanelWidth, setSidePanelWidth] = useState(400);
  const [inlineViewerHeight, setInlineViewerHeight] = useState(400); // Height for inline viewer
  const [isWorkflowViewerExpanded, setIsWorkflowViewerExpanded] = useState(false);
  const isResizingRef = useRef(false); // Track if a resize operation is in progress

  // Helper to update both local and persisted state
  const updateWorkflowViewerOpen = useCallback((open: boolean) => {
    setIsWorkflowViewerOpen(open);
    if (chatId && projectId) {
      setWorkflowViewerOpen(projectId, worktreeId ?? null, chatId, open);
    }
  }, [chatId, projectId, worktreeId, setWorkflowViewerOpen]);

  const updateWorkflowViewerMode = useCallback((mode: 'inline' | 'side') => {
    setWorkflowViewerMode(mode);
    workflowViewerModeRef.current = mode;
    // Save chat-specific mode if we have both chatId and projectId
    if (chatId && projectId) {
      setWorkflowViewerModeStore(projectId, worktreeId ?? null, chatId, mode);
    }
  }, [chatId, projectId, worktreeId, setWorkflowViewerModeStore]);

  // Load persisted workflow viewer state when chatId changes. Skipped off
  // desktop: the viewer never renders there (showDesktopChrome below), so
  // there is nothing for this state to drive.
  useEffect(() => {
    if (!showDesktopChrome || !chatId || !projectId) return;

    // Load persisted state
    const persistedOpen = getWorkflowViewerOpen(projectId, worktreeId ?? null, chatId);
    const persistedMode = getWorkflowViewerMode(projectId, worktreeId ?? null, chatId);

    // If we have persisted mode for this chat, use it (user has set a preference for this specific chat)
    if (persistedMode !== null) {
      setWorkflowViewerMode(persistedMode);
      workflowViewerModeRef.current = persistedMode;
    } else {
      // NEW chat - no persisted mode, use the setting
      const stored = settingsSync.getSetting(SETTINGS_KEYS.WORKFLOW_VIEWER_DEFAULT_MODE, 'side');
      const defaultMode = (stored === 'inline' || stored === 'side') ? stored : 'side';
      setWorkflowViewerMode(defaultMode);
      workflowViewerModeRef.current = defaultMode;
      // Don't persist it - only persist when user explicitly toggles
    }

    // Set open state from persisted state, or default based on workflow execution
    if (workflowExecution !== undefined) {
      // If workflow exists, use persisted state or default to true
      updateWorkflowViewerOpen(persistedOpen !== false);
    } else {
      // No workflow, use persisted state or default to false
      updateWorkflowViewerOpen(persistedOpen);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chatId, projectId, worktreeId]); // Only depend on chatId, projectId, worktreeId

  // When workflowExecution appears, restore persisted mode if it exists
  // This handles the case where a workflow starts after the chat is already loaded
  useEffect(() => {
    if (!showDesktopChrome || !chatId || !projectId || !workflowExecution) return;
    
    const persistedMode = getWorkflowViewerMode(projectId, worktreeId ?? null, chatId);
    
    // If we have persisted mode, use it (user has set a preference for this specific chat)
    if (persistedMode !== null) {
      setWorkflowViewerMode(persistedMode);
      workflowViewerModeRef.current = persistedMode;
    } else {
      // No persisted mode, use setting (for new chats)
      const stored = settingsSync.getSetting(SETTINGS_KEYS.WORKFLOW_VIEWER_DEFAULT_MODE, 'side');
      const defaultMode = (stored === 'inline' || stored === 'side') ? stored : 'side';
      setWorkflowViewerMode(defaultMode);
      workflowViewerModeRef.current = defaultMode;
      // Don't persist it - only persist when user explicitly toggles
    }
    
    // Open state is already handled in the chatId effect above
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workflowExecution?.id]); // Only when workflow execution ID changes


  // Keep ref in sync with state (already handled in updateWorkflowViewerMode)

  // Determine if viewers should be open based on mode and open state
  const isInlineWorkflowViewerOpen = showDesktopChrome && workflowViewerMode === 'inline' && isWorkflowViewerOpen && workflowExecution !== undefined;
  const isSidePanelWorkflowViewerOpen = showDesktopChrome && workflowViewerMode === 'side' && isWorkflowViewerOpen && workflowExecution !== undefined;


  // Show/hide the viewer, keeping whichever mode (inline or side) is already
  // set from the persisted per-chat preference or the global setting. Mode is
  // switched from inside the viewer panel itself, not from here.
  const handleToggleWorkflowViewer = useCallback(() => {
    updateWorkflowViewerOpen(!isWorkflowViewerOpen);
  }, [isWorkflowViewerOpen, updateWorkflowViewerOpen]);

  // Mode switch, driven by the viewer panel's own inline/side control.
  const handleToggleWorkflowViewerMode = useCallback(() => {
    updateWorkflowViewerMode(workflowViewerMode === 'inline' ? 'side' : 'inline');
  }, [workflowViewerMode, updateWorkflowViewerMode]);

  // Listen for settings changes (only update if no persisted mode exists - i.e., new chats)
  // This ensures new chats use the updated setting, but existing chats keep their preference.
  // No-op off desktop — nothing here is read once showDesktopChrome is false.
  useEffect(() => {
    if (!showDesktopChrome) return;
    const handleSettingsChange = () => {
      if (!chatId || !projectId) return;
      
      // Only update if we don't have persisted state for this chat (new chat)
      // Existing chats with persisted modes should keep their preference
      const persistedMode = getWorkflowViewerMode(projectId, worktreeId ?? null, chatId);
      if (persistedMode === null) {
        const stored = settingsSync.getSetting(SETTINGS_KEYS.WORKFLOW_VIEWER_DEFAULT_MODE, 'side');
        const newDefault = (stored === 'inline' || stored === 'side') ? stored : 'side';
        // Update the mode without persisting (since user hasn't explicitly set it for this chat)
        setWorkflowViewerMode(newDefault);
        workflowViewerModeRef.current = newDefault;
      }
    };
    
    window.addEventListener('appearance-updated', handleSettingsChange);
    return () => {
      window.removeEventListener('appearance-updated', handleSettingsChange);
    };
  }, [showDesktopChrome, chatId, projectId, worktreeId, getWorkflowViewerMode]);

  // Reset thread selection when navigating to a different chat. Only our own:
  // a host that controls it knows which thread goes with which chat (the
  // desktop chat's URL names it, `/c/<chat>/t/<thread>`; the mobile screen
  // resets its own), and resetting it here would drop a thread the URL opened.
  // Workflow viewer state is now loaded from persisted state in the effect above
  const threadControlled = controlledThreadId !== undefined;
  useEffect(() => {
    if (!threadControlled) setLocalThreadId(null);
  }, [chatId, threadControlled]);

  // Convert single thread ID to Set for timeline filtering
  const selectedThreads = useMemo(() => {
    if (selectedThreadId === null) return null; // null = show all
    return new Set([selectedThreadId]);
  }, [selectedThreadId]);

  // A selected SIDE thread is fetched on its own; the main thread keeps
  // reading the chat-wide list, which is already exactly the main transcript
  // (plus the interleaved thread-start / handoff markers the timeline draws
  // around it, which only exist in the chat-wide view).
  // The `!!` matters: `selectedThreadId && …` yields the FALSY OPERAND when
  // selectedThreadId is null, so the ternary's condition — and therefore the
  // whole expression — was `string | null`, while useThreadMessages takes
  // `string | undefined`. Coercing to a boolean keeps the branch value in the
  // `string | undefined` the hook expects.
  const selectedSideThreadId =
    !!selectedThreadId &&
    selectedThreadId !== chatId &&
    selectedThreadId !== "0" &&
    selectedThreadId !== ""
      ? selectedThreadId
      : undefined;
  // chatId is `string | null` on this component's props, while the hook takes
  // `string | undefined` — both mean "no chat selected", so normalize at the
  // boundary rather than widening the hook.
  const {
    data: selectedThreadMessages,
    hasOlder: threadHasOlder,
    isLoadingOlder: isLoadingOlderInThread,
    loadOlder: loadOlderInThread,
    loadFailed: threadLoadFailed,
    isRetrying: isRetryingThread,
    retry: retryThread,
  } = useThreadMessages(chatId ?? undefined, selectedSideThreadId);

  // Wrapper to inject selectedThreadId into onSendMessage
  const handleSendWithThread = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      workflow?: string | null,
      workflowParams?: Record<string, unknown>,
      _targetThread?: string | null, // ignored - we use selectedThreadId instead
      selectedPresets?: Record<string, string | null>
    ) => {
      await onSendMessage(content, attachmentIds, workflow, workflowParams, selectedThreadId, selectedPresets);
    },
    [onSendMessage, selectedThreadId]
  );
  // Replying in an automation run takes it over (§6.3). The composer starts
  // collapsed to a bar that says so; expanding it is per chat, so opening the
  // next run starts collapsed again.
  const handleAdoptingSend = useAdoptOnSend(chatForQueue, handleSendWithThread);

  // Which chat has a send awaiting the server. The server wakes the chat's
  // machine inside that call, so this is half of the "Waking <machine>…"
  // signal (ComposerWakeStatus); keyed by chat so a send left in flight by a
  // chat switch never lights the next chat's composer.
  const [sendingChatId, setSendingChatId] = useState<string | null>(null);
  const handleSend = useCallback(
    async (...args: Parameters<typeof handleAdoptingSend>) => {
      const sendingFor = chatId;
      setSendingChatId(sendingFor);
      try {
        await handleAdoptingSend(...args);
      } finally {
        setSendingChatId((current) => (current === sendingFor ? null : current));
      }
    },
    [handleAdoptingSend, chatId],
  );
  const [takeOverExpandedFor, setTakeOverExpandedFor] = useState<string | null>(null);

  // A chat with no machine by design (NO_MACHINE_CHATS.md): none of the
  // machine surfaces apply, and the composer says what the chat can do.
  const currentChat = chatForQueue?.id === chatId ? chatForQueue : undefined;
  const noMachine = !!currentChat?.noMachine;
  // Someone reading another person's chat. Nothing between the transcript and
  // the composer is theirs (queued messages, background work, approvals, the
  // machine). A member granted reply or manage gets the member's composer,
  // text only (MemberComposer); anyone else, an unknown level and a server
  // that names none included, reads it with ViewerNotice in the composer's
  // place (lib/chatAccess).
  const isViewer = !!currentChat?.viewerAccess;
  const isReplyingMemberHere = isReplyingMember(currentChat);
  useMemberMailbox(chatId, isReplyingMemberHere, connectionStatus === "connected");

  // The run is parked until a provider's usage limit resets (server-side timer;
  // it retries by itself). The reset time rides on the chat, the activity says
  // whether it applies.
  // Its note (Retry now, another model, Stop) is the owner's: a member at
  // reply or manage reads why it waits and nothing to press (MemberWaitNote),
  // the server sending them no retry time; a viewer at view, no note.
  const usageLimitWait =
    chatActivity === ChatActivity.WAITING_FOR_USAGE_LIMIT && !isViewer ? usageLimitWaitOf(currentChat) : undefined;
  const memberWait = chatActivity === ChatActivity.WAITING_FOR_USAGE_LIMIT && isReplyingMemberHere;
  // For a chat ON a machine that is unavailable, "Continue without machine"
  // branches at its latest stored main-thread message.
  const continueFromMessageId = useMemo(
    () => (noMachine ? undefined : continueBranchPoint(messages, currentChat?.workflowId || currentChat?.id)),
    [noMachine, messages, currentChat?.workflowId, currentChat?.id],
  );
  const showTakeOverBar =
    !!chatForQueue && chatForQueue.id === chatId && isUnadoptedAutomation(chatForQueue) && takeOverExpandedFor !== chatId;

  // Scroll state bridge: whether the transcript is at the bottom (drives the
  // scroll-to-bottom button), and the timeline's "jump to bottom and resume
  // following" callback (the button, and the composer after a send).
  const [timelineAtBottom, setTimelineAtBottom] = useState(true);
  const resumeFollowRef = useRef<(() => void) | null>(null);

  const handleResumeFollow = useCallback((cb: () => void) => {
    resumeFollowRef.current = cb;
  }, []);

  const scrollToBottom = useCallback(() => {
    resumeFollowRef.current?.();
  }, []);

  // Thinking indicator element, rendered as the timeline's footer
  const hasThinkingFooter =
    (isChatBusy || waitingOnMachine) && pendingApprovals.length === 0 && !hasPendingQuestion;
  // A held run that has not read the user's latest message yet is holding
  // THAT message: the footer says it is queued, not that it is stuck.
  const unanswered = useMemo(
    () => unansweredMessage(messages, currentChat?.workflowId || chatId || undefined),
    [messages, currentChat?.workflowId, chatId],
  );
  const latestMessageUnanswered = unanswered !== undefined;
  const messageQueuedForMachine = waitingOnMachine && latestMessageUnanswered;
  // The run ended and its message waits for the machine: a static line, not
  // the thinking indicator — nothing is running.
  const hasQueuedForMachineFooter =
    !hasThinkingFooter && queuedForMachine && latestMessageUnanswered && pendingApprovals.length === 0 && !hasPendingQuestion;

  // The chat's machine, read from the machine registry rather than from the
  // run (lib/chatMachineNotice). Whenever work is waiting — a live run, a run
  // held for (or a message queued for) the machine, a send in flight — and
  // the machine is coming up, reconnecting, asleep or failed, the footer says
  // so. The run's state does not gate it: chat 66a045ce's run was failing its
  // replay while its machine resumed, never reached the machine wait, and
  // read "Processing" throughout.
  useEffect(() => {
    if (isFocused && currentChat) {
      useCurrentMachineStore.getState().setCurrentMachine(currentChat.noMachine ? null : currentChat.activeDaemonId ?? null);
    }
  }, [isFocused, currentChat]);
  const sendingThisChat = !!chatId && sendingChatId === chatId;
  // Never for someone else's chat: the machine is the owner's, and the
  // reader's own machines say nothing about it.
  const workWaitsOnMachine =
    !isViewer &&
    !noMachine &&
    pendingApprovals.length === 0 &&
    !hasPendingQuestion &&
    (isAgentWorking || heldForMachine || sendingThisChat || usageLimitWait !== undefined);
  const { data: daemons } = useDaemonList({ enabled: workWaitsOnMachine });
  const wakes = useWakingMachines();
  const installs = useProjectDaemonInstalls(workWaitsOnMachine && !currentChat?.activeDaemonId);
  const chatMachineDaemon = workWaitsOnMachine
    ? resolveChatMachine(daemons, currentChat?.activeDaemonId, installedDaemonIds(installs.data ?? [], projectId ?? undefined))
    : undefined;
  const chatMachineWakeStartedAt = chatMachineDaemon ? wakes.get(chatMachineDaemon.daemonId) : undefined;
  const unansweredSentAt = unanswered ? Date.parse(unanswered.createdAt) : NaN;
  const machineNotice = useMemo(
    () =>
      chatMachineNotice({
        daemon: chatMachineDaemon,
        messageUnanswered: latestMessageUnanswered || sendingThisChat,
        messageSentAt: Number.isFinite(unansweredSentAt) ? unansweredSentAt : undefined,
        sending: sendingThisChat,
        runWaitingForMachine: waitingOnMachine,
        // A live run waiting off the machine wakes it itself on resume.
        runHeld: usageLimitWait ? "usage_limit" : isAgentWorking ? "run" : undefined,
        wakeStartedAt: chatMachineWakeStartedAt,
      }),
    [
      chatMachineDaemon,
      latestMessageUnanswered,
      sendingThisChat,
      waitingOnMachine,
      usageLimitWait,
      isAgentWorking,
      unansweredSentAt,
      chatMachineWakeStartedAt,
    ],
  );

  // What the thinking indicator times "no response yet" from: anything the
  // run shows — a new message, streamed text, run output.
  const lastMessage = messages[messages.length - 1];
  const lastBlock = lastMessage?.contentBlocks?.[lastMessage.contentBlocks.length - 1];
  const progressKey = `${messages.length}:${lastMessage?.id ?? ""}:${lastMessage?.contentBlocks?.length ?? 0}:${
    lastBlock?.content?.length ?? 0
  }:${runOutputs.length}`;
  const canShowRunStatus = showDesktopChrome && workflowExecution !== undefined;
  const handleShowRunStatus = useCallback(() => updateWorkflowViewerOpen(true), [updateWorkflowViewerOpen]);
  const handleStopRun = useCallback(() => {
    void onStopStreaming();
  }, [onStopStreaming]);

  // Work that waits for the machine is the owner's to cancel.
  const cancelChatId = heldForMachine && !isViewer && chatId ? chatId : undefined;

  // Memoized because it is a prop of the memo()'d timeline: a fresh element
  // on every render would re-render the whole transcript on each pass —
  // which, during streaming, is many times per second.
  const thinkingFooter = useMemo(() => {
    if (memberWait) {
      return <MemberWaitNote reason={currentChat?.usageLimitWaitReason} />;
    }
    if (machineNotice && usageLimitWait && chatId) {
      // Held on a usage limit with the machine asleep: the limit is still
      // what the run waits on (with its countdown and Retry now), and the
      // machine line says it will wake by itself when the run resumes.
      return (
        <div className="flex flex-col gap-1.5">
          <UsageLimitWaitNote chatId={chatId} wait={usageLimitWait} onStop={handleStopRun} />
          <ChatMachineNoticeLine notice={machineNotice} />
        </div>
      );
    }
    if (machineNotice) {
      return <ChatMachineNoticeLine notice={machineNotice} cancelChatId={cancelChatId} />;
    }
    if (usageLimitWait && chatId) {
      return <UsageLimitWaitNote chatId={chatId} wait={usageLimitWait} onStop={handleStopRun} />;
    }
    if (hasThinkingFooter) {
      return (
        <ChatThinkingIndicator
          chatId={chatId || undefined}
          filterThreadId={selectedThreadId}
          waitingOnMachine={waitingOnMachine}
          messageQueuedForMachine={messageQueuedForMachine}
          progressKey={progressKey}
          onShowRunStatus={canShowRunStatus ? handleShowRunStatus : undefined}
          onStop={isViewer ? undefined : handleStopRun}
          cancelChatId={cancelChatId}
        />
      );
    }
    return hasQueuedForMachineFooter ? <QueuedForMachineNote cancelChatId={cancelChatId} /> : undefined;
  }, [
    memberWait,
    currentChat?.usageLimitWaitReason,
    isViewer,
    machineNotice,
    usageLimitWait,
    hasThinkingFooter,
    hasQueuedForMachineFooter,
    chatId,
    selectedThreadId,
    waitingOnMachine,
    messageQueuedForMachine,
    progressKey,
    canShowRunStatus,
    handleShowRunStatus,
    handleStopRun,
    cancelChatId,
  ]);
  // A voice call in this chat: its turns, as they are said, until their saved
  // rows arrive (Voice/liveTranscript.ts).
  const liveTurns = useLiveTurns(chatId);
  const toolUses = useToolUses(chatId);
  const onCall = useComposerOnCall(chatId);
  const callOf = useVoiceCallStore((s) => (s.phase === "idle" ? null : s.chatId));
  // The transcript, and with it that footer, is only drawn once there is
  // something in it.
  const showsTimeline =
    // A call nobody has spoken on yet holds only its own bootstrap: an empty page, not "No messages yet".
    (messages.length > 0 && !(onCall && withoutCallPlumbing(messages).length === 0)) || liveTurns.length > 0 || runOutputs.length > 0 || errorEvents.length > 0 || infoEvents.length > 0;

  // With a thread selected, render THAT THREAD's own messages rather than the
  // chat-wide list narrowed down to it. Filtering only showed whatever part of
  // the thread happened to survive a window sized for the main transcript, so
  // selecting a busy spawn could show a fraction of it and look complete. The
  // thread-scoped read has the thread's newest page, and pages back from it.
  //
  // Only the thread branch is filtered here: `messages` arrives from
  // ChatContainer already sorted and TOOL-filtered, while the thread-scoped
  // read comes straight from the API with neither applied. Memoized because
  // this array is InterleavedTimeline's `messages` prop and the timeline is
  // memo()'d — filtering on every render would hand it a fresh array each
  // pass and defeat that memo entirely.
  const timelineMessages = useMemo(() => {
    if (!selectedThreadMessages) return withToolUses(withoutCallPlumbing(withLiveTurns(messages, liveTurns), callOf !== null && callOf === chatId), toolUses);
    return selectedThreadMessages.filter(
      (message: Message) => message.role !== MessageRole.TOOL
    );
  }, [selectedThreadMessages, messages, liveTurns, toolUses, callOf, chatId]);

  // The call's own page (Voice/CallScreen.tsx): the call beside the chat's own
  // thread. Not where the composer is not on screen: the away bar shows there.
  const call = useCallScreen({
    chatId,
    possible: !selectedSideThreadId && isFocused && !isViewer && !showTakeOverBar && !(isWorkflowViewerExpanded && workflowViewerMode === 'inline'),
    lines: showsTimeline ? timelineMessages.length : 0,
    composerAsks: hasPendingQuestion,
    questionOf: pendingQuestion?.questionId,
  });
  // On a call "Thinking" is the call's own word, and a sub-agent's row says
  // that it works. With no project there is no such row: the chat's agent does
  // the work itself, and its line stays. So does what the run waits for.
  const footerSaysTwice = call.on && !currentChat?.generalChat && hasThinkingFooter && !waitingOnMachine && !machineNotice && !usageLimitWait && !memberWait;

  // Catch-up overlay, for the timeline in view: the chat's (main thread) or
  // the selected side thread's (lib/timelineCatchUp). Delayed so a quick
  // catch-up shows nothing. It stands for the catch-up only while that lasts:
  // the render the timeline caught up in makes it usable, and the overlay
  // just fades out over it ("leaving", which covers and blocks nothing).
  // Only a timeline with nothing of its own to read is covered; a cached
  // transcript stays readable under a small indicator.
  const timelineSync = useTimelineSync(chatId, selectedSideThreadId);
  const timelineCatchingUp = isTimelineCatchingUp({
    ...timelineSync,
    messages: timelineMessages,
    connectionStatus,
  });
  const catchUpCovers = timelineCatchUpCovers({
    threadHistoryPending: timelineSync.threadHistoryPending,
    messages: timelineMessages,
  });
  const catchUpOverlay = useDelayedVisibility(timelineCatchingUp && catchUpCovers, {
    showDelayMs: CATCH_UP_SHOW_DELAY_MS,
    exitMs: CATCH_UP_EXIT_MS,
  });
  const catchUpIndicator = useDelayedVisibility(timelineCatchingUp && !catchUpCovers, {
    showDelayMs: CATCH_UP_SHOW_DELAY_MS,
    exitMs: CATCH_UP_EXIT_MS,
  });
  const catchUpOverlayVisible = catchUpOverlay === "shown";
  // The reader could not scroll while the overlay was up, so where they are
  // meant to be when it lifts is the end of the caught-up transcript. Under
  // the indicator they could, so catching up leaves them where they are (the
  // timeline itself follows the end for a reader who is at it).
  const catchUpOverlayWasVisibleRef = useRef(false);
  useEffect(() => {
    if (catchUpOverlayWasVisibleRef.current && !catchUpOverlayVisible) {
      scrollToBottom();
    }
    catchUpOverlayWasVisibleRef.current = catchUpOverlayVisible;
  }, [catchUpOverlayVisible, scrollToBottom]);
  // A chat far enough behind is caught up by a snapshot that shares nothing
  // with the cached transcript and replaces it: the row being read is gone, so
  // the place to be is the end. Any overlap and the reader keeps their place.
  const readWhileCatchingUpRef = useRef<{ chatId: typeof chatId; ids: Set<string> } | null>(null);
  useEffect(() => {
    if (timelineCatchingUp && !catchUpCovers) {
      if (readWhileCatchingUpRef.current?.chatId !== chatId) {
        readWhileCatchingUpRef.current = { chatId, ids: new Set(timelineMessages.map((m) => m.id)) };
      }
      return;
    }
    const read = readWhileCatchingUpRef.current;
    readWhileCatchingUpRef.current = null;
    if (!read || read.chatId !== chatId || timelineCatchingUp) return;
    if (!timelineMessages.some((m) => read.ids.has(m.id))) scrollToBottom();
  }, [chatId, timelineCatchingUp, catchUpCovers, timelineMessages, scrollToBottom]);
  // The chat.open interaction started for this chat (chatStore.selectChat,
  // or the mobile chat route) ends on the frame after the timeline is
  // usable: caught up, which lifts the overlay in the same render.
  useChatOpenEnd(chatId, {
    catchingUp: timelineCatchingUp,
    overlayVisible: catchUpOverlayVisible,
    indicatorVisible: catchUpIndicator === "shown",
    syncAbandoned:
      timelineSync.chatSyncPending &&
      connectionStatus !== "connecting" &&
      connectionStatus !== "connected",
  });

  // Scroll-back belongs to the thread in view. A side thread pages its own
  // history, and until its first page lands there is nothing to page: what is
  // under the overlay is the chat's transcript, which must not load more.
  let scrollBack = { onLoadOlderMessages, isLoadingOlderMessages, hasOlderMessages };
  if (selectedSideThreadId) {
    scrollBack = selectedThreadMessages
      ? { onLoadOlderMessages: loadOlderInThread, isLoadingOlderMessages: isLoadingOlderInThread, hasOlderMessages: threadHasOlder }
      : { onLoadOlderMessages: undefined, isLoadingOlderMessages: false, hasOlderMessages };
  }

  // Render the timeline
  const renderTimeline = () => (
    <InterleavedTimeline
      messages={timelineMessages}
      approvals={approvals}
      errorEvents={errorEvents}
      infoEvents={infoEvents}
      runOutputs={runOutputs}
      chatId={chatId || ""}
      workflowExecution={workflowExecution}
      selectedThreads={selectedThreads}
      // Parked on the person (a blocking question or an approval), nothing is
      // being written: the latest answer is finished and keeps its actions.
      isStreaming={isChatBusy && chatActivity !== ChatActivity.AWAITING_INPUT}
      onCall={onCall}
      callScreen={call.shown}
      onAtBottomStateChange={setTimelineAtBottom}
      onResumeFollow={handleResumeFollow}
      footer={footerSaysTwice ? undefined : thinkingFooter}
      onSelectThread={setSelectedThreadId}
      {...scrollBack}
      pinnedPromptSlot={hideHeader ? null : pinnedPromptSlot}
    />
  );

  return (
    <CallScreenContext.Provider value={call.shown}>
    <div className="flex h-full layout-stable relative flex-1 min-w-0 min-h-0">
      {/* Main chat area */}
      <div
        ref={call.areaRef}
        className={isWorkflowViewerExpanded && workflowViewerMode === 'side' ? "hidden" : "flex flex-col flex-1 min-w-0 min-h-0 relative"}
        data-testid="chat-interface"
      >
        {/* Chat Header */}
        {!hideHeader && <ChatHeader
          chatId={chatId}
          selectedThreadId={selectedThreadId}
          onSelectThread={setSelectedThreadId}
          workflowExecution={workflowExecutions ?? workflowExecution}
          // Omitting the callback (rather than passing a no-op) is what
          // suppresses the "Show/Hide Workflow" menu entry — ChatHeader
          // gates on `onToggleWorkflowViewer &&`.
          onToggleWorkflowViewer={showDesktopChrome ? handleToggleWorkflowViewer : undefined}
          isWorkflowViewerOpen={isWorkflowViewerOpen}
          hideTitle={hideChatTitle}
          pinnedPromptSlotRef={setPinnedPromptSlot}
        />}

        {/* Inline Workflow Viewer Panel - shown when in inline mode */}
        {isInlineWorkflowViewerOpen && workflowExecution && projectId && (
          <div 
            className={isWorkflowViewerExpanded ? "flex-1 border-b border-border bg-background flex flex-col relative min-h-0" : "flex-shrink-0 border-b border-border bg-background flex flex-col relative"}
            style={isWorkflowViewerExpanded ? undefined : { height: inlineViewerHeight }}
          >
            {/* Resize handle at the bottom - hidden when expanded */}
            {!isWorkflowViewerExpanded && (
            <div
              className="absolute bottom-0 left-0 right-0 h-2 cursor-row-resize hover:bg-primary/20 transition-colors z-10 flex items-center justify-center group"
              onMouseDown={(e) => {
                e.preventDefault();
                e.stopPropagation();
                // Prevent multiple simultaneous resize operations
                if (isResizingRef.current) {
                  return;
                }
                // Only allow resize if we're actually in inline mode
                if (workflowViewerModeRef.current !== 'inline') {
                  return;
                }
                isResizingRef.current = true;
                const startY = e.clientY;
                const startHeight = inlineViewerHeight;
                const onMouseMove = (e: MouseEvent) => {
                  // Double-check mode hasn't changed during resize
                  if (workflowViewerModeRef.current !== 'inline') {
                    isResizingRef.current = false;
                    document.removeEventListener('mousemove', onMouseMove);
                    document.removeEventListener('mouseup', onMouseUp);
                    return;
                  }
                  // For bottom handle: dragging down (Y increases) = increase height
                  // Dragging up (Y decreases) = decrease height
                  const delta = e.clientY - startY;
                  const newHeight = Math.max(200, Math.min(800, startHeight + delta));
                  setInlineViewerHeight(newHeight);
                };
                const onMouseUp = () => {
                  isResizingRef.current = false;
                  document.removeEventListener('mousemove', onMouseMove);
                  document.removeEventListener('mouseup', onMouseUp);
                };
                document.addEventListener('mousemove', onMouseMove);
                document.addEventListener('mouseup', onMouseUp);
              }}
            >
              <GripHorizontal className="w-4 h-4 text-muted-foreground/40 group-hover:text-muted-foreground/70 transition-colors" />
            </div>
            )}
            <WorkflowViewerPanel
              projectId={projectId}
              chatId={chatId}
              workflowName={workflowExecution.workflowName}
              execution={workflowExecution}
              onClose={() => updateWorkflowViewerOpen(false)}
              compact={false}
              hideFullscreen={false}
              viewerMode={workflowViewerMode}
              onToggleViewerMode={handleToggleWorkflowViewerMode}
              onExpandedChange={setIsWorkflowViewerExpanded}
            />
          </div>
        )}

        {/* On the call screen the call takes a side (or the top) and the chat the
            rest. Off it these two boxes are not there for the layout; they stay
            in the tree, so a call that starts or ends keeps the composer's
            draft, focus and uploads. */}
        <div className={call.shown ? cn("flex min-h-0 flex-1", call.wide ? "flex-row" : "flex-col") : "contents"}>
        {call.shown && <CallStage layout={call} projectId={currentChat?.generalChat ? null : projectId} />}
        <div className={call.wide ? "flex min-h-0 min-w-0 flex-1 flex-col pb-4" : "contents"}>
        {/* Messages Area - hidden when workflow viewer is expanded in inline mode */}
        {!(isWorkflowViewerExpanded && workflowViewerMode === 'inline') && (
        <ChatMessagesContainer chatId={chatId ?? undefined} busy={catchUpOverlayVisible} className={call.shown ? "[--chat-top-inset:0px]" : undefined}>
          {/* display:contents, so this wrapper is invisible to layout; it
              exists to make the content under the catch-up overlay inert. */}
          <div className="contents" inert={catchUpOverlayVisible || undefined}>
            {threadLoadFailed ? (
              <ThreadLoadError retrying={isRetryingThread} onRetry={retryThread} />
            ) : (
              <TranscriptInsets active={call.shown} under={call.under}>{showsTimeline ? renderTimeline() : call.shown && <CallEmpty layout={call} />}</TranscriptInsets>
            )}
          </div>
          {/* Overlaid rather than inserted, so the transcript never shifts
              when it appears or lifts. */}
          {catchUpOverlay !== "hidden" && (
            <TimelineCatchUpOverlay hasContent={showsTimeline} leaving={catchUpOverlay === "leaving"} />
          )}
          {catchUpIndicator !== "hidden" && (
            <TimelineCatchingUpIndicator leaving={catchUpIndicator === "leaving"} />
          )}
          {/* Inside the transcript frame, anchored to its bottom edge, so the
              band between the transcript and the composer (queued strip,
              background-work pill, permissions) can never sit on top of it. */}
          <ScrollToBottomButton
            visible={!timelineAtBottom && !threadLoadFailed}
            onClick={scrollToBottom}
          />
          <SelectionReplyMenu chatId={chatId} />
        </ChatMessagesContainer>
        )}
        {/* Outside the busy frame: a live region inside an aria-busy one may
            not be announced. */}
        <TimelineCatchUpStatus covered={catchUpOverlayVisible} catchingUp={catchUpIndicator === "shown"} />

        {/* The bottom band. Docked, `contents` keeps every child a direct
            flex item of the column, exactly as before. Floating, it is one
            glass panel over the transcript's bottom edge, padded clear of the
            home indicator, with its hairline drawn only while transcript
            content continues underneath it. */}
        <div
          ref={floatingChrome?.bottomBandRef}
          data-testid={floatingChrome ? "floating-composer-band" : undefined}
          className={
            floatingChrome
              ? cn(
                  "absolute inset-x-0 bottom-0 z-20 flex flex-col",
                  FLOATING_BAR_SURFACE,
                  FLOATING_BOTTOM_EDGE,
                  // The call's buttons stand apart in it: words would show between them.
                  call.on && "bg-background backdrop-blur-none",
                )
              : "contents"
          }
          style={
            floatingChrome ? { paddingBottom: "var(--mobile-safe-bottom, env(safe-area-inset-bottom))" } : undefined
          }
        >
          {/* Everything between the transcript and the composer goes through
              the status slot: in full on desktop and on a wide phone column,
              one line (three at medium width) plus a sheet on a narrow phone
              column. Approvals are never collapsed. */}
          {isViewer && currentChat ? (
            isReplyingMemberHere ? (
              !(isWorkflowViewerExpanded && workflowViewerMode === 'inline') && isFocused ? (
                <div className="flex-shrink-0">
                  <Suspense fallback={null}>
                    <MemberComposer
                      key={currentChat.id}
                      chat={currentChat}
                      selectedThreadId={selectedThreadId}
                      onSent={scrollToBottom}
                      textareaRef={chatInputRef}
                    />
                  </Suspense>
                </div>
              ) : null
            ) : (
              <ViewerNotice chat={currentChat} />
            )
          ) : (
          <>
          <ComposerStatusSlot
            upper={
              <>
                {/* Messages already queued into the running agent's mailbox.
                    Above the background-work pill deliberately: this is what the
                    user already sent and can still take back, so it outranks the
                    ambient readout of what is running. Same gutters and max
                    width as the composer, so the strip and the input it belongs
                    to share one column. */}
                <StatusSlotItem id="queued">
                  <QueuedMessages
                    chatId={chatId || undefined}
                    threadId={queueThreadId}
                    messages={queuedMessages}
                    onRefresh={refreshQueuedMessages}
                    onForget={forgetQueuedMessage}
                    onInterrupted={refreshQueuedMessages}
                    isRunning={isAgentWorking}
                    waitingOnMachine={heldForMachine}
                  />
                </StatusSlotItem>
                {/* Background work (async spawns + running commands) — the spawn
                    tool call that started them scrolls away, so this is the
                    fixed surface that keeps them reachable. */}
                {/* Not where a question's own card has only just room: it says the same. */}
                {!(call.buttonsInRow && call.questions.length > 0) && <StatusSlotItem id="background">
                  <BackgroundWorkPill
                    chatId={chatId || undefined}
                    worktreeId={worktreeId ?? undefined}
                    selectedThreadId={selectedThreadId}
                    mainThreadId={chatForQueue?.workflowId}
                    onSelectThread={setSelectedThreadId}
                    onSelectCommand={handleSelectBackgroundCommand}
                  />
                </StatusSlotItem>}
                {/* The chat is parked on a condition its agent set
                    (wait_for): what on, until when, and Cancel. */}
                {chatId && (
                  <StatusSlotItem id="waiting">
                    <WaitingNote chatId={chatId} />
                  </StatusSlotItem>
                )}
              </>
            }
            approvals={
              call.cardsAway ? <CallCardsAway layout={call} /> : (
              <PermissionsPanelWrapper>
                <PermissionsPanel chatId={chatId || undefined} />
              </PermissionsPanelWrapper>
              )
            }
            lower={
              <>
                {/* Floats over the top of the column on a wide layout (the
                    column is its containing block); a slot entry otherwise. */}
                {!noMachine && (
                  <StatusSlotItem id="resume">
                    <ResumeDaemonPill />
                  </StatusSlotItem>
                )}
                {/* OOM banner — machine ran out of memory recently (cloud daemons) */}
                {!noMachine && (
                  <StatusSlotItem id="oom">
                    <OomKillBanner />
                  </StatusSlotItem>
                )}
                {/* Health banner — the chat's machine is connected but cannot start processes */}
                {!noMachine && (
                  <StatusSlotItem id="machine-health">
                    <MachineHealthBanner daemonId={currentChat?.activeDaemonId} />
                  </StatusSlotItem>
                )}
                {/* Disk banner — a volume on the chat's machine is (nearly) full */}
                {!noMachine && (
                  <StatusSlotItem id="disk">
                    <DiskPressureBanner daemonId={currentChat?.activeDaemonId} onlyIfStopped={call.on} />
                  </StatusSlotItem>
                )}
                {/* The chat is in another org than the app acts in (its project moved) */}
                <StatusSlotItem id="org-moved">
                  <OrgMovedBanner chatOrgId={currentChat?.orgId} chatUserId={currentChat?.userId} />
                </StatusSlotItem>
                {/* "Continue on your own account?": a chat of an org asks before it spends the person's money */}
                {chatId && currentChat?.orgId && !isViewer && (
                  <PersonalFundingPrompt chatId={chatId} waiting={usageLimitWait !== undefined} focused={isFocused} />
                )}
                {currentChat?.generalChat ? null : noMachine && chatId ? (
                  <StatusSlotItem id="no-machine">
                    <NoMachineComposerHint chatId={chatId} />
                  </StatusSlotItem>
                ) : (
                  // "Waking <machine>…" while this send wakes the chat's machine,
                  // and "Continue without machine" whenever that machine is
                  // unavailable.
                  <StatusSlotItem id="wake">
                    <ComposerWakeStatus
                      sending={sendingThisChat}
                      daemonId={currentChat?.activeDaemonId}
                      waitingOnMachine={heldForMachine}
                      machineStatusInTranscript={!!machineNotice && showsTimeline}
                      continueWithoutMachine={
                        chatId ? (
                          <>
                            {/* Only while the chat's machine is offline and another is up: the move there, or why not. */}
                            <MoveChatToMachineButton
                              chatId={chatId}
                              projectId={projectId ?? undefined}
                              worktreeId={currentChat?.worktreeId}
                              fromDaemonId={currentChat?.activeDaemonId}
                              waitingMessage={
                                !heldForMachine || !latestMessageUnanswered ? undefined : queuedForMachine ? "queued" : "held"
                              }
                              variant="link"
                            />
                            <ContinueWithoutMachineButton chatId={chatId} messageId={continueFromMessageId} />
                          </>
                        ) : undefined
                      }
                    />
                  </StatusSlotItem>
                )}
                {/* Shown when the run's workflow was lost */}
                {needsRecovery && (
                  <StatusSlotItem id="recovery">
                    <RecoveryBanner onRestart={onRestartConversation} />
                  </StatusSlotItem>
                )}
              </>
            }
          />


          {call.on && chatId && <CallQuestions layout={call} chatId={chatId} />}

          {/* Input Area - Collapsible when not focused, hidden when workflow viewer is expanded in inline mode */}
          {!(isWorkflowViewerExpanded && workflowViewerMode === 'inline') && isFocused && showTakeOverBar && chatForQueue ? (
            <TakeOverRunBar
              chat={chatForQueue}
              onReply={() => {
                setTakeOverExpandedFor(chatId);
                // The composer mounts on this render; focus it on the next frame.
                requestAnimationFrame(() => chatInputRef.current?.focus());
              }}
            />
          ) : !(isWorkflowViewerExpanded && workflowViewerMode === 'inline') && isFocused ? (
            <div {...call.composerProps}>
              {currentChat?.generalChat ? <GeneralChatComposer key={chatId} chatId={chatId ?? undefined} chatOrgId={currentChat.orgId ?? null} draftKey={`chat:${currentChat.orgId}:${chatId}`} onReply={async (message, attachments, params) => { await handleSend(message, attachments, undefined, params); }} onStop={onStopStreaming} busy={isChatBusy} /> : <ChatInputWrapper
                ref={chatInputRef}
                onScrollToBottom={scrollToBottom}
                onSend={handleSend}
                onStop={onStopStreaming}
                disabled={false}
                worktreeId={worktreeId ?? undefined}
                isStreaming={isChatBusy}
                chatId={chatId ?? undefined}
                connectionStatus={
                  connectionStatus as ConnectionStatus | undefined
                }
                isChatBusy={isChatBusy}
                projectId={projectId ?? undefined}
                paneId={paneId}
                selectedThreadId={selectedThreadId}
                // The composer's thread chip × sends the next message back to
                // the main thread.
                onSelectThread={setSelectedThreadId}
                workflowExecution={workflowExecution}
              />}
            </div>
          ) : !(isWorkflowViewerExpanded && workflowViewerMode === 'inline') ? (
            <div className="p-2 border-t border-border-subtle text-center text-ui text-muted-foreground flex-shrink-0">
              Click to focus and type a message
            </div>
          ) : null}
          {call.on && !call.wide && !call.buttonsInRow && <CallButtons layout={call} />}
          </>
          )}
        </div>
        </div>
        </div>
      </div>
      
      {/* Side Panel Workflow Viewer - resizable panel beside chat */}
      {isSidePanelWorkflowViewerOpen && workflowExecution && projectId && (
        <div 
          className={isWorkflowViewerExpanded ? "flex-1 border-l border-border bg-background flex flex-col h-full relative min-w-0" : "flex-shrink-0 border-l border-border bg-background flex flex-col h-full relative"}
          style={isWorkflowViewerExpanded ? undefined : { width: sidePanelWidth }}
        >
          {/* Resize handle - hidden when expanded */}
          {!isWorkflowViewerExpanded && (
          <div
            className="absolute left-0 top-0 bottom-0 w-2 cursor-col-resize hover:bg-primary/20 transition-colors z-10 flex items-center justify-center group"
            onMouseDown={(e) => {
              e.preventDefault();
              e.stopPropagation();
              // Prevent multiple simultaneous resize operations
              if (isResizingRef.current) {
                return;
              }
              // Only allow resize if we're actually in side panel mode
              if (workflowViewerModeRef.current !== 'side') {
                return;
              }
              isResizingRef.current = true;
              const startX = e.clientX;
              const startWidth = sidePanelWidth;
              const onMouseMove = (e: MouseEvent) => {
                // Double-check mode hasn't changed during resize
                if (workflowViewerModeRef.current !== 'side') {
                  isResizingRef.current = false;
                  document.removeEventListener('mousemove', onMouseMove);
                  document.removeEventListener('mouseup', onMouseUp);
                  return;
                }
                // For left handle: dragging right (X increases) = decrease width (panel gets narrower)
                // Dragging left (X decreases) = increase width (panel gets wider)
                const delta = startX - e.clientX;
                const newWidth = Math.max(300, Math.min(800, startWidth + delta));
                setSidePanelWidth(newWidth);
              };
              const onMouseUp = () => {
                isResizingRef.current = false;
                document.removeEventListener('mousemove', onMouseMove);
                document.removeEventListener('mouseup', onMouseUp);
              };
              document.addEventListener('mousemove', onMouseMove);
              document.addEventListener('mouseup', onMouseUp);
            }}
          >
            <GripVertical className="w-4 h-4 text-muted-foreground/40 group-hover:text-muted-foreground/70 transition-colors" />
          </div>
          )}
          <WorkflowViewerPanel
            projectId={projectId}
            chatId={chatId}
            workflowName={workflowExecution.workflowName}
            execution={workflowExecution}
            onClose={() => updateWorkflowViewerOpen(false)}
            compact={false}
            hideFullscreen={false}
            viewerMode={workflowViewerMode}
            onToggleViewerMode={handleToggleWorkflowViewerMode}
            onExpandedChange={setIsWorkflowViewerExpanded}
          />
        </div>
      )}
    </div>
    </CallScreenContext.Provider>
  );
});