import { useQuery, useQueryClient } from "@tanstack/react-query";
import * as Notifications from "expo-notifications";
import { useState } from "react";
import {
  ActivityIndicator,
  FlatList,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  View,
} from "react-native";
import { inbox } from "../lib/chats";
import { describeInboxItem, type ReviewFocus } from "../lib/inbox-item";
import { usePalette } from "../lib/theme";
import { usePollInterval } from "../shell/context";
import { Action } from "./action";
import { NativeIcon } from "./native-icon";

export function useChatInbox(enabled = true, orgId?: string) {
  const poll = usePollInterval(15_000);
  return useQuery({
    queryKey: ["chat-inbox"],
    enabled,
    queryFn: ({ signal }) => inbox.listInbox({ orgId, limit: 60 }, { signal }),
    refetchOnWindowFocus: true,
    refetchInterval: poll,
  });
}

export function ChatInbox({
  openChat,
  query,
}: {
  openChat: (id: string, focus?: ReviewFocus) => void;
  query: ReturnType<typeof useChatInbox>;
}) {
  const colors = usePalette();
  const items = query.data?.items.filter((item) => !!item.chatId) ?? [];
  return (
    <View style={styles.shell}>
      <FlatList
        contentContainerStyle={styles.list}
        data={items}
        keyExtractor={(item) => item.itemId}
        refreshing={query.isRefetching}
        onRefresh={() => void query.refetch()}
        ListHeaderComponent={
          items.length ? (
            <Text accessibilityRole="header" style={[styles.heading, { color: colors.quiet }]}>
              Needs attention
            </Text>
          ) : undefined
        }
        ListFooterComponent={
          __DEV__ && Platform.OS === "ios" ? DevNotificationPermission : undefined
        }
        ItemSeparatorComponent={() => (
          <View style={[styles.separator, { backgroundColor: colors.border }]} />
        )}
        ListEmptyComponent={
          query.isPending ? (
            <ActivityIndicator
              accessibilityLabel="Loading inbox"
              color={colors.quiet}
              style={styles.loading}
            />
          ) : (
            <View style={styles.emptyState}>
              <View style={[styles.emptyIcon, { backgroundColor: colors.surface }]}>
                <NativeIcon
                  name={query.isError ? "exclamationmark.circle" : "tray"}
                  color={colors.quiet}
                  size={24}
                />
              </View>
              <Text style={[styles.emptyTitle, { color: colors.ink }]}>
                {query.isError ? "Inbox unavailable" : "You’re all caught up"}
              </Text>
              <Text style={[styles.emptyCopy, { color: colors.quiet }]}>
                {query.isError
                  ? "Try again to see what needs your attention."
                  : "Questions and approvals from your chats will appear here."}
              </Text>
              {query.isError ? (
                <Action label="Retry" colors={colors} onPress={() => void query.refetch()} />
              ) : null}
            </View>
          )
        }
        renderItem={({ item }) => {
          const row = describeInboxItem(item);
          return (
            <Pressable
              onPress={() => openChat(item.chatId, row.focus)}
              accessibilityRole="button"
              accessibilityLabel={[row.action, row.title, row.detail].filter(Boolean).join(", ")}
              style={({ pressed }) => [
                styles.row,
                { backgroundColor: pressed ? colors.selected : colors.background },
              ]}
            >
              <View
                style={[
                  styles.kindIcon,
                  { backgroundColor: row.focus ? colors.attentionSurface : colors.surface },
                ]}
              >
                <NativeIcon
                  name={row.icon}
                  size={17}
                  color={row.focus ? colors.attention : colors.quiet}
                />
              </View>
              <View style={styles.rowBody}>
                <Text style={[styles.kind, { color: row.focus ? colors.attention : colors.quiet }]}>
                  {row.action}
                </Text>
                <Text numberOfLines={2} style={[styles.title, { color: colors.ink }]}>
                  {row.title}
                </Text>
                {row.detail ? (
                  <Text numberOfLines={1} style={[styles.detail, { color: colors.quiet }]}>
                    {row.detail}
                  </Text>
                ) : null}
              </View>
              <NativeIcon name="chevron.right" size={12} color={colors.quiet} />
            </Pressable>
          );
        }}
      />
    </View>
  );
}

// The shipped UI must not offer an opt-in until a remote sender exists.
const DevNotificationPermission = __DEV__
  ? function DevNotificationPermission() {
      const colors = usePalette();
      const client = useQueryClient();
      const key = ["local-notification-permission"];
      const permission = useQuery({ queryKey: key, queryFn: Notifications.getPermissionsAsync });
      const [error, setError] = useState(false);
      if (permission.data?.granted) return null;
      return (
        <View style={styles.empty}>
          <Action
            label="Allow simulator notifications"
            colors={colors}
            onPress={() => {
              setError(false);
              void Notifications.requestPermissionsAsync()
                .then((result) => {
                  client.setQueryData(key, result);
                  setError(!result.granted);
                })
                .catch(() => setError(true));
            }}
          />
          {error ? (
            <Text accessibilityRole="alert" style={{ color: colors.danger }}>
              Notifications are off. Change this in Settings to test taps.
            </Text>
          ) : null}
        </View>
      );
    }
  : undefined;

const styles = StyleSheet.create({
  shell: { flex: 1, minHeight: 0 },
  heading: {
    paddingHorizontal: 6,
    paddingTop: 12,
    paddingBottom: 8,
    fontSize: 13,
    fontWeight: "600",
  },
  list: { paddingHorizontal: 16, paddingBottom: 14 },
  empty: { padding: 8, gap: 6, alignItems: "flex-start" },
  loading: { marginTop: 48 },
  emptyState: {
    alignItems: "center",
    gap: 8,
    paddingHorizontal: 16,
    paddingTop: 52,
    paddingBottom: 24,
  },
  emptyIcon: {
    width: 52,
    height: 52,
    borderRadius: 26,
    alignItems: "center",
    justifyContent: "center",
    marginBottom: 5,
  },
  emptyTitle: { fontSize: 17, fontWeight: "600", textAlign: "center" },
  emptyCopy: { fontSize: 14, lineHeight: 19, textAlign: "center" },
  row: {
    borderRadius: 12,
    minHeight: 70,
    flexDirection: "row",
    alignItems: "center",
    paddingHorizontal: 12,
    paddingVertical: 10,
    gap: 10,
  },
  rowBody: { flex: 1, minWidth: 0, gap: 3 },
  separator: { marginLeft: 56, height: StyleSheet.hairlineWidth },
  kindIcon: {
    width: 34,
    height: 34,
    borderRadius: 9,
    alignItems: "center",
    justifyContent: "center",
  },
  kind: { fontSize: 12, fontWeight: "600" },
  title: { fontSize: 15, fontWeight: "600" },
  detail: { fontSize: 13 },
});
