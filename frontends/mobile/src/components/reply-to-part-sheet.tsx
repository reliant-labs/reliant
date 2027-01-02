import { markdownOfPart } from "@reliantlabs/app-core/quote-reply";
import { useLayoutEffect, useRef, useState } from "react";
import {
  AppState,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from "react-native";

import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { ChatSheet } from "./chat-sheet";

type Props = {
  visible: boolean;
  /** All the message says, as Markdown. Kept while the sheet slides away. */
  text: string;
  onClose: () => void;
  onReply: (markdown: string) => void;
  /** After a reply, once the sheet has gone: only then can the composer take focus. */
  onReplied: () => void;
};

/** "Reply to part": pick a part of a message in its own Markdown, and quote it. */
export function ReplyToPartSheet({ visible, text, onClose, onReply, onReplied }: Props) {
  const c = usePalette();
  const replied = useRef(false);
  const gone = () => {
    if (!replied.current) return;
    replied.current = false;
    onReplied();
  };
  useLayoutEffect(() => {
    if (Platform.OS !== "android" || visible || !replied.current) return;
    // Android has no onDismiss: the window under the sheet gets its focus back instead.
    const focus = AppState.addEventListener("focus", () => {
      replied.current = false;
      onReplied();
    });
    return () => focus.remove();
  }, [visible, onReplied]);
  return (
    <ChatSheet
      visible={visible}
      onClose={onClose}
      onDismiss={gone}
      title="Reply to part of this message"
      scroll={false}
      rightAction={
        <Pressable accessibilityRole="button" onPress={onClose} style={styles.cancel}>
          <Text style={{ color: c.action }}>Cancel</Text>
        </Pressable>
      }
    >
      <PartPicker
        text={text}
        onReply={(markdown) => {
          replied.current = true;
          onClose();
          onReply(markdown);
        }}
      />
    </ChatSheet>
  );
}

function PartPicker({ text, onReply }: { text: string; onReply: (markdown: string) => void }) {
  const c = usePalette();
  const source = text.replace(/\r\n?/g, "\n");
  const [{ start, end }, setSelection] = useState({ start: 0, end: 0 });
  return (
    // The message scrolls in its field; the sheet itself does only when large
    // text or a short window leaves the field less than its least height.
    <ScrollView
      alwaysBounceVertical={false}
      keyboardShouldPersistTaps="handled"
      contentContainerStyle={styles.content}
    >
      <Text style={[styles.help, { color: c.quiet }]}>Select the part you want to reply to.</Text>
      <View style={[styles.field, { borderColor: c.border, backgroundColor: c.surface }]}>
        <TextInput
          accessibilityLabel="Message text"
          accessibilityHint="Select the part you want to reply to."
          multiline
          value={source}
          // Android selects nothing in a field that is not editable. There it
          // is, without a keyboard, and `value` undoes any other edit.
          editable={Platform.OS === "android"}
          showSoftInputOnFocus={false}
          onSelectionChange={({ nativeEvent }) => setSelection(nativeEvent.selection)}
          style={[styles.text, { color: c.ink }]}
        />
      </View>
      <Action
        label={end > start ? "Reply with selection" : "Reply with whole message"}
        colors={c}
        prominent
        onPress={() => onReply(markdownOfPart(source, start, end))}
      />
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  cancel: { minWidth: 44, minHeight: 44, justifyContent: "center", alignItems: "center" },
  content: { flexGrow: 1, paddingHorizontal: 20, paddingBottom: 20, gap: 12 },
  help: { fontSize: 14, lineHeight: 20 },
  field: {
    flexGrow: 1,
    minHeight: 180,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 12,
    overflow: "hidden",
  },
  // Filling the field, not sizing it: the text's own height would be the whole message's.
  text: {
    position: "absolute",
    top: 0,
    right: 0,
    bottom: 0,
    left: 0,
    paddingHorizontal: 12,
    paddingVertical: 12,
    fontSize: 16,
    lineHeight: 24,
    textAlignVertical: "top",
  },
});
