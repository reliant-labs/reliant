import { useQuery, useQueryClient } from "@tanstack/react-query";
import { randomUUID } from "expo-crypto";
import { useState } from "react";
import {
  FlatList,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  View,
  useWindowDimensions,
} from "react-native";
import { SafeAreaView, useSafeAreaInsets } from "react-native-safe-area-context";

import { Conversation } from "../src/components/conversation";
import { ChatActivity, MessageRole, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { useAuth } from "../src/lib/auth/use-auth";
import { chatLayout } from "../src/lib/chat-layout";
import { chats, projects } from "../src/lib/chats";
import { usePalette, type Palette } from "../src/lib/theme";

const activityLabel: Partial<Record<ChatActivity, string>> = {
  [ChatActivity.RUNNING]: "Running",
  [ChatActivity.AWAITING_INPUT]: "Needs your input",
  [ChatActivity.ERROR]: "Run failed",
  [ChatActivity.PAUSED]: "Paused",
  [ChatActivity.WAITING_FOR_DAEMON]: "Waiting for machine",
  [ChatActivity.QUEUED_FOR_MACHINE]: "Queued for machine",
  [ChatActivity.WAITING_FOR_USAGE_LIMIT]: "Waiting for usage limit",
};

function Action({
  label,
  onPress,
  colors,
  prominent = false,
}: {
  label: string;
  onPress: () => void;
  colors: Palette;
  prominent?: boolean;
}) {
  return (
    <Pressable
      accessibilityRole="button"
      onPress={onPress}
      style={[styles.action, prominent && { backgroundColor: colors.action }]}
    >
      <Text style={[styles.actionLabel, { color: prominent ? "#fff" : colors.ink }]}>{label}</Text>
    </Pressable>
  );
}

export default function HomeScreen() {
  const { isAuthenticated, identity, logout } = useAuth();
  const colors = usePalette();
  if (!isAuthenticated) return <View style={{ flex: 1, backgroundColor: colors.background }} />;
  return <Agents key={identity.subject} logout={() => void logout()} />;
}

function Agents({ logout }: { logout: () => void }) {
  const { width } = useWindowDimensions();
  const { left, right } = useSafeAreaInsets();
  const { split, listWidth } = chatLayout(width - left - right);
  const colors = usePalette();
  const [selected, setSelected] = useState<Chat>();
  const [creating, setCreating] = useState(false);
  const recent = useQuery({
    queryKey: ["recent-chats"],
    queryFn: ({ signal }) => chats.listChats({ limit: 40 }, { signal }),
    refetchInterval: 15_000,
    refetchOnWindowFocus: true,
  });
  const client = useQueryClient();
  const listVisible = split || (!selected && !creating);
  const detailVisible = split || selected || creating;
  const title = creating ? "New chat" : selected?.title || "Conversation";

  return (
    <SafeAreaView style={[styles.root, { backgroundColor: colors.background }]}>
      <KeyboardAvoidingView
        behavior={Platform.OS === "ios" ? "padding" : undefined}
        style={styles.shell}
      >
        {listVisible ? (
          <View
            style={[
              styles.sidebar,
              split && {
                flexBasis: listWidth,
                flexGrow: 0,
                borderRightWidth: StyleSheet.hairlineWidth,
                borderColor: colors.border,
              },
            ]}
          >
            <View style={[styles.header, { borderColor: colors.border }]}>
              <Text accessibilityRole="header" style={[styles.title, { color: colors.ink }]}>
                Agents
              </Text>
              <Action
                label="New chat"
                colors={colors}
                prominent
                onPress={() => setCreating(true)}
              />
            </View>
            <FlatList
              data={recent.data?.chats ?? []}
              keyExtractor={({ id }) => id}
              refreshing={recent.isRefetching}
              onRefresh={() => void recent.refetch()}
              ListEmptyComponent={
                <View style={styles.empty}>
                  <Text style={{ color: colors.quiet }}>
                    {recent.isPending
                      ? "Loading chats…"
                      : recent.isError
                        ? "Couldn’t load chats."
                        : "No recent chats yet."}
                  </Text>
                  {recent.isError ? (
                    <Action label="Retry" colors={colors} onPress={() => void recent.refetch()} />
                  ) : null}
                </View>
              }
              renderItem={({ item }) => (
                <Pressable
                  accessibilityRole="button"
                  accessibilityState={{ selected: selected?.id === item.id && !creating }}
                  onPress={() => {
                    setSelected(item);
                    setCreating(false);
                  }}
                  style={[
                    styles.row,
                    { borderColor: colors.border },
                    selected?.id === item.id && !creating && { backgroundColor: colors.selected },
                  ]}
                >
                  <Text numberOfLines={2} style={[styles.rowTitle, { color: colors.ink }]}>
                    {item.title || "Untitled chat"}
                  </Text>
                  <Text style={[styles.caption, { color: colors.quiet }]}>
                    {activityLabel[item.activity] ?? "Idle"}
                  </Text>
                </Pressable>
              )}
            />
            <View style={[styles.listFooter, { borderColor: colors.border }]}>
              <Action label="Sign out" colors={colors} onPress={logout} />
            </View>
          </View>
        ) : null}
        {detailVisible ? (
          <View style={styles.detail}>
            {selected || creating ? (
              <View style={[styles.header, { borderColor: colors.border }]}>
                {!split || creating ? (
                  <Action
                    label={creating ? "Cancel" : "Chats"}
                    colors={colors}
                    onPress={() => (creating ? setCreating(false) : setSelected(undefined))}
                  />
                ) : null}
                <Text
                  numberOfLines={1}
                  accessibilityRole="header"
                  style={[styles.detailTitle, { color: colors.ink }]}
                >
                  {title}
                </Text>
              </View>
            ) : null}
            {creating ? (
              <NewChat
                colors={colors}
                onStart={(chat) => {
                  setSelected(chat);
                  setCreating(false);
                  void client.invalidateQueries({ queryKey: ["recent-chats"] });
                }}
              />
            ) : selected ? (
              <Conversation key={selected.id} chatId={selected.id} />
            ) : (
              <View style={styles.placeholder}>
                <Text accessibilityRole="header" style={[styles.title, { color: colors.ink }]}>
                  Your conversations
                </Text>
                <Text style={{ color: colors.quiet }}>Open a recent chat or start a new one.</Text>
              </View>
            )}
          </View>
        ) : null}
      </KeyboardAvoidingView>
    </SafeAreaView>
  );
}

function NewChat({ colors, onStart }: { colors: Palette; onStart: (chat: Chat) => void }) {
  const list = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => projects.listProjects({ limit: 50 }, { signal }),
  });
  const [projectId, setProject] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState<{ key: string; id: string }>();
  async function start() {
    const content = text.trim();
    const project = list.data?.projects.find(({ id }) => id === projectId);
    if (!content || !project || busy) return;
    const key = JSON.stringify([project.id, content]);
    const id = attempt?.key === key ? attempt.id : randomUUID();
    setAttempt({ key, id });
    setBusy(true);
    setError("");
    try {
      const result = await chats.startChat({
        projectId: project.id,
        orgId: project.orgId || undefined,
        messages: [{ role: MessageRole.USER, content }],
        clientMessageId: id,
      });
      if (!result.chat) throw new Error("No chat returned");
      onStart(result.chat);
    } catch {
      setError("Couldn’t start the chat. Try again.");
    } finally {
      setBusy(false);
    }
  }
  return (
    <FlatList
      data={list.data?.projects ?? []}
      keyExtractor={({ id }) => id}
      keyboardShouldPersistTaps="handled"
      contentContainerStyle={styles.form}
      ListHeaderComponent={
        <Text style={[styles.rowTitle, { color: colors.ink }]}>Choose a project</Text>
      }
      ListEmptyComponent={
        <Text style={{ color: colors.quiet }}>
          {list.isPending
            ? "Loading projects…"
            : list.isError
              ? "Couldn’t load projects."
              : "No projects available."}
        </Text>
      }
      renderItem={({ item }) => (
        <Pressable
          accessibilityRole="radio"
          accessibilityState={{ checked: projectId === item.id }}
          disabled={busy}
          onPress={() => setProject(item.id)}
          style={[
            styles.row,
            { borderColor: colors.border },
            projectId === item.id && { backgroundColor: colors.selected },
          ]}
        >
          <Text style={[styles.rowTitle, { color: colors.ink }]}>{item.name}</Text>
        </Pressable>
      )}
      ListFooterComponent={
        <View style={styles.formFooter}>
          {list.isError ? (
            <Action label="Retry" colors={colors} onPress={() => void list.refetch()} />
          ) : null}
          <TextInput
            accessibilityLabel="First message"
            multiline
            value={text}
            onChangeText={setText}
            editable={!busy}
            placeholder="What should the agent do?"
            placeholderTextColor={colors.quiet}
            style={[styles.draft, { color: colors.ink, backgroundColor: colors.surface }]}
          />
          {error ? (
            <Text accessibilityRole="alert" style={{ color: colors.danger }}>
              {error}
            </Text>
          ) : null}
          <Pressable
            disabled={busy || !text.trim() || !projectId}
            onPress={() => void start()}
            accessibilityRole="button"
            style={[
              styles.action,
              {
                backgroundColor: colors.action,
                opacity: busy || !text.trim() || !projectId ? 0.5 : 1,
              },
            ]}
          >
            <Text style={[styles.actionLabel, { color: "#fff" }]}>
              {busy ? "Starting…" : "Start chat"}
            </Text>
          </Pressable>
        </View>
      }
    />
  );
}

