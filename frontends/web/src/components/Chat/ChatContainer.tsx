/**
 * ChatContainer - State management for tab-based chats
 *
 * Subscribes to stores and manages state for a specific tab.
 * Passes all data as props to ChatPresenter for rendering.
 */

import { useMemo, useCallback, useEffect } from "react";
import { MessageRole } from "../../gen/reliant/v1/chat_pb";
import { sendOnExistingChat } from "../../lib/chatSendRouting";
import { sortMessagesForDisplay } from "../../lib/messageOrder";
import { armChatOpen } from "../../lib/chatOpenInteraction";
import { ChatPresenter } from "./ChatPresenter";
import { BlockRemoteImagesContext } from "./blockRemoteImagesContext";
import { isUnattendedLaunchKind } from "../../lib/runStatus";
import {
  useChat,
  useChatMessages,
  useErrorEvents,
  useInfoEvents,
  useRunOutputs,
  useStreamingMessages,
  useHasOlderMessages,
  useIsLoadingOlderMessages,
} from "../../store/chatStoreHooks";
import {
  usePendingApprovals,
  useApprovals,
} from "../../hooks/approval-queries";
import { useGlobalUpdatesStore } from "../../store/globalUpdatesStore";
import { useIsChatRunning } from "../../store/activityStore";
import { useChatStore } from "../../store/chatStore";
import { useWorktreeStore } from "../../store/worktreeStore";
import { useProjectStore } from "../../store/projectStore";
import { useWorkflowExecutions } from "../../hooks/useWorkflowExecutions";
import { transformWorkflowExecution } from "./ExecutionSidebar";
import { reportError } from "@/lib/errorReporting";
import { logger } from "../../lib/logger";
import { toast } from "../../lib/toast-manager";
import { isDaemonConnectingError } from "../../lib/daemon-errors";
import { sendWithDaemonWait } from "../../lib/daemon-retry";
import { newClientMessageId } from "../../lib/pendingSends";
import { runRecipientRefusal } from "../../lib/runRecipient";
import { isMissingProviderKeyError, trackSendBlocked } from "../../lib/sendBlocked";
import { useModalStore } from "../../store/modalStore";

import type { Approval } from "../../gen/reliant/v1/approval_pb";

/** One empty list, so a chat with no approvals keeps a stable reference. */
const NO_APPROVALS: Approval[] = [];

// Stable empty references
const EMPTY_ARRAY: never[] = [];

interface ChatContainerProps {
  tabId: string;
  isFocused?: boolean;
  /** The host shows the chat's title itself (run detail). */
  hideChatTitle?: boolean;
  /** The host renders the chat header itself (the mobile top bar). */
  hideHeader?: boolean;
  /** Controlled thread selection; see ChatPresenter. */
  selectedThreadId?: string | null;
  onSelectThread?: (threadId: string | null) => void;
}

