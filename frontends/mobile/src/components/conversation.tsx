import type { JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { FAILED_SEND_PREFIX } from "@reliantlabs/sdk/client";
import { isPersonMessage } from "@reliantlabs/app-core/transcript-message";
import { createFoldKeys, liveFoldIndex } from "@reliantlabs/app-core/transcript-timeline";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { FlatList, StyleSheet, Text, TextInput, View, useWindowDimensions } from "react-native";
import { ApprovalService } from "../gen/reliant/v1/approval_pb";
import { WaitService, WaitState, type Wait } from "../gen/reliant/v1/wait_pb";
import {
  ChatAccessLevel,
  ChatActivity,
  DisplayStyle,
  MessageRole,
  type Chat,
} from "../gen/reliant/v1/chat_pb";
import { activityLabel, chatRecency } from "../lib/agent-history";
import { chats, openConversation, workflows } from "../lib/chats";
import {
  eligibleWorkflowScalars,
  rootScalarInputs,
  validWorkflowScalar,
  type WorkflowScalarValue,
} from "../lib/workflow-settings";
import type { ReviewFocus } from "../lib/inbox-item";
import { connectClient } from "../lib/connect";
import { modeInput, modelInputPath, modelOverride } from "../lib/composer-options";
import { runControl } from "../lib/run-controls";
import { usePalette } from "../lib/theme";
import { useLargeText } from "../lib/large-text";
import { questionProjection } from "../lib/surfaced-question";
import { transcriptRows } from "../lib/transcript-rows";
import { activeSpawns, spawnProjection } from "../lib/spawn-activity";
import { useAttachments } from "../lib/use-attachments";
import { useDismissUnread } from "../lib/use-dismiss-unread";
import { webBaseUrl } from "../lib/chat-web-origin";
import { Action } from "./action";
import { AgentMarkdown } from "./agent-markdown";
import { AttachmentControls } from "./attachment-controls";
import { ChatActions } from "./chat-actions";
import { ChatRunningIndicator } from "./chat-running-indicator";
import { ComposerOptions, type ModelSelection } from "./composer-options";
import { MessageAttachment } from "./message-attachment";
import { NativeIconButton } from "./native-icon";
import { WorkActivityFold } from "./work-activity";
import { ActiveSpawnRoster, SpawnActivityRow } from "./spawn-activity";
import { QueuedMessages } from "./queued-messages";
import {
  scrollToListEnd,
  transcriptHorizontalPadding,
  transcriptMaxWidth,
  useTranscriptViewport,
} from "./use-transcript-viewport";
import { DockNote, ScrollDock } from "./scroll-dock";
import { InputSurface } from "./text-field";

const approvals = connectClient(ApprovalService);
const waitService = connectClient(WaitService);

type ContextUsageListener = (chatId: string, usage: { used: number; limit: number } | null) => void;

export type TranscriptNavigation = {
  canJumpToBottom: boolean;
  jumpToBottom: () => void;
};
type NavigationListener = (chatId: string, navigation: TranscriptNavigation | null) => void;

export function Conversation({
  chat,
  review,
  readOnly = false,
  active = true,
  preservePositionOnResize = false,
  bottomInset = 0,
  onContextUsage,
  onSessionChange,
  onTranscriptNavigationChange,
  transcriptJumpControls,
}: {
  chat: Chat;
  review?: { focus: ReviewFocus };
  readOnly?: boolean;
  active?: boolean;
  preservePositionOnResize?: boolean;
  /** Screen below the message box, which the transcript scrolls through too. */
  bottomInset?: number;
  onContextUsage?: ContextUsageListener;
  onSessionChange?: (chatId: string, session: ReturnType<typeof openConversation> | null) => void;
  onTranscriptNavigationChange?: NavigationListener;
  transcriptJumpControls?: ReactNode;
}) {
  const chatId = chat.id;
  const [session, setSession] = useState<ReturnType<typeof openConversation>>();
  useEffect(() => {
    let cancelled = false;
    let next: ReturnType<typeof openConversation> | undefined;
    // A closed SDK session cannot restart. Let Strict Mode's probe clean up
    // before starting a stream and exposing it to the transcript.
    queueMicrotask(() => {
      if (cancelled) return;
      next = openConversation(chatId).start();
      setSession(next);
      onSessionChange?.(chatId, next);
    });
    return () => {
      cancelled = true;
      if (next) {
        onSessionChange?.(chatId, null);
        next.close();
      }
    };
  }, [chatId, onSessionChange]);
  return session?.chatId === chatId ? (
    <Transcript
      key={chatId}
      session={session}
      chat={chat}
      review={review}
      readOnly={readOnly}
      active={active}
      preservePositionOnResize={preservePositionOnResize}
      bottomInset={bottomInset}
      onContextUsage={onContextUsage}
      onTranscriptNavigationChange={onTranscriptNavigationChange}
      transcriptJumpControls={transcriptJumpControls}
    />
  ) : null;
}

function Transcript({
  session,
  chat,
  review,
  readOnly,
  active,
  preservePositionOnResize,
  bottomInset,
  onContextUsage,
  onTranscriptNavigationChange,
  transcriptJumpControls,
}: {
  session: ReturnType<typeof openConversation>;
  chat: Chat;
  review?: { focus: ReviewFocus };
  readOnly: boolean;
  active: boolean;
  preservePositionOnResize: boolean;
  bottomInset: number;
  onContextUsage?: ContextUsageListener;
  onTranscriptNavigationChange?: NavigationListener;
  transcriptJumpControls?: ReactNode;
}) {
  const colors = usePalette();
  const largeText = useLargeText();
  const { fontScale } = useWindowDimensions();
  const state = useSyncExternalStore(session.subscribe, session.getState);
  const status = useSyncExternalStore(session.subscribe, session.getConnectionStatus);
  const error = useSyncExternalStore(session.subscribe, session.getError);
  const [text, setText] = useState("");
  const [dockHeight, setDockHeight] = useState(0);
  const list = useRef<FlatList<(typeof messages)[number]>>(null);
  const followLatest = useRef(true);
  const listSize = useRef<{ width: number; height: number }>(null);
  const contentHeight = useRef(0);
  const readingActivity = useRef(false);
  const userScrolling = useRef(false);
  const [canJumpToBottom, setCanJumpToBottom] = useState(false);
  const retry = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pendingJump = useRef<{ id: string; attempts: number } | null>(null);
  const cancelJump = useCallback(() => {
    if (retry.current) clearTimeout(retry.current);
    retry.current = null;
    pendingJump.current = null;
  }, []);
  useEffect(() => cancelJump, [cancelJump]);
  const holdTranscript = useCallback(() => {
    // Opening a fold, and then loading its tool details, should grow below
    // the tapped line rather than making the composer pull the list to its end.
    readingActivity.current = true;
    followLatest.current = false;
    setCanJumpToBottom(true);
  }, []);
  const [model, setModel] = useState<(ModelSelection & { workflow: string }) | null>(null);
  const [options, setOptions] = useState<{
    workflow: string;
    params: Record<string, JsonValue>;
    presets: Record<string, string>;
    presetDirty: boolean;
  } | null>(null);
  const scalarRef = useRef<{ token: object; values: Record<string, WorkflowScalarValue> }>({
    token: {},
    values: {},
  });
  const [scalarState, setScalarState] = useState<{
    token: object;
    values: Record<string, WorkflowScalarValue>;
  }>({ token: {}, values: {} });
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState("");
  const sendInFlight = useRef(false);
  // Preserve the exact payload after an ambiguous response. Server metadata may
  // refresh before the next tap, but it must not change this logical send's id.
  const pendingSend = useRef<{
    draftKey: string;
    workflowParams: Record<string, JsonValue> | undefined;
    selectedPresets: Record<string, string> | undefined;
  }>(null);
  const mounted = useRef(false);
  const runInFlight = useRef<AbortController>(null);
  const [runBusy, setRunBusy] = useState(false);
  const [runError, setRunError] = useState("");
  const client = useQueryClient();
  const key = useMemo(() => ["chat-detail", chat.id], [chat.id]);
  const meta = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => {
      const { chat: current } = await chats.getChat({ chatId: chat.id }, { signal });
      if (!current || current.id !== chat.id)
        throw new ConnectError("Chat unavailable", Code.NotFound);
      return current;
    },
    placeholderData: chat,
    refetchOnWindowFocus: "always",
  });
  const current = meta.data ?? chat;
  const detailCode = meta.error ? ConnectError.from(meta.error).code : undefined;
  const accessLost = detailCode === Code.PermissionDenied || detailCode === Code.NotFound;
  const retrying = meta.fetchStatus === "fetching" || meta.fetchStatus === "paused";
  let statusMessage: string | undefined;
  if (status !== "connected" || error) {
    statusMessage = state.syncPending && !error ? "Loading conversation…" : "Reconnecting to chat…";
  } else if (meta.isError) {
    statusMessage = retrying ? "Checking chat status…" : "Chat status couldn’t refresh.";
  }
  const { threadTokenCount: used, compactionThreshold: limit } = state.contextUsage ?? {};
  useEffect(() => {
    if (!onContextUsage) return;
    const valid =
      !meta.isError &&
      !current.viewerAccess &&
      !readOnly &&
      typeof used === "number" &&
      Number.isFinite(used) &&
      used >= 0 &&
      typeof limit === "number" &&
      Number.isFinite(limit) &&
      limit > 0;
    onContextUsage(chat.id, valid ? { used, limit } : null);
  }, [chat.id, current.viewerAccess, limit, meta.isError, onContextUsage, readOnly, used]);
  const workflowName = current.selection?.workflowName || current.workflowName || "";
  const activeModel = model?.workflow === workflowName ? model : null;
  const activeOptions = options?.workflow === workflowName ? options : null;
  const approvalKey = useMemo(() => ["chat-approvals", chat.id], [chat.id]);
  const pendingApprovals = useQuery({
    queryKey: approvalKey,
    enabled: !readOnly && !current.viewerAccess && !meta.isError,
    queryFn: ({ signal }) => approvals.listApprovalsByChat({ chatId: chat.id }, { signal }),
    refetchOnWindowFocus: "always",
  });
  const control = runControl(current);
  const activity = current.activity;
  const running = activity === ChatActivity.RUNNING;
  const runLabel = running ? "Thinking" : activityLabel[activity];
  const runNotice =
    current.activity === ChatActivity.ERROR
      ? state.errors.at(-1)?.error_summary || "The run stopped after an error."
      : null;
  const canWrite = !readOnly && !current.viewerAccess && !meta.isError;
  // Placeholder chat metadata is not authoritative for access or selection.
  const canConfigure =
    canWrite &&
    !!meta.data &&
    !meta.isPlaceholderData &&
    (current.accessLevel === undefined ||
      current.accessLevel === ChatAccessLevel.UNSPECIFIED ||
      current.accessLevel === ChatAccessLevel.MANAGE);
  const definition = useQuery({
    queryKey: ["composer-workflow", current.projectId, current.worktreeId, workflowName],
    enabled: canConfigure && !current.generalChat && !!current.projectId && !!workflowName,
    queryFn: ({ signal }) =>
      workflows.getWorkflow(
        { projectId: current.projectId, worktreeId: current.worktreeId, name: workflowName },
        { signal },
      ),
  });
  const workflow =
    canConfigure && !current.generalChat && !definition.isError && !definition.data?.parseError
      ? definition.data?.workflow
      : undefined;
  const inputs = workflow?.inputs ?? {};
  const scalarInputs = rootScalarInputs(
    inputs,
    modeInput(inputs)?.name,
    modelInputPath(inputs)?.[0],
  );
  const fields = eligibleWorkflowScalars(scalarInputs);
  const scalarScope = JSON.stringify([
    chat.id,
    current.orgId,
    current.projectId,
    current.worktreeId,
    workflowName,
    canConfigure,
  ]);
  const schemaKey = JSON.stringify(fields);
  const scalarToken = useMemo(
    () => ({ scope: scalarScope, schema: schemaKey }),
    [scalarScope, schemaKey],
  );
  useLayoutEffect(() => {
    const previousToken = scalarRef.current.token as { scope?: string };
    const currentFields = JSON.parse(schemaKey) as typeof fields;
    const values =
      previousToken.scope === scalarScope
        ? Object.fromEntries(
            Object.entries(scalarRef.current.values).filter(
              ([name, value]) =>
                currentFields[name] && validWorkflowScalar(currentFields[name], value),
            ),
          )
        : {};
    scalarRef.current = { token: scalarToken, values };
    setScalarState({ token: scalarToken, values });
  }, [scalarToken, scalarScope, schemaKey]);
  const uploads = useAttachments(current.orgId);
  const hasDraft = !!text.trim() || uploads.attachmentIds.length > 0;
  const canSend =
    canWrite && !sending && !runBusy && !uploads.isPending && !uploads.hasErrors && hasDraft;

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      runInFlight.current?.abort();
    };
  }, []);
  useEffect(() => {
    // Run transitions arrive on the stream; GetChat owns the state/reason pair.
    if (status === "connected") void client.invalidateQueries({ queryKey: key });
  }, [client, key, status, state.workflowStatus, state.metadata]);
  useEffect(() => {
    // The feed is a change signal; the authoritative list also covers a card
    // still pending when the chat is reopened or the browser returns.
    if (status === "connected") void client.invalidateQueries({ queryKey: approvalKey });
  }, [client, approvalKey, state.approvals, status]);

  function refreshMetadata() {
    void client.invalidateQueries({ queryKey: ["recent-chats"] });
    void client.invalidateQueries({ queryKey: ["chat-inbox"] });
    return client.invalidateQueries({ queryKey: key });
  }

  async function changeRun() {
    if (!control || !canWrite || runInFlight.current || sendInFlight.current) return;
    const request = new AbortController();
    runInFlight.current = request;
    setRunBusy(true);
    setRunError("");
    try {
      const args = { chatId: chat.id };
      const options = { signal: request.signal };
      const result =
        control === "stop"
          ? await chats.pauseChat(args, options)
          : await chats.resumeChat(args, options);
      if (request.signal.aborted) return;
      if (!result.success) {
        setRunError(
          "needsRecovery" in result && result.needsRecovery
            ? "This run can’t resume. Your history is saved; open the web chat for recovery options."
            : result.message || "The run didn’t change. Try again.",
        );
      }
    } catch {
      if (!request.signal.aborted)
        setRunError("Couldn’t change the run. Check its status and try again.");
    } finally {
      if (!request.signal.aborted) {
        // Cancel any older metadata read, then wait for the post-mutation read.
        await client.cancelQueries({ queryKey: key });
        await refreshMetadata();
      }
      if (!request.signal.aborted) setRunBusy(false);
      runInFlight.current = null;
    }
  }

  const canInspectToolBodies =
    !readOnly && !current.viewerAccess && !meta.isError && !meta.isPlaceholderData;
  // Only the owner can clear unread, and placeholder metadata does not say who that is.
  useDismissUnread(
    chat.id,
    active && canInspectToolBodies && !!current.unread && !state.syncPending,
  );
  // Fold keys outlive each rebuild, so an older page does not remount a fold.
  const [foldKeys] = useState(createFoldKeys);
  const viewer = !!current.viewerAccess;
  const timeline = useMemo(
    () => transcriptRows(state, { ownerDetails: canInspectToolBodies, viewer, foldKeys }),
    [state, canInspectToolBodies, viewer, foldKeys],
  );
  const projectQuestion = useMemo(
    () => (canInspectToolBodies ? questionProjection(state) : undefined),
    [state, canInspectToolBodies],
  );
  // A bounded, chat-scoped snapshot; absence from a page is never evidence of
  // absence. The SDK does not expose the waits refetch event, so do not claim
  // an open snapshot is still live or poll in the background.
  const canReadWaitDetails =
    canInspectToolBodies &&
    !!meta.data &&
    current.accessLevel === undefined &&
    state.chatId === chat.id;
  const waitSnapshot = useQuery({
    queryKey: ["chat-waits-snapshot", chat.id],
    enabled: canReadWaitDetails && !!chat.id && timeline.some((row) => row.surfacedWait),
    queryFn: ({ signal }) => waitService.listWaits({ chatId: chat.id, pageSize: 100 }, { signal }),
    refetchOnWindowFocus: "always",
  });
  const waitsByCall = useMemo(() => {
    const index = new Map<string, Wait | null>();
    if (!canReadWaitDetails || waitSnapshot.isError) return index;
    for (const wait of waitSnapshot.data?.waits ?? []) {
      if (wait.chatId !== chat.id || !wait.toolCallId) continue;
      index.set(wait.toolCallId, index.has(wait.toolCallId) ? null : wait);
    }
    return index;
  }, [canReadWaitDetails, chat.id, waitSnapshot.data, waitSnapshot.isError]);
  const fetchBodies = useCallback(
    (ids: string[], options?: { signal?: AbortSignal }) =>
      session.fetchContentBlockBodies(ids, options),
    [session],
  );
  const {
    chatId: stateChatId,
    messages: stateMessages,
    streaming,
    threads,
    toolCalls,
    workflowStatus,
  } = state;
  const projectSpawn = useMemo(
    () =>
      canInspectToolBodies
        ? spawnProjection({
            chatId: stateChatId,
            messages: stateMessages,
            streaming,
            threads,
            toolCalls,
            workflowStatus,
          })
        : undefined,
    [
      canInspectToolBodies,
      stateChatId,
      stateMessages,
      streaming,
      threads,
      toolCalls,
      workflowStatus,
    ],
  );
  const roster = useMemo(
    () =>
      canInspectToolBodies ? activeSpawns({ chatId: stateChatId, threads, workflowStatus }) : [],
    [canInspectToolBodies, stateChatId, threads, workflowStatus],
  );
  const messages = useMemo(() => {
    return timeline.flatMap((message) => {
      const { work } = message;
      const prompt =
        message.surfaced === "machine"
          ? current.noMachine
            ? "The agent needs a machine. Connect one in the web app."
            : "The agent asked for a machine."
          : message.surfaced === "automation"
            ? "Automation drafted. Review and create it in the web app."
            : undefined;
      const spawn = projectSpawn?.(message);
      const question = projectQuestion?.(message);
      const waitCall = message.surfacedWait ? message.contentBlocks[0]?.toolCallId : undefined;
      const storedWait = waitCall ? waitsByCall.get(waitCall) : undefined;
      const wait = message.surfacedWait
        ? {
            title: storedWait?.title || "Wait",
            status: storedWait
              ? storedWait.state === WaitState.CANCELLED
                ? "Cancelled"
                : storedWait.state === WaitState.DELIVERED
                  ? "Result delivered"
                  : storedWait.state === WaitState.RESOLVED
                    ? "Resolved"
                    : storedWait.state === WaitState.OPEN
                      ? "Registered"
                      : "Status unknown"
              : "Status unknown",
          }
        : undefined;
      const { body } = message;
      const unconfirmed = message.id.startsWith(FAILED_SEND_PREFIX);
      if (
        !body &&
        message.attachments.length === 0 &&
        !unconfirmed &&
        !work &&
        !spawn &&
        !question &&
        !wait &&
        !prompt
      )
        return [];
      return [
        {
          ...message,
          unconfirmed,
          spawn,
          question,
          wait,
          prompt,
        },
      ];
    });
  }, [timeline, projectSpawn, projectQuestion, waitsByCall, current.noMachine]);

  const messagesRef = useRef(messages);
  useEffect(() => {
    messagesRef.current = messages;
  }, [messages]);
  const restoreIndex = useCallback(
    (id: string) => {
      const index = messagesRef.current.findIndex((message) => message.id === id);
      if (index < 0) return;
      cancelJump();
      pendingJump.current = { id, attempts: 0 };
      list.current?.scrollToIndex({ index, animated: false, viewPosition: 0 });
    },
    [cancelJump],
  );
  const cancelIndexRecovery = useCallback(
    (id: string) => {
      if (pendingJump.current?.id === id) cancelJump();
    },
    [cancelJump],
  );
  const { cancelResize, onLayout, onScroll, onContentSizeChange, CellRendererComponent } =
    useTranscriptViewport(
      list,
      followLatest,
      restoreIndex,
      cancelIndexRecovery,
      preservePositionOnResize,
    );
  const updateScrollPosition = (nativeEvent: Parameters<typeof onScroll>[0], user: boolean) => {
    if (onScroll(nativeEvent)) return;
    if (readingActivity.current || (preservePositionOnResize && !user)) return;
    const { contentOffset, contentSize, layoutMeasurement } = nativeEvent;
    // The keyboard moved the end, not the person.
    const resized =
      listSize.current && Math.abs(listSize.current.height - layoutMeasurement.height) > 1;
    if (!user && resized) return;
    const atBottom = contentSize.height - layoutMeasurement.height - contentOffset.y < 72;
    followLatest.current = atBottom;
    setCanJumpToBottom(!atBottom);
  };
  const hasMessages = messages.length > 0;
  const jumpToBottom = useCallback(() => {
    cancelJump();
    cancelResize();
    userScrolling.current = false;
    readingActivity.current = false;
    followLatest.current = true;
    setCanJumpToBottom(false);
    scrollToListEnd(list.current, true);
  }, [cancelJump, cancelResize]);
  useEffect(() => {
    onTranscriptNavigationChange?.(chat.id, hasMessages ? { canJumpToBottom, jumpToBottom } : null);
  }, [chat.id, onTranscriptNavigationChange, canJumpToBottom, hasMessages, jumpToBottom]);
  useEffect(
    () => () => onTranscriptNavigationChange?.(chat.id, null),
    [chat.id, onTranscriptNavigationChange],
  );

  async function send() {
    if (!canSend || sendInFlight.current || runInFlight.current) return;
    if (!pendingSend.current && !canConfigure && (activeModel || activeOptions)) return;
    cancelJump();
    cancelResize();
    userScrolling.current = false;
    setCanJumpToBottom(false);
    readingActivity.current = false;
    followLatest.current = true;
    scrollToListEnd(list.current, false);
    const body = text.trim();
    const ids = uploads.attachmentIds;
    const scalarDraft = scalarRef.current.token === scalarToken ? scalarRef.current.values : {};
    // Only explicit composer edits retire a pending request. Metadata/schema
    // refreshes may filter the editable draft, but cannot change a retry's payload.
    // Text/settings callbacks clear pendingSend; attachment edits are detected here.
    const draftKey = JSON.stringify([body, ids]);
    if (pendingSend.current?.draftKey !== draftKey) {
      const workflowParams = {
        ...activeOptions?.params,
        ...(activeModel
          ? modelOverride(activeModel.path, activeModel.value, {
              ...current.selection?.params,
              ...activeOptions?.params,
            })
          : {}),
        ...scalarDraft,
      };
      pendingSend.current = {
        draftKey,
        workflowParams: Object.keys(workflowParams).length
          ? JSON.parse(JSON.stringify(workflowParams))
          : undefined,
        selectedPresets: activeOptions?.presetDirty ? { ...activeOptions.presets } : undefined,
      };
    }
    const { workflowParams, selectedPresets } = pendingSend.current;
    sendInFlight.current = true;
    setSending(true);
    setSendError("");
    // Even an error can mean the server accepted the message before the reply was lost.
    uploads.retain(ids);
    try {
      await session.send(body, {
        attachments: ids,
        workflowParams,
        selectedPresets,
      });
      pendingSend.current = null;
      setText("");
      setModel(null);
      setOptions(null);
      if (scalarRef.current.token === scalarToken) {
        scalarRef.current = { token: scalarToken, values: {} };
        setScalarState({ token: scalarToken, values: {} });
      }
      uploads.clear();
    } catch {
      setSendError(
        "Couldn’t confirm the message was sent. Retry without editing to send it only once.",
      );
    } finally {
      sendInFlight.current = false;
      setSending(false);
      if (mounted.current) {
        void refreshMetadata();
        void client
          .cancelQueries({ queryKey: ["agent-mailbox", chat.id] })
          .then(() => client.invalidateQueries({ queryKey: ["agent-mailbox", chat.id] }));
      }
    }
  }

  const liveIndex = liveFoldIndex(messages, running, (message) => !!message.work);
  const liveWorkId = messages[liveIndex]?.work?.id;
  const showRunLabel = activity !== ChatActivity.ERROR && !liveWorkId;
  if (accessLost) {
    return (
      <View style={styles.conversation}>
        <Text accessibilityLiveRegion="polite" style={[styles.notice, { color: colors.danger }]}>
          This chat is no longer available.
        </Text>
      </View>
    );
  }
  return (
    // Kept as a real view: the dock looks for its list beside it.
    <View collapsable={false} style={styles.conversation}>
      {statusMessage ? (
        <View style={styles.status}>
          <Text
            accessibilityLiveRegion="polite"
            style={[styles.statusText, { color: colors.quiet }]}
          >
            {statusMessage}
          </Text>
          {(status === "error" || status === "disconnected") &&
          !accessLost &&
          session.canReconnect() ? (
            <Action label="Retry connection" colors={colors} onPress={() => session.reconnect()} />
          ) : null}
          {meta.isError && !retrying ? (
            <Action label="Retry chat status" colors={colors} onPress={() => void meta.refetch()} />
          ) : null}
        </View>
      ) : null}
      <FlatList
        ref={list}
        data={messages}
        ListHeaderComponent={
          state.pagination?.hasMore ? (
            <Action
              label="Load older messages"
              colors={colors}
              onPress={() => {
                holdTranscript();
                void session.loadOlder().catch(() => undefined);
              }}
            />
          ) : undefined
        }
        ListFooterComponent={
          runLabel && showRunLabel ? (
            <ChatRunningIndicator label={runLabel} live={running && active} />
          ) : undefined
        }
        keyExtractor={(item) => item.id}
        contentContainerStyle={[styles.transcript, { paddingBottom: 16 + dockHeight }]}
        scrollIndicatorInsets={{ bottom: dockHeight }}
        keyboardShouldPersistTaps="handled"
        // Lets onLayout scroll to an end that is real only once the keyboard is up.
        scrollToOverflowEnabled
        maintainVisibleContentPosition={{ minIndexForVisible: 0 }}
        CellRendererComponent={CellRendererComponent}
        onLayout={(event) => {
          const { width, height } = event.nativeEvent.layout;
          const last = listSize.current;
          listSize.current = { width, height };
          onLayout(event);
          // The keyboard shortens the list without scrolling it. The native view
          // is still sliding to this height, so its own idea of the end is the
          // old one. A new width also rewraps the rows, and the viewport follows
          // that itself.
          if (followLatest.current && last?.width === width && last.height !== height)
            list.current?.scrollToOffset({
              offset: Math.max(0, contentHeight.current - height),
              animated: true,
            });
        }}
        onScrollBeginDrag={() => {
          cancelJump();
          cancelResize();
          readingActivity.current = false;
          userScrolling.current = true;
          followLatest.current = false;
        }}
        onScrollEndDrag={({ nativeEvent }) => {
          if (userScrolling.current) updateScrollPosition(nativeEvent, true);
          if (Math.abs(nativeEvent.velocity?.y ?? 0) < 0.01) userScrolling.current = false;
        }}
        onMomentumScrollEnd={({ nativeEvent }) => {
          if (userScrolling.current) updateScrollPosition(nativeEvent, true);
          userScrolling.current = false;
        }}
        // Resize, insertion, and programmatic jumps emit scroll events too.
        // Only an actual gesture should resume iOS live-follow.
        onScroll={({ nativeEvent }) => updateScrollPosition(nativeEvent, userScrolling.current)}
        onScrollToIndexFailed={({ index, averageItemLength }) => {
          const pending = pendingJump.current;
          if (!pending || pending.attempts >= 5) {
            cancelJump();
            return;
          }
          pending.attempts++;
          // Jump near the unmeasured row, let the list render there, then retry.
          list.current?.scrollToOffset({
            offset: Math.max(0, averageItemLength * index),
            animated: false,
          });
          if (retry.current) clearTimeout(retry.current);
          retry.current = setTimeout(() => {
            retry.current = null;
            if (pendingJump.current !== pending) return;
            const nextIndex = messagesRef.current.findIndex((message) => message.id === pending.id);
            if (nextIndex < 0) return cancelJump();
            list.current?.scrollToIndex({
              index: nextIndex,
              animated: false,
              viewPosition: 0,
            });
          }, 100);
        }}
        scrollEventThrottle={32}
        onContentSizeChange={(width, height) => {
          contentHeight.current = height;
          onContentSizeChange(width, height);
          if (followLatest.current) scrollToListEnd(list.current, false);
        }}
        onStartReached={() => {
          if (state.pagination?.hasMore && !followLatest.current)
            void session.loadOlder().catch(() => undefined);
        }}
        onStartReachedThreshold={0.25}
        ListEmptyComponent={
          !state.syncPending ? (
            <Text style={[styles.empty, { color: colors.quiet }]}>No messages yet.</Text>
          ) : undefined
        }
        renderItem={({ item }) => {
          const isYou =
            isPersonMessage(item) &&
            (!item.authorUserId || (!current.viewerAccess && item.authorUserId === current.userId));
          const label =
            item.sender?.title ||
            item.authorName ||
            (isYou ? "You" : item.role === MessageRole.ASSISTANT ? "Agent" : "Participant");
          if (item.kind === "notice" || item.kind === "compaction") {
            const tone =
              item.displayStyle === DisplayStyle.WARNING
                ? colors.attention
                : item.displayStyle === DisplayStyle.SUCCESS
                  ? colors.success
                  : colors.quiet;
            return (
              <Text selectable style={[styles.systemNote, { color: tone }]}>
                {item.kind === "compaction"
                  ? "Conversation continued from earlier context"
                  : item.body}
              </Text>
            );
          }
          const time =
            item.body &&
            !item.continuation &&
            item.role === MessageRole.ASSISTANT &&
            item.kind === "message"
              ? chatRecency(item.createdAt)
              : "";
          const work = item.work ? (
            <WorkActivityFold
              work={item.work}
              isLive={active && item.work.id === liveWorkId}
              onInspect={holdTranscript}
              fetchBodies={canInspectToolBodies ? fetchBodies : undefined}
            />
          ) : null;
          return (
            <View style={styles.message}>
              {!isYou &&
              item.role === MessageRole.USER &&
              (item.body || item.attachments.length > 0) ? (
                <Text style={[styles.author, { color: colors.quiet }]}>{label}</Text>
              ) : null}
              {item.attachments.length > 0 ? (
                <View style={[styles.attachments, isYou && styles.trailingAttachments]}>
                  {item.attachments.map((attachment, index) => (
                    <MessageAttachment key={attachment.id || index} attachment={attachment} />
                  ))}
                </View>
              ) : null}
              {item.body ? (
                <View
                  style={isYou ? [styles.yours, { backgroundColor: colors.surface }] : undefined}
                >
                  {item.role === MessageRole.ASSISTANT && item.kind === "message" ? (
                    <AgentMarkdown content={item.body} />
                  ) : (
                    <Text selectable style={[styles.body, { color: colors.ink }]}>
                      {item.body}
                    </Text>
                  )}
                </View>
              ) : null}
              {time ? <Text style={[styles.meta, { color: colors.quiet }]}>{time}</Text> : null}
              {item.unconfirmed ? (
                <Text style={{ color: colors.danger }}>Send unconfirmed</Text>
              ) : null}
              {work}
              {item.question ? (
                <View style={{ gap: 8 }}>
                  <Text style={{ color: colors.quiet }}>{item.question.status}</Text>
                  {item.question.text ? <AgentMarkdown content={item.question.text} /> : null}
                </View>
              ) : null}
              {item.wait ? (
                <View accessibilityLabel={`${item.wait.title}: ${item.wait.status}`}>
                  <Text style={{ color: colors.ink }}>{item.wait.title}</Text>
                  <Text style={{ color: colors.quiet }}>{item.wait.status}</Text>
                </View>
              ) : null}
              {item.prompt ? <Text style={{ color: colors.ink }}>{item.prompt}</Text> : null}
              {item.spawn ? <SpawnActivityRow spawn={item.spawn} active={active} /> : null}
            </View>
          );
        }}
      />
      {transcriptJumpControls ? (
        // Beside the dock, not in it: the blur covers only what is in there.
        <View pointerEvents="box-none" style={[styles.jumps, { bottom: dockHeight }]}>
          {transcriptJumpControls}
        </View>
      ) : null}
      <ScrollDock
        bottomInset={bottomInset}
        onLayout={({ nativeEvent }) => setDockHeight(nativeEvent.layout.height)}
      >
        {!current.viewerAccess ? (
          <ChatActions
            chatId={chat.id}
            compact
            readOnly={readOnly || meta.isError}
            state={state}
            pendingApprovals={readOnly || meta.isError ? [] : pendingApprovals.data?.approvals}
            review={review}
            webBaseUrl={webBaseUrl}
            onQuestionAnswered={() => void refreshMetadata()}
          />
        ) : null}
        <View pointerEvents="box-none" style={styles.footer}>
          {roster.length ? <ActiveSpawnRoster agents={roster} active={active} /> : null}
          {runError || runNotice ? (
            <DockNote accessibilityRole="alert" style={{ color: colors.danger }}>
              {runError || runNotice}
            </DockNote>
          ) : null}
          <QueuedMessages
            chatId={chat.id}
            threadId={current.workflowId || ""}
            enabled={
              canWrite &&
              !!meta.data &&
              !meta.isPlaceholderData &&
              current.accessLevel === undefined &&
              !!current.workflowId
            }
            running={running && !state.pendingQuestions?.length}
            status={status}
            messages={state.messages.map((message) => message.id).join("|")}
            onChanged={() => void refreshMetadata()}
          />
          {sendError ? (
            <DockNote accessibilityRole="alert" style={{ color: colors.danger }}>
              {sendError}
            </DockNote>
          ) : null}
          {readOnly || current.viewerAccess ? (
            <DockNote style={{ color: colors.quiet }}>
              Read-only conversation. Open Reliant on the web to make changes.
            </DockNote>
          ) : (
            <>
              <AttachmentControls hidePicker state={uploads} disabled={sending || !canWrite} />
              <InputSurface style={styles.composer}>
                <ComposerOptions
                  chat={current}
                  disabled={sending || !canWrite}
                  canConfigure={canConfigure}
                  onAddAttachment={() => void uploads.pickFiles()}
                  onAddPhotos={() => void uploads.pickPhotos()}
                  selected={activeModel}
                  params={activeOptions?.params ?? {}}
                  selectedPresets={activeOptions?.presets ?? current.selectedPresets}
                  scalarInputs={scalarInputs}
                  scalarScopeKey={JSON.stringify([scalarScope, schemaKey])}
                  scalarDraft={scalarState.token === scalarToken ? scalarState.values : {}}
                  onScalarChange={(name, value) => {
                    if (
                      !canConfigure ||
                      scalarRef.current.token !== scalarToken ||
                      !fields[name] ||
                      (value !== undefined && !validWorkflowScalar(fields[name], value))
                    )
                      return;
                    const values = { ...scalarRef.current.values };
                    if (value === undefined) delete values[name];
                    else values[name] = value;
                    scalarRef.current = { token: scalarToken, values };
                    pendingSend.current = null;
                    setScalarState({ token: scalarToken, values });
                  }}
                  onOptionsChange={(params, presets, replacesModel, presetKeys) => {
                    pendingSend.current = null;
                    if (replacesModel) setModel(null);
                    if (presetKeys && scalarRef.current.token === scalarToken) {
                      const values = { ...scalarRef.current.values };
                      for (const key of presetKeys) delete values[key];
                      scalarRef.current = { token: scalarToken, values };
                      setScalarState({ token: scalarToken, values });
                    }
                    setOptions({
                      workflow: workflowName,
                      params,
                      presets,
                      presetDirty: !!presetKeys || !!activeOptions?.presetDirty,
                    });
                  }}
                  onSelect={(selection) => {
                    pendingSend.current = null;
                    setModel({ ...selection, workflow: workflowName });
                  }}
                >
                  <TextInput
                    accessibilityLabel="Message"
                    placeholder="Describe a task…"
                    placeholderTextColor={colors.quiet}
                    multiline
                    value={text}
                    editable={!sending && canWrite}
                    onChangeText={(next) => {
                      if (next !== text) pendingSend.current = null;
                      setText(next);
                    }}
                    style={[
                      styles.input,
                      largeText && styles.inputStacked,
                      // iOS can keep the height of a sent draft after its text is cleared.
                      !text && !largeText && { maxHeight: 22 + 22 * fontScale },
                      { color: colors.ink },
                    ]}
                  />
                  {control ? (
                    <NativeIconButton
                      name={control === "stop" ? "stop.fill" : "play.fill"}
                      label={control === "stop" ? "Pause agent" : "Resume agent"}
                      hint={runBusy ? "Updating run" : undefined}
                      disabled={runBusy || sending || !canWrite}
                      onPress={() => void changeRun()}
                      // Always a filled circle; Send is the dark one once there is a draft.
                      tone={canSend ? "default" : "primary"}
                      size={15}
                    />
                  ) : null}
                  <NativeIconButton
                    name="arrow.up"
                    label={running ? "Queue message for the agent’s next turn" : "Send message"}
                    disabled={!canSend}
                    onPress={() => void send()}
                    tone="primary"
                  />
                </ComposerOptions>
              </InputSurface>
            </>
          )}
        </View>
      </ScrollDock>
    </View>
  );
}