const styles = StyleSheet.create({
  root: { flex: 1 },
  shell: { flex: 1, flexDirection: "row" },
  sidebar: { flexGrow: 1, flexBasis: 0 },
  detail: { flex: 1, minWidth: 0 },
  header: {
    minHeight: 56,
    flexDirection: "row",
    justifyContent: "space-between",
    alignItems: "center",
    gap: 8,
    padding: 10,
    paddingHorizontal: 16,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  title: { fontSize: 24, fontWeight: "700" },
  detailTitle: { flex: 1, fontSize: 18, fontWeight: "600" },
  action: {
    minHeight: 44,
    justifyContent: "center",
    alignItems: "center",
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: 12,
  },
  actionLabel: { fontSize: 14, fontWeight: "600" },
  row: {
    paddingHorizontal: 16,
    paddingVertical: 12,
    minHeight: 54,
    justifyContent: "center",
    gap: 3,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  rowTitle: { fontSize: 16, fontWeight: "600" },
  caption: { fontSize: 13 },
  listFooter: {
    borderTopWidth: StyleSheet.hairlineWidth,
    alignItems: "flex-start",
    paddingHorizontal: 8,
  },
  empty: { padding: 18, alignItems: "flex-start" },
  placeholder: { flex: 1, gap: 8, alignItems: "center", justifyContent: "center", padding: 24 },
  form: { padding: 18, gap: 8, width: "100%", maxWidth: 640, alignSelf: "center" },
  formFooter: { paddingTop: 12, gap: 12 },
  draft: { minHeight: 105, textAlignVertical: "top", borderRadius: 14, padding: 12, fontSize: 16 },
});
