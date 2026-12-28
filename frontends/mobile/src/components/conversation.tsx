import { useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { FlatList, Pressable, StyleSheet, Text, TextInput, View } from "react-native";

import { ContentBlockType, MessageRole } from "../gen/reliant/v1/chat_pb";
import { openConversation } from "../lib/chats";
import { usePalette } from "../lib/theme";

export function Conversation({ chatId }: { chatId: string }) {
  const [session, setSession] = useState<ReturnType<typeof openConversation>>();
  useEffect(() => {
    const next = openConversation(chatId).start();
    setSession(next);
    return () => next.close();
  }, [chatId]);
  return session?.chatId === chatId ? <Transcript session={session} /> : null;
}

function Transcript({ session }: { session: ReturnType<typeof openConversation> }) {
  const colors = usePalette();
  const state = useSyncExternalStore(session.subscribe, session.getState);
  const status = useSyncExternalStore(session.subscribe, session.getConnectionStatus);
  const error = useSyncExternalStore(session.subscribe, session.getError);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState("");

  const messages = useMemo(() => {
    const saved = new Set(state.messages.map(({ id }) => id));
    return [...state.messages, ...Object.values(state.streaming).filter(({ id }) => !saved.has(id))]
      .filter(({ role }) => role === MessageRole.USER || role === MessageRole.ASSISTANT)
      .flatMap((message) => {
        const body = message.contentBlocks
          .filter(({ type }) => type === ContentBlockType.TEXT)
          .map(({ content }) => content ?? "")
          .join("\n\n");
        return body ? [{ ...message, body }] : [];
      })
      .reverse();
  }, [state.messages, state.streaming]);

  async function send() {
    const body = text.trim();
    if (!body || sending) return;
    setSending(true);
    setSendError("");
    try {
      await session.send(body);
      setText((current) => (current.trim() === body ? "" : current));
    } catch {
      setSendError("Message not sent. Try again.");
    } finally {
      setSending(false);
    }
  }

  return (
    <View style={styles.conversation}>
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
          return (
            <View
              style={[
                styles.message,
                isYou && styles.yours,
                isYou ? { backgroundColor: colors.surface } : undefined,
              ]}
            >
              <Text style={[styles.author, { color: colors.quiet }]}>{label}</Text>
              <Text selectable style={[styles.body, { color: colors.ink }]}>
                {item.body}
              </Text>
            </View>
          );
        }}
      />
      <View style={[styles.footer, { borderColor: colors.border }]}>
        {sendError ? (
          <Text accessibilityRole="alert" style={{ color: colors.danger }}>
            {sendError}
          </Text>
        ) : null}
        <View style={styles.composer}>
          <TextInput
            accessibilityLabel="Message"
            placeholder="Message the agent"
            placeholderTextColor={colors.quiet}
            multiline
            value={text}
            onChangeText={setText}
            style={[styles.input, { color: colors.ink, backgroundColor: colors.surface }]}
          />
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Send message"
            disabled={!text.trim() || sending}
            onPress={() => void send()}
            style={[
              styles.button,
              { backgroundColor: colors.action, opacity: !text.trim() || sending ? 0.5 : 1 },
            ]}
          >
            <Text style={styles.buttonText}>{sending ? "…" : "↑"}</Text>
          </Pressable>
        </View>
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  conversation: { flex: 1 },
  transcript: { padding: 16, gap: 14, width: "100%", maxWidth: 760, alignSelf: "center" },
  notice: { paddingHorizontal: 16, paddingVertical: 8, fontSize: 13 },
  empty: { transform: [{ scaleY: -1 }], textAlign: "center", padding: 24 },
  message: { paddingVertical: 4, maxWidth: "100%" },
  yours: {
    alignSelf: "flex-end",
    maxWidth: "90%",
    padding: 12,
    paddingVertical: 12,
    borderRadius: 16,
  },
  author: { fontSize: 12, fontWeight: "600", marginBottom: 3 },
  body: { fontSize: 16, lineHeight: 24 },
  footer: { borderTopWidth: StyleSheet.hairlineWidth, padding: 10, gap: 6 },
  composer: {
    flexDirection: "row",
    alignItems: "flex-end",
    gap: 8,
    width: "100%",
    maxWidth: 760,
    alignSelf: "center",
  },
  input: { flex: 1, minHeight: 44, maxHeight: 136, padding: 11, borderRadius: 14, fontSize: 16 },
  button: {
    width: 44,
    height: 44,
    alignItems: "center",
    justifyContent: "center",
    borderRadius: 14,
  },
  buttonText: { color: "#fff", fontSize: 24, fontWeight: "600" },
});