const styles = StyleSheet.create({
  conversation: { flex: 1, minWidth: 0, minHeight: 0 },
  transcript: {
    flexGrow: 1,
    paddingHorizontal: transcriptHorizontalPadding,
    paddingVertical: 16,
    gap: 16,
    width: "100%",
    maxWidth: transcriptMaxWidth,
    alignSelf: "center",
  },
  status: {
    paddingHorizontal: 16,
    minHeight: 34,
    flexDirection: "row",
    alignItems: "center",
    flexWrap: "wrap",
  },
  statusText: { flex: 1, minWidth: 140, paddingVertical: 6, fontSize: 13 },
  notice: { paddingHorizontal: 16, paddingVertical: 8, fontSize: 13 },
  empty: { textAlign: "center", padding: 24 },
  message: { gap: 6, maxWidth: "100%" },
  meta: { fontSize: 12, paddingTop: 2 },
  attachments: { flexDirection: "row", flexWrap: "wrap", gap: 6 },
  trailingAttachments: { justifyContent: "flex-end" },

  systemNote: { fontSize: 13, lineHeight: 19, paddingVertical: 4 },
  yours: {
    alignSelf: "flex-end",
    maxWidth: "90%",
    paddingHorizontal: 16,
    paddingVertical: 10,
    borderRadius: 16,
  },
  author: { fontSize: 12, fontWeight: "600", marginBottom: 3 },
  body: { fontSize: 16, lineHeight: 24 },
  jumps: { position: "absolute", left: 0, right: 0, alignItems: "center" },
  footer: { paddingHorizontal: 16, paddingTop: 10, paddingBottom: 12, gap: 6 },
  composer: {
    width: "100%",
    maxWidth: 720,
    alignSelf: "center",
    // Half the height of one line, so it is a capsule until the text wraps.
    borderRadius: 27,
    minHeight: 54,
    padding: 5,
    gap: 2,
  },
  input: {
    flex: 1,
    minWidth: 0,
    minHeight: 44,
    maxHeight: 136,
    paddingHorizontal: 4,
    paddingVertical: 11,
    fontSize: 16,
    lineHeight: 22,
  },
  // A whole line of the composer row, with the buttons wrapped under it.
  inputStacked: { flexBasis: "100%" },
});
