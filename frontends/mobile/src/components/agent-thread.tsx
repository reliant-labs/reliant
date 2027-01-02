import { useCallback, useMemo, useSyncExternalStore, type ReactNode } from "react";
import { StyleSheet, Text, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import type { openConversation } from "../lib/chats";
import { useLargeText } from "../lib/large-text";
import { runControl } from "../lib/run-controls";
import { chatSpawns, isWorking, spawnIsLive, spawnLabel } from "../lib/spawn-activity";
import { usePalette } from "../lib/theme";
import type { TranscriptState } from "../lib/transcript-rows";
import { useAgentThreadHistory } from "../lib/agent-thread-history";
import type { AgentRef, OpenAgentThread } from "../lib/use-agent-threads";
import { useTranscriptRows } from "../lib/use-transcript-rows";
import { Action } from "./action";
import { NativeIconButton } from "./native-icon";
import { TranscriptList, type TranscriptNavigation } from "./transcript-list";

/** One sub-agent's conversation, over the chat it works for. It can be read, not written to. */
export function AgentThread({
  agent,
  parent,
  chat,
  session,
  readOnly,
  verified,
  unavailable,
  active,
  preservePositionOnResize,
  bottomInset = 0,
  trailingClearance = 0,
  onBack,
  onOpenThread,
  onNavigationChange,
  transcriptJumpControls,
}: {
  agent: AgentRef;
  /** The agent that started this one. Absent when the chat did. */
  parent?: AgentRef;
  chat: Chat;
  session: ReturnType<typeof openConversation>;
  readOnly: boolean;
  /** The server has said who this person is to the chat. */
  verified: boolean;
  /** The chat itself is gone, or no longer this person's to read. */
  unavailable: boolean;
  active: boolean;
  preservePositionOnResize: boolean;
  /** Screen below the thread, such as the tab bar’s. */
  bottomInset?: number;
  trailingClearance?: number;
  onBack: () => void;
  onOpenThread: OpenAgentThread;
  onNavigationChange?: (id: string, navigation: TranscriptNavigation | null) => void;
  transcriptJumpControls?: ReactNode;
}) {
  const c = usePalette();
  const largeText = useLargeText();
  const state = useSyncExternalStore(session.subscribe, session.getState);
  const connection = useSyncExternalStore(session.subscribe, session.getConnectionStatus);
  const streamError = useSyncExternalStore(session.subscribe, session.getError);
  const history = useAgentThreadHistory(session, agent.id);
  const gone = unavailable || history.status === "gone";
  const ready = history.status === "ready";
  const readable = !readOnly && !chat.viewerAccess;
  const ownerDetails = readable && verified;
  const runPaused = runControl(chat) === "resume";

  const { chatId, threads, workflowStatus, toolCalls, pendingQuestions, asyncQuestions } = state;
  const spawn = useMemo(
    () =>
      chatSpawns({ chatId, threads, workflowStatus }, runPaused).find(({ id }) => id === agent.id),
    [chatId, threads, workflowStatus, runPaused, agent.id],
  );
  const live = state.streaming[agent.id];
  const { messages, toolResults } = history;
  // The chat's own state, but this agent's messages: nothing said elsewhere in
  // the chat is rebuilt here, or shown.
  const threadState = useMemo(
    (): TranscriptState => ({
      chatId,
      messages,
      toolResults,
      streaming: ready && live ? { [agent.id]: live } : {},
      threads,
      toolCalls,
      workflowStatus,
      pendingQuestions,
      asyncQuestions,
    }),
    [
      chatId,
      messages,
      toolResults,
      ready,
      live,
      agent.id,
      threads,
      toolCalls,
      workflowStatus,
      pendingQuestions,
      asyncQuestions,
    ],
  );
  const rows = useTranscriptRows(threadState, chat, {
    ownerDetails,
    waits: ownerDetails && chat.accessLevel === undefined,
    runPaused,
    thread: agent.id,
  });
  const fetchBodies = useCallback(
    (ids: string[], options?: { signal?: AbortSignal }) =>
      session.fetchContentBlockBodies(ids, options),
    [session],
  );

  const name = spawn?.name ?? agent.name;
  const working = !!spawn && isWorking(spawn);
  const offline = connection !== "connected" || !!streamError;
  const line = (message: string, action?: ReactNode, danger = false) => (
    <View style={styles.line}>
      <Text
        accessibilityLiveRegion="polite"
        style={[styles.lineText, { color: danger ? c.danger : c.quiet }]}
      >
        {message}
      </Text>
      {action}
    </View>
  );
  const middle = (message: string, action?: ReactNode) => (
    <View style={styles.middle}>
      <Text accessibilityLiveRegion="polite" style={[styles.middleText, { color: c.quiet }]}>
        {message}
      </Text>
      {action}
    </View>
  );
  const nothingYet = chat.viewerAccess
    ? // Its tool calls are not listed for them, so it may well have worked.
      "There is nothing to show from this agent yet."
    : !spawn || spawnIsLive(spawn.status)
      ? "This agent is starting. What it writes will appear here."
      : spawn.status === "paused"
        ? "This agent was paused before it wrote anything."
        : "This agent ended without writing anything.";

  // At large sizes the note would take half a small screen from the messages,
  // so it goes above them: a thread opens at its latest.
  const noteScrolls = largeText && ready;
  const note = (
    <Text
      style={[
        styles.note,
        { color: c.quiet },
        noteScrolls ? null : { paddingBottom: 12 + bottomInset },
      ]}
    >
      {readable
        ? "Read-only for now. To steer this agent, message the main agent."
        : "Read-only conversation."}
    </Text>
  );

  return (
    <View style={styles.screen}>
      <View
        style={[
          styles.header,
          { borderColor: c.border },
          trailingClearance ? { paddingRight: 14 + trailingClearance } : null,
        ]}
      >
        <NativeIconButton
          name="chevron.left"
          label={`Back to ${parent?.name ?? "the chat"}`}
          onPress={onBack}
        />
        <View style={styles.heading}>
          <Text
            accessibilityRole="header"
            numberOfLines={largeText ? 2 : 1}
            style={[styles.title, { color: c.ink }]}
          >
            {name}
          </Text>
          <Text numberOfLines={largeText ? 2 : 1} style={[styles.subtitle, { color: c.quiet }]}>
            {[spawn && spawnLabel(spawn), parent && `Started by ${parent.name}`]
              .filter(Boolean)
              .join(" · ")}
          </Text>
        </View>
      </View>
      {gone ? (
        middle("This agent’s thread is no longer available.")
      ) : (
        <>
          {offline
            ? line(
                "Reconnecting to chat…",
                (connection === "error" || connection === "disconnected") &&
                  session.canReconnect() ? (
                  <Action label="Retry connection" colors={c} onPress={() => session.reconnect()} />
                ) : null,
              )
            : history.stale
              ? line(
                  "Some messages may be missing.",
                  <Action label="Load again" colors={c} onPress={history.retry} />,
                  true,
                )
              : null}
          {ready ? (
            <View style={styles.list}>
              <TranscriptList
                id={agent.id}
                rows={rows}
                chat={chat}
                running={working}
                runLabel={working && rows.length ? spawn.activity : undefined}
                active={active}
                preservePositionOnResize={preservePositionOnResize}
                bottomInset={noteScrolls ? bottomInset : 0}
                fetchBodies={ownerDetails ? fetchBodies : undefined}
                older={
                  history.hasMore
                    ? {
                        load: history.loadOlder,
                        loading: history.loadingOlder,
                        failed: history.olderFailed,
                      }
                    : undefined
                }
                empty={
                  <Text style={[styles.middleText, styles.empty, { color: c.quiet }]}>
                    {history.hasMore ? "Nothing to show from its latest steps." : nothingYet}
                  </Text>
                }
                header={noteScrolls ? note : undefined}
                onOpenThread={onOpenThread}
                onNavigationChange={onNavigationChange}
              />
              {transcriptJumpControls ? (
                <View
                  pointerEvents="box-none"
                  style={[styles.jumps, { bottom: noteScrolls ? bottomInset : 0 }]}
                >
                  {transcriptJumpControls}
                </View>
              ) : null}
            </View>
          ) : history.status === "failed" ? (
            middle(
              "Couldn’t load this agent’s messages.",
              <Action label="Try again" colors={c} onPress={history.retry} />,
            )
          ) : (
            middle("Loading messages…")
          )}
          {noteScrolls ? null : note}
        </>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  screen: { flex: 1, minWidth: 0, minHeight: 0 },
  header: {
    minHeight: 60,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    paddingHorizontal: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  heading: { flex: 1, minWidth: 0, paddingVertical: 6 },
  title: { fontSize: 17, fontWeight: "600" },
  subtitle: { fontSize: 12, marginTop: 2 },
  list: { flex: 1, minHeight: 0 },
  jumps: { position: "absolute", left: 0, right: 0, alignItems: "center" },
  line: {
    minHeight: 34,
    flexDirection: "row",
    alignItems: "center",
    flexWrap: "wrap",
    paddingHorizontal: 16,
  },
  lineText: { flex: 1, minWidth: 140, paddingVertical: 6, fontSize: 13 },
  middle: { flex: 1, alignItems: "center", justifyContent: "center", gap: 8, padding: 24 },
  middleText: { textAlign: "center", fontSize: 15, lineHeight: 21 },
  empty: { padding: 24 },
  note: {
    width: "100%",
    maxWidth: 752,
    alignSelf: "center",
    paddingHorizontal: 16,
    paddingTop: 10,
    paddingBottom: 12,
    fontSize: 13,
    lineHeight: 18,
  },
});
