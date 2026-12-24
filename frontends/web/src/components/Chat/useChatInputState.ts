import { useState, useEffect, useRef, useCallback } from "react";
import { useChat, seedChatDetail, patchChatCaches } from "../../hooks/chat-queries";
import { useChatParamsStore } from "../../store/chatParamsStore";
import { useProjectStore } from "../../store/projectStore";
import { useWorktreeStore } from "../../store/worktreeStore";
import { useWorkspaceStateStore } from "../../store/workspaceStateStore";
import { useDefaultWorkflow } from "../../hooks/settings-queries";
import * as chatActions from "../../hooks/chat-actions";
import { registerDraftFlush } from "../../lib/draftFlush";

interface UseChatInputStateProps {
  chatId?: string;
  tabId?: string; // Add tabId to track which tab this input belongs to
}

export function useChatInputState({
  chatId,
  tabId,
}: UseChatInputStateProps) {
  // Get project/worktree context for draft persistence
  const currentProjectId = useProjectStore((state) => state.currentProject?.id);
  const currentWorktreeId = useWorktreeStore((state) => state.currentWorktreeId);
  
  // For new chats (no chatId), use project-level draft storage
  // This ensures drafts persist when switching workspaces within NewChatView
  const isNewChat = !chatId;
  const draftKey = chatId || "temp-new-chat";
  
  // Basic state - initialize from persisted draft if available
  const [input, setInputRaw] = useState(() => {
    if (!currentProjectId) return "";
    
    // For new chats, use project-level draft (persists across worktree switches)
    if (isNewChat) {
      return useWorkspaceStateStore.getState().getNewChatDraft(currentProjectId);
    }
    
    // For existing chats, use worktree-level draft
    const worktreeState = useWorkspaceStateStore.getState().getWorktreeState(
      currentProjectId,
      currentWorktreeId
    );
    return worktreeState.chatDrafts?.[draftKey] || "";
  });

  // Ref for debounce timer, and the value it will save when it fires
  const draftSaveTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pendingDraftRef = useRef<string | null>(null);

  // Get user's default workflow from preferences
  const effectiveDefaultWorkflow = useDefaultWorkflow();

  // Workflow selection state - tracks which workflow is selected.
  // null means use user's default workflow (from preferences).
  // For new chats, the selection is mirrored in
  // chatParamsStore.tempNewChatWorkflow so it survives a NewChatView remount.
  const [selectedWorkflow, setSelectedWorkflow] = useState<string | null>(
    () => useChatParamsStore.getState().tempNewChatWorkflow,
  );

  // Subscribe to tempNewChatWorkflow so store-side changes (the reset in
  // transferTempToChat / clearTempNewChatParams) propagate to the composer.
  // Without this subscription, the initial useState reads the value once and
  // never reacts to changes.
  const tempNewChatWorkflow = useChatParamsStore(
    (state) => state.tempNewChatWorkflow,
  );

  // Sync external temp workflow changes into local state for new chats.
  // Only fires when the external value actually differs from local — this
  // prevents infinite loops when the user changes workflow locally via
  // WorkflowSelector (which doesn't touch tempNewChatWorkflow).
  useEffect(() => {
    if (chatId) return; // Only sync temp value for new chats
    setSelectedWorkflow((current) =>
      current === tempNewChatWorkflow ? current : tempNewChatWorkflow,
    );
  }, [tempNewChatWorkflow, chatId]);

  // Computed values — read chat from React Query cache
  const { data: currentChat } = useChat(chatId);

  const saveDraft = useCallback((value: string) => {
    const projectId = useProjectStore.getState().currentProject?.id;
    const worktreeId = useWorktreeStore.getState().currentWorktreeId ?? null;

    if (projectId) {
      // For new chats, use project-level draft (persists across worktree switches)
      if (isNewChat) {
        if (value.trim()) {
          useWorkspaceStateStore.getState().setNewChatDraft(projectId, value);
        } else {
          useWorkspaceStateStore.getState().clearNewChatDraft(projectId);
        }
      } else {
        // For existing chats, use worktree-level draft
        if (value.trim()) {
          useWorkspaceStateStore.getState().setChatDraft(
            projectId,
            worktreeId,
            draftKey,
            value
          );
        } else {
          useWorkspaceStateStore.getState().clearChatDraft(
            projectId,
            worktreeId,
            draftKey
          );
        }
      }
    }
  }, [draftKey, isNewChat]);

  // Debounced draft save - wraps setInput to persist drafts
  const setInput = useCallback((value: string | ((prev: string) => string)) => {
    setInputRaw((prev) => {
      const newValue = typeof value === 'function' ? value(prev) : value;
      
      // Debounce saving to workspace state (300ms)
      if (draftSaveTimeoutRef.current) {
        clearTimeout(draftSaveTimeoutRef.current);
      }
      
      pendingDraftRef.current = newValue;
      draftSaveTimeoutRef.current = setTimeout(() => {
        draftSaveTimeoutRef.current = null;
        pendingDraftRef.current = null;
        saveDraft(newValue);
      }, 300);
      
      return newValue;
    });
  }, [saveDraft]);

  // A reload must not drop the keystrokes still inside the debounce: the
  // forced upgrade prompt and pagehide flush them (lib/draftFlush.ts).
  useEffect(() => {
    return registerDraftFlush(() => {
      if (!draftSaveTimeoutRef.current || pendingDraftRef.current === null) return;
      clearTimeout(draftSaveTimeoutRef.current);
      draftSaveTimeoutRef.current = null;
      const value = pendingDraftRef.current;
      pendingDraftRef.current = null;
      saveDraft(value);
    });
  }, [saveDraft]);

  // Save `value` as the draft this composer shows as of this render, even when
  // it is called once the composer has moved on (what was being dictated).
  const keepDraft = useCallback((value: string) => {
    if (draftSaveTimeoutRef.current) {
      clearTimeout(draftSaveTimeoutRef.current);
      draftSaveTimeoutRef.current = null;
    }
    if (!currentProjectId) return;
    const store = useWorkspaceStateStore.getState();
    if (isNewChat) store.setNewChatDraft(currentProjectId, value);
    else store.setChatDraft(currentProjectId, currentWorktreeId ?? null, draftKey, value);
  }, [currentProjectId, currentWorktreeId, draftKey, isNewChat]);

  // Replace the input with text the host supplied, saved as the draft at once
  // rather than after the debounce: the draft effect below re-reads the draft
  // whenever the worktree changes, and must not read the one this replaced.
  const replaceInput = useCallback((value: string) => {
    if (draftSaveTimeoutRef.current) {
      clearTimeout(draftSaveTimeoutRef.current);
      draftSaveTimeoutRef.current = null;
    }
    saveDraft(value);
    setInputRaw(value);
  }, [saveDraft]);
  
  // Clean up debounce timer on unmount
  useEffect(() => {
    return () => {
      if (draftSaveTimeoutRef.current) {
        clearTimeout(draftSaveTimeoutRef.current);
      }
    };
  }, []);
  
  // Load draft when switching chats (chatId changes)
  useEffect(() => {
    if (!currentProjectId) return;
    
    let draft: string;
    if (isNewChat) {
      // Project-level draft for new chats
      draft = useWorkspaceStateStore.getState().getNewChatDraft(currentProjectId);
    } else {
      // Worktree-level draft for existing chats
      const worktreeState = useWorkspaceStateStore.getState().getWorktreeState(
        currentProjectId,
        currentWorktreeId
      );
      draft = worktreeState.chatDrafts?.[draftKey] || "";
    }
    setInputRaw(draft);
  }, [currentProjectId, currentWorktreeId, draftKey, isNewChat]);

  // Sync workflow from currentChat when it loads/changes
  useEffect(() => {
    if (!currentChat) return;
    
    // For custom workflows, display the workflow name
    // If workflow matches user's default, use null (means "use default")
    const workflow = currentChat.workflowName === effectiveDefaultWorkflow
      ? null
      : currentChat.workflowName || null;
    
    setSelectedWorkflow(workflow);
  }, [currentChat, effectiveDefaultWorkflow, chatId]);

  // Reset state when chatId or tabId changes
  useEffect(() => {
    // Reset workflow selection for new chats, but preserve any
    // one-time workflow hint set by onboarding (tempNewChatWorkflow).
    if (!chatId) {
      const temp = useChatParamsStore.getState().tempNewChatWorkflow;
      setSelectedWorkflow(temp ?? null);
    }
  }, [chatId, tabId]);

  const handleClearInput = useCallback(() => {
    setInputRaw("");
    
    // Immediately clear the draft from persistence
    const projectId = useProjectStore.getState().currentProject?.id;
    const worktreeId = useWorktreeStore.getState().currentWorktreeId ?? null;
    
    if (projectId) {
      // Clear any pending debounced save
      if (draftSaveTimeoutRef.current) {
        clearTimeout(draftSaveTimeoutRef.current);
        draftSaveTimeoutRef.current = null;
      }
      
      // For new chats, clear project-level draft
      if (isNewChat) {
        useWorkspaceStateStore.getState().clearNewChatDraft(projectId);
      } else {
        // For existing chats, clear worktree-level draft
        useWorkspaceStateStore.getState().clearChatDraft(
          projectId,
          worktreeId,
          draftKey
        );
      }
    }
  }, [draftKey, isNewChat]);

  // The composer's draft identity as of the last render, read by a submitted
  // draft's cleanup to tell whether this composer still shows that draft.
  const identityRef = useRef({ projectId: currentProjectId, worktreeId: currentWorktreeId ?? null, draftKey, isNewChat });
  identityRef.current = { projectId: currentProjectId, worktreeId: currentWorktreeId ?? null, draftKey, isNewChat };
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  // Bind a draft's cleanup to the draft being submitted, for a send that clears
  // only after it completes. By then the user may have moved to another chat,
  // worktree or project, and handleClearInput would clear whatever draft is
  // current then. The returned function clears the submitted draft's own
  // persisted copy (only while it still holds the submitted text) and empties
  // the composer only if it still shows that draft, which it reports.
  const captureSubmittedDraft = useCallback((submitted: string) => {
    const target = {
      projectId: useProjectStore.getState().currentProject?.id,
      worktreeId: useWorktreeStore.getState().currentWorktreeId ?? null,
      draftKey,
      isNewChat,
    };
    // Persist the submitted text now, so a debounced save cannot write it back
    // after the clear below.
    if (draftSaveTimeoutRef.current) {
      clearTimeout(draftSaveTimeoutRef.current);
      draftSaveTimeoutRef.current = null;
    }
    saveDraft(submitted);
    return () => {
      const { projectId } = target;
      if (projectId) {
        const store = useWorkspaceStateStore.getState();
        if (target.isNewChat) {
          if (store.getNewChatDraft(projectId) === submitted) store.clearNewChatDraft(projectId);
        } else {
          const saved = store.getWorktreeState(projectId, target.worktreeId).chatDrafts?.[target.draftKey] ?? "";
          if (saved === submitted) store.clearChatDraft(projectId, target.worktreeId, target.draftKey);
        }
      }
      const now = identityRef.current;
      const stillShown = mountedRef.current &&
        now.projectId === target.projectId &&
        now.worktreeId === target.worktreeId &&
        now.draftKey === target.draftKey &&
        now.isNewChat === target.isNewChat;
      if (stillShown) setInputRaw((prev) => (prev === submitted ? "" : prev));
      return stillShown;
    };
  }, [draftKey, isNewChat, saveDraft]);

  // Check if chat is pending (hasn't started yet - can switch workflows)
  // A pending chat has no messages yet (lastMessageAt is unset)
  const isPendingChat = !chatId || !currentChat?.lastMessageAt;

  // Wrapped workflow setter that persists to backend for pending chats
  const handleSetSelectedWorkflow = useCallback(async (workflow: string | null) => {
    // Always update local state immediately
    setSelectedWorkflow(workflow);
    
    // If chat is pending, persist the workflow change to backend
    if (chatId && isPendingChat) {
      try {
        const workflowName = workflow ?? effectiveDefaultWorkflow;
        const updatedChat = await chatActions.updateChat(chatId, { workflow_name: workflowName });
        // Home the updated chat into the React Query caches (the single source
        // of truth): replace the detail entry and patch workflowName in the
        // list so the sidebar stays in sync.
        seedChatDetail(updatedChat);
        patchChatCaches(currentProjectId, chatId, {
          workflowName: updatedChat.workflowName,
        });
      } catch (error) {
        console.error("Failed to update workflow:", error);
        // Revert local state on error
        if (currentChat?.workflowName) {
          setSelectedWorkflow(
            currentChat.workflowName === effectiveDefaultWorkflow
              ? null
              : currentChat.workflowName
          );
        }
      }
    }
  }, [chatId, isPendingChat, currentChat?.workflowName, effectiveDefaultWorkflow, currentProjectId]);

  return {
    // State
    input,
    setInput,
    replaceInput,
    keepDraft,

    // Workflow selection
    selectedWorkflow,
    setSelectedWorkflow: handleSetSelectedWorkflow,
    isPendingChat,

    // Handlers
    handleClearInput,
    captureSubmittedDraft,
  };
}