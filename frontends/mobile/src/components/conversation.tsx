import type { JsonValue } from "@bufbuild/protobuf";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { FAILED_SEND_PREFIX } from "@reliantlabs/sdk/client";
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { FlatList, StyleSheet, Text, TextInput, View } from "react-native";
import { ApprovalService } from "../gen/reliant/v1/approval_pb";
import {
  ChatAccessLevel,
  ChatActivity,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  type Chat,
} from "../gen/reliant/v1/chat_pb";
import { activityLabel, chatRecency } from "../lib/agent-history";
import { chats, openConversation } from "../lib/chats";
import type { ReviewFocus } from "../lib/inbox-item";
import { connectClient } from "../lib/connect";
import { modelOverride } from "../lib/composer-options";
import { runControl } from "../lib/run-controls";
import { usePalette } from "../lib/theme";
import { groupTurnWork } from "../lib/turn-work";
import { transcriptKind } from "../lib/transcript-visibility";
import { useAttachments } from "../lib/use-attachments";
import { webBaseUrl } from "../lib/chat-web-origin";
import { Action } from "./action";
import { AttachmentControls } from "./attachment-controls";
import { ChatActions } from "./chat-actions";
import { ChatRunningIndicator } from "./chat-running-indicator";
import { ChatCanvas } from "./chat-canvas";
import { ComposerOptions, type ModelSelection } from "./composer-options";
import { NativeIcon, NativeIconButton } from "./native-icon";
import { WorkActivityFold } from "./work-activity";

const approvals = connectClient(ApprovalService);

type ContextUsageListener = (chatId: string, usage: { used: number; limit: number } | null) => void;

export function Conversation({
  chat,
  review,
  readOnly = false,
  active = true,
  onContextUsage,
}: {
  chat: Chat;
  review?: { focus: ReviewFocus };
  readOnly?: boolean;
  active?: boolean;
  onContextUsage?: ContextUsageListener;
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
    });
    return () => {
      cancelled = true;
      next?.close();
    };
  }, [chatId]);
  return session?.chatId === chatId ? (
    <Transcript
      key={chatId}
      session={session}
      chat={chat}
      review={review}
      readOnly={readOnly}
      active={active}
      onContextUsage={onContextUsage}
    />
  ) : null;
}

