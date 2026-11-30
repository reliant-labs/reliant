import { logger } from "../../lib/logger";
import {
  memo,
  useRef,
  useState,
  useEffect,
  useCallback,
  useMemo,
  forwardRef,
  useImperativeHandle,
  type ReactElement,
} from "react";
import { ChevronDown, Plus, GitBranch, Layers } from "lucide-react";
import { useCapability, useSurface } from "../../lib/surfaceContext";
import { ComposerOptions, type AttachKind, type ComposerOptionsPage } from "./ComposerOptions";
import { ChatProjectAddPanel, ChatProjectChips } from "./ChatProjectChips";
import { useChatProjects } from "../../hooks/useChatProjects";
import { usePriorityFold } from "./composerPriority";
import { useCoarsePointer } from "./useCoarsePointer";
import { CodeContextChip } from "./CodeContextChip";
import { detectPlatform } from "../../lib/keyboard/platform";
import { useComposerUploads } from "./useComposerUploads";
import { legacyPasteDraftKeys, migrateLegacyPasteDrafts, pastedTextFilename, useLongPaste } from "./useLongPaste";
import { isDraftAttachmentPersisted, useAttachmentStore } from "../../store/attachmentStore";
import {
  cannotAttachMessage,
  goesToMachine,
  machineUploadContext,
  useMachineUploadStore,
} from "../../store/machineUploadStore";
import { getOrgScope } from "../../lib/orgScope";
import { useAuthUserId } from "@/lib/auth/use-auth";
import { useChatParamsStore } from "../../store/chatParamsStore";
import { useActiveChatId } from "../../store/chatStoreHooks";
import { useModels } from "../../store/globalDataStore";
import { useChatNavigationStore } from "../../store/chatNavigationStore";
import { AttachmentPreview, ComposerChip, MachineUploadChip, UploadChip } from "./AttachmentPreview";
import { WorkflowSelector } from "./WorkflowSelector";
import { ChatTextArea } from "./ChatTextArea";
import { useCodeContexts, extractMarkers } from "./useCodeContexts";
import { useSlashCommands } from "../../hooks/useSlashCommands";
import { compactChatWithFeedback } from "./useChatActions";
import { PromptPicker } from "./PromptPicker";
import { useThinkingCapability } from "../../hooks/useThinkingCapability";
import { getMessagesFromCache } from "../../hooks/message-queries";
import { formatTranscript } from "../../lib/transcript";
import { toast } from "../../lib/toast-manager";
import { ComposerActionSlot } from "./ChatActionButtons";
import { useChatInputState } from "./useChatInputState";
import { useDragAndDrop } from "../../hooks/useDragAndDrop";
import { DragDropOverlay } from "./DragDropOverlay";
import type { ConnectionStatus } from "../../types/streaming";
import { cn } from "../../lib/utils";
import Tooltip from "../forge-ui/tooltip";
import { getAcceptedMimeTypes } from "../../lib/filetypes";
import { type WorkflowInputs } from "../workflow/WorkflowParamsPanel";
import { ChatSettingsPopover } from "./settings";
import type { PopoverTriggerProps } from "../forge-ui/popover";
import { findModelParamKey, type PageId as SettingsPageId } from "./settings/ChatSettingsPopover";
import type { InputDef } from "../../lib/inputHelpers";
import { fetchWorkflow, useWorkflowDefinitionQuery } from "../../hooks/workflow-queries";
import { AgentMessageKind } from "../../gen/reliant/v1/chat_pb";
import { useProjectStore } from "../../store/projectStore";
import { useDefaultWorkflow, useHiddenItems } from "../../hooks/settings-queries";
import { useChatStore } from "../../store/chatStore";
import {
  useChat,
  useChatSelection,
  getChatFromCache,
  patchChatCaches,
  refetchChatSelection,
} from "../../hooks/chat-queries";
import { pushChatParams } from "../../lib/chatSelection";
import { Code, ConnectError } from "@connectrpc/connect";
import { answerQuestion, usePendingQuestions } from "../../hooks/question-queries";
import { questionForThread } from "../../lib/pendingQuestions";
import type { WorkflowExecution } from "./ExecutionSidebar/types";
import { getThreadColor, formatNodeId, resolveThreadNameFromActiveThreads } from "./thread-views/threadUtils";
import { useActiveThreads } from "../../store/threadActivityStore";
import { getInputDefault, getInputEnumValues, getInputNestedInputs, getInputPresetConfig, getInputUI } from "../../lib/inputHelpers";
import { isSelectorHidden } from "../../lib/executionMode";
import { InlineParamInput } from "../workflow/InlineParamInput";
import { isRequiredInput } from "../workflow/run/runWorkflowValues";
import {
  adoptServerParams,
  applyParamPatch,
  currentThinkingLevel,
  flatToNestedParams,
  groupNamesOf,
  nestChangedParams,
  nestedToFlatParams,
  paramValuesEqual,
  threadParamsAcceptChanges,
  unsyncedParams,
  withThinkingLevel,
} from "../../lib/paramUtils";
import { askUserQuestionItems, isTaskAskUserMetadata } from "./askUserUtils";
import { QuestionPrompt } from "./QuestionPrompt";
import { TaskPrompt } from "./TaskPrompt";
import { COMPOSER_CONTROL, COMPOSER_ROUND_BUTTON } from "./composerControl";
import { useQueuedAgentMessages } from "../../hooks/queued-agent-messages";
import { fetchThreadWorkflowInputs } from "../../hooks/chat-pull-queries";
import { fetchDefaultPresets, useDefaultPresets, usePresetsForWorkflow, type Preset } from "../../hooks/preset-queries";

/** Workflow tag metadata for preset matching. */
interface WorkflowTagInfo {
  workflowTag?: string;
  groupTags: Record<string, string>; // groupName -> tag
  groupUIs: Record<string, string | undefined>; // groupName -> ui
}

// Stable while the definition is loading or unavailable: the default-presets
// effect lists this object in its dependencies.
const EMPTY_WORKFLOW_TAG_INFO: WorkflowTagInfo = { groupTags: {}, groupUIs: {} };
import { findPinnedModel } from "../../lib/modelId";
import { ComposerModelName } from "./ComposerModelName";
import { AccountUsageChip } from "./AccountUsageChip";
import { FundingBadge } from "./FundingBadge";
import {
  beginQueuedSend,
  endQueuedSend,
  newClientMessageId,
  type QueuedRow,
} from "../../lib/pendingSends";
import { initEventBus } from "../../lib/events";
import * as chatActions from "../../hooks/chat-actions";

/** Extract WorkflowInputs schema from a proto Workflow's inputs.
 *  Returns { inputs, groupTags, groupUIs } for use with WorkflowParamsPanel. */
export function buildWorkflowInputsFromProto(
  inputsMap: Record<string, any> | undefined
): {
  inputs: Record<string, InputDef>;
  groupTags: Record<string, string>;
  groupUIs: Record<string, string | undefined>;
} {
  const inputs: Record<string, InputDef> = {};
  const groupTags: Record<string, string> = {};
  const groupUIs: Record<string, string | undefined> = {};

  if (!inputsMap) return { inputs, groupTags, groupUIs };

  for (const [name, rawInput] of Object.entries(inputsMap)) {
    if (rawInput?.type === "group") {
      const nestedInputs = getInputNestedInputs(rawInput);
      const presetConfig = getInputPresetConfig(rawInput);
      const ui = getInputUI(rawInput);

      if (presetConfig?.tag) {
        groupTags[name] = presetConfig.tag;
      }
      groupUIs[name] = ui;

      if (nestedInputs) {
        for (const [paramName, nestedRaw] of Object.entries(nestedInputs)) {
          inputs[`${name}.${paramName}`] = nestedRaw;
        }
      }
    } else {
      inputs[name] = rawInput;
    }
  }

  return { inputs, groupTags, groupUIs };
}

/** Debounce window for auto-syncing edited params to an in-flight workflow run.
 *  Rapid edits within this window coalesce into a single updateWorkflowParams call. */
const PARAM_SYNC_DEBOUNCE_MS = 500;

/**
 * Text a host puts in the composer: what the chat is about, or a suggested
 * prompt the user picked. It replaces what is there, once per `id`, so the
 * same suggestion can be picked twice and a re-render never overwrites what
 * the user typed since.
 */
export interface ComposerPrefill {
  text: string;
  id: number;
}

interface ChatInputProps {
  onSend: (
    message: string,
    attachmentIds?: string[],
    workflow?: string | null,
    workflowParams?: Record<string, unknown>,
    targetThread?: string | null,
    selectedPresets?: Record<string, string | null>
  ) => void | Promise<void>;
  onStop?: () => void;
  disabled?: boolean;
  isStreaming?: boolean;
  projectId?: string;
  worktreeId?: string;
  chatId?: string;
  connectionStatus?: ConnectionStatus;
  isChatBusy?: boolean;
  placeholder?: string;
  // Command center mode
  paneId?: string;
  // Thread-specific params
  selectedThreadId?: string | null;  // Currently selected thread (null = main/all)
  workflowExecution?: WorkflowExecution;  // Root workflow execution tree
  prefill?: ComposerPrefill;
  /** Explicit attachment bucket for hosts creating a chat without changing active selection. */
  attachmentDraftId?: string;
  /** Change the thread messages go to; the thread chip's × returns to main (null). */
  onSelectThread?: (threadId: string | null) => void;
}

