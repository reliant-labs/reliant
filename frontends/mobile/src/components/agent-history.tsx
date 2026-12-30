import { useState } from "react";
import { Pressable, SectionList, StyleSheet, Text, TextInput, View } from "react-native";
import { ChatActivity, type Chat } from "../gen/reliant/v1/chat_pb";
import { activityLabel, chatRecency, groupHistory } from "../lib/agent-history";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { NativeIcon } from "./native-icon";

export function AgentHistory({
  chats,
  selected,
  loading,
  fetching,
  failed,
  refresh,
  open,
  onNew,
}: {
  chats: Chat[];
  selected?: string;
  loading: boolean;
  fetching: boolean;
  failed: boolean;
  refresh: () => void;
  open: (chat: Chat) => void;
  onNew?: () => void;
}) {
  const c = usePalette();
  const [search, setSearch] = useState("");
  return (
    <View style={styles.history}>
      <SectionList
        sections={groupHistory(chats, search)}
        stickySectionHeadersEnabled={false}
        keyExtractor={(item) => item.id}
        keyboardShouldPersistTaps="handled"
        keyboardDismissMode="on-drag"
        refreshing={fetching && !loading}
        onRefresh={refresh}
        contentContainerStyle={styles.list}
        ListHeaderComponent={
          <View style={styles.searchArea}>
            <View style={[styles.searchField, { backgroundColor: c.surface }]}>
              <NativeIcon name="magnifyingglass" color={c.quiet} size={16} />
              <TextInput
                accessibilityLabel="Search recent chats"
                placeholder="Search recent chats"
                placeholderTextColor={c.quiet}
                value={search}
                onChangeText={setSearch}
                clearButtonMode="while-editing"
                autoCorrect={false}
                returnKeyType="search"
                style={[styles.search, { color: c.ink }]}
              />
            </View>
          </View>
        }
        ListEmptyComponent={
          <View style={styles.empty}>
            <Text style={[styles.emptyTitle, { color: c.ink }]}>
              {loading
                ? "Loading history…"
                : failed
                  ? "History unavailable"
                  : search.trim()
                    ? "No matching chats"
                    : onNew
                      ? "Your chats start here"
                      : "No recent chats"}
            </Text>
            {!loading && !failed && !search.trim() && onNew ? (
              <Text style={{ color: c.quiet }}>Start a chat and pick it up from any device.</Text>
            ) : null}
            {failed ? (
              <Action colors={c} label="Retry" onPress={refresh} />
            ) : !loading && !search.trim() && onNew ? (
              <Action colors={c} label="New chat" onPress={onNew} />
            ) : null}
          </View>
        }
        renderSectionHeader={({ section }) => (
          <Text accessibilityRole="header" style={[styles.section, { color: c.quiet }]}>
            {section.title}
          </Text>
        )}
        renderItem={({ item }) => {
          const active = item.id === selected;
          const status = activityLabel[item.activity];
          const time = chatRecency(item.lastActive || item.updatedAt);
          const tone =
            item.activity === ChatActivity.RUNNING
              ? c.success
              : item.activity === ChatActivity.ERROR
                ? c.danger
                : item.activity === ChatActivity.AWAITING_INPUT
                  ? c.attention
                  : c.quiet;
          return (
            <Pressable
              accessibilityRole="button"
              accessibilityState={{ selected: active }}
              onPress={() => open(item)}
              style={({ pressed }) => [
                styles.row,
                (active || pressed) && { backgroundColor: active ? c.selected : c.surface },
              ]}
            >
              <View style={styles.rowBody}>
                <Text numberOfLines={2} style={[styles.rowTitle, { color: c.ink }]}>
                  {item.title || "Untitled chat"}
                </Text>
                {status ? (
                  <View style={styles.meta}>
                    <View style={[styles.dot, { backgroundColor: tone }]} />
                    <Text style={[styles.caption, { color: tone }]}>{status}</Text>
                  </View>
                ) : null}
              </View>
              {time ? (
                <Text numberOfLines={1} style={[styles.time, { color: c.quiet }]}>
                  {time}
                </Text>
              ) : null}
            </Pressable>
          );
        }}
      />
    </View>
  );
}

const styles = StyleSheet.create({
  history: { flex: 1, minHeight: 0 },
  list: { paddingHorizontal: 10, paddingBottom: 16 },
  searchArea: { paddingHorizontal: 6, paddingTop: 8, paddingBottom: 12 },
  searchField: {
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    borderRadius: 12,
    paddingHorizontal: 12,
  },
  search: { flex: 1, minWidth: 0, minHeight: 44, fontSize: 16 },
  section: {
    paddingLeft: 11,
    paddingTop: 15,
    paddingBottom: 6,
    fontSize: 13,
    letterSpacing: 0.45,
    fontWeight: "600",
  },
  row: {
    minHeight: 48,
    paddingVertical: 10,
    paddingHorizontal: 11,
    borderRadius: 11,
    flexDirection: "row",
    alignItems: "flex-start",
    gap: 8,
  },
  rowBody: { flex: 1, minWidth: 0, gap: 3 },
  time: { maxWidth: "33%", fontSize: 11, paddingTop: 3, fontVariant: ["tabular-nums"] },
  rowTitle: { fontSize: 15, lineHeight: 21, fontWeight: "500" },
  meta: { flexDirection: "row", alignItems: "center", gap: 6 },
  dot: { width: 6, height: 6, borderRadius: 3 },
  caption: { fontSize: 13 },
  empty: { padding: 14, gap: 8, alignItems: "flex-start" },
  emptyTitle: { fontSize: 17, fontWeight: "600" },
});
