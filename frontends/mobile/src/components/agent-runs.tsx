import { useEffect, useState, useSyncExternalStore } from "react";
import type { ChatState } from "@reliantlabs/sdk/client";
import { ToolBodyMode } from "../gen/reliant/v1/chat_pb";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { chats, type openConversation } from "../lib/chats";
import { agentRunMessages, agentRuns } from "../lib/agent-runs";
import { usePalette } from "../lib/theme";
import { AgentMarkdown } from "./agent-markdown";

type Session = ReturnType<typeof openConversation>;

/** Reuse the chat stream and fetch only the selected spawn's authorized history. */
export function AgentRuns({
  session,
  rootWorkflowId,
}: {
  session: Session;
  rootWorkflowId?: string;
}) {
  const state = useSyncExternalStore(session.subscribe, session.getState);
  const connection = useSyncExternalStore(session.subscribe, session.getConnectionStatus);
  const colors = usePalette();
  const [selected, setSelected] = useState<string>();
  const rows = agentRuns(state, rootWorkflowId);
  const run = rows.find((item) => item.id === selected);
  const spawnId = run && run.id !== rows[0].id ? run.id : undefined;
  const [attempt, setAttempt] = useState(0);
  const [history, setHistory] = useState<{
    id: string;
    messages?: ChatState["messages"];
    error?: boolean;
    hasMore?: boolean;
  }>();
  useEffect(() => {
    if (!spawnId) return;
    const controller = new AbortController();
    void chats
      .listMessages(
        { chatId: session.chatId, threadId: spawnId, recent: 100, toolBodies: ToolBodyMode.STUB },
        { signal: controller.signal },
      )
      .then(
        (response) => {
          if (!controller.signal.aborted)
            setHistory({ id: spawnId, messages: response.messages, hasMore: response.hasMore });
        },
        () => {
          if (!controller.signal.aborted) setHistory({ id: spawnId, error: true });
        },
      );
    return () => controller.abort();
  }, [session, spawnId, attempt]);
  if (run) {
    const fetched = spawnId && history?.id === spawnId ? (history.messages ?? []) : [];
    const liveIds = new Set(state.messages.map((message) => message.id));
    const combined = {
      ...state,
      messages: [...fetched.filter((message) => !liveIds.has(message.id)), ...state.messages],
    };
    const messages = agentRunMessages(combined, run.id, rootWorkflowId);
    return (
      <View style={styles.list}>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Back to agent runs"
          onPress={() => setSelected(undefined)}
          style={styles.row}
        >
          <Text style={{ color: colors.action }}>‹ Agent runs</Text>
        </Pressable>
        <Text accessibilityRole="header" style={[styles.title, { color: colors.ink }]}>
          {run.title}
        </Text>
        {run.status ? <Text style={{ color: colors.quiet }}>{run.status}</Text> : null}
        <Text style={{ color: colors.quiet }}>
          {spawnId
            ? "Showing recent messages and live updates."
            : "Showing messages loaded in this conversation."}
        </Text>
        {spawnId &&
        (!history || history.id !== spawnId || (!history.messages && !history.error)) ? (
          <Text style={{ color: colors.quiet }}>Loading agent messages…</Text>
        ) : null}
        {spawnId && history?.id === spawnId && history.error ? (
          <Pressable
            accessibilityRole="button"
            onPress={() => {
              setHistory({ id: spawnId });
              setAttempt((value) => value + 1);
            }}
          >
            <Text style={{ color: colors.danger }}>
              Could not load agent messages. Tap to retry.
            </Text>
          </Pressable>
        ) : null}
        {spawnId && history?.id === spawnId && history.hasMore ? (
          <Text style={{ color: colors.quiet }}>Older messages are not shown.</Text>
        ) : null}
        {messages.length ? (
          messages.map((message) => (
            <View key={message.id} style={[styles.message, { borderColor: colors.border }]}>
              {message.markdown ? (
                <AgentMarkdown content={message.text} />
              ) : (
                <Text selectable style={{ color: colors.ink, lineHeight: 21 }}>
                  {message.text}
                </Text>
              )}
            </View>
          ))
        ) : !spawnId || (history?.id === spawnId && !!history.messages) ? (
          <Text style={{ color: colors.quiet }}>No loaded messages for this agent.</Text>
        ) : null}
      </View>
    );
  }
  return (
    <View style={styles.list}>
      {connection !== "connected" || state.syncPending ? (
        <Text style={{ color: colors.quiet }}>
          Agent statuses may be out of date while reconnecting.
        </Text>
      ) : null}
      {rows.map((item) => (
        <Pressable
          key={item.id}
          accessibilityRole="button"
          accessibilityLabel={`Inspect ${item.title}`}
          onPress={() => {
            setHistory(undefined);
            setSelected(item.id);
          }}
          style={[styles.row, { borderColor: colors.border }]}
        >
          <View style={{ flex: 1 }}>
            <Text style={[styles.title, { color: colors.ink }]}>{item.title}</Text>
            {item.status ? <Text style={{ color: colors.quiet }}>{item.status}</Text> : null}
          </View>
          <Text style={{ color: colors.quiet }}>›</Text>
        </Pressable>
      ))}
    </View>
  );
}

const styles = StyleSheet.create({
  list: { gap: 12 },
  row: {
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    borderBottomWidth: StyleSheet.hairlineWidth,
    paddingVertical: 8,
  },
  title: { fontSize: 16, fontWeight: "600" },
  message: { paddingVertical: 12, borderBottomWidth: StyleSheet.hairlineWidth, lineHeight: 21 },
});
