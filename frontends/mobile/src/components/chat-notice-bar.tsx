import { useEffect, useEffectEvent } from "react";
import { AccessibilityInfo, Platform, Pressable, StyleSheet, Text, View } from "react-native";

import { usePalette } from "../lib/theme";
import type { ChatNotice } from "../lib/use-chat-commands";

/** Long enough to read and reach Undo; an archived chat can be restored later too. */
const SHOWN_FOR = 8000;

/** What just happened to a chat, with the way back. It takes its own space, so it covers nothing. */
export function ChatNoticeBar({
  notice,
  onDismiss,
}: {
  notice: ChatNotice;
  onDismiss: () => void;
}) {
  const c = usePalette();
  const { message, failed, pending, action } = notice;
  const dismiss = useEffectEvent(onDismiss);
  useEffect(() => {
    if (Platform.OS === "ios") AccessibilityInfo.announceForAccessibility(notice.message);
    // A failure waits to be read, and work in progress is replaced by its result.
    if (notice.failed || notice.pending) return;
    const timer = setTimeout(() => dismiss(), SHOWN_FOR);
    return () => clearTimeout(timer);
  }, [notice]);
  const button = action ?? (failed ? { label: "Dismiss", onPress: () => {} } : undefined);
  return (
    <View style={[styles.bar, { backgroundColor: c.surface }]}>
      <Text
        accessibilityLiveRegion="polite"
        style={[styles.message, { color: failed ? c.danger : pending ? c.quiet : c.ink }]}
      >
        {message}
      </Text>
      {button ? (
        <Pressable
          accessibilityRole="button"
          onPress={() => {
            onDismiss();
            button.onPress();
          }}
          style={({ pressed }) => [styles.button, { opacity: pressed ? 0.6 : 1 }]}
        >
          <Text style={[styles.label, { color: c.action }]}>{button.label}</Text>
        </Pressable>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  bar: {
    minHeight: 48,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    marginHorizontal: 10,
    marginVertical: 6,
    paddingLeft: 14,
    borderRadius: 12,
  },
  message: { flex: 1, paddingVertical: 8, fontSize: 14 },
  button: { minWidth: 44, minHeight: 44, justifyContent: "center", paddingHorizontal: 14 },
  label: { fontSize: 14, fontWeight: "600" },
});
