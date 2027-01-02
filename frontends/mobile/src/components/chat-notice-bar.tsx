import { Pressable, StyleSheet, Text, View } from "react-native";

import { useLargeText } from "../lib/large-text";
import { usePalette } from "../lib/theme";
import type { ChatNotice } from "../lib/use-chat-commands";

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
  const largeText = useLargeText();
  const button = action ?? (failed ? { label: "Dismiss", onPress: () => {} } : undefined);
  return (
    <View style={[styles.bar, largeText && styles.stacked, { backgroundColor: c.surface }]}>
      <Text
        accessibilityLiveRegion="polite"
        style={[
          styles.message,
          !largeText && styles.beside,
          { color: failed ? c.danger : pending ? c.quiet : c.ink },
        ]}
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
          style={({ pressed }) => [
            styles.button,
            largeText && styles.buttonStacked,
            { opacity: pressed ? 0.6 : 1 },
          ]}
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
  // At large text sizes the button goes under the message, not into its width.
  stacked: { flexDirection: "column", alignItems: "stretch", gap: 0, paddingRight: 14 },
  message: { paddingVertical: 8, fontSize: 14 },
  beside: { flex: 1 },
  button: { minWidth: 44, minHeight: 44, justifyContent: "center", paddingHorizontal: 14 },
  buttonStacked: { alignSelf: "flex-start", paddingHorizontal: 0 },
  label: { fontSize: 14, fontWeight: "600" },
});
