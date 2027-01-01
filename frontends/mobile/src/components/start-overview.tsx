import { navigation } from "@reliantlabs/app-core/navigation";
import type { ReactNode } from "react";
import { ScrollView, StyleSheet, Text, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import type { ReviewFocus } from "../lib/inbox-item";
import { orderedChats } from "../lib/sidebar-grouping";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { InboxRow, type useChatInbox } from "./inbox";
import { ChatRow } from "./workspace-sidebar";

/** A few rows of each: the full lists are one tap away. */
const ROWS = 3;

/**
 * What the start screen shows above the message box: what is waiting on the
 * person, then recent chats. Undefined when there is nothing to show, so the
 * screen stays as it is with no chats.
 */
export function useStartOverview({
  inbox,
  recent,
  chats,
  projectNames,
  sidebarVisible,
  openChat,
  openInboxItem,
  openInbox,
  openChats,
}: {
  inbox: Pick<ReturnType<typeof useChatInbox>, "data" | "isError" | "refetch">;
  recent: { data?: unknown; isError: boolean; refetch: () => unknown };
  /** The chats the sidebar lists. */
  chats: readonly Chat[];
  projectNames: ReadonlyMap<string, string>;
  /** The sidebar is beside this screen, already listing the recent chats. */
  sidebarVisible: boolean;
  openChat: (chat: Chat) => void;
  openInboxItem: (chatId: string, focus?: ReviewFocus) => void;
  openInbox: () => void;
  openChats: () => void;
}): ReactNode {
  const c = usePalette();
  const items = inbox.data?.items.filter((item) => item.chatId) ?? [];
  // One row per chat, its first in the Inbox's own order.
  const waiting = items
    .filter((item, at) => items.findIndex((other) => other.chatId === item.chatId) === at)
    .slice(0, ROWS);
  const shown = new Set(waiting.map((item) => item.chatId));
  const latest = sidebarVisible
    ? []
    : orderedChats(chats.filter((chat) => !shown.has(chat.id))).slice(0, ROWS);
  // A failed refresh keeps what it had. The sidebar reports its own list.
  const inboxFailed = inbox.isError && !inbox.data;
  const recentFailed = !sidebarVisible && recent.isError && !recent.data;
  if (!waiting.length && !latest.length && !inboxFailed && !recentFailed) return undefined;

  const heading = (label: string) => (
    <Text accessibilityRole="header" style={[styles.heading, { color: c.quiet }]}>
      {label}
    </Text>
  );
  return (
    <ScrollView
      style={styles.scroll}
      contentContainerStyle={styles.content}
      keyboardShouldPersistTaps="handled"
      keyboardDismissMode="on-drag"
    >
      {waiting.length ? (
        <View>
          {heading("Needs attention")}
          {waiting.map((item) => (
            <InboxRow key={item.itemId} item={item} openChat={openInboxItem} />
          ))}
          <View style={styles.more}>
            <Action
              colors={c}
              label={
                items.length > waiting.length
                  ? `See all in ${navigation.inbox.label} (${items.length})`
                  : `Open ${navigation.inbox.label}`
              }
              onPress={openInbox}
            />
          </View>
        </View>
      ) : null}
      {latest.length ? (
        <View>
          {heading(`Recent ${navigation.chats.label.toLowerCase()}`)}
          {latest.map((chat) => (
            <ChatRow
              key={chat.id}
              chat={chat}
              open={openChat}
              titleLines={2}
              projectName={chat.generalChat ? undefined : projectNames.get(chat.projectId)}
            />
          ))}
          <View style={styles.more}>
            <Action colors={c} label="See all chats" onPress={openChats} />
          </View>
        </View>
      ) : null}
      {inboxFailed || recentFailed ? (
        <View style={styles.failed}>
          <Text style={{ color: c.quiet }}>Some chats couldn’t load.</Text>
          <Action
            colors={c}
            label="Retry"
            onPress={() => {
              if (inboxFailed) void inbox.refetch();
              if (recentFailed) void recent.refetch();
            }}
          />
        </View>
      ) : null}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  scroll: { flex: 1, minHeight: 0 },
  content: { paddingHorizontal: 16, paddingTop: 8, paddingBottom: 8, gap: 12 },
  heading: { paddingHorizontal: 12, paddingTop: 8, paddingBottom: 4, fontSize: 13, fontWeight: "600" },
  more: { alignSelf: "flex-start", maxWidth: "100%" },
  failed: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", gap: 4, paddingHorizontal: 12 },
});
