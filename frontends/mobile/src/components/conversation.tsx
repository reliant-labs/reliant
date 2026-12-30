import type { JsonValue } from "@bufbuild/protobuf";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { FAILED_SEND_PREFIX } from "@reliantlabs/sdk/client";
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  FlatList,
  Keyboard,
  Modal,
  Platform,
  StyleSheet,
  Text,
  TextInput,
  View,
} from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";

import { ApprovalService } from "../gen/reliant/v1/approval_pb";
import {
  ChatAccessLevel,
  ChatActivity,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  type Chat,
} from "../gen/reliant/v1/chat_pb";
import { activityLabel } from "../lib/agent-history";
import { chats, openConversation } from "../lib/chats";
import type { ReviewFocus } from "../lib/inbox-item";
import { connectClient } from "../lib/connect";
import { modelOverride } from "../lib/composer-options";
import { runControl } from "../lib/run-controls";
import { usePalette } from "../lib/theme";
import { groupTurnWork } from "../lib/turn-work";
import { transcriptKind } from "../lib/transcript-visibility";
import { useAttachments } from "../lib/use-attachments";
import { Action } from "./action";
import { AttachmentControls, useAttachmentPicker } from "./attachment-controls";
import { ChatActions } from "./chat-actions";
import { ChatRunningIndicator } from "./chat-running-indicator";
import { ComposerOptions, type ModelSelection } from "./composer-options";
import { NativeIconButton } from "./native-icon";
import { WorkActivityDetails, WorkActivityRow } from "./work-activity";

// forge:lint-disable-next-line forgeconv-frontend-process-env: The trusted browser origin is fixed for this native build's environment.
const webBaseUrl = process.env.EXPO_PUBLIC_RELIANT_WEB_URL;
const approvals = connectClient(ApprovalService);

export function Conversation({
  chat,
  review,
  readOnly = false,
  active = true,
}: {
  chat: Chat;
  review?: { focus: ReviewFocus };
  readOnly?: boolean;
  active?: boolean;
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
    />
  ) : null;
}

