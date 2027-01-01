import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AppState, ScrollView, StyleSheet, Text, View } from "react-native";
import { AgentMessageKind } from "../gen/reliant/v1/chat_pb";
import { chats } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { usePollInterval } from "../shell/context";

/** The mailbox is authoritative: queued messages are not transcript entries yet. */
export function QueuedMessages({
  chatId,
  threadId,
  enabled,
  running,
  status,
  messages,
  onChanged,
}: {
  chatId: string;
  threadId: string;
  enabled: boolean;
  running: boolean;
  status: string;
  messages: unknown;
  onChanged: () => void;
}) {
  const colors = usePalette();
  const client = useQueryClient();
  const key = useMemo(() => ["agent-mailbox", chatId, threadId], [chatId, threadId]);
  const [busy, setBusy] = useState("");
  const busyRef = useRef(false);
  const [error, setError] = useState("");
  const poll = usePollInterval(60_000);
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      chats.listQueuedAgentMessages({ chatId, threadId }, { signal, timeoutMs: 15_000 }),
    networkMode: "always",
    enabled: enabled && !!threadId,
    refetchInterval: enabled && threadId && running ? poll : false,
    refetchOnWindowFocus: "always",
  });
  const refresh = async () => {
    // Discard a read begun before the change; it cannot establish current state.
    await client.cancelQueries({ queryKey: key });
    await client.invalidateQueries({ queryKey: key });
  };
  useEffect(() => {
    if (enabled && threadId && status === "connected") void refresh();
    // Transcript changes include the messages produced when the mailbox drains.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, status, messages, running, key]);
  useEffect(() => {
    const listener = AppState.addEventListener("change", (state) => {
      if (enabled && threadId && state === "active") void refresh();
    });
    return () => listener.remove();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, key]);

  async function act(id: string, work: () => Promise<void>) {
    if (busyRef.current) return;
    busyRef.current = true;
    setBusy(id);
    setError("");
    try {
      await client.cancelQueries({ queryKey: key });
      await work();
    } catch {
      setError("Couldn’t update the queue. Check its status and try again.");
    } finally {
      await refresh();
      onChanged();
      busyRef.current = false;
      setBusy("");
    }
  }
  const pending = enabled
    ? (query.data?.messages ?? []).filter((m) => m.senderKind === AgentMessageKind.HUMAN_MESSAGE)
    : [];
  if (!enabled) return null;
  return (
    <View style={styles.container}>
      {query.isError ? (
        <View>
          <Text accessibilityRole="alert" style={{ color: colors.danger }}>
            Couldn’t load queued messages.
          </Text>
          <Action label="Retry loading queue" colors={colors} onPress={() => void refresh()} />
        </View>
      ) : null}
      {error ? (
        <Text accessibilityRole="alert" style={{ color: colors.danger }}>
          {error}
        </Text>
      ) : null}
      {pending.length > 0 && running ? (
        <View>
          <Text style={{ color: colors.quiet }}>
            Stop the agent’s current work so it reads all queued messages now.
          </Text>
          <Action
            label={busy === "interrupt" ? "Interrupting…" : "Interrupt & send now"}
            colors={colors}
            disabled={!!busy}
            onPress={() =>
              void act("interrupt", async () => {
                const result = await chats.interruptThread(
                  { chatId, threadId },
                  { timeoutMs: 15_000 },
                );
                if (result.undeliverableToolCalls.length) {
                  setError(
                    "The agent was interrupted, but some tool calls could not be stopped. Check the run status.",
                  );
                }
              })
            }
          />
        </View>
      ) : null}
      {pending.length > 0 ? (
        <ScrollView style={styles.list}>
          {pending.map((message) => (
            <View key={message.id} style={[styles.row, { borderColor: colors.border }]}>
              <View style={styles.body}>
                <Text numberOfLines={3} style={{ color: colors.ink }}>
                  {message.authorUserId ? `${message.authorName || "A member"}: ` : ""}
                  {message.body}
                </Text>
                <Text style={{ color: colors.quiet }}>
                  Queued for the agent
                  {message.attachments.length
                    ? ` · ${message.attachments.length} attachment(s)`
                    : ""}
                </Text>
              </View>
              <Action
                label="Cancel"
                colors={colors}
                disabled={!!busy}
                onPress={() =>
                  void act(message.id, async () => {
                    const result = await chats.cancelQueuedAgentMessage(
                      {
                        chatId,
                        messageId: message.id,
                      },
                      { timeoutMs: 15_000 },
                    );
                    if (result.success) {
                      client.setQueryData(
                        key,
                        (previous: typeof query.data) =>
                          previous && {
                            ...previous,
                            messages: previous.messages.filter((m) => m.id !== message.id),
                          },
                      );
                    } else {
                      setError(
                        result.message || "Already delivered to the agent — too late to cancel.",
                      );
                    }
                  })
                }
              />
            </View>
          ))}
        </ScrollView>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  container: { width: "100%", maxWidth: 720, alignSelf: "center" },
  list: { maxHeight: 180 },
  row: {
    flexDirection: "row",
    alignItems: "center",
    borderWidth: 1,
    borderStyle: "dashed",
    borderRadius: 10,
    paddingHorizontal: 10,
    marginBottom: 4,
  },
  body: { flex: 1, gap: 3, paddingVertical: 8 },
});