function Transcript({
  session,
  chat,
  review,
  readOnly,
  active,
  onContextUsage,
}: {
  session: ReturnType<typeof openConversation>;
  chat: Chat;
  review?: { focus: ReviewFocus };
  readOnly: boolean;
  active: boolean;
  onContextUsage?: ContextUsageListener;
}) {
  const colors = usePalette();
  const state = useSyncExternalStore(session.subscribe, session.getState);
  const status = useSyncExternalStore(session.subscribe, session.getConnectionStatus);
  const error = useSyncExternalStore(session.subscribe, session.getError);
  const [text, setText] = useState("");
  const [model, setModel] = useState<(ModelSelection & { workflow: string }) | null>(null);
  const [options, setOptions] = useState<{
    workflow: string;
    params: Record<string, JsonValue>;
    presets: Record<string, string>;
  } | null>(null);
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
  const [queued, setQueued] = useState(false);
  const client = useQueryClient();
  const key = useMemo(() => ["chat-detail", chat.id], [chat.id]);
  const meta = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => {
      const { chat: current } = await chats.getChat({ chatId: chat.id }, { signal });
      if (!current || current.id !== chat.id) throw new Error("Chat unavailable");
      return current;
    },
    placeholderData: chat,
    refetchOnWindowFocus: "always",
  });
  const current = meta.data ?? chat;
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
  const uploads = useAttachments(current.orgId);
  const hasDraft = !!text.trim() || uploads.attachmentIds.length > 0;
  const canSend =
    canWrite && !sending && !runBusy && !uploads.isPending && !uploads.hasErrors && hasDraft;
  const showSend = control !== "stop" || hasDraft || sending;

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

  const { byMessage } = useMemo(
    () => (current.viewerAccess ? { byMessage: undefined } : groupTurnWork(state)),
    [current.viewerAccess, state],
  );
  const messages = useMemo(() => {
    const saved = new Set(state.messages.map(({ id }) => id));
    return [...state.messages, ...Object.values(state.streaming).filter(({ id }) => !saved.has(id))]
      .flatMap((message) => {
        const kind = transcriptKind(message);
        if (kind === "hidden") return [];
        const body = message.contentBlocks
          .filter(({ type }) => type === ContentBlockType.TEXT)
          .map(({ content }) => content ?? "")
          .join("\n\n");
        const unconfirmed = message.id.startsWith(FAILED_SEND_PREFIX);
        const work = byMessage?.get(message.id);
        if (!body && message.attachments.length === 0 && !unconfirmed && !work) return [];
        const firstText = message.contentBlocks.findIndex(
          ({ type, content }) => type === ContentBlockType.TEXT && !!content?.trim(),
        );
        const firstTool = message.contentBlocks.findIndex(
          ({ type }) => type === ContentBlockType.TOOL_CALL,
        );
        return [
          {
            ...message,
            body,
            unconfirmed,
            work,
            kind,
            workBeforeText: firstTool >= 0 && firstTool < firstText,
          },
        ];
      })
      .reverse();
  }, [byMessage, state.messages, state.streaming]);

  async function send() {
    if (!canSend || sendInFlight.current || runInFlight.current) return;
    if (!canConfigure && (activeModel || activeOptions)) return;
    const body = text.trim();
    const ids = uploads.attachmentIds;
    const draftKey = JSON.stringify([body, ids, activeModel, activeOptions]);
    if (pendingSend.current?.draftKey !== draftKey) {
      const workflowParams = {
        ...activeOptions?.params,
        ...(activeModel
          ? modelOverride(activeModel.path, activeModel.value, {
              ...current.selection?.params,
              ...activeOptions?.params,
            })
          : {}),
      };
      pendingSend.current = {
        draftKey,
        workflowParams: Object.keys(workflowParams).length
          ? JSON.parse(JSON.stringify(workflowParams))
          : undefined,
        selectedPresets: activeOptions ? { ...activeOptions.presets } : undefined,
      };
    }
    const { workflowParams, selectedPresets } = pendingSend.current;
    sendInFlight.current = true;
    setSending(true);
    setSendError("");
    setQueued(false);
    // Even an error can mean the server accepted the message before the reply was lost.
    uploads.retain(ids);
    try {
      const result = await session.send(body, {
        attachments: ids,
        workflowParams,
        selectedPresets,
      });
      pendingSend.current = null;
      setText("");
      setModel(null);
      setOptions(null);
      uploads.clear();
      setQueued(result.queued);
    } catch {
      setSendError(
        "Couldn’t confirm the message was sent. Retry without editing to send it only once.",
      );
    } finally {
      sendInFlight.current = false;
      setSending(false);
      if (mounted.current) void refreshMetadata();
    }
  }

  const liveWorkId =
    running && messages[0]?.role === MessageRole.ASSISTANT ? messages[0].work?.id : undefined;
  const showRunLabel = activity !== ChatActivity.ERROR && !liveWorkId;
  return (
    <View style={styles.conversation}>
      <ChatCanvas />
      {status !== "connected" || error ? (
        <Text
          accessibilityLiveRegion="polite"
          style={[styles.notice, { color: error ? colors.danger : colors.quiet }]}
        >
          {error ?? (state.syncPending ? "Loading conversation…" : "Reconnecting…")}
        </Text>
      ) : null}
      <FlatList
        inverted
        data={messages}
        ListHeaderComponent={
          runLabel && showRunLabel ? (
            <ChatRunningIndicator label={runLabel} live={running && active} />
          ) : undefined
        }
        keyExtractor={(item) => item.id}
        contentContainerStyle={styles.transcript}
        keyboardShouldPersistTaps="handled"
        onEndReached={() => {
          void session.loadOlder().catch(() => undefined);
        }}
        ListEmptyComponent={
          !state.syncPending ? (
            <Text style={[styles.empty, { color: colors.quiet }]}>No messages yet.</Text>
          ) : undefined
        }
        renderItem={({ item }) => {
          const isYou =
            item.role === MessageRole.USER &&
            !item.sender &&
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
            item.body && item.role === MessageRole.ASSISTANT && item.kind === "message"
              ? chatRecency(item.createdAt)
              : "";
          const work = item.work ? (
            <WorkActivityFold work={item.work} isLive={active && item.work.id === liveWorkId} />
          ) : null;
          return (
            <View style={styles.message}>
              {item.workBeforeText ? work : null}
              {!isYou &&
              item.role === MessageRole.USER &&
              (item.body || item.attachments.length > 0) ? (
                <Text style={[styles.author, { color: colors.quiet }]}>{label}</Text>
              ) : null}
              {item.attachments.length > 0 ? (
                <View style={[styles.attachments, isYou && styles.trailingAttachments]}>
                  {item.attachments.map(({ id, filename }, index) => (
                    <View
                      key={id || index}
                      style={[
                        styles.attachment,
                        { borderColor: colors.border, backgroundColor: colors.background },
                      ]}
                    >
                      <NativeIcon name="paperclip" color={colors.quiet} size={13} />
                      <Text selectable style={[styles.attachmentLabel, { color: colors.ink }]}>
                        {filename || "Attachment"}
                      </Text>
                    </View>
                  ))}
                </View>
              ) : null}
              {item.body ? (
                <View
                  style={isYou ? [styles.yours, { backgroundColor: colors.surface }] : undefined}
                >
                  <Text selectable style={[styles.body, { color: colors.ink }]}>
                    {item.body}
                  </Text>
                </View>
              ) : null}
              {time ? <Text style={[styles.meta, { color: colors.quiet }]}>{time}</Text> : null}
              {item.unconfirmed ? (
                <Text style={{ color: colors.danger }}>Send unconfirmed</Text>
              ) : null}
              {!item.workBeforeText ? work : null}
            </View>
          );
        }}
      />
      {!current.viewerAccess ? (
        <ChatActions
          chatId={chat.id}
          compact
          readOnly={readOnly}
          state={state}
          pendingApprovals={readOnly ? [] : pendingApprovals.data?.approvals}
          review={review}
          webBaseUrl={webBaseUrl}
          onQuestionAnswered={() => void refreshMetadata()}
        />
      ) : null}
      <View style={styles.footer}>
        {meta.isError ? (
          <Action
            label="Retry loading chat status"
            colors={colors}
            onPress={() => void meta.refetch()}
          />
        ) : null}
        {runError || runNotice ? (
          <Text accessibilityRole="alert" style={[styles.footerItem, { color: colors.danger }]}>
            {runError || runNotice}
          </Text>
        ) : null}
        {queued ? (
          <Text
            accessibilityLiveRegion="polite"
            style={[styles.footerItem, { color: colors.quiet }]}
          >
            Message queued for the agent.
          </Text>
        ) : null}
        {sendError ? (
          <Text accessibilityRole="alert" style={[styles.footerItem, { color: colors.danger }]}>
            {sendError}
          </Text>
        ) : null}
        {readOnly || current.viewerAccess ? (
          <Text style={[styles.footerItem, { color: colors.quiet }]}>
            Read-only conversation. Open Reliant on the web to make changes.
          </Text>
        ) : (
          <>
            <AttachmentControls hidePicker state={uploads} disabled={sending || !canWrite} />
            <View
              style={[
                styles.composer,
                { backgroundColor: colors.background, borderColor: colors.border },
              ]}
            >
              <ComposerOptions
                chat={current}
                disabled={sending || !canWrite}
                canConfigure={canConfigure}
                onAddAttachment={() => void uploads.pickFiles()}
                onAddPhotos={() => void uploads.pickPhotos()}
                selected={activeModel}
                params={activeOptions?.params ?? {}}
                selectedPresets={activeOptions?.presets ?? current.selectedPresets}
                onOptionsChange={(params, presets, replacesModel) => {
                  pendingSend.current = null;
                  if (replacesModel) setModel(null);
                  setOptions({ workflow: workflowName, params, presets });
                }}
                onSelect={(selection) => {
                  pendingSend.current = null;
                  setModel({ ...selection, workflow: workflowName });
                }}
              />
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
                style={[styles.input, { color: colors.ink }]}
              />
              {control ? (
                <NativeIconButton
                  name={control === "stop" ? "stop.fill" : "play.fill"}
                  label={control === "stop" ? "Pause agent" : "Resume agent"}
                  hint={runBusy ? "Updating run" : undefined}
                  disabled={runBusy || sending || !canWrite}
                  onPress={() => void changeRun()}
                  tone={showSend && canSend ? "quiet" : "primary"}
                  size={15}
                />
              ) : null}
              {showSend ? (
                <NativeIconButton
                  name="arrow.up"
                  label={running ? "Queue message for the agent’s next turn" : "Send message"}
                  disabled={!canSend}
                  onPress={() => void send()}
                  tone="primary"
                />
              ) : null}
            </View>
          </>
        )}
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  conversation: { flex: 1, minWidth: 0, minHeight: 0 },
  transcript: {
    flexGrow: 1,
    justifyContent: "flex-end",
    paddingHorizontal: 16,
    paddingVertical: 16,
    gap: 16,
    width: "100%",
    maxWidth: 720,
    alignSelf: "center",
  },
  notice: { paddingHorizontal: 16, paddingVertical: 8, fontSize: 13 },
  empty: { transform: [{ scaleY: -1 }], textAlign: "center", padding: 24 },
  message: { gap: 6, maxWidth: "100%" },
  meta: { fontSize: 12, paddingTop: 2 },
  attachments: { flexDirection: "row", flexWrap: "wrap", gap: 6 },
  trailingAttachments: { justifyContent: "flex-end" },
  attachment: {
    flexDirection: "row",
    alignItems: "center",
    gap: 6,
    maxWidth: "100%",
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 9,
    padding: 7,
  },
  attachmentLabel: { flexShrink: 1, fontSize: 13 },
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
  footer: { paddingHorizontal: 16, paddingTop: 10, paddingBottom: 12, gap: 6 },
  footerItem: { width: "100%", maxWidth: 720, alignSelf: "center" },
  composer: {
    width: "100%",
    maxWidth: 720,
    alignSelf: "center",
    borderWidth: 1,
    borderRadius: 16,
    minHeight: 54,
    padding: 4,
    flexDirection: "row",
    alignItems: "flex-end",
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
});
