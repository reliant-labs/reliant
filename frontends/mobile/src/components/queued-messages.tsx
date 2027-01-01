import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AppState, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import { AgentMessageKind } from "../gen/reliant/v1/chat_pb";
import { chats } from "../lib/chats";
import { useLargeText } from "../lib/large-text";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { usePollInterval } from "../shell/context";
import { NativeIcon } from "./native-icon";

type QueuedMessage = Awaited<ReturnType<typeof chats.listQueuedAgentMessages>>["messages"][number];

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
  const interrupt = () =>
    void act("interrupt", async () => {
      const result = await chats.interruptThread({ chatId, threadId }, { timeoutMs: 15_000 });
      if (result.undeliverableToolCalls.length) {
        setError(
          "The agent was interrupted, but some tool calls could not be stopped. Check the run status.",
        );
      }
    });
  const cancel = (messageId: string) =>
    void act(messageId, async () => {
      const result = await chats.cancelQueuedAgentMessage(
        { chatId, messageId },
        { timeoutMs: 15_000 },
      );
      if (result.success) {
        client.setQueryData(
          key,
          (previous: typeof query.data) =>
            previous && {
              ...previous,
              messages: previous.messages.filter((m) => m.id !== messageId),
            },
        );
      } else {
        setError(result.message || "Already delivered to the agent — too late to cancel.");
      }
    });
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
      {pending.length > 0 ? (
        <QueueStrip
          pending={pending}
          busy={busy}
          onInterrupt={running ? interrupt : undefined}
          onCancel={cancel}
        />
      ) : null}
    </View>
  );
}

function attachmentCount({ attachments }: QueuedMessage) {
  const count = attachments.length;
  return count ? `${count} attachment${count === 1 ? "" : "s"}` : "";
}

function messageText(message: QueuedMessage) {
  const author = message.authorUserId ? `${message.authorName || "A member"}: ` : "";
  return `${author}${message.body || attachmentCount(message)}`;
}

/**
 * One line above the message box, whatever is queued: the transcript keeps the
 * screen. Tapping it opens the full messages. Mounted only while something is
 * queued, so each new queue starts folded.
 */
function QueueStrip({
  pending,
  busy,
  onInterrupt,
  onCancel,
}: {
  pending: readonly QueuedMessage[];
  busy: string;
  /** Undefined while the agent is idle: there is no work to stop. */
  onInterrupt?: () => void;
  onCancel: (messageId: string) => void;
}) {
  const c = usePalette();
  const largeText = useLargeText();
  const [open, setOpen] = useState(false);
  const first = pending[0];
  const many = pending.length > 1;
  const count = `${pending.length} queued`;
  const summary = open ? count : many ? `${count} · ${messageText(first)}` : messageText(first);
  const cancelButton = (message: QueuedMessage) => (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`Cancel queued message: ${messageText(message)}`}
      accessibilityState={{ disabled: !!busy }}
      disabled={!!busy}
      onPress={() => onCancel(message.id)}
      style={({ pressed }) => [styles.cancel, { opacity: busy ? 0.5 : pressed ? 0.6 : 1 }]}
    >
      <NativeIcon name="xmark" size={13} color={c.quiet} />
    </Pressable>
  );
  return (
    <View testID="queued-messages" style={[styles.strip, { borderColor: c.border }]}>
      <View style={styles.bar}>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={
            many ? `${pending.length} messages queued` : `Queued: ${messageText(first)}`
          }
          accessibilityHint={open ? "Folds the queue" : "Shows the full text"}
          accessibilityState={{ expanded: open }}
          onPress={() => setOpen((value) => !value)}
          style={[styles.summary, largeText && styles.summaryStacked]}
        >
          <NativeIcon name="clock" size={14} color={c.quiet} />
          <Text numberOfLines={1} style={[styles.summaryText, { color: c.ink }]}>
            {summary}
          </Text>
          {!open && first.body && pending.some((message) => message.attachments.length) ? (
            <NativeIcon name="paperclip" size={13} color={c.quiet} />
          ) : null}
          <NativeIcon name={open ? "chevron.down" : "chevron.right"} size={11} color={c.quiet} />
        </Pressable>
        {onInterrupt ? (
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Interrupt and send now"
            accessibilityHint="Stops the agent’s current work so it reads all queued messages now"
            accessibilityState={{ disabled: !!busy }}
            disabled={!!busy}
            onPress={onInterrupt}
            style={({ pressed }) => [styles.interrupt, { opacity: busy ? 0.5 : pressed ? 0.6 : 1 }]}
          >
            <Text style={[styles.interruptText, { color: c.action }]}>
              {busy === "interrupt" ? "Interrupting…" : "Interrupt"}
            </Text>
          </Pressable>
        ) : null}
        {!many && !open ? cancelButton(first) : null}
      </View>
      {open ? (
        <ScrollView style={styles.list}>
          {pending.map((message) => (
            <View key={message.id} style={[styles.row, { borderColor: c.border }]}>
              <View style={styles.body}>
                <Text style={[styles.summaryText, { color: c.ink }]}>{messageText(message)}</Text>
                {message.body && message.attachments.length ? (
                  <Text style={[styles.note, { color: c.quiet }]}>{attachmentCount(message)}</Text>
                ) : null}
              </View>
              {cancelButton(message)}
            </View>
          ))}
          {onInterrupt ? (
            <Text style={[styles.note, styles.explanation, { color: c.quiet }]}>
              The agent reads these on its next step. Interrupt stops its current work so it reads
              them now.
            </Text>
          ) : null}
        </ScrollView>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  container: { width: "100%", maxWidth: 720, alignSelf: "center" },
  strip: { borderWidth: 1, borderStyle: "dashed", borderRadius: 12, marginBottom: 4 },
  bar: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", justifyContent: "flex-end" },
  summary: {
    flexGrow: 1,
    flexShrink: 1,
    flexBasis: 0,
    minWidth: 0,
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    paddingLeft: 12,
    paddingRight: 4,
  },
  // At large text sizes the buttons wrap under the message, not into its width.
  // Yoga gives a row's only shrinking and growing child a basis of 0, which
  // would never wrap, so this one does not shrink.
  summaryStacked: { flexBasis: "100%", flexShrink: 0 },
  summaryText: { flexShrink: 1, fontSize: 14 },
  interrupt: { minHeight: 44, justifyContent: "center", paddingHorizontal: 8 },
  interruptText: { fontSize: 14, fontWeight: "600" },
  cancel: { width: 44, minHeight: 44, alignItems: "center", justifyContent: "center" },
  list: { maxHeight: 180 },
  row: {
    flexDirection: "row",
    alignItems: "flex-start",
    borderTopWidth: StyleSheet.hairlineWidth,
    paddingLeft: 12,
  },
  body: { flex: 1, gap: 2, paddingVertical: 12 },
  note: { fontSize: 13 },
  explanation: { paddingHorizontal: 12, paddingBottom: 10 },
});
