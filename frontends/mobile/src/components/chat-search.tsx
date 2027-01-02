import { Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import type { Chat } from "../gen/reliant/v1/chat_pb";
import { usePalette } from "../lib/theme";
import { TextField } from "./text-field";
import { ChatRow, type ChatMenuHandler } from "./workspace-sidebar";

export type ChatSearchProps = {
  query: string;
  onChange: (query: string) => void;
  chats: Chat[];
  open: (chat: Chat) => void;
  onCancel?: () => void;
  loading?: boolean;
  failed?: boolean;
  onRetry?: () => void;
  scopeLabel?: string;
  projectNames?: ReadonlyMap<string, string>;
  onMenu?: ChatMenuHandler;
};

export function ChatSearch({
  query,
  onChange,
  chats,
  open,
  onCancel,
  loading,
  failed,
  onRetry,
  scopeLabel,
  projectNames,
  onMenu,
}: ChatSearchProps) {
  const c = usePalette();
  return (
    <View style={[styles.root, { backgroundColor: c.background }]}>
      <View style={styles.toolbar}>
        <View style={styles.field}>
          <TextField
            icon="magnifyingglass"
            accessibilityLabel="Search chats"
            autoFocus
            value={query}
            onChangeText={onChange}
            placeholder="Search"
            clearButtonMode="while-editing"
            autoCorrect={false}
            returnKeyType="search"
          />
        </View>
        {onCancel ? (
          <Pressable accessibilityRole="button" onPress={onCancel} style={styles.cancel}>
            <Text style={{ color: c.action, fontSize: 16 }}>Cancel</Text>
          </Pressable>
        ) : null}
      </View>
      <ScrollView
        style={styles.scroll}
        contentContainerStyle={styles.content}
        keyboardShouldPersistTaps="handled"
        keyboardDismissMode="on-drag"
      >
        {scopeLabel ? <Text style={[styles.section, { color: c.quiet }]}>{scopeLabel}</Text> : null}
        <Text accessibilityRole="header" style={[styles.section, { color: c.quiet }]}>
          {query.trim() ? "Results" : "Recent chats"}
        </Text>
        {loading ? (
          <Text style={[styles.message, { color: c.quiet }]}>Searching chats…</Text>
        ) : failed ? (
          <View style={styles.message}>
            <Text style={{ color: c.quiet }}>Search unavailable</Text>
            {onRetry ? (
              <Pressable accessibilityRole="button" onPress={onRetry} style={styles.retry}>
                <Text style={{ color: c.action }}>Retry</Text>
              </Pressable>
            ) : null}
          </View>
        ) : chats.length === 0 ? (
          <Text style={[styles.message, { color: c.quiet }]}>
            {query.trim() ? "No matching chats" : "No recent chats"}
          </Text>
        ) : null}
        {!loading && !failed
          ? chats.map((chat) => (
              <ChatRow
                key={chat.id}
                chat={chat}
                open={open}
                onMenu={onMenu}
                projectName={projectNames?.get(chat.projectId)}
              />
            ))
          : null}
      </ScrollView>
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, minHeight: 0 },
  toolbar: {
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    paddingHorizontal: 16,
    paddingVertical: 8,
  },
  field: { flex: 1 },
  cancel: { minHeight: 44, justifyContent: "center", paddingHorizontal: 4 },
  scroll: { flex: 1, minHeight: 0 },
  content: { paddingHorizontal: 10, paddingBottom: 20 },
  section: {
    paddingHorizontal: 12,
    paddingTop: 12,
    paddingBottom: 6,
    fontSize: 13,
    fontWeight: "600",
  },
  message: { paddingHorizontal: 12, paddingVertical: 10 },
  retry: { minHeight: 44, justifyContent: "center" },
});