const ChatInputComponent = forwardRef<HTMLTextAreaElement, ChatInputProps>(
  function ChatInputComponent(
    {
      onSend,
      onStop,
      disabled = false,
      isStreaming = false,
      chatId,
      isChatBusy = false,
      placeholder,
      paneId,
      selectedThreadId,
      workflowExecution,
      prefill,
      attachmentDraftId,
      onSelectThread,
    },
    ref
  ) {
    // Surface is capability (what this route can do), never layout: the
    // composer's arrangement follows its container width (chat-composer.css).
    const mobile = useSurface() === "mobile";
    const canAttach = useCapability("chatAttachments");
    const canConfigure = useCapability("chatWorkflowParams");
    // How the user types and taps: Return-is-newline lives in ChatTextArea;
    // here it keeps the model pill off the composer on touch (design doc D1).
    const coarsePointer = useCoarsePointer();
    // The ⊕ sheet and the page it shows; null while closed.
    const [optionsPage, setOptionsPage] = useState<ComposerOptionsPage | null>(null);
    const sendingRef = useRef(false);
    const [sending, setSending] = useState(false);
    const [queueing, setQueueing] = useState(false);
    const fileInputRef = useRef<HTMLInputElement>(null);
    const photoInputRef = useRef<HTMLInputElement>(null);
    const cameraInputRef = useRef<HTMLInputElement>(null);
    const containerRef = useRef<HTMLDivElement>(null);
    const toolsRef = useRef<HTMLDivElement>(null);
    const textareaRef = useRef<HTMLTextAreaElement>(null);
    // Guards against double-queueing from a fast second Enter while the RPC is
    // in flight. A ref, not state: it must be readable synchronously.
    const queueingRef = useRef(false);

    // Actions offered by the "/" menu in the composer.
    const slashCommandList = useSlashCommands();

    // File references attached to the next message. Held as state rather than
    // as marker text inside the message so the composer stays a plain textarea.
    const { contexts, removeContext, clearContexts } = useCodeContexts();

    // Controlled so the "change workflow" shortcut can open the picker.
    const [workflowSelectorOpen, setWorkflowSelectorOpen] = useState(false);
    // Opened by the "/prompt" slash command.
    const [showPromptPicker, setShowPromptPicker] = useState(false);

    // Models list for resolving tags to display names in the toolbar pill
    const { models: availableModels, tiers } = useModels();

    // Forward the internal ref to the parent
    useImperativeHandle(ref, () => textareaRef.current!, []);

    // Transfer workflow params from temp to real chatId when chat is created
    const previousChatId = useRef<string | undefined>(chatId);
    useEffect(() => {
      if (previousChatId.current === undefined && chatId !== undefined) {
        // Chat just created - transfer params from temp to real chatId
        useChatParamsStore.getState().transferTempToChat(chatId);
        logger.info("[ChatInput] Transferred temp params to chat", {
          chatId: chatId.slice(0, 8),
        });
      }
      previousChatId.current = chatId;
    }, [chatId]);

    // Get current tab ID for auto-draft functionality
    const activeChatId = useActiveChatId();
    // In command center mode, use paneId+chatId as unique identifier; otherwise use activeChatId
    const tabId = paneId && chatId ? `pane-${paneId}-${chatId}` : activeChatId;

    // Handle click on chat input container to activate chat tab and focus textarea
    const handleInputContainerClick = useCallback(
      (e: React.MouseEvent) => {
        // Don't focus if clicking on interactive elements (buttons, selectors, inputs, textareas, etc.)
        const target = e.target as HTMLElement;
        if (
          target.closest(
            'button, select, input, textarea, [role="button"], [role="combobox"]'
          )
        ) {
          return;
        }

        // Focus the textarea when clicking on padding/container area
        textareaRef.current?.focus();

        // Don't clear viewer - just ensure chat is active
        // Only activate in normal mode (not command center)
        if (activeChatId && !paneId && !attachmentDraftId) {
          useChatNavigationStore.getState().navigateToChat(activeChatId);
        }
      },
      [activeChatId, paneId, attachmentDraftId]
    );

    // Use our custom hook for all state management
    const {
      input,
      setInput,
      replaceInput,
      selectedWorkflow,
      setSelectedWorkflow,
      isPendingChat,
      handleClearInput,
      captureSubmittedDraft,
    } = useChatInputState({
      chatId,
      tabId: tabId ?? undefined,
    });
    const latestInputRef = useRef(input);
    latestInputRef.current = input;

    // Declared after useChatInputState, so on mount this runs after the
    // draft is read and the prefill wins. The focus waits a frame for the new
    // value to reach the textarea, so the caret lands after it.
    const appliedPrefillId = useRef<number | undefined>(undefined);
    useEffect(() => {
      if (!prefill || appliedPrefillId.current === prefill.id) return;
      appliedPrefillId.current = prefill.id;
      replaceInput(prefill.text);
      requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
      });
    }, [prefill, replaceInput]);

    // Question (ask_user) state. The question shown and answered here is the
    // one the thread IN VIEW is parked on — never "the chat's newest": each
    // spawned agent can park on its own question, and a reply meant for one
    // thread must not answer (or be queued past) another's. Questions on other
    // threads surface in the background-work pill, which navigates to them.
    const pendingQuestionsQuery = usePendingQuestions(chatId || undefined);
    const chatForProjects = useChat(chatId || undefined).data;
    const questionMainThreadId = chatForProjects?.workflowId;
    // The projects this chat works in (hooks/useChatProjects). Nothing for a
    // new chat (its view shows the draft's), a viewer of a shared chat, a
    // chat with no machine, or a server that cannot keep them.
    const chatProjects = useChatProjects(chatId ? chatForProjects : undefined);
    const showProjectChips =
      chatProjects.supported && (chatProjects.projects.length > 1 || chatProjects.setUp !== null);
    const pendingQuestion = useMemo(
      () =>
        questionForThread(
          pendingQuestionsQuery.data?.questions,
          chatId,
          selectedThreadId,
          questionMainThreadId
        ),
      [pendingQuestionsQuery.data, chatId, selectedThreadId, questionMainThreadId]
    );
    const hasPendingQuestion = !!pendingQuestion;
    const askUserQuestion = useMemo(
      () => askUserQuestionItems(pendingQuestion?.metadata),
      [pendingQuestion?.metadata]
    );
    // A blocking to-do (ask_user task: true): marked done or not, not answered.
    const pendingIsTask = useMemo(
      () => isTaskAskUserMetadata(pendingQuestion?.metadata),
      [pendingQuestion?.metadata]
    );
    // A blocking question takes the composer's place, but never locks the
    // user out of it: "Send a message instead" brings the textarea back (to
    // say "stop, wrong branch" rather than pick an answer), per question.
    const [composeDuringQuestionId, setComposeDuringQuestionId] = useState<string | null>(null);
    const composingDespiteQuestion =
      !!pendingQuestion && composeDuringQuestionId === pendingQuestion.questionId;
    const showAskOnly = hasPendingQuestion && !!askUserQuestion && !composingDespiteQuestion;

    // The composer's params. For an existing chat they are the chat's
    // server-side selection, adopted by an effect below (chatParamsStore holds
    // only this session's in-memory draft, shown until the server answers); a
    // new chat starts empty so workflow defaults are used.
    const [workflowParams, setWorkflowParams] = useState<
      Record<string, unknown>
    >(() =>
      chatId ? { ...useChatParamsStore.getState().getChatParams(chatId) } : {}
    );
    // The params last known to be on the server — the baseline an edit is
    // measured against. A ref mirrors the state so the adoption effect and async
    // pushes read the latest without re-running on every change.
    const [syncedParams, setSyncedParams] = useState<Record<string, unknown>>(
      {}
    );
    const syncedRef = useRef<Record<string, unknown>>({});
    const commitSynced = useCallback((next: Record<string, unknown>) => {
      syncedRef.current = next;
      setSyncedParams(next);
    }, []);
    // The chat the baseline above belongs to, once the server's selection has
    // been adopted. Nothing is pushed before then: an unadopted baseline would
    // read the whole composer as an edit.
    const [adoptedFor, setAdoptedFor] = useState<string | null>(null);
    const adoptedKeyRef = useRef<string | null>(null);
    const selectionQuery = useChatSelection(chatId);
    const selection = chatId ? selectionQuery.data : undefined;
    const selectionRef = useRef(selection);
    selectionRef.current = selection;
    const [settingsPage, setSettingsPage] = useState<'main' | 'model' | 'preset' | 'params' | null>(null);
    useEffect(() => {
      if (settingsPage !== null) {
        window.dispatchEvent(new CustomEvent("contextual-tip-params-opened"));
      }
    }, [settingsPage]);
    const [isSyncing, setIsSyncing] = useState(false);

    // Get user's default workflow preference
    const userDefaultWorkflow = useDefaultWorkflow();

    // Compute the effective workflow name
    // selectedWorkflow is the user's selection (null = use user's default)
    const workflowName = selectedWorkflow || userDefaultWorkflow;

    // Track the workflow that user explicitly changed to - skip loading default presets for it
    // We store the workflow name (not just a boolean) because useEffect runs multiple times
    // (once for workflowName change, again when presets load)
    const skipDefaultPresetsForWorkflowRef = useRef<string | null>(null);
    // Track previous workflow name so we only clear temp params on actual workflow changes,
    // not on re-renders or effect re-runs from other dependency changes.
    const prevWorkflowNameRef = useRef<string | undefined>(workflowName);

    // Thread-specific params state: when viewing a sub-agent thread's params
    const [threadParamsOverride, setThreadParamsOverride] = useState<{
      workflowName: string;
      inputs: WorkflowInputs;  // Schema for the thread's workflow
      values: Record<string, unknown>;  // Flattened param values from Temporal
      isRunning: boolean;
      resumable: boolean;  // Stopped on an error; a message resumes it with these params
    } | null>(null);
    // Current thread param values (full values map, updated by WorkflowParamsPanel.onChange)
    const [threadParamValues, setThreadParamValues] = useState<Record<string, unknown> | null>(null);

    // Whether we're currently showing a non-main thread's params
    const isViewingThreadParams = selectedThreadId != null && selectedThreadId !== chatId && threadParamsOverride != null;

    const currentProjectFromStore = useProjectStore(
      (state) => state.currentProject
    );

    // Get hidden preset check function
    const { isPresetHidden } = useHiddenItems();

    // Fetch compatible presets for the selected workflow
    const { presets, loading: presetsLoading } = usePresetsForWorkflow(
      workflowName
    );
    // Track selected preset per group (group name -> preset name).
    // For existing chats, prefer the chat record (backend source of truth);
    // fall back to the chatParamsStore preset cache for offline restoration.
    // For new chats, restore any pending preset selection from onboarding.
    const [selectedPresets, setSelectedPresets] = useState<
      Record<string, string | null>
    >(() => {
      if (chatId) {
        const chatObj = getChatFromCache(chatId);
        if (chatObj?.selectedPresets && Object.keys(chatObj.selectedPresets).length > 0) {
          return chatObj.selectedPresets as Record<string, string | null>;
        }
        return useChatParamsStore.getState().getChatPresets(chatId);
      }
      return useChatParamsStore.getState().tempNewChatPresets;
    });

    // The selected workflow's inputs. Cached per (project, workflow), so a
    // reopened chat has its params UI on the first frame instead of after a
    // GetWorkflow round trip on every mount.
    const workflowDefinition = useWorkflowDefinitionQuery(
      currentProjectFromStore?.id,
      workflowName
    );
    const { workflowInputs, workflowTagInfo } = useMemo((): {
      workflowInputs: WorkflowInputs | null;
      workflowTagInfo: WorkflowTagInfo;
    } => {
      const result = workflowDefinition.data;
      if (!result) {
        return { workflowInputs: null, workflowTagInfo: EMPTY_WORKFLOW_TAG_INFO };
      }
      const workflow = result.workflow;
      const { inputs, groupTags, groupUIs } = buildWorkflowInputsFromProto(
        workflow?.inputs as Record<string, any> | undefined
      );
      return {
        workflowInputs: inputs,
        workflowTagInfo: { workflowTag: workflow?.presets?.tag, groupTags, groupUIs },
      };
    }, [workflowDefinition.data]);
    useEffect(() => {
      if (workflowDefinition.error) {
        logger.warn("[ChatInput] Failed to load workflow inputs", {
          error: workflowDefinition.error,
          targetWorkflow: workflowName,
        });
      }
    }, [workflowDefinition.error, workflowName]);

    // Fetch thread-specific workflow inputs when a non-main thread is selected
    useEffect(() => {
      // Clear override when switching to main thread or "All"
      if (!selectedThreadId || selectedThreadId === chatId) {
        setThreadParamsOverride(null);
        setThreadParamValues(null);
        return;
      }

      if (!chatId || !currentProjectFromStore?.id) {
        setThreadParamsOverride(null);
        setThreadParamValues(null);
        return;
      }

      // Clear stale state from previous thread immediately on switch
      setThreadParamValues(null);

      let cancelled = false;

      const fetchThreadParams = async () => {
        try {
          // Fetch the thread's workflow inputs from the backend
          const result = await fetchThreadWorkflowInputs(chatId, selectedThreadId);

          if (cancelled) return;

          // Load the workflow schema for the thread's workflow name
          const schemaResult = await fetchWorkflow(
            currentProjectFromStore!.id,
            { name: result.workflowName }
          );

          if (cancelled) return;

          const workflow = schemaResult.workflow;
          const { inputs } = buildWorkflowInputsFromProto(
            workflow?.inputs as Record<string, any> | undefined
          );

          // The backend returns nested structure like { agent: { model: {...} } }
          // but the params panel expects flat keys like "agent.model".
          const flatValues = nestedToFlatParams(result.inputs, groupNamesOf(inputs));

          setThreadParamsOverride({
            workflowName: result.workflowName,
            inputs,
            values: flatValues,
            isRunning: result.isRunning,
            resumable: result.resumable,
          });
        } catch (error) {
          if (!cancelled) {
            logger.warn("[ChatInput] Failed to fetch thread workflow inputs", { error, threadId: selectedThreadId });
            setThreadParamsOverride(null);
          }
        }
      };

      fetchThreadParams();

      return () => {
        cancelled = true;
      };
    }, [selectedThreadId, chatId, currentProjectFromStore]);

    // Reset params and preset when workflow changes
    // For existing chats, restore from persisted storage
    // For new chats, start fresh so workflow defaults are applied
    useEffect(() => {
      let persistedParams: Record<string, unknown> = {};
      let persistedPresets: Record<string, string | null> = {};

      if (chatId) {
        // Existing chat - restore from storage
        persistedParams = useChatParamsStore.getState().getChatParams(chatId);
        const chatObj = getChatFromCache(chatId);

        // Only load persisted presets if the workflow matches
        // Presets are workflow-specific, so if user switched workflows, don't apply old presets
        const storedWorkflow = chatObj?.workflowName;
        const workflowMatches = storedWorkflow === workflowName;

        if (workflowMatches) {
          if (chatObj?.selectedPresets && Object.keys(chatObj.selectedPresets).length > 0) {
            persistedPresets = chatObj.selectedPresets as Record<string, string | null>;
          } else {
            persistedPresets = useChatParamsStore.getState().getChatPresets(chatId);
          }
        }
        // If workflow doesn't match, persistedPresets stays empty - fresh start for new workflow
      } else {
        // New chat (no chatId): always read the latest temp state. The
        // composer mirrors its params/presets there (setTempNewChatParams /
        // setTempNewChatPresets below) so they survive a NewChatView remount;
        // clearing it here on workflow change would wipe them.
        //
        // The manual WorkflowSelector path is responsible for clearing temp
        // params/presets itself when the user switches workflows interactively
        // (see the WorkflowSelector onChange handler below), so by the time
        // this effect runs after a manual switch, temp state is already empty.
        const tempState = useChatParamsStore.getState();
        if (Object.keys(tempState.tempNewChatParams).length > 0) {
          persistedParams = { ...tempState.tempNewChatParams };
          logger.debug("[ChatInput] Restoring temp params for new chat", {
            keys: Object.keys(tempState.tempNewChatParams),
          });
        }
        if (Object.keys(tempState.tempNewChatPresets).length > 0) {
          persistedPresets = tempState.tempNewChatPresets;
        }
      }
      prevWorkflowNameRef.current = workflowName;

      setWorkflowParams({ ...persistedParams });
      // An existing chat's baseline belongs to the adoption effect; a new
      // chat has no server copy to measure against.
      if (!chatId) commitSynced({});
      setSelectedPresets(persistedPresets);

      // Load default preset for this workflow (only if no preset is already selected)
      const loadDefaultPresets = async () => {
        if (!currentProjectFromStore?.id || !workflowName) return;

        // Skip if user just explicitly changed to this workflow
        // (we want to start fresh, not load defaults from the new workflow)
        if (skipDefaultPresetsForWorkflowRef.current === workflowName) {
          return;
        }

        // Skip if user already has presets selected for this workflow
        if (Object.keys(persistedPresets).length > 0) {
          logger.debug("[ChatInput] Skipping default presets - user has presets selected", {
            persistedPresets
          });
          return;
        }

        // Skip if user has explicitly set any workflow params (including model)
        // — don't overwrite manual selections with workflow defaults.
        if (Object.keys(persistedParams).length > 0) {
          logger.debug("[ChatInput] Skipping default presets - user has manually set params", {
            persistedParams: Object.keys(persistedParams)
          });
          return;
        }

        // A chat's defaults are the server's to apply: it runs the chat's presets
        // and the workflow's defaults itself. Writing them here would push them
        // back as if the user had picked them, over a pick made on another
        // device that has not loaded yet. Only a new chat has no server copy.
        if (chatId) return;

        // Get all default presets for this workflow (one RPC, cached across
        // chat opens alongside the definition and preset list).
        const defaults = await fetchDefaultPresets(
          currentProjectFromStore.id,
          workflowName
        );

        if (Object.keys(defaults).length === 0 || presets.length === 0) {
          return;
        }

        logger.info("[ChatInput] Auto-loading default presets", {
          workflowName,
          defaults
        });

        const newSelectedPresets: Record<string, string> = {};
        const newValues = { ...persistedParams };

        // Apply each group's default preset
        for (const [groupName, presetName] of Object.entries(defaults)) {
          const preset = presets.find(p => p.name === presetName);
          if (!preset) continue;

          newSelectedPresets[groupName] = presetName;

          // Apply preset params with proper prefixing
          for (const [key, value] of Object.entries(preset.params)) {
            const fullKey = groupName ? `${groupName}.${key}` : key;
            newValues[fullKey] = value;
          }
        }

        if (Object.keys(newSelectedPresets).length === 0) {
          return;
        }

        setSelectedPresets(newSelectedPresets);
        setWorkflowParams(newValues);

        // Persist params and preset selections separately.
        if (chatId) {
          useChatParamsStore.getState().setChatParams(chatId, newValues);
          useChatParamsStore.getState().setChatPresets(chatId, newSelectedPresets);
        } else {
          useChatParamsStore.getState().setTempNewChatParams(newValues);
          useChatParamsStore.getState().setTempNewChatPresets(newSelectedPresets);
        }
      };

      loadDefaultPresets();
    }, [workflowName, chatId, currentProjectFromStore?.id, presets, workflowTagInfo, commitSynced]);

    // Per-tag model preferences (Settings → Model) are resolved server-side
    // in resolveLLMCall, so the composer no longer merges them into the model value.

    // Handle preset selection for a specific target (workflow or group)
    // targetName is "" for workflow-level, or group name like "Agent A"
    const handlePresetChange = useCallback(
      (targetName: string, preset: Preset | null) => {
        const newSelectedPresets = {
          ...selectedPresets,
          [targetName]: preset?.name ?? null,
        };
        setSelectedPresets(newSelectedPresets);

        // Merge preset params with current workflow inputs (preset overrides).
        const newValues: Record<string, unknown> = { ...workflowParams };
        if (preset) {
          for (const [key, value] of Object.entries(preset.params)) {
            // For groups, prefix with group name; for workflow, use as-is
            const fullKey = targetName ? `${targetName}.${key}` : key;
            // Normalize model values: if a preset has a bare string model, convert to {id: string}
            if (key === "model" && typeof value === "string" && value !== "") {
              newValues[fullKey] = { id: value };
            } else {
              newValues[fullKey] = value;
            }
          }
        }

        setWorkflowParams(newValues);

        // Persist params and preset selections separately.
        if (chatId) {
          useChatParamsStore.getState().setChatParams(chatId, newValues);
          useChatParamsStore.getState().setChatPresets(chatId, newSelectedPresets);
        } else {
          useChatParamsStore.getState().setTempNewChatParams(newValues);
          useChatParamsStore.getState().setTempNewChatPresets(newSelectedPresets);
        }
      },
      [workflowParams, chatId, selectedPresets]
    );

    // Check if there are configurable params (non-hidden, non-message)
    const hasConfigurableParams = useMemo(() => {
      if (!workflowInputs) return false;
      return Object.values(workflowInputs).some(
        (schema) =>
          getInputUI(schema) !== "hidden" &&
          schema.type !== "message" &&
          schema.type !== "attachments"
      );
    }, [workflowInputs]);

    // Get params explicitly marked for toolbar display
    const toolbarParams = useMemo(() => {
      if (!workflowInputs) return [];
      const result: [string, InputDef][] = [];
      for (const [name, schema] of Object.entries(workflowInputs)) {
        if (getInputUI(schema) === "toolbar" && !isSelectorHidden(getInputEnumValues(schema))) {
          result.push([name, schema]);
        }
      }
      return result;
    }, [workflowInputs]);

    // Group presets by their tag, filtering out hidden presets
    // Presets with the same tag show up in pickers for targets with that tag
    const presetsByTag = useMemo(() => {
      const map = new Map<string, Preset[]>();
      for (const preset of presets) {
        const tag = preset.tag || ""; // Empty string = no tag
        if (tag === "") continue; // Skip presets without tags
        if (isPresetHidden(preset.name)) continue; // Skip hidden presets
        if (!map.has(tag)) {
          map.set(tag, []);
        }
        map.get(tag)!.push(preset);
      }
      return map;
    }, [presets, isPresetHidden]);

    // Identify preset targets - workflow + groups that have tags
    // Each target gets its own preset picker
    // Returns array of { name, tag, isWorkflow } where name is "" for workflow or group name
    const presetTargets = useMemo(() => {
      const targets: Array<{ name: string; tag: string; isWorkflow: boolean }> = [];

      // Use actual tag metadata from workflow definition
      const { workflowTag, groupTags, groupUIs } = workflowTagInfo;

      // Add workflow-level target if it has a tag (presets may not exist yet — user can create them)
      if (workflowTag) {
        targets.push({ name: "", tag: workflowTag, isWorkflow: true });
      }

      // Add group targets if the group has ui: "toolbar" AND a tag
      for (const [groupName, groupTag] of Object.entries(groupTags)) {
        if (groupTag && groupUIs[groupName] === "toolbar") {
          targets.push({ name: groupName, tag: groupTag, isWorkflow: false });
        }
      }

      // Sort: workflow first, then groups alphabetically
      return targets.sort((a, b) => {
        if (a.isWorkflow) return -1;
        if (b.isWorkflow) return 1;
        return a.name.localeCompare(b.name);
      });
    }, [workflowTagInfo]);

    // Compute which params are covered by the CURRENTLY SELECTED presets
    // (not all presets, just the ones the user has selected)
    // Keys are full param names ("mode" for workflow, "Agent A.model" for groups)
    const paramsFromSelectedPresets = useMemo(() => {
      const covered = new Set<string>();
      for (const [targetName, presetName] of Object.entries(selectedPresets)) {
        if (!presetName) continue;
        // Find the target to get its tag
        const target = presetTargets.find(t => t.name === targetName);
        if (!target) continue;

        const tagPresets = presetsByTag.get(target.tag) || [];
        const selectedPreset = tagPresets.find(p => p.name === presetName);
        if (selectedPreset) {
          for (const paramName of Object.keys(selectedPreset.params)) {
            // For groups, prefix with group name; for workflow, use as-is
            const fullKey = targetName ? `${targetName}.${paramName}` : paramName;
            covered.add(fullKey);
          }
        }
      }
      return covered;
    }, [selectedPresets, presetTargets, presetsByTag]);

    // Check if any required, non-hidden, non-message, non-attachments param is
    // unset (no value in workflowParams, no meaningful default in schema, and
    // not covered by a selected preset). "Required" is the server's rule
    // (model.IsInputRequired, mirrored by isRequiredInput): marked required, or
    // no default. An optional input is one with a default, so it is never unset.
    const hasUnsetParams = useMemo(() => {
      if (!workflowInputs) return false;
      for (const [name, schema] of Object.entries(workflowInputs)) {
        if (!isRequiredInput(schema)) continue;
        if (getInputUI(schema) === "hidden") continue;
        if (schema.type === "message" || schema.type === "attachments") continue;
        if (schema.type === "tools" || schema.type === "preset" || schema.type === "thread") continue;

        // Model params need valid id or tags - check for empty/invalid model values
        const isEmptyModelValue = (val: unknown): boolean => {
          if (val === undefined || val === null || val === "") return true;
          if (typeof val === "object" && val !== null) {
            const obj = val as Record<string, unknown>;
            // Model selector needs 'id' or 'tags' to be valid
            const hasId = typeof obj.id === "string" && obj.id.length > 0;
            const hasTags = Array.isArray(obj.tags) && obj.tags.length > 0;
            return !hasId && !hasTags;
          }
          return false;
        };

        const schemaDefault = getInputDefault(schema);
        const hasDefault = schemaDefault !== undefined && schemaDefault !== null &&
          !(schema.type === "model" && isEmptyModelValue(schemaDefault));

        if (name.includes(".")) {
          const hasValue = workflowParams[name] !== undefined && workflowParams[name] !== null && workflowParams[name] !== "" &&
            !(schema.type === "model" && isEmptyModelValue(workflowParams[name]));
          const coveredByPreset = paramsFromSelectedPresets.has(name);
          if (!hasValue && !hasDefault && !coveredByPreset) return true;
          continue;
        }
        const hasValue = workflowParams[name] !== undefined && workflowParams[name] !== null && workflowParams[name] !== "" &&
          !(schema.type === "model" && isEmptyModelValue(workflowParams[name]));
        const coveredByPreset = paramsFromSelectedPresets.has(name);
        if (!hasValue && !hasDefault && !coveredByPreset) return true;
      }
      return false;
    }, [workflowInputs, workflowParams, paramsFromSelectedPresets]);

    // Handle workflow param changes - update local state and persist all params to chatParamsStore
    const handleWorkflowParamsChange = useCallback(
      (newParams: Record<string, unknown>) => {
        setWorkflowParams(newParams);

        // Persist all params to chatParamsStore
        if (chatId) {
          useChatParamsStore.getState().setChatParams(chatId, newParams);
        } else {
          useChatParamsStore.getState().setTempNewChatParams(newParams);
        }
      },
      [chatId]
    );

    // Mirror of workflowParams for async callbacks that must read the latest
    // value without being re-created (and re-triggering the debounced sync)
    // on every keystroke.
    const workflowParamsRef = useRef(workflowParams);
    useEffect(() => {
      workflowParamsRef.current = workflowParams;
    }, [workflowParams]);

    const groupNames = useMemo(() => groupNamesOf(workflowInputs), [workflowInputs]);
    const groupNamesRef = useRef(groupNames);
    groupNamesRef.current = groupNames;

    // Take in the chat's server-side selection: what runs, and what every device
    // shows. It is adopted when the chat is opened (the baseline is the server's,
    // never "nothing", so opening a chat pushes nothing), and again whenever the
    // selection changes under us — another device's pick, or a model the server
    // moved off a provider that cannot serve it. A param edited here and not yet
    // pushed is kept; the next push carries it.
    const schemaReady = !!workflowInputs;
    useEffect(() => {
      if (!chatId) {
        setAdoptedFor(null);
        adoptedKeyRef.current = null;
        return;
      }
      if (selection === undefined || !schemaReady) return;

      const key = `${chatId}:${workflowName}`;
      const opened = adoptedKeyRef.current !== key;
      const forThisWorkflow =
        selection !== null && selection.workflowName === workflowName && !!selection.params;
      const serverFlat = forThisWorkflow
        ? nestedToFlatParams(selection!.params as Record<string, unknown>, groupNames)
        : {};

      // The draft is what this session showed. On open it is only the first
      // paint; the server's copy replaces it.
      const local = opened ? {} : workflowParamsRef.current;
      const adopted = adoptServerParams(local, opened ? {} : syncedRef.current, serverFlat);
      adoptedKeyRef.current = key;

      commitSynced(adopted.synced);
      // On open the ref still holds the previous chat's params, so equality
      // against it proves nothing: always set.
      if (opened || !paramValuesEqual(adopted.params, workflowParamsRef.current)) {
        setWorkflowParams(adopted.params);
        useChatParamsStore.getState().setChatParams(chatId, adopted.params);
      }
      setAdoptedFor(key);
    }, [chatId, workflowName, selection, schemaReady, groupNames, commitSynced]);

    // An edit still inside the push debounce when the user leaves the chat (or
    // closes the tab) is pushed on the way out, so it is not lost.
    useEffect(() => {
      if (!chatId) return;
      const key = `${chatId}:${workflowName}`;
      return () => {
        if (adoptedKeyRef.current !== key) return;
        void pushChatParams(chatId, workflowParamsRef.current, syncedRef.current, groupNamesRef.current).catch(
          (error) => logger.warn("[ChatInput] Failed to push params on leaving the chat", { error, chatId })
        );
      };
    }, [chatId, workflowName]);

    // Anything the server holds but this composer was never shown is not
    // "unsynced"; only keys that differ from the baseline are.
    const hasUnsyncedChanges = useMemo(() => {
      if (!chatId || adoptedFor !== `${chatId}:${workflowName}`) return false;
      return Object.keys(unsyncedParams(workflowParams, syncedParams)).length > 0;
    }, [chatId, adoptedFor, workflowName, workflowParams, syncedParams]);

    // Push the composer's unsynced params to the chat's selection. The server
    // stores them whether or not a run is live (and signals a live one), so an
    // edit made between turns is not lost to "no active workflow".
    const handleSyncParams = useCallback(async () => {
      if (!chatId || isSyncing) return;

      setIsSyncing(true);
      const sentFrom = workflowParamsRef.current;
      try {
        logger.info("[ChatInput] Syncing workflow params", { chatId });
        const result = await pushChatParams(chatId, sentFrom, syncedRef.current, groupNamesRef.current);
        if (!result) return;
        commitSynced(applyParamPatch(syncedRef.current, result.pushed));
        // The server's copy is the truth: it may have moved a model off a
        // provider that cannot serve it. Adopt that, keeping any edit made
        // while the request was in flight.
        if (result.selection) {
          const serverFlat = nestedToFlatParams(
            (result.selection.params ?? {}) as Record<string, unknown>,
            groupNamesRef.current
          );
          const adopted = adoptServerParams(workflowParamsRef.current, syncedRef.current, serverFlat);
          commitSynced(adopted.synced);
          if (!paramValuesEqual(adopted.params, workflowParamsRef.current)) {
            handleWorkflowParamsChange(adopted.params);
          }
        }
      } catch (error) {
        if (error instanceof ConnectError && error.code === Code.Aborted) {
          // Another device changed the selection first. Take its version and let
          // the adoption effect merge: this device's edit is still unsynced, so
          // the next push carries it on top of the new version.
          logger.info("[ChatInput] Chat selection changed elsewhere; refetching", { chatId });
          await refetchChatSelection(chatId);
        } else {
          logger.error("[ChatInput] Failed to sync params", { error, chatId });
        }
      } finally {
        setIsSyncing(false);
      }
    }, [chatId, isSyncing, commitSynced, handleWorkflowParamsChange]);

    // Thread-specific param change handler (receives full values map from WorkflowParamsPanel)
    const handleThreadParamsChange = useCallback(
      (newParams: Record<string, unknown>) => {
        setThreadParamValues(newParams);
      },
      []
    );

    // Current thread param values: local edits if any, otherwise fetched from Temporal
    const currentThreadParams = threadParamValues ?? threadParamsOverride?.values ?? {};

    // Check if thread params have unsaved changes (compare against fetched baseline)
    const hasUnsyncedThreadChanges = useMemo(() => {
      if (!isViewingThreadParams || !threadParamsAcceptChanges(threadParamsOverride)) return false;
      if (!chatId || !threadParamValues) return false;  // No local edits yet

      return Object.keys(unsyncedParams(threadParamValues, threadParamsOverride.values)).length > 0;
    }, [isViewingThreadParams, threadParamsOverride, chatId, threadParamValues]);

    const selectedThreadRef = useRef(selectedThreadId);
    selectedThreadRef.current = selectedThreadId;

    // Sync thread params to server
    const handleSyncThreadParams = useCallback(async () => {
      if (!chatId || !selectedThreadId || !threadParamValues || isSyncing) return;

      const baseline = threadParamsOverride?.values ?? {};
      const changedParams = unsyncedParams(threadParamValues, baseline);
      if (Object.keys(changedParams).length === 0) return;
      const patch = nestChangedParams(changedParams, threadParamValues, groupNamesOf(threadParamsOverride?.inputs));

      setIsSyncing(true);
      try {
        logger.info("[ChatInput] Syncing thread workflow params", {
          chatId,
          threadId: selectedThreadId,
          changedParams,
        });
        await chatActions.updateWorkflowParams(chatId, patch, selectedThreadId);
        if (selectedThreadRef.current !== selectedThreadId) return;
        const acknowledged = applyParamPatch(baseline, changedParams);
        setThreadParamsOverride((current) => current ? { ...current, values: acknowledged } : current);
        // Keep edits made while this request was pending, including another reset.
        setThreadParamValues((current) => current && !paramValuesEqual(current, threadParamValues) ? current : null);

        logger.info("[ChatInput] Thread params synced successfully");
      } catch (error) {
        logger.error("[ChatInput] Failed to sync thread params", { error, chatId, threadId: selectedThreadId });
      } finally {
        setIsSyncing(false);
      }
    }, [chatId, selectedThreadId, threadParamValues, threadParamsOverride, isSyncing]);

    // Auto-sync edited params to the in-flight workflow run, debounced.
    // Replaces the former manual "Sync" button: while a run is active, param
    // edits are pushed to the running workflow ~500ms after the user stops
    // editing. Rapid edits reset the timer and coalesce into one request.
    // A sync already in flight (isSyncing) defers the next attempt — when it
    // settles, syncedParams changes, this effect re-runs, and any remaining
    // unsynced edits are flushed. Params are also persisted locally on every
    // change (handleWorkflowParamsChange), so they still apply on the next send
    // even if this debounced push is skipped (e.g. component unmounts / chat
    // switches before the timer fires).
    useEffect(() => {
      // Wait for an in-flight sync to settle; re-runs once isSyncing clears.
      if (isSyncing) return;
      const flush = hasUnsyncedThreadChanges
        ? handleSyncThreadParams
        : hasUnsyncedChanges
          ? handleSyncParams
          : null;
      if (!flush) return;
      const timer = setTimeout(() => {
        void flush();
      }, PARAM_SYNC_DEBOUNCE_MS);
      return () => clearTimeout(timer);
    }, [
      hasUnsyncedChanges,
      hasUnsyncedThreadChanges,
      isSyncing,
      handleSyncParams,
      handleSyncThreadParams,
    ]);

    // Attachment management. An upload is stamped with the chat's org (none
    // for a chat in no org); only before a chat exists does it take the org
    // the app is scoped to.
    const storeAttachFile = useAttachmentStore((state) => state.attachFile);
    const chatOrgId = chatForProjects?.orgId;
    const uploadOrgId = useCallback(() => (chatId ? (chatOrgId ?? null) : getOrgScope().orgId), [chatId, chatOrgId]);
    const attachFile = useCallback(
      (sessionId: string, file: File) => storeAttachFile(sessionId, file, uploadOrgId()),
      [storeAttachFile, uploadOrgId],
    );
    const removeAttachment = useAttachmentStore(
      (state) => state.removeAttachment
    );
    const clearAttachments = useAttachmentStore(
      (state) => state.clearAttachments
    );
    const replaceAttachment = useAttachmentStore((state) => state.replaceAttachment);
    const uploading = useAttachmentStore((state) => state.uploading);

    // Use tabId to isolate attachments per tab when no chatId exists
    // Subscribe directly to attachments Map for reactivity
    const attachmentSessionId = attachmentDraftId ?? (chatId || tabId || "temp");
    const attachmentsMap = useAttachmentStore((state) => state.attachments);
    const attachments = useMemo(
      () => attachmentsMap.get(attachmentSessionId) || [],
      [attachmentsMap, attachmentSessionId]
    );

    const chatForStatusQuery = useChat(chatId || undefined);
    const chatForStatus = chatForStatusQuery.data;

    // Thread color for border - non-main threads get their color
    const threadBorderColor = useMemo(() => {
      if (!selectedThreadId || !chatId || selectedThreadId === chatId) return undefined;
      return getThreadColor(selectedThreadId, false);
    }, [selectedThreadId, chatId]);

    // Resolve thread display name from workflow execution tree + activeThreads fallback
    const activeThreadsForName = useActiveThreads(chatId || "");
    const threadDisplayName = useMemo(() => {
      if (!selectedThreadId || !workflowExecution) return 'Thread';
      const findThread = (wf: WorkflowExecution): WorkflowExecution | undefined => {
        if (wf.thread === selectedThreadId) return wf;
        for (const child of wf.children) {
          const found = findThread(child);
          if (found) return found;
        }
        return undefined;
      };
      const match = findThread(workflowExecution);
      if (match) {
        if (match.threadTitle) return formatNodeId(match.threadTitle);
        if (match.spawnedByNodeId) return formatNodeId(match.spawnedByNodeId);
      }
      // Fallback: resolve from activeThreads streaming data
      return resolveThreadNameFromActiveThreads(selectedThreadId, activeThreadsForName) || 'Thread';
    }, [selectedThreadId, workflowExecution, activeThreadsForName]);

    // When a question is pending, treat as not-streaming so the input stays enabled
    const effectiveStreaming = hasPendingQuestion ? false : isStreaming;

    // Allow messaging at all times - users can type while workflow is running
    const isMessagingAllowed = true;


    // Debug: Log streaming state changes
    useEffect(() => {
      logger.info("[ChatInput] Streaming state:", {
        isStreaming,
        effectiveStreaming,
        isChatBusy,
        chatId: chatId?.slice(0, 8),
      });
    }, [isStreaming, effectiveStreaming, isChatBusy, chatId]);

    const uploadQueue = useComposerUploads(attachFile, removeAttachment, attachmentSessionId);

    // Files chat can't attach (an xlsx, a zip, a file over the attachment
    // cap) go to the chat's machine instead, into ~/.reliant/uploads/<chat>/
    // outside the repo, and the message names their absolute path
    // (store/machineUploadStore.ts).
    const allMachineUploads = useMachineUploadStore((state) => state.uploads);
    const machineUploads = useMemo(
      () => allMachineUploads.filter((upload) => upload.session === attachmentSessionId),
      [allMachineUploads, attachmentSessionId],
    );
    const machineUploading = machineUploads.some((upload) => upload.status === "uploading");
    const machineUploadsDone = machineUploads.some((upload) => upload.status === "done");
    const sendToMachine = (files: File[]) => {
      if (files.length === 0) return;
      // A new chat has no machine until its first message starts it (the
      // default, a chosen one, or none), so there is nowhere certain to send
      // the file yet: say so instead of guessing a machine.
      if (!chatId) {
        for (const file of files) {
          toast.error(
            `Send a message to start this chat, then add ${file.name}: files chat can't attach go to the chat's machine, and a new chat doesn't have one yet.`,
            { duration: 8000 },
          );
        }
        return;
      }
      const projectId = chatForStatus?.projectId ?? currentProjectFromStore?.id;
      if (!projectId) {
        for (const file of files) toast.error(cannotAttachMessage(file), { duration: 6000 });
        return;
      }
      useMachineUploadStore.getState().add(attachmentSessionId, files, {
        scope: { projectId, worktreeId: chatForStatus?.worktreeId || undefined, chatId },
        uploadsFolder: chatId,
      });
    };
    // A long paste is an ordinary upload, named after the draft's other files.
    useLongPaste({
      textarea: textareaRef,
      input,
      setInput: replaceInput,
      attach: (text) => {
        const name = pastedTextFilename([
          ...attachments.map((attachment) => attachment.filename),
          ...uploadQueue.uploads.map((upload) => upload.file.name),
        ]);
        void uploadQueue.add(attachmentSessionId, [new File([text], name, { type: "text/plain" })]);
      },
      disabled: !canAttach || disabled || sending || queueing,
    });

    // Long pastes a v1.10 composer stored for this draft become its attachments.
    const pasteUserId = useAuthUserId() ?? undefined;
    const pasteProjectId = currentProjectFromStore?.id;
    useEffect(() => {
      if (!canAttach) return;
      const keys = legacyPasteDraftKeys({
        userId: pasteUserId,
        projectId: pasteProjectId,
        sessionId: attachmentSessionId,
        newChat: !chatId,
      });
      if (keys.length === 0) return;
      void migrateLegacyPasteDrafts(
        keys,
        async (text) => {
          const taken = useAttachmentStore.getState().getAttachments(attachmentSessionId).map((a) => a.filename);
          const attachment = await attachFile(attachmentSessionId, new File([text], pastedTextFilename(taken), { type: "text/plain" }));
          return attachment.id;
        },
        (id) => isDraftAttachmentPersisted(attachmentSessionId, id),
      );
    }, [canAttach, pasteUserId, pasteProjectId, attachmentSessionId, chatId, attachFile]);
    // Drag and drop functionality
    const handleFileDrop = async (files: File[]) => {
      if (!canAttach || disabled || sendingRef.current || queueingRef.current) return;
      sendToMachine(files.filter(goesToMachine));
      const direct = files.filter((file) => !goesToMachine(file));
      if (direct.length > 0) await uploadQueue.add(attachmentSessionId, direct);
    };

    const { isDragging, isValidDrag, handlers, handlePaste } = useDragAndDrop({
      onDrop: handleFileDrop,
      // Use broad MIME type filtering for drag-drop UI feedback
      // Actual validation happens in attachmentStore using filename-based detection
      allowedMimeTypes: [
        "image/", // All image types
        "text/", // All text types
        "application/json",
        "application/xml",
        "application/x-yaml",
        "application/pdf",
        "application/msword",
        "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
        "application/octet-stream", // Allow unknown types, will be validated by filename
      ],
      // Any type, up to the machine upload cap: what chat cannot attach goes
      // to the chat's machine (handleFileDrop).
      acceptAnyType: true,
      maxFileSize: 2 * 1024 * 1024 * 1024, // 2 GiB
      maxFiles: 10,
      disabled: disabled || uploading,
    });

    // Add paste listener for file pasting
    useEffect(() => {
      const handlePasteEvent = (e: ClipboardEvent) => {
        // Only handle paste if the chat input or a child element is focused
        if (e.target === textareaRef.current && !e.defaultPrevented) {
          handlePaste(e);
        }
      };

      document.addEventListener("paste", handlePasteEvent);
      return () => document.removeEventListener("paste", handlePasteEvent);
    }, [handlePaste]);

    const handleQuestionSubmit = useCallback(async (answer: { answers: Array<{ question: string; selected: string[]; freetext?: string }> }) => {
      if (!chatId || !pendingQuestion) return;
      await answerQuestion(chatId, pendingQuestion.questionId, answer);
    }, [chatId, pendingQuestion]);

    const handleSend = async () => {
      if (disabled || sendingRef.current || queueingRef.current || uploading || uploadQueue.hasPending() || machineUploading) return;
      if (canConfigure && hasUnsetParams) {
        // The server refuses a run missing a required input; take the user
        // straight to where they can fill it in.
        setSettingsPage(null);
        setOptionsPage({ id: "settings", initial: "main" });
        toast.error("Complete the required workflow parameters before sending");
        return;
      }
      const hasContent = input.trim().length > 0;
      const hasAttachments = attachments.length > 0;

      
      // File references come from the chip row. A draft saved before chips
      // existed can still carry raw marker text, so fold any of those in too.
      const fromText = extractMarkers(input);
      const markers = [...contexts, ...fromText.contexts];
      const hasCodeContexts = markers.length > 0;

      const uploadedToMachine = machineUploadContext(machineUploads);
      const hasSomethingToSend = hasContent || hasAttachments || hasCodeContexts || uploadedToMachine !== "";
      const willSend =
        hasSomethingToSend && !effectiveStreaming && isMessagingAllowed;

      if (willSend) {
        sendingRef.current = true;
        setSending(true);
        // Markers never appear in the body now — the chips hold them, and the
        // referenced content is appended below as code blocks.
        const messageText = fromText.text.trim();
        const attachmentIds = attachments.map((a) => a.id);
        
        // Format code contexts as part of the message
        // Read file content and include it directly in the message text
        let messageWithContexts = messageText;
        
        if (markers.length > 0) {
          // Read file content for each marker and format it in the message
          try {
            const { getFileContent, getFilePreviewInfo } = await import('../../api/fileSystem');
            const { getCurrentWorktree } = await import('../../hooks/worktree-queries');
            const currentWorktree = getCurrentWorktree();
            
            const contextSections: string[] = [];
            
            for (const marker of markers) {
              try {
                const previewInfo = await getFilePreviewInfo(marker.filePath, currentWorktree?.id);
                if (previewInfo.viewerKind !== 'text') {
                  contextSections.push(
                    `[Cannot include line-based context from ${marker.fileName}:${marker.startLine}-${marker.endLine} — ${previewInfo.viewerKind} files are preview-only (${previewInfo.mimeType})]`
                  );
                  continue;
                }

                // Use the full file path to read the file
                const fileContent = await getFileContent(marker.filePath, currentWorktree?.id);
                const lines = fileContent.split('\n');
                
                // Extract the selected lines (1-indexed to 0-indexed)
                const selectedLines = lines.slice(marker.startLine - 1, marker.endLine);
                const selectedContent = selectedLines.join('\n');
                
                // Format as code block with file path and line numbers
                const language = marker.fileName.split('.').pop() || '';
                const contextSection = `${marker.fileName}:${marker.startLine}-${marker.endLine}\n\`\`\`${language}\n${selectedContent}\n\`\`\``;
                contextSections.push(contextSection);
              } catch (error) {
                console.warn(`Failed to read file content for ${marker.fileName}:`, error);
                // Add a note if file couldn't be read
                contextSections.push(`[Could not read ${marker.fileName}:${marker.startLine}-${marker.endLine}]`);
              }
            }
            
            // Append context sections to the message
            if (contextSections.length > 0) {
              const contextText = '\n\n' + contextSections.join('\n\n');
              messageWithContexts = messageText + contextText;
            }
          } catch (error) {
            console.warn('Failed to import fileSystem:', error);
            // Fallback: just use the original message
            messageWithContexts = messageText;
          }
        }
        
        // Files sent to the chat's machine: the agent is told where they are.
        if (uploadedToMachine) {
          messageWithContexts = messageWithContexts ? `${messageWithContexts}\n\n${uploadedToMachine}` : uploadedToMachine;
        }

        // Only use regular attachments (no file reference attachments)
        const allAttachmentIds = [...attachmentIds];

        // For first message in a new chat, we MUST send the effective workflow.
        // Relying on backend defaults here is brittle (and has caused fallbacks to Agent).
        const workflowToSend = selectedWorkflow ?? workflowName;

        // The composer holds a group's params flat ("<group>.<param>"); a send
        // and the server's selection nest them.
        // Sending before the debounce fires must carry resets too. New chats
        // have no server baseline and therefore no overrides to delete.
        const sendParams = {
          ...flatToNestedParams(workflowParams, groupNames),
          ...nestChangedParams(unsyncedParams(workflowParams, chatId ? syncedRef.current : {}), workflowParams, groupNames),
        };
        const paramsToSend = Object.keys(sendParams).length > 0 ? sendParams : undefined;

        // Filter selectedPresets to only include valid targets for current workflow
        // This prevents stale presets from a different workflow from being sent
        const validTargetNames = new Set(presetTargets.map(t => t.name));
        const presetsToSend = Object.entries(selectedPresets).reduce(
          (acc, [k, v]) => (v && validTargetNames.has(k) ? { ...acc, [k]: v } : acc),
          {} as Record<string, string>
        );

        // Clear before awaiting, not after. The send can take a while (a cold
        // daemon defers it and retries for a full budget) and it can reject; in
        // both cases the user has already committed the message, so leaving the
        // text in the box reads as "not sent" and invites a double-send. The
        // message is never lost: a send that fails stays in the transcript as
        // "Not sent" with Retry (chatStore.markSendFailed), a new chat that
        // fails to start hands its text back (NewChatView), and either raises
        // its own toast.
        // Mobile keeps the draft until the send succeeds, so its cleanup is
        // bound now to the draft being submitted: by the time the send settles
        // the user may be looking at another chat or project's draft.
        const clearSubmittedDraft = mobile ? captureSubmittedDraft(input) : undefined;
        if (!mobile) {
          handleClearInput(); // Desktop failures are retained in the transcript.
          clearAttachments(attachmentSessionId);
          useMachineUploadStore.getState().clearDone(attachmentSessionId);
          clearContexts();
        }

        try {
          await onSend(
            messageWithContexts,
            allAttachmentIds.length > 0 ? allAttachmentIds : undefined,
            workflowToSend,
            paramsToSend,
            undefined, // targetThread
            Object.keys(presetsToSend).length > 0 ? presetsToSend : undefined
          );
          if (clearSubmittedDraft) {
            // attachmentSessionId is the submitted draft's bucket, captured
            // with this send. The code-context chips are this composer's own
            // state, so they go only while it still shows the submitted draft.
            clearAttachments(attachmentSessionId);
            useMachineUploadStore.getState().clearDone(attachmentSessionId);
            if (clearSubmittedDraft()) clearContexts();
          }
        } catch (error) {
          // ChatContainer already reported this to the user before rethrowing.
          // Swallow it here so an Enter keypress — which cannot await this
          // handler — doesn't surface as an unhandled rejection.
          logger.error("[ChatInput] Send failed", { error, chatId });
          return;
        } finally {
          sendingRef.current = false;
          setSending(false);
        }

        // Don't restore params from chatParamsStore after sending - keep current state
        // The params were already sent and saved. Restoring from store would overwrite
        // any changes the user made right before sending (like switching models).
        // The current workflowParams state is the source of truth.

        // The send carried these params and the server recorded them as the
        // chat's selection: they are now the baseline.
        if (paramsToSend && chatId) {
          commitSynced({ ...syncedRef.current, ...workflowParams });
          // The send is a write to the chat's selection; without its new version
          // the next edit would be refused as stale.
          void refetchChatSelection(chatId);
        }
      } else if (hasSomethingToSend && effectiveStreaming) {
        // ChatTextArea decided "not streaming, send" at keydown time, but
        // effectiveStreaming flipped true before this handler ran (it is
        // derived from hasPendingQuestion / isStreaming,
        // any of which can change between keydown and here). Falling off
        // the end here would silently drop the keystroke -- queue it into
        // the running agent's mailbox instead, same as onQueue does.
        await handleQueue();
      }
    };

    // Queue a message into the running agent's mailbox instead of sending it as
    // a new turn. Delivered at the agent's next loop-step boundary -- the same
    // mechanism spawn_send uses for agent-to-agent messages, so the receipt says
    // "queued", not "delivered". Attachments ride along as attachment IDs,
    // exactly like an ordinary send -- the drain fold gives the delivered
    // message the same content blocks a direct SendMessage would.
    const mainThreadId = chatForStatus?.workflowId;
    const targetThreadId =
      selectedThreadId && selectedThreadId !== chatId
        ? selectedThreadId
        : mainThreadId;

    // The mailbox we are queueing INTO. ChatPresenter renders the strip that
    // displays it (above the background-work pill, which the composer cannot
    // reach from here); this subscription exists so a fresh queue can be
    // published the instant the RPC succeeds rather than a poll later. Both
    // readers key on the same chat+thread, so they share one cache entry.
    const { refresh: refreshQueuedMessages } = useQueuedAgentMessages(
      chatId,
      targetThreadId,
      effectiveStreaming,
    );

    const handleQueue = useCallback(async () => {
      // The mailbox requires a body; attachment-only submissions get an
      // explicit description rather than a fabricated blank message.
      const typed = input.trim() || (attachments.length ? `Attached: ${attachments.map((a) => a.filename).join(", ")}` : "");
      const uploadedToMachine = machineUploadContext(machineUploads);
      const message = uploadedToMachine ? (typed ? `${typed}\n\n${uploadedToMachine}` : uploadedToMachine) : typed;
      if (!message || sendingRef.current || queueingRef.current || disabled || uploading || uploadQueue.hasPending() || machineUploading) return;
      if (!chatId || !targetThreadId) {
        toast.error("Can't queue a message: this chat has no running agent yet.");
        return;
      }

      const attachmentIds = attachments.map((a) => a.id);
      const clientMessageId = newClientMessageId();
      const row: QueuedRow = {
        id: clientMessageId,
        body: message,
        created_at: new Date().toISOString(),
        sender_kind: AgentMessageKind.HUMAN_MESSAGE,
        attachments: attachmentIds,
      };

      queueingRef.current = true;
      setQueueing(true);
      let queued = false;
      try {
        beginQueuedSend({ chatId, thread: targetThreadId, row });
        initEventBus().emit("agentMailbox:queued", {
          chatId,
          thread: targetThreadId,
          message: row,
        });
        handleClearInput();
        const response = await chatActions.sendAgentMessage(
          chatId,
          targetThreadId,
          message,
          attachmentIds,
          clientMessageId,
        );
        if (response.success === false) {
          toast.error(response.message);
          return;
        }
        queued = true;
        clearAttachments(attachmentSessionId);
        useMachineUploadStore.getState().clearDone(attachmentSessionId);
      } catch (error) {
        logger.error("[ChatInput] Failed to queue agent message", {
          error,
          chatId,
          targetThreadId,
        });
        toast.error(error);
      } finally {
        endQueuedSend(clientMessageId);
        queueingRef.current = false;
        setQueueing(false);
        if (!queued) {
          initEventBus().emit("agentMailbox:drained", {
            chatId,
            thread: targetThreadId,
            messageIds: [clientMessageId],
          });
          const typedSince = latestInputRef.current.trim();
          // The machine uploads' lines stay in their chips, not the text.
          replaceInput(typedSince ? `${typed}\n\n${typedSince}` : typed);
        }
      }
      await refreshQueuedMessages();
    }, [
      input,
      chatId,
      targetThreadId,
      attachments,
      attachmentSessionId,
      handleClearInput,
      replaceInput,
      clearAttachments,
      refreshQueuedMessages,
      disabled,
      uploading,
      uploadQueue,
      machineUploads,
      machineUploading,
    ]);

    const handleAttachClick = () => {
      fileInputRef.current?.click();
    };

    // --- The priority+ row (design doc §5.5) ---
    //
    // At a wide container the controls below the text fill one row in
    // priority order, and whatever does not fit folds into ⊕ (whose sheet has
    // a row for every one of them, so folding never removes a control). The
    // workflow shows only before the first send: after it, it is fixed and
    // the sheet says so. The model pill shows only with a fine pointer: on a
    // touch layout, at any width, the model lives in ⊕ alone (D1).
    const modelInlineAllowed = !coarsePointer && canConfigure && hasConfigurableParams;
    //
    // At rest the row holds the workflow, the model and the mode (the
    // workflow's toolbar params): with ⊕ and Send, four controls. Presets,
    // the other params and every setting live in ⊕, so the composer reads as
    // a text box, not a toolbar.
    const toolKeys = [
      ...(isPendingChat ? ["workflow"] : []),
      ...(modelInlineAllowed ? ["model"] : []),
      ...(canConfigure ? toolbarParams.map(([name]) => `param:${name}`) : []),
      // A chat in one project: "+ Project" (more than one: the chip row).
      ...(chatProjects.supported && !showProjectChips ? ["projects"] : []),
      // Situational, not a control: renders only when someone other than
      // you pays, or the account is near a limit.
      "account",
    ];
    const fold = usePriorityFold(toolsRef, toolKeys.join("|"));
    const isFolded = (key: string) => {
      const index = toolKeys.indexOf(key);
      return !fold.shown || index < 0 || index >= fold.visible;
    };
    const isFoldedRef = useRef(isFolded);
    isFoldedRef.current = isFolded;

    // --- Keyboard shortcuts that act on the composer's parameters ---
    //
    // These live here rather than in ModernApp because the state they touch
    // (settingsPage, workflowParams) is local to this component. ModernApp's
    // handlers dispatch the events; this is the only place that can serve them.
    const thinkingCapability = useThinkingCapability(
      "thinking_level",
      workflowParams
    );

    useEffect(() => {
      // Open a settings page: as the anchored popover beside its control when
      // that control is inline, else as the ⊕ sheet's page. Toggles, so
      // pressing the same shortcut again closes it.
      const openPage = (page: "model" | "params") => () => {
        if (disabled || !isMessagingAllowed) return;
        if (!isFoldedRef.current(page === "model" ? "model" : "settings")) {
          setSettingsPage((current) => (current === page ? null : page));
          return;
        }
        const sheetPage: ComposerOptionsPage = page === "model" ? { id: "model" } : { id: "settings", initial: "params" };
        setOptionsPage((current) => (current?.id === sheetPage.id ? null : sheetPage));
      };

      const handleOpenModel = openPage("model");
      const handleOpenParams = openPage("params");

      const handleOpenWorkflow = () => {
        if (disabled || !isMessagingAllowed) return;
        // The workflow picker is its own dropdown, not a settings page.
        if (!isFoldedRef.current("workflow")) {
          setWorkflowSelectorOpen((open) => !open);
          return;
        }
        setOptionsPage((current) => (current?.id === "workflow" ? null : { id: "workflow" }));
      };

      // Cycle reasoning effort through the levels this model actually supports,
      // rather than a fixed list — models expose different subsets.
      const handleCycleThinking = () => {
        if (disabled || !isMessagingAllowed) return;
        const levels = thinkingCapability.levels;
        if (!thinkingCapability.supportsThinking || levels.length === 0) {
          toast.info("This model does not support adjustable thinking");
          return;
        }

        const current = currentThinkingLevel(workflowParams);
        const index = current ? levels.indexOf(current) : -1;
        const next = levels[(index + 1) % levels.length];

        handleWorkflowParamsChange(withThinkingLevel(workflowParams, next));
        toast.info(`Thinking level: ${next}`);
      };

      window.addEventListener("open-model-selector", handleOpenModel);
      window.addEventListener("open-workflow-params", handleOpenParams);
      window.addEventListener("open-workflow-selector", handleOpenWorkflow);
      window.addEventListener("cycle-thinking-level", handleCycleThinking);
      return () => {
        window.removeEventListener("open-model-selector", handleOpenModel);
        window.removeEventListener("open-workflow-params", handleOpenParams);
        window.removeEventListener("open-workflow-selector", handleOpenWorkflow);
        window.removeEventListener("cycle-thinking-level", handleCycleThinking);
      };
    }, [
      disabled,
      isMessagingAllowed,
      workflowParams,
      thinkingCapability,
      handleWorkflowParamsChange,
    ]);

    // --- Slash-menu commands that act on this conversation ---
    //
    // These have no keyboard shortcut by design: they operate on the message or
    // chat in front of you, so they only make sense from the composer. The
    // slash menu addresses them by command id via a `run-command` event.
    useEffect(() => {
      const handlers: Record<string, () => void | Promise<void>> = {
        attach: () => {
          if (disabled || !isMessagingAllowed) return;
          handleAttachClick();
        },

        // Empty threadId targets the main thread, which is what "compact
        // this conversation" means from the composer.
        compact: () => compactChatWithFeedback(chatId ?? null, selectedThreadId ?? ""),

        branch: async () => {
          if (!chatId) {
            toast.info("Start a conversation before branching it");
            return;
          }
          const messages = getMessagesFromCache(chatId);
          const lastMessage = messages[messages.length - 1];
          if (!lastMessage) {
            toast.info("Nothing to branch from yet");
            return;
          }
          try {
            await useChatStore.getState().branchChat(chatId, lastMessage.id);
          } catch (error) {
            logger.error("[ChatInput] Branch failed", error);
            toast.error("Could not branch this chat");
          }
        },

        "copy-transcript": async () => {
          if (!chatId) return;
          const transcript = formatTranscript(getMessagesFromCache(chatId));
          if (!transcript) {
            toast.info("Nothing to copy yet");
            return;
          }
          try {
            await navigator.clipboard.writeText(transcript);
            toast.success("Transcript copied");
          } catch (error) {
            logger.error("[ChatInput] Clipboard write failed", error);
            toast.error("Could not copy the transcript");
          }
        },

        prompt: () => {
          // Opens the prompt picker; insertion happens there so the composer
          // does not need to know about prompt storage.
          setShowPromptPicker(true);
        },
      };

      const handleRunCommand = (event: Event) => {
        const id = (event as CustomEvent<{ id?: string }>).detail?.id;
        if (!id) return;
        void handlers[id]?.();
      };

      window.addEventListener("run-command", handleRunCommand);
      return () => window.removeEventListener("run-command", handleRunCommand);
    }, [chatId, disabled, isMessagingAllowed, selectedThreadId]);


    const handleFileSelect = async (
      event: React.ChangeEvent<HTMLInputElement>
    ) => {
      const files = event.target.files;
      if (!files) return;

      await handleFileDrop(Array.from(files));
      event.target.value = "";
    };

    // A submission in flight owns the draft's attachments: removing or
    // replacing one now would delete what the message references.
    const handleRemoveAttachment = (attachmentId: string) => {
      if (sendingRef.current || queueingRef.current) return;
      removeAttachment(attachmentSessionId, attachmentId);
    };

    const handleSaveTextAttachment = async (attachmentId: string, filename: string, text: string) => {
      if (sendingRef.current || queueingRef.current) throw new Error("A message is being sent");
      const type = attachments.find((attachment) => attachment.id === attachmentId)?.mime_type || "text/plain";
      await replaceAttachment(attachmentSessionId, attachmentId, new File([text], filename, { type }), uploadOrgId());
    };

    const handleInsertTextAttachment = (attachmentId: string, text: string) => {
      if (sendingRef.current || queueingRef.current) return;
      const el = textareaRef.current;
      const current = latestInputRef.current;
      const start = el?.selectionStart ?? current.length;
      const end = el?.selectionEnd ?? start;
      replaceInput(current.slice(0, start) + text + current.slice(end));
      removeAttachment(attachmentSessionId, attachmentId);
    };

    const handleStop = useCallback(() => {
      logger.info("🔴 Stop button handleStop called", {
        onStop: !!onStop,
        isStreaming,
      });
      if (onStop) {
        onStop();
      } else {
        console.warn("⚠️ No onStop handler provided");
      }
    }, [onStop, isStreaming]);


    // Note: Global ESC key handling is done in ModernApp.tsx with proper priority checks
    // (checks for open modals, workflow builder, etc. before pausing chat)

    // Escape on an open settings panel is the panel's own (forge-ui Popover
    // claims it in the capture phase, before the global pause/stop handler).

    // Compute effective popover props once (used by whichever trigger renders it)
    const popoverInputs = isViewingThreadParams && threadParamsOverride
      ? threadParamsOverride.inputs
      : workflowInputs;
    const popoverValues = isViewingThreadParams && threadParamsOverride
      ? currentThreadParams
      : workflowParams;
    const popoverOnChange = isViewingThreadParams && threadParamsOverride
      ? handleThreadParamsChange
      : handleWorkflowParamsChange;

    const hasSettings = !!popoverInputs && canConfigure;

    // The settings page tree, either anchored to a toolbar control (it renders
    // that control as its trigger, so it renders whether or not it is open) or
    // embedded as a page of the ⊕ sheet.
    type SettingsShell =
      | { embedded: { onExit: () => void } }
      | { anchored: { open: boolean; onOpen: () => void; trigger: (props: PopoverTriggerProps) => ReactElement } };
    const renderSettingsPopover = (initialPage: SettingsPageId, shell: SettingsShell) => {
      const embedded = "embedded" in shell ? shell.embedded : undefined;
      const anchored = "anchored" in shell ? shell.anchored : undefined;
      if (embedded && !hasSettings) return null;
      return (
        <ChatSettingsPopover
          isOpen={embedded ? true : !!anchored?.open && hasSettings}
          onClose={() => (embedded ? setOptionsPage(null) : setSettingsPage(null))}
          onOpen={anchored?.onOpen}
          trigger={anchored?.trigger}
          initialPage={initialPage}
          embedded={!!embedded}
          onExit={embedded?.onExit}
          disabled={disabled || !isMessagingAllowed}
          inputs={popoverInputs}
          values={popoverValues}
          onChange={popoverOnChange}
          presets={presets}
          selectedPreset={selectedPresets?.[""] ?? null}
          onPresetChange={(preset) => handlePresetChange("", preset)}
          workflowTag={workflowTagInfo?.workflowTag}
          groupTags={workflowTagInfo?.groupTags}
          chatId={isViewingThreadParams ? undefined : chatId}
        />
      );
    };

    // The model the composer's params select, named the way the user's model
    // list names it. Shown on the inline pill (fine pointer) and on the ⊕
    // sheet's Model row.
    const composerModel = (() => {
      const modelValue = popoverValues?.model as Record<string, unknown> | undefined
        ?? Object.entries(popoverValues ?? {}).find(([k]) => k.endsWith('.model'))?.[1] as Record<string, unknown> | undefined;
      const currentModelTag = (modelValue?.tags as string[])?.[0];
      const currentModelId = modelValue?.id as string | undefined;
      const tierModelId = currentModelTag ? tiers?.[currentModelTag]?.modelId : undefined;
      const resolvedModel = currentModelTag
        ? availableModels.find(m => tierModelId ? m.id === tierModelId : m.tags?.includes(currentModelTag))
        : currentModelId
          ? findPinnedModel(currentModelId, availableModels)
          : null;
      const provider = resolvedModel?.driverId || (modelValue?.driver_id as string) || undefined;
      return { name: resolvedModel?.name, pinnedId: currentModelId, provider };
    })();
    const providerDotColor = (driverId?: string): string => {
      switch (driverId) {
        case 'anthropic': case 'claude': return 'bg-orange-400';
        case 'openai': case 'codex': return 'bg-green-500';
        case 'gemini': case 'vertexai': return 'bg-blue-400';
        default: return 'bg-gray-400';
      }
    };

    const handleWorkflowChange = (wf: string | null) => {
      // Mark the workflow user explicitly changed to - skip loading defaults for it
      // We need to compute the effective workflow name (wf or userDefaultWorkflow)
      const effectiveWf = wf || userDefaultWorkflow;
      skipDefaultPresetsForWorkflowRef.current = effectiveWf;
      setSelectedWorkflow(wf);
      // Close settings popover when workflow changes
      setSettingsPage(null);
      // Clear workflow params when switching workflows
      // This prevents stale params from a different workflow
      // being sent to the new workflow (which would cause validation errors)
      setWorkflowParams({});
      setSelectedPresets({});
      // Also clear persisted params for this chat
      if (chatId) {
        useChatParamsStore.getState().setChatParams(chatId, {});
        // Clear selected_presets in the RQ cache so the
        // useEffect doesn't reload them.
        patchChatCaches(
          useProjectStore.getState().currentProject?.id,
          chatId,
          { selectedPresets: {} }
        );
      } else {
        // New chat: also clear temp params/presets so the
        // workflow-change effect doesn't reapply stale values
        // from a previous workflow.
        // Note: we keep tempNewChatWorkflow in sync with the
        // user's manual selection so the subscription in
        // useChatInputState doesn't snap us back.
        useChatParamsStore.getState().setTempNewChatParams({});
        useChatParamsStore.getState().setTempNewChatPresets({});
        useChatParamsStore.getState().setTempNewChatWorkflow(wf);
      }
    };

    // Attach tiles in the ⊕ sheet. The input is clicked inside the tap's
    // handler (a file picker opens only from a user gesture), after the sheet
    // is closed so the picker's result lands on a visible composer.
    const handleAttachPick = (kind: AttachKind) => {
      setOptionsPage(null);
      const input = kind === "photos" ? photoInputRef.current : kind === "camera" ? cameraInputRef.current : fileInputRef.current;
      input?.click();
    };

    const openOptions = (page: ComposerOptionsPage = { id: "root" }) => {
      setSettingsPage(null);
      setWorkflowSelectorOpen(false);
      setOptionsPage(page);
    };

    // A preset differs from the default when one is picked and it is not the
    // workflow's default for that target: that is when the chip row says so.
    // The defaults are read only once some preset is picked (cached per
    // workflow, so a chat open with none pays nothing).
    const anyPresetPicked = canConfigure && presetTargets.some((t) => !!selectedPresets[t.name]);
    const { defaults: defaultPresets, loading: defaultsLoading } = useDefaultPresets(
      currentProjectFromStore?.id,
      anyPresetPicked ? workflowName : undefined,
    );
    const armedPresets = canConfigure
      ? presetTargets.filter((t) => {
          const value = selectedPresets[t.name];
          return !!value && !defaultsLoading && value !== defaultPresets[t.name];
        })
      : [];

    const hasText = input.trim().length > 0;
    const hasContent = hasText || attachments.length > 0 || contexts.length > 0 || machineUploadsDone;
    // Send waits for every file still on its way to the chat's machine.
    const sendDisabled = disabled || sending || queueing || uploading || uploadQueue.uploads.length > 0 || machineUploading || !isMessagingAllowed;
    const { isMac } = detectPlatform();
    const sendKeyHint = coarsePointer ? (isMac ? "⌘↵" : "Ctrl+Enter") : "Enter";

    const hasChips =
      contexts.length > 0 ||
      uploadQueue.uploads.length > 0 ||
      machineUploads.length > 0 ||
      attachments.length > 0 ||
      !!threadBorderColor ||
      armedPresets.length > 0;

    // Each priority+ item carries `data-fold-item`, and once it does not fit,
    // `data-folded` (chat-composer.css takes it out of the row).
    const toolProps = (key: string) => {
      const folded = isFolded(key);
      return {
        "data-fold-item": key,
        "data-folded": folded ? "true" : undefined,
        "aria-hidden": folded || undefined,
        inert: folded || undefined,
      } as const;
    };

    return (
      <div
        className={`layout-stable ${
          effectiveStreaming ? "chat-streaming" : ""
        }`}
        style={{ minHeight: 0, position: "relative", zIndex: 20 }}
      >
        {/* The conversation column: the composer is as wide as the
            transcript it writes into, with the same gutter. */}
        <div className="px-[var(--chat-gutter)]">
          <div className="mx-auto max-w-[var(--chat-column)]">
            {/* px, not rem, for the card's inset and the band around it: the
                one-line card is 44px controls + 1px border + 3px padding = 52
                (design §5.3), and the band adds 7px + its hairline, at every
                Appearance step. */}
            <div ref={containerRef} className="composer-root mb-[4px] mt-[3px]">
              <div
                className={cn(
                  // The page surface, one firm edge that turns blue while
                  // you write, and room inside.
                  "relative rounded-2xl border bg-background p-2 chat-input-container cursor-text transition-[border-color,box-shadow] duration-200",
                  hasPendingQuestion
                    ? "border-warning/70"
                    : "border-border focus-within:border-ring focus-within:ring-1 focus-within:ring-ring",
                  isDragging && "bg-[var(--chat-drag-bg,var(--transparent-button-hover))]",
                )}
                data-onboarding="chat-input"
                onClick={handleInputContainerClick}
                {...handlers}
              >
                {/* Drag overlay indicator */}
                <DragDropOverlay
                  isDragging={isDragging}
                  isValid={isValidDrag}
                />
                <div className="flex flex-col gap-1 relative z-[1001]">
                  {/* Question prompt - replaces normal input when ask_user question is pending */}
                  {showAskOnly && askUserQuestion && (
                    <>
                      {pendingIsTask ? (
                        <TaskPrompt
                          tasks={askUserQuestion.map((item) => item.question)}
                          onSubmit={handleQuestionSubmit}
                        />
                      ) : (
                        <QuestionPrompt
                          questions={askUserQuestion}
                          onSubmit={handleQuestionSubmit}
                        />
                      )}
                      <div className="flex justify-end px-2 pb-1">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!pendingQuestion) return;
                            setComposeDuringQuestionId(pendingQuestion.questionId);
                            requestAnimationFrame(() => textareaRef.current?.focus());
                          }}
                          className="inline-flex min-h-8 items-center rounded-md px-2 text-xs font-medium text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        >
                          Send a message instead
                        </button>
                      </div>
                    </>
                  )}

                  {/* Writing a message while a question waits: say so, and
                      offer the way back to the answer form. */}
                  {composingDespiteQuestion && askUserQuestion && (
                    <div className="flex items-center justify-between gap-2 px-2 pt-2 text-xs text-warning-ink">
                      <span>
                        {pendingIsTask
                          ? "The agent is waiting for you to mark a to-do done."
                          : "The agent is waiting on your answer to a question."}
                      </span>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          setComposeDuringQuestionId(null);
                        }}
                        className="inline-flex min-h-8 shrink-0 items-center rounded-md px-2 font-medium hover:bg-warning/10 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      >
                        {pendingIsTask ? "Mark it" : "Answer it"}
                      </button>
                    </div>
                  )}

                  {/* Normal input UI - hidden when question prompt is shown */}
                  {!showAskOnly && (
                  <div className="composer-grid">
                    {/* Armed state, only when there is some: what this send
                        carries beyond its text. No chips, no row. */}
                    {(hasChips || showProjectChips) && (
                    <div className="composer-chips mb-1 flex min-w-0 flex-col gap-1 px-1 pt-1">
                    {hasChips && (
                      <div className="flex gap-1.5 overflow-x-auto" data-testid="composer-chips">
                        {contexts.map((context) => (
                          <CodeContextChip
                            key={context.id}
                            context={context}
                            onRemove={() => removeContext(context.id)}
                          />
                        ))}
                        {uploadQueue.uploads.map((upload) => (
                          <UploadChip
                            key={upload.id}
                            name={upload.file.name}
                            failed={upload.status === "failed"}
                            onRetry={() => void uploadQueue.retry(upload.id)}
                            onCancel={() => uploadQueue.cancel(upload.id)}
                          />
                        ))}
                        {machineUploads.map((upload) => (
                          <MachineUploadChip
                            key={upload.id}
                            upload={upload}
                            onRetry={() => useMachineUploadStore.getState().retry(upload.id)}
                            onRemove={sending || queueing ? undefined : () => useMachineUploadStore.getState().remove(upload.id)}
                          />
                        ))}
                        <AttachmentPreview
                          attachments={attachments}
                          onRemove={handleRemoveAttachment}
                          onSave={sending || queueing ? undefined : handleSaveTextAttachment}
                          onInsert={sending || queueing ? undefined : handleInsertTextAttachment}
                        />
                        {threadBorderColor && (
                          <ComposerChip
                            icon={<GitBranch className="h-3.5 w-3.5" style={{ color: threadBorderColor }} aria-hidden />}
                            label={threadDisplayName}
                            onRemove={onSelectThread ? () => onSelectThread(null) : undefined}
                            removeLabel="Send to the main thread instead"
                          />
                        )}
                        {armedPresets.map((target) => (
                          <ComposerChip
                            key={`preset-${target.name || "workflow"}`}
                            icon={<Layers className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />}
                            label={`${target.name || "Preset"}: ${selectedPresets[target.name]}`}
                            onOpen={() => openOptions({ id: "preset", target: target.name })}
                            openLabel={`Change ${target.name || "the"} preset`}
                            onRemove={() => handlePresetChange(target.name, null)}
                            removeLabel={`Clear ${target.name || "the"} preset`}
                          />
                        ))}
                      </div>
                    )}
                    {/* The chat's projects, once it has more than its own (or
                        one is being set up): the chips, each removable, and
                        Add project. With one project the tools row's "+
                        Project" is all there is. */}
                    {showProjectChips && (
                      <ChatProjectChips control={chatProjects} orgId={chatForProjects?.orgId} disabled={disabled} />
                    )}
                    </div>
                    )}

                    <div className="composer-plus" data-onboarding="chat-controls">
                      <Tooltip content="Chat options" side="top" delay={300} triggerClassName="inline-flex">
                        <button
                          type="button"
                          aria-label="Chat options"
                          aria-haspopup="dialog"
                          onClick={() => openOptions()}
                          className={cn(COMPOSER_ROUND_BUTTON, "text-muted-foreground hover:bg-foreground/5 hover:text-foreground")}
                        >
                          <Plus className="h-5 w-5" aria-hidden />
                          {canConfigure && hasUnsetParams && (
                            <span data-testid="options-required-dot" className="absolute right-1 top-1 h-2 w-2 rounded-full bg-destructive" aria-hidden />
                          )}
                        </button>
                      </Tooltip>
                    </div>

                    <div className="composer-text">
                      <ChatTextArea
                        ref={textareaRef}
                        value={input}
                        onChange={setInput}
                        onSend={handleSend}
                        onStop={handleStop}
                        onQueue={handleQueue}
                        disabled={disabled || (mobile && sending) || !isMessagingAllowed}
                        isStreaming={effectiveStreaming}
                        chatId={chatId}
                        placeholder={placeholder}
                        slashCommands={slashCommandList}
                      />
                    </div>

                    {/* Priority+ row: wide containers only (chat-composer.css). */}
                    <div ref={toolsRef} className="composer-tools" data-testid="composer-tools">
                      {isPendingChat && (
                        <div {...toolProps("workflow")}>
                          <WorkflowSelector
                            isOpen={workflowSelectorOpen}
                            onOpenChange={setWorkflowSelectorOpen}
                            value={selectedWorkflow}
                            onChange={handleWorkflowChange}
                            isStreaming={effectiveStreaming}
                            disabled={disabled}
                          />
                        </div>
                      )}

                      {/* Model pill - opens settings popover directly to model page */}
                      {modelInlineAllowed && (
                        <div {...toolProps("model")}>
                          {renderSettingsPopover('model', {
                            anchored: {
                              open: settingsPage === 'model',
                              onOpen: () => setSettingsPage('model'),
                              trigger: (triggerProps) => (
                                <Tooltip content="Model settings" side="top" delay={300} triggerClassName="inline-flex">
                                  <button
                                    {...triggerProps}
                                    type="button"
                                    // The toolbar params' pill (InlineParamInput): same shape, fill and open state.
                                    className={cn(
                                      "flex items-center gap-1.5 rounded-full px-2.5 text-xs font-medium transition-colors",
                                      COMPOSER_CONTROL,
                                      settingsPage === 'model'
                                        ? "bg-primary/20 text-primary-ink"
                                        : "bg-[var(--chat-button-bg)] text-[var(--chat-button-text)] hover:bg-[var(--chat-button-hover)]"
                                    )}
                                    disabled={disabled || !isMessagingAllowed}
                                    aria-label="Model settings"
                                  >
                                    <span className={cn("w-1.5 h-1.5 rounded-full", providerDotColor(composerModel.provider))} />
                                    <ComposerModelName name={composerModel.name} pinnedId={composerModel.pinnedId} />
                                    <ChevronDown className="size-3.5 opacity-60" />
                                  </button>
                                </Tooltip>
                              ),
                            },
                          })}
                        </div>
                      )}

                      {/* Toolbar Params - explicitly marked with ui: "toolbar" */}
                      {canConfigure && toolbarParams.map(([paramName, schema]) => (
                        <div key={paramName} {...toolProps(`param:${paramName}`)}>
                          <InlineParamInput
                            name={paramName}
                            schema={schema}
                            value={workflowParams[paramName] ?? getInputDefault(schema)}
                            onChange={(value) => {
                              // `undefined` resets the param: drop the key so its default applies.
                              const { [paramName]: _previous, ...rest } = workflowParams;
                              handleWorkflowParamsChange(value === undefined ? rest : { ...rest, [paramName]: value });
                            }}
                            disabled={disabled || !isMessagingAllowed}
                            isStreaming={false}
                          />
                        </div>
                      ))}

                      {/* One project: a small "+ Project" to add another. */}
                      {chatProjects.supported && !showProjectChips && (
                        <div {...toolProps("projects")}>
                          <ChatProjectChips
                            control={chatProjects}
                            orgId={chatForProjects?.orgId}
                            showPrimary={false}
                            addLabel="Project"
                            addSize="toolbar"
                            disabled={disabled}
                          />
                        </div>
                      )}

                      <div {...toolProps("account")} className="flex items-center gap-1.5">
                        <FundingBadge chatId={chatId} />
                        <AccountUsageChip chatId={chatId} />
                      </div>
                    </div>

                    <div className="composer-action">
                      <ComposerActionSlot
                        onSend={handleSend}
                        onStop={handleStop}
                        onQueue={handleQueue}
                        isStreaming={effectiveStreaming}
                        hasContent={hasContent}
                        hasText={hasText || attachments.length > 0 || machineUploadsDone}
                        disabled={sendDisabled}
                        sendKeyHint={sendKeyHint}
                      />
                    </div>
                  </div>
                  )}

                  {/* Hidden file inputs: Files, Photos, and Camera (capture
                      opens the camera directly on a phone). */}
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    // In a chat any file is taken: what chat can't attach
                    // goes to the chat's machine. A new chat has no machine
                    // yet, so its picker offers only what chat attaches.
                    accept={chatId ? undefined : getAcceptedMimeTypes()}
                    onChange={handleFileSelect}
                    className="hidden"
                    data-testid="attach-files-input"
                  />
                  <input
                    ref={photoInputRef}
                    type="file"
                    multiple
                    accept="image/*"
                    onChange={handleFileSelect}
                    className="hidden"
                    data-testid="attach-photos-input"
                  />
                  <input
                    ref={cameraInputRef}
                    type="file"
                    accept="image/*"
                    capture="environment"
                    onChange={handleFileSelect}
                    className="hidden"
                    data-testid="attach-camera-input"
                  />

                  {/* Opened by the "/prompt" slash command and the ⊕ sheet's
                      Prompts row. Inserts the prompt body into the composer so
                      it can be edited before sending. */}
                  <PromptPicker
                    isOpen={showPromptPicker}
                    projectId={currentProjectFromStore?.id}
                    onClose={() => setShowPromptPicker(false)}
                    onSelect={(content) => {
                      setInput(input ? `${input}\n\n${content}` : content);
                      window.dispatchEvent(new CustomEvent("focus-chat-input"));
                    }}
                  />
                </div>
              </div>
            </div>
          </div>
        </div>

        {optionsPage && (
          <ComposerOptions
            page={optionsPage}
            onNavigate={setOptionsPage}
            onClose={() => setOptionsPage(null)}
            chatId={chatId}
            attach={canAttach ? { camera: coarsePointer, disabled: disabled || uploading, onPick: handleAttachPick } : null}
            configure={
              canConfigure
                ? {
                    status: workflowDefinition.isLoading
                      ? "loading"
                      : workflowDefinition.error
                        ? "error"
                        : !popoverInputs || Object.keys(popoverInputs).length === 0
                          ? "empty"
                          : "ready",
                    onRetry: () => void workflowDefinition.refetch(),
                    hasUnsetParams,
                    model: findModelParamKey(popoverInputs) ? (
                      <ComposerModelName name={composerModel.name} pinnedId={composerModel.pinnedId} />
                    ) : null,
                    renderSettings: (page, onExit) => renderSettingsPopover(page, { embedded: { onExit } }),
                  }
                : null
            }
            presets={
              canConfigure
                ? presetTargets.map((target) => ({
                    target: target.name,
                    label: target.name,
                    value: selectedPresets[target.name] ?? null,
                    presets: presetsByTag.get(target.tag) || [],
                    loading: presetsLoading,
                  }))
                : []
            }
            onPresetChange={handlePresetChange}
            workflow={{
              value: selectedWorkflow,
              locked: !isPendingChat,
              disabled,
              onChange: handleWorkflowChange,
            }}
            onPrompts={() => {
              setOptionsPage(null);
              setShowPromptPicker(true);
            }}
            commands={slashCommandList}
            onCommand={(command) => {
              // As if typed: the sheet steps aside and the command runs. A
              // command that opens something (the model page, the file
              // picker) opens it from here, inside this same tap.
              setOptionsPage(null);
              command.action();
            }}
            projects={
              chatProjects.supported
                ? {
                    summary:
                      chatProjects.projects.length > 1
                        ? `${chatProjects.projects.length} projects`
                        : chatProjects.projects[0]?.name ?? "",
                    renderPage: (onBack) => (
                      <div className="space-y-3">
                        <ChatProjectChips control={chatProjects} showAdd={false} disabled={disabled} />
                        <div className="overflow-hidden rounded-xl border border-border/60">
                          <ChatProjectAddPanel control={chatProjects} orgId={chatForProjects?.orgId} onClose={onBack} />
                        </div>
                      </div>
                    ),
                  }
                : null
            }
          />
        )}
      </div>
    );
  }
);

export const ChatInput = memo(ChatInputComponent);
