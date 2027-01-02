import { useEffect, useRef, useState } from "react";
import { Pressable, StyleSheet, Text } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { chats } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { TextField } from "./text-field";

/** The one rename form, in the chat's own sheet and from the chat list. */
export function ChatRenameForm({
  chat,
  title,
  onRenamed,
  onDone,
}: {
  chat: Chat;
  title: string;
  onRenamed: (chat: Chat) => void;
  onDone: () => void;
}) {
  const c = usePalette();
  const [draft, setDraft] = useState(title);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const disabled = saving || !draft.trim();
  // A cancelled rename can still answer, and must not close or reopen a sheet.
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  async function rename() {
    const next = draft.trim();
    if (!next || saving) return;
    if (next === chat.title) {
      onDone();
      return;
    }
    setSaving(true);
    setError("");
    try {
      const result = await chats.updateChat({ chatId: chat.id, title: next });
      if (!result.chat || result.chat.id !== chat.id) throw new Error("Chat unavailable");
      onRenamed(result.chat);
      if (mounted.current) onDone();
    } catch {
      setError("Could not rename this chat. Try again.");
    } finally {
      setSaving(false);
    }
  }
  return (
    <>
      <TextField
        accessibilityLabel="Chat title"
        autoFocus
        value={draft}
        onChangeText={setDraft}
        editable={!saving}
        returnKeyType="done"
        onSubmitEditing={() => void rename()}
      />
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Save chat title"
        accessibilityState={{ disabled }}
        disabled={disabled}
        style={styles.save}
        onPress={() => void rename()}
      >
        <Text style={[styles.saveLabel, { color: c.action, opacity: disabled ? 0.5 : 1 }]}>
          {saving ? "Saving…" : "Save"}
        </Text>
      </Pressable>
      {error ? (
        <Text accessibilityRole="alert" style={{ color: c.danger }}>
          {error}
        </Text>
      ) : null}
    </>
  );
}

const styles = StyleSheet.create({
  save: { minHeight: 52, justifyContent: "center", paddingHorizontal: 14 },
  saveLabel: { fontSize: 16, fontWeight: "600" },
});
