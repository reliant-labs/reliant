import { useState } from "react";
import { Linking, Pressable, Share, StyleSheet, Text, TextInput, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { chatWebUrl } from "../lib/chat-action-link";
import { webBaseUrl } from "../lib/chat-web-origin";
import { chats } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon, NativeIconButton } from "./native-icon";

/** A pane-local header, below UIKit's reserved toolbar and status region. */
export function ChatHeader({
  chat,
  title,
  projectName,
  onToggleSidebar,
  sidebarVisible,
  readOnly,
  onRenamed,
}: {
  chat: Chat;
  title: string;
  projectName?: string;
  onToggleSidebar?: () => void;
  sidebarVisible?: boolean;
  readOnly?: boolean;
  onRenamed?: (chat: Chat) => void;
}) {
  const c = usePalette();
  const [panel, setPanel] = useState<"details" | "menu" | "rename">();
  const [draft, setDraft] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const url = chatWebUrl(webBaseUrl, chat.id);
  const details = [
    projectName && ["Project", projectName],
    chat.worktree?.name && ["Checkout", chat.worktree.name],
    (chat.selection?.workflowName || chat.workflowName) && [
      "Workflow",
      chat.selection?.workflowName || chat.workflowName,
    ],
    chat.runId && ["Run", chat.runId],
    ["Chat ID", chat.id],
  ].filter((item): item is string[] => !!item);
  const close = () => {
    // UIKit may already have dismissed the sheet while the rename finishes.
    setPanel(undefined);
    setError("");
  };
  const open = (next: "details" | "menu" | "rename") => {
    setError("");
    setPanel(next);
  };
  const canRename = !readOnly && !chat.viewerAccess && !!onRenamed;
  async function rename() {
    const next = draft.trim();
    if (!next || saving || !canRename) return;
    if (next === chat.title) {
      close();
      return;
    }
    setSaving(true);
    setError("");
    try {
      const result = await chats.updateChat({ chatId: chat.id, title: next });
      if (!result.chat || result.chat.id !== chat.id) throw new Error("Chat unavailable");
      onRenamed?.(result.chat);
      setPanel(undefined);
    } catch {
      setError("Could not rename this chat. Try again.");
    } finally {
      setSaving(false);
    }
  }
  return (
    <View style={[styles.container, { borderColor: c.border, backgroundColor: c.background }]}>
      <View style={styles.row}>
        {onToggleSidebar ? (
          <NativeIconButton
            name="sidebar.leading"
            label={sidebarVisible ? "Hide sidebar" : "Show sidebar"}
            expanded={sidebarVisible}
            onPress={onToggleSidebar}
          />
        ) : null}
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Chat details"
          accessibilityState={{ expanded: panel === "details" }}
          onPress={() => open("details")}
          style={styles.titleButton}
        >
          <View style={styles.heading}>
            <Text
              numberOfLines={1}
              accessibilityRole="header"
              style={[styles.title, { color: c.ink }]}
            >
              {title}
            </Text>
            {projectName ? (
              <Text numberOfLines={1} style={[styles.subtitle, { color: c.quiet }]}>
                {projectName}
              </Text>
            ) : null}
          </View>
          <NativeIcon name="chevron.down" size={13} color={c.quiet} />
        </Pressable>
        <NativeIconButton
          name="ellipsis"
          label="More options"
          expanded={panel === "menu"}
          onPress={() => open("menu")}
        />
      </View>
      <ChatSheet
        visible={!!panel}
        onClose={close}
        onBack={panel === "rename" && !saving ? () => open("menu") : undefined}
        title={
          panel === "details" ? "Chat details" : panel === "rename" ? "Rename chat" : "Chat actions"
        }
      >
        {panel === "details"
          ? details.map(([label, value]) => (
              <View key={label} style={styles.detail}>
                <Text style={[styles.label, { color: c.quiet }]}>{label}</Text>
                <Text selectable style={[styles.value, { color: c.ink }]}>
                  {value}
                </Text>
              </View>
            ))
          : null}
        {panel === "menu" ? (
          <>
            {canRename ? (
              <Pressable
                accessibilityRole="button"
                accessibilityLabel="Rename chat"
                style={styles.menuItem}
                onPress={() => {
                  setDraft(title);
                  open("rename");
                }}
              >
                <Text style={{ color: c.action }}>Rename chat</Text>
              </Pressable>
            ) : null}
            <Pressable
              accessibilityRole="button"
              style={styles.menuItem}
              onPress={() => {
                void Share.share({ message: chat.id }).catch(() =>
                  setError("Could not share the chat ID."),
                );
              }}
            >
              <Text style={{ color: c.action }}>Share chat ID</Text>
            </Pressable>
            {url ? (
              <>
                <Pressable
                  accessibilityRole="button"
                  style={styles.menuItem}
                  onPress={() => {
                    void Share.share({ message: url }).catch(() =>
                      setError("Could not share the chat link."),
                    );
                  }}
                >
                  <Text style={{ color: c.action }}>Share chat link</Text>
                </Pressable>
                <Pressable
                  accessibilityRole="button"
                  style={styles.menuItem}
                  onPress={() => {
                    void Linking.openURL(url).catch(() => setError("Could not open the browser."));
                  }}
                >
                  <Text style={{ color: c.action }}>Open chat in browser</Text>
                </Pressable>
              </>
            ) : null}
          </>
        ) : null}
        {panel === "rename" ? (
          <>
            <TextInput
              accessibilityLabel="Chat title"
              value={draft}
              onChangeText={setDraft}
              editable={!saving && canRename}
              style={[styles.input, { color: c.ink, borderColor: c.border }]}
            />
            <Pressable
              accessibilityRole="button"
              accessibilityLabel="Save chat title"
              accessibilityState={{ disabled: saving || !canRename || !draft.trim() }}
              disabled={saving || !canRename || !draft.trim()}
              style={styles.menuItem}
              onPress={() => void rename()}
            >
              <Text style={{ color: c.action }}>{saving ? "Saving…" : "Save"}</Text>
            </Pressable>
          </>
        ) : null}
        {error ? (
          <Text accessibilityRole="alert" style={{ color: c.danger }}>
            {error}
          </Text>
        ) : null}
      </ChatSheet>
    </View>
  );
}

const styles = StyleSheet.create({
  container: { borderBottomWidth: StyleSheet.hairlineWidth },
  row: { minHeight: 60, flexDirection: "row", alignItems: "center", paddingHorizontal: 14, gap: 8 },
  titleButton: {
    flex: 1,
    minWidth: 0,
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
  },
  heading: { flexShrink: 1, minWidth: 0 },
  title: { fontSize: 17, fontWeight: "600" },
  subtitle: { fontSize: 12, marginTop: 2 },
  detail: { flexDirection: "row", gap: 12, paddingVertical: 6 },
  label: { width: 72, fontSize: 13 },
  value: { flex: 1, fontSize: 13 },
  menuItem: { minHeight: 44, justifyContent: "center" },
  input: {
    minHeight: 44,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 8,
    paddingHorizontal: 12,
  },
});