function Transcript({
  session,
  chat,
  review,
  readOnly,
  active,
}: {
  session: ReturnType<typeof openConversation>;
  chat: Chat;
  review?: { focus: ReviewFocus };
  readOnly: boolean;
  active: boolean;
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
  const [contentWidth, setContentWidth] = useState(0);
  const [selectedWorkId, setSelectedWorkId] = useState<string>();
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
  const openAttachments = useAttachmentPicker(uploads);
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
  const selectedWork =
    active && selectedWorkId && byMessage
      ? [...byMessage.values()].find(({ id }) => id === selectedWorkId)
      : undefined;
  // Keep a usable ~360-point transcript. The navigation sidebar already takes
  // its space out of this measurement, so a third pane is never forced on Duo.
  const workBesideChat = contentWidth >= 620;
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
        const filenames = message.attachments.map(({ filename }) => filename || "Attachment");
        const unconfirmed = message.id.startsWith(FAILED_SEND_PREFIX);
        const work = byMessage?.get(message.id);
        return body || filenames.length || unconfirmed || work
          ? [{ ...message, body, filenames, unconfirmed, work, kind }]
          : [];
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

  const closeWork = () => setSelectedWorkId(undefined);
  const workDetails = selectedWork ? (
    <WorkActivityDetails work={selectedWork} onClose={closeWork} />
  ) : null;
  return (
    <View
      style={styles.workspace}
      onLayout={({ nativeEvent }) => setContentWidth(nativeEvent.layout.width)}
    >
      <View
        style={styles.conversation}
        accessibilityElementsHidden={!!selectedWork && !workBesideChat}
        importantForAccessibility={selectedWork && !workBesideChat ? "no-hide-descendants" : "auto"}
      >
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
            runLabel && activity !== ChatActivity.ERROR ? (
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
            const isYou = item.role === MessageRole.USER && !item.sender && !item.authorUserId;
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
            return (
              <View
                style={[
                  styles.message,
                  isYou && styles.yours,
                  isYou ? { backgroundColor: colors.surface } : undefined,
                ]}
              >
                {!isYou &&
                item.role === MessageRole.USER &&
                (item.body || item.filenames.length > 0) ? (
                  <Text style={[styles.author, { color: colors.quiet }]}>{label}</Text>
                ) : null}
                {item.body ? (
                  <Text selectable style={[styles.body, { color: colors.ink }]}>
                    {item.body}
                  </Text>
                ) : null}
                {item.filenames.map((name, index) => (
                  <Text key={index} style={{ color: colors.ink }}>
                    Attachment: {name}
                  </Text>
                ))}
                {item.unconfirmed ? (
                  <Text style={{ color: colors.danger }}>Send unconfirmed</Text>
                ) : null}
                {item.work ? (
                  <WorkActivityRow
                    work={item.work}
                    selected={selectedWork?.id === item.work.id}
                    onPress={() => {
                      Keyboard.dismiss();
                      setSelectedWorkId(item.work?.id);
                    }}
                  />
                ) : null}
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
                  { backgroundColor: colors.surface, borderColor: colors.border },
                ]}
              >
                <TextInput
                  accessibilityLabel="Message"
                  placeholder="Message Reliant…"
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
                <View style={styles.composerActions}>
                  <NativeIconButton
                    name="plus"
                    label="Add attachment"
                    onPress={openAttachments}
                    disabled={sending || !canWrite}
                    tone="quiet"
                  />
                  <ComposerOptions
                    chat={current}
                    disabled={sending || !canConfigure}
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
                  <View style={styles.composerSpacer} />
                  {control ? (
                    <NativeIconButton
                      name={control === "stop" ? "stop.fill" : "play.fill"}
                      label={control === "stop" ? "Pause agent" : "Resume agent"}
                      hint={runBusy ? "Updating run" : undefined}
                      disabled={runBusy || sending || !canWrite}
                      onPress={() => void changeRun()}
                      tone={showSend && canSend ? "quiet" : "accent"}
                      size={15}
                    />
                  ) : null}
                  {showSend ? (
                    <NativeIconButton
                      name="arrow.up"
                      label={running ? "Queue message for the agent’s next turn" : "Send message"}
                      disabled={!canSend}
                      onPress={() => void send()}
                      tone="accent"
                    />
                  ) : null}
                </View>
              </View>
            </>
          )}
        </View>
      </View>
      {workDetails ? (
        workBesideChat ? (
          <View
            testID="work-activity-panel"
            style={[
              styles.workPanel,
              { backgroundColor: colors.background, borderColor: colors.border },
            ]}
          >
            {workDetails}
          </View>
        ) : (
          <Modal
            animationType={Platform.OS === "ios" ? "slide" : "fade"}
            presentationStyle="pageSheet"
            allowSwipeDismissal
            onRequestClose={closeWork}
          >
            <SafeAreaView
              testID="work-activity-sheet"
              style={[styles.workSheet, { backgroundColor: colors.background }]}
            >
              {workDetails}
            </SafeAreaView>
          </Modal>
        )
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  workspace: { flex: 1, minHeight: 0, flexDirection: "row" },
  conversation: { flex: 1, minWidth: 0 },
  workPanel: { width: 256, borderLeftWidth: StyleSheet.hairlineWidth },
  workSheet: { flex: 1 },
  transcript: {
    flexGrow: 1,
    justifyContent: "flex-end",
    paddingHorizontal: 20,
    paddingVertical: 18,
    gap: 24,
    width: "100%",
    maxWidth: 720,
    alignSelf: "center",
  },
  notice: { paddingHorizontal: 16, paddingVertical: 8, fontSize: 13 },
  empty: { transform: [{ scaleY: -1 }], textAlign: "center", padding: 24 },
  message: { paddingVertical: 2, maxWidth: "100%" },
  systemNote: { fontSize: 13, lineHeight: 19, paddingVertical: 4 },
  yours: {
    alignSelf: "flex-end",
    maxWidth: "90%",
    padding: 12,
    paddingVertical: 12,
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
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 22,
    padding: 3,
  },
  composerActions: { flexDirection: "row", alignItems: "center" },
  composerSpacer: { flex: 1 },
  input: {
    minHeight: 44,
    maxHeight: 136,
    paddingHorizontal: 12,
    paddingTop: 11,
    fontSize: 16,
    lineHeight: 22,
  },
});