export function ChatContainer({
  tabId,
  isFocused = true,
  hideChatTitle,
  hideHeader,
  selectedThreadId,
  onSelectThread,
}: ChatContainerProps) {
  // In the new navigation system, tabId IS the chatId (no separate tabs)
  // We keep the tabId prop name for compatibility but treat it as chatId
  const chatId = tabId;

  // Get worktree and project IDs
  const currentWorktreeId = useWorktreeStore((state) => state.currentWorktreeId);
  const currentProjectId = useProjectStore(
    (state) => state.currentProject?.id || null,
  );

  // Subscribe to chat-specific data using optimized hooks
  const storeMessages = useChatMessages(chatId);
  const streamingMessages = useStreamingMessages(chatId);

  // FIX 2: Merge streaming messages with store messages
  // This ensures buffered streaming content is immediately visible
  // Streaming messages are keyed by thread, so we merge by ID
  const messages = useMemo(() => {
    if (streamingMessages.length === 0) return storeMessages;

    const msgs = [...storeMessages];
    for (const streamingMsg of streamingMessages) {
      const existingIdx = msgs.findIndex((m) => m.id === streamingMsg.id);
      if (existingIdx >= 0) {
        // Update existing streaming message in place
        msgs[existingIdx] = streamingMsg;
      } else {
        // Add new streaming message
        msgs.push(streamingMsg);
      }
    }
    return msgs;
  }, [storeMessages, streamingMessages]);

  const currentChat = useChat(chatId);
  // A viewer of a shared chat has no approvals to read or act on: the server
  // answers ListApprovalsByChat as not found for them, so it is not asked.
  const approvalsChatId = currentChat?.viewerAccess ? undefined : chatId;
  const approvals = useApprovals(approvalsChatId).data?.approvals ?? NO_APPROVALS;
  const errorEvents = useErrorEvents(chatId);
  const infoEvents = useInfoEvents(chatId);
  const runOutputs = useRunOutputs(chatId);
  const userFeedStatus = useGlobalUpdatesStore((s) => s.connectionStatus);
  const chatConnectionStatus = useGlobalUpdatesStore((s) =>
    s.subscribedChatId === chatId ? s.chatConnectionStatus : "disconnected",
  );
  const isChatBusy = useIsChatRunning(chatId);
  const pendingApprovals = usePendingApprovals(approvalsChatId).data?.approvals ?? NO_APPROVALS;

  // Self-healing subscription invariant: this component renders the active
  // chat, so it's the natural place to assert "the rendered chat is the
  // subscribed chat" — re-checked whenever the chat or the connection state
  // changes, not just once at selection time. Without this, another
  // component stealing the single subscription slot (e.g. another panel
  // subscribing to its own chat, or a reconnect forwarding a stale id) leaves
  // this chat silently unsubscribed with no error and no recovery path short
  // of a manual refresh. See globalUpdatesStore.reconcileChatSubscription.
  const reconcileChatSubscription = useGlobalUpdatesStore(
    (s) => s.reconcileChatSubscription,
  );
  useEffect(() => {
    reconcileChatSubscription(chatId);
    // An open the router started (the mobile chat screen, which never goes
    // through selectChat) is set up once the subscription is asserted, here.
    // selectChat's own opens are armed already, so this is a no-op for them.
    armChatOpen(chatId);
  }, [chatId, userFeedStatus, reconcileChatSubscription]);

  // Process messages: canonical order (lib/messageOrder), filter out tool messages
  const processedMessages = useMemo(() => {
    if (messages.length === 0) {
      return EMPTY_ARRAY;
    }

    const sorted = sortMessagesForDisplay(messages, chatId || "");

    const filtered = sorted.filter((message) => message.role !== MessageRole.TOOL);

    return filtered;
  }, [messages, chatId]);

  // Handle send message
  const handleSendMessage = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      workflow?: string | null,
      workflowParams?: Record<string, unknown>,
      targetThread?: string | null,
      selectedPresets?: Record<string, string | null>,
    ) => {
      logger.info("🚀 Sending message:", {
        content,
        attachmentIds,
        connectionStatus: userFeedStatus,
        currentChat: currentChat?.id,
        currentWorktreeId,
        workflow,
        workflowParams,
        targetThread,
        selectedPresets,
      });

      // The send is wrapped so a machine that is still coming online defers the
      // message instead of rejecting it. Every attempt is the same message —
      // one id — so a retry replaces its bubble rather than adding another.
      // A send that fails for good stays in the transcript as "Not sent", with
      // Retry (chatStore.markSendFailed).
      const clientMessageId = newClientMessageId();
      const performSend = async () => {
        if (!currentChat) {
          logger.info(
            "📝 Creating new chat with workspace:",
            currentWorktreeId,
          );
          // Filter out null values from selectedPresets for backend
          const presetsForBackend = selectedPresets
            ? (Object.fromEntries(
                Object.entries(selectedPresets).filter(([_, v]) => v != null),
              ) as Record<string, string>)
            : undefined;
          const newChat = await useChatStore
            .getState()
            .startChat(
              currentWorktreeId || undefined,
              content,
              attachmentIds,
              workflowParams,
              workflow,
              presetsForBackend,
            );

          useChatStore.getState().selectChat(newChat);
        } else {
          if (chatId) {
            // Send message - backend handles resume automatically if workflow is paused
            // Filter out null values from selectedPresets for backend
            const presetsForSend = selectedPresets
              ? (Object.fromEntries(
                  Object.entries(selectedPresets).filter(([_, v]) => v != null),
                ) as Record<string, string>)
              : undefined;
            const chatActions = useChatStore.getState();
            await sendOnExistingChat(
              currentChat,
              chatId,
              content,
              attachmentIds,
              {
                workflow: workflow || null,
                workflowParams,
                targetThread,
                selectedPresets: presetsForSend,
                clientMessageId,
              },
              {
                startExistingChat: chatActions.startExistingChat,
                sendMessage: chatActions.sendMessage,
              },
            );
          } else {
            throw new Error("No chat ID available");
          }
        }
      };

      try {
        await sendWithDaemonWait({ action: performSend });
      } catch (error) {
        logger.error("Error sending message:", error);
        if (isDaemonConnectingError(error)) {
          // Retried for the full budget and the machine never came up. This is
          // now a real failure, so say so plainly rather than implying it will
          // resolve on its own. The store left the message pending for these
          // retries; it is failed now, with a Retry on it.
          if (currentChat && chatId) {
            useChatStore.getState().markSendFailed(chatId, clientMessageId);
          }
          toast.error(
            new Error("Your machine didn't come online, so the message wasn't sent."),
          );
          trackSendBlocked("no_machine");
        } else {
          // A run with several agents running (open one's thread to message
          // it), or none, refuses the message: nothing was queued.
          const refusal = runRecipientRefusal(error);
          toast.error(refusal ? new Error(refusal) : error);
          // Refused for want of an AI: the way out is the setup dialog. The
          // message stays in the transcript as "Not sent", with Retry.
          if (error instanceof Error && isMissingProviderKeyError(error.message)) {
            useModalStore.getState().openModal("api-key-setup");
          }
        }
        throw error;
      }
    },
    [currentChat, currentWorktreeId, chatId, userFeedStatus],
  );

  // Handle stop streaming (pause the workflow so it can be resumed)
  const handleStopStreaming = useCallback(async () => {
    logger.info("🛑 Stop button clicked, attempting to pause...");
    const currentChatId = chatId || currentChat?.id;

    if (currentChatId) {
      logger.info("🛑 Calling pauseChat API...");
      try {
        await useChatStore.getState().pauseChat(currentChatId);
        logger.info("✅ pauseChat API call completed");
      } catch (error) {
        logger.error("pauseChat API call failed:", error);
        reportError(error, { component: 'chat', operation: 'stop_streaming' });
      }
    }
  }, [chatId, currentChat?.id]);

  // --- Scroll-back paging ---
  // The initial snapshot is bounded to the newest messages, so older history is
  // fetched on demand when the user nears the top of the timeline. Both flags
  // are reactive store state: hasMore rides the message envelope and the
  // in-flight flag is the store's own (a duplicate call that the store's guard
  // turns away cannot clear it).
  const hasOlderMessages = useHasOlderMessages(chatId);
  const isLoadingOlderMessages = useIsLoadingOlderMessages(chatId);

  const handleLoadOlderMessages = useCallback(() => {
    if (!chatId) return;
    void useChatStore.getState().loadOlderMessages(chatId);
  }, [chatId]);

  // Fetch workflow executions for sidebar/header metadata
  const { data: workflowExecutionsData, allWorkflows: allWorkflowExecutionsData } = useWorkflowExecutions(chatId);
  const workflowExecution = useMemo(() => {
    if (!workflowExecutionsData) return undefined;
    return transformWorkflowExecution(workflowExecutionsData);
  }, [workflowExecutionsData]);
  const workflowExecutions = useMemo(
    () => allWorkflowExecutionsData.map(transformWorkflowExecution),
    [allWorkflowExecutionsData],
  );

  // Handle restart conversation (when workflow was lost)
  const handleRestartConversation = useCallback(async () => {
    if (!chatId) return;
    logger.info("🔄 Restart conversation requested", { chatId });
    try {
      // Send a continuation message to start a new workflow
      await useChatStore
        .getState()
        .sendMessage(chatId, "Continue", undefined, {});
      logger.info("✅ Restart conversation message sent");
    } catch (error) {
      logger.error("Failed to restart conversation:", error);
      reportError(error, { component: 'chat', operation: 'restart_conversation' });
    }
  }, [chatId]);

  // A run nobody watches shows remote images as text. So does a chat that has
  // not loaded, which has not said yet what started it.
  const blockRemoteImages = !currentChat || isUnattendedLaunchKind(currentChat.launchKind);

  return (
    <BlockRemoteImagesContext.Provider value={blockRemoteImages}>
      <ChatPresenter
        messages={processedMessages}
        approvals={approvals}
        errorEvents={errorEvents}
        infoEvents={infoEvents}
        runOutputs={runOutputs}
        chatId={chatId}
        isChatBusy={isChatBusy}
        pendingApprovals={pendingApprovals}
        connectionStatus={chatConnectionStatus}
        worktreeId={currentChat?.worktreeId ?? undefined}
        projectId={currentProjectId ?? undefined}
        needsRecovery={currentChat?.needsRecovery}
        onRestartConversation={handleRestartConversation}
        onSendMessage={handleSendMessage}
        onStopStreaming={handleStopStreaming}
        isFocused={isFocused}
        workflowExecution={workflowExecution}
        workflowExecutions={workflowExecutions}
        onLoadOlderMessages={handleLoadOlderMessages}
        isLoadingOlderMessages={isLoadingOlderMessages}
        hasOlderMessages={hasOlderMessages}
        hideChatTitle={hideChatTitle}
        hideHeader={hideHeader}
        selectedThreadId={selectedThreadId}
        onSelectThread={onSelectThread}
      />
    </BlockRemoteImagesContext.Provider>
  );
}