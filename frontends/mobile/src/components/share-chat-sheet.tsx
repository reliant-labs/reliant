import {
  canShareChat,
  SHARED_CHAT_DOES_NOT_SEE,
  SHARED_CHAT_SEES,
  shareChatWords,
} from "@reliantlabs/app-core/chat-sharing";
import { useQuery } from "@tanstack/react-query";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../gen/reliant/v1/common_pb";
import { chats } from "../lib/chats";
import { useLargeText } from "../lib/large-text";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";

/**
 * Who can read a chat, and the one button that changes it. Sharing is a
 * disclosure, so it says what members will and will not see first.
 */
export function ShareChatSheet({
  chat,
  orgName,
  onClose,
  onConfirm,
}: {
  /** The chat to share or stop sharing; none closes the sheet. */
  chat?: Chat;
  orgName?: string;
  onClose: () => void;
  onConfirm: (chat: Chat, orgName: string, shared: boolean) => void;
}) {
  const c = usePalette();
  const name = orgName || "your organization";
  const chatId = chat?.id;
  // The list can be behind, so the server says whether the chat is shared now.
  const current = useQuery({
    queryKey: ["chat-sharing", chatId],
    enabled: !!chatId,
    staleTime: 0,
    gcTime: 0,
    networkMode: "always",
    queryFn: async ({ signal }) => {
      const { chat: read } = await chats.getChat({ chatId }, { signal });
      if (!read || read.id !== chatId || !canShareChat(read)) throw new Error("Chat unavailable");
      return read;
    },
  });
  const known = current.isFetching ? undefined : current.data;
  const shared = known?.visibility === ResourceVisibility.ORG;
  const words = shareChatWords(name, shared);
  return (
    <ChatSheet
      visible={!!chat}
      onClose={onClose}
      title={known && !current.isError ? words.title : "Chat sharing"}
      rightAction={
        <Pressable accessibilityRole="button" onPress={onClose} style={styles.cancel}>
          <Text style={{ color: c.action }}>Cancel</Text>
        </Pressable>
      }
    >
      {!chat ? null : current.isFetching ? (
        <View style={styles.checking}>
          <ActivityIndicator size="small" color={c.action} />
          <Text style={[styles.body, styles.fill, { color: c.quiet }]}>
            Checking who can read this chat…
          </Text>
        </View>
      ) : current.isError || !known ? (
        <>
          <Text accessibilityRole="alert" style={[styles.body, { color: c.danger }]}>
            Couldn’t check who can read this chat. Nothing was changed.
          </Text>
          <Action label="Try again" colors={c} onPress={() => void current.refetch()} />
        </>
      ) : (
        <>
          <Text style={[styles.body, { color: c.ink }]}>{words.description}</Text>
          {shared ? null : (
            <View style={styles.lists}>
              <Disclosure title="Members can see" items={SHARED_CHAT_SEES} icon="checkmark" />
              <Disclosure
                title="Members cannot see"
                items={SHARED_CHAT_DOES_NOT_SEE}
                icon="xmark"
              />
            </View>
          )}
          {words.note ? <Text style={[styles.note, { color: c.quiet }]}>{words.note}</Text> : null}
          <Action
            label={words.confirm}
            prominent
            colors={c}
            onPress={() => onConfirm(known, name, !shared)}
          />
        </>
      )}
    </ChatSheet>
  );
}

function Disclosure({
  title,
  items,
  icon,
}: {
  title: string;
  items: readonly string[];
  icon: "checkmark" | "xmark";
}) {
  const c = usePalette();
  const largeText = useLargeText();
  return (
    // Side by side where the sheet is wide enough, one above the other on a phone.
    <View style={[styles.list, largeText ? styles.fullWidth : null, { borderColor: c.border }]}>
      <Text accessibilityRole="header" style={[styles.listTitle, { color: c.quiet }]}>
        {title}
      </Text>
      {items.map((item) => (
        <View key={item} style={styles.item}>
          <View style={styles.mark}>
            <NativeIcon name={icon} size={14} color={c.quiet} />
          </View>
          <Text style={[styles.body, styles.fill, { color: c.ink }]}>{item}</Text>
        </View>
      ))}
    </View>
  );
}

const styles = StyleSheet.create({
  cancel: { minWidth: 44, minHeight: 44, justifyContent: "center", alignItems: "center" },
  checking: { minHeight: 44, flexDirection: "row", alignItems: "center", gap: 10 },
  fill: { flex: 1, minWidth: 0 },
  body: { fontSize: 15, lineHeight: 21 },
  lists: { flexDirection: "row", flexWrap: "wrap", gap: 12, marginTop: 8 },
  list: {
    flexGrow: 1,
    flexBasis: 220,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 12,
    padding: 14,
    gap: 8,
  },
  fullWidth: { flexBasis: "100%" },
  listTitle: { fontSize: 13, fontWeight: "600" },
  item: { flexDirection: "row", gap: 10 },
  mark: { paddingTop: 4 },
  note: { fontSize: 13, lineHeight: 18, marginVertical: 8 },
});
