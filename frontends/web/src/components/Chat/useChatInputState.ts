import { useState, useEffect, useRef, useCallback } from "react";
import { useChat, seedChatDetail, patchChatCaches } from "../../hooks/chat-queries";
import { useChatParamsStore } from "../../store/chatParamsStore";
import { useProjectStore } from "../../store/projectStore";
import { useWorktreeStore } from "../../store/worktreeStore";
import { useDefaultWorkflow } from "../../hooks/settings-queries";
import * as chatActions from "../../hooks/chat-actions";
import { registerDraftFlush } from "../../lib/draftFlush";
import { ComposerDraft } from "./composerDraft";

interface UseChatInputStateProps {
  chatId?: string;
  tabId?: string; // Add tabId to track which tab this input belongs to
}

export function useChatInputState({
  chatId,
  tabId,
}: UseChatInputStateProps) {
  // What is selected in the app, for draft persistence
  const currentProjectId = useProjectStore((state) => state.currentProject?.id);
  const currentWorktreeId = useWorktreeStore((state) => state.currentWorktreeId);

  // Read chat from React Query cache
  const { data: currentChat } = useChat(chatId);
  const chatProjectId = currentChat?.projectId;
  const chatWorktreeId = currentChat?.worktreeId;

  // The draft on screen, and the box's text, which starts as what was saved.
  // Another object means another draft (composerDraft.ts).
  const openDraft = () =>
    new ComposerDraft(
      chatId,
      { projectId: chatProjectId, worktreeId: chatWorktreeId },
      { projectId: currentProjectId, worktreeId: currentWorktreeId ?? null },
    );
  const [draft, setDraft] = useState(openDraft);
  const [input, setInputRaw] = useState(() => draft.read());
  if (draft.isOther(chatId, currentProjectId)) {
    const next = openDraft();
    setDraft(next);
    setInputRaw(next.read());
  }
  const draftRef = useRef(draft);
  draftRef.current = draft;
  const inputRef = useRef(input);
  inputRef.current = input;

  // Text the debounce has yet to save, and the draft it belongs to
  const pendingSaveRef = useRef<{ draft: ComposerDraft; value: string; timer: ReturnType<typeof setTimeout> } | null>(null);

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

  const cancelPendingSave = useCallback(() => {
    if (pendingSaveRef.current) clearTimeout(pendingSaveRef.current.timer);
    pendingSaveRef.current = null;
  }, []);

  const flushPendingSave = useCallback(() => {
    const pending = pendingSaveRef.current;
    cancelPendingSave();
    pending?.draft.save(pending.value);
  }, [cancelPendingSave]);

  // Debounced draft save - wraps setInput to persist drafts
  const setInput = useCallback((value: string | ((prev: string) => string)) => {
    setInputRaw((prev) => {
      const newValue = typeof value === 'function' ? value(prev) : value;
      
      // Debounce saving to workspace state (300ms)
      cancelPendingSave();
      pendingSaveRef.current = { draft, value: newValue, timer: setTimeout(flushPendingSave, 300) };
      
      return newValue;
    });
  }, [draft, cancelPendingSave, flushPendingSave]);

  // A reload must not drop the keystrokes still inside the debounce: the
  // forced upgrade prompt and pagehide flush them (lib/draftFlush.ts).
  useEffect(() => registerDraftFlush(flushPendingSave), [flushPendingSave]);

  // Nor may another draft in the composer.
  useEffect(() => {
    if (pendingSaveRef.current && pendingSaveRef.current.draft !== draft) flushPendingSave();
  }, [draft, flushPendingSave]);

  // Save `value` as the draft this composer shows as of this render, even when
  // it is called once the composer has moved on (what was being dictated).
  // Another function means another draft: a project that arrives late does not
  // change it.
  const keepDraft = useCallback((value: string) => {
    cancelPendingSave();
    draft.save(value);
  }, [draft, cancelPendingSave]);

  // Replace the input with text the host supplied, saved as the draft at once
  // rather than after the debounce.
  const replaceInput = useCallback((value: string) => {
    cancelPendingSave();
    draft.save(value);
    setInputRaw(value);
  }, [draft, cancelPendingSave]);

  // The chat, its project and its workspace can arrive once the composer is in
  // use. What it holds then stays, after what was saved there before. While
  // `busy` (someone dictates, a message is being sent) the box does not change
  // under them: the saved text is put in by the next call that is not.
  const followDraft = useCallback((busy: boolean) => {
    draft.arrived(
      { projectId: chatProjectId, worktreeId: chatWorktreeId },
      { projectId: currentProjectId, worktreeId: currentWorktreeId ?? null },
      inputRef.current,
    );
    const putFirst = busy ? null : draft.takeWaiting();
    if (putFirst) setInput(putFirst);
  }, [draft, chatProjectId, chatWorktreeId, currentProjectId, currentWorktreeId, setInput]);
  
  // Clean up debounce timer on unmount
  useEffect(() => cancelPendingSave, [cancelPendingSave]);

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
    
    // Immediately clear the draft from persistence, and never save it again
    cancelPendingSave();
    draft.save("");
  }, [draft, cancelPendingSave]);

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  // Bind a draft's cleanup to the draft being submitted, for a send that clears
  // only after it completes. By then the user may have moved to another chat
  // or project, and handleClearInput would clear whatever draft is
  // current then. The returned function clears the submitted draft's own
  // persisted copy (only while it still holds the submitted text) and empties
  // the composer only if it still shows that draft, which it reports.
  const captureSubmittedDraft = useCallback((submitted: string) => {
    // Persist the submitted text now, so a debounced save cannot write it back
    // after the clear below.
    cancelPendingSave();
    draft.save(submitted);
    return () => {
      draft.sent(submitted);
      const stillShown = mountedRef.current && draftRef.current === draft;
      if (stillShown) setInputRaw((prev) => (prev === submitted ? "" : prev));
      return stillShown;
    };
  }, [draft, cancelPendingSave]);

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
    followDraft,

    // Workflow selection
    selectedWorkflow,
    setSelectedWorkflow: handleSetSelectedWorkflow,
    isPendingChat,

    // Handlers
    handleClearInput,
    captureSubmittedDraft,
  };
}