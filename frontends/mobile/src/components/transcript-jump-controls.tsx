import type { SFSymbol } from "expo-symbols";
import { Pressable, StyleSheet, View } from "react-native";
import { usePalette } from "../lib/theme";
import { GlassCapsule } from "./glass-capsule";
import { NativeIcon } from "./native-icon";

export type TranscriptJumps = {
  canJumpToBottom: boolean;
  canJumpToLastUserMessage: boolean;
  onJumpToBottom: () => void;
  onJumpToLastUserMessage: () => void;
};

export function TranscriptJumpControls({
  placement,
  canJumpToBottom,
  canJumpToLastUserMessage,
  onJumpToBottom,
  onJumpToLastUserMessage,
  glassWidth,
}: TranscriptJumps & {
  placement: "rail" | "inline";
  /** Set beside the app's own tab rail: the same glass, at the same width. */
  glassWidth?: number;
}) {
  const c = usePalette();
  const actions: { label: string; icon: SFSymbol; enabled: boolean; onPress: () => void }[] = [
    {
      label: "Scroll to last user message",
      icon: "text.bubble",
      enabled: canJumpToLastUserMessage,
      onPress: onJumpToLastUserMessage,
    },
    {
      label: "Scroll to bottom",
      icon: "arrow.down.to.line",
      enabled: canJumpToBottom,
      onPress: onJumpToBottom,
    },
  ];

  const Capsule = glassWidth ? GlassCapsule : View;
  return (
    <Capsule
      style={[
        styles.capsule,
        placement === "rail" && styles.rail,
        glassWidth
          ? { width: glassWidth, alignItems: "center", borderWidth: 0 }
          : { backgroundColor: c.surface, borderColor: c.border },
      ]}
    >
      {(placement === "rail" ? actions : [...actions].reverse()).map(
        ({ label, icon, enabled, onPress }) => (
          <Pressable
            key={label}
            accessibilityRole="button"
            accessibilityLabel={label}
            accessibilityState={{ disabled: !enabled }}
            disabled={!enabled}
            onPress={onPress}
            style={({ pressed }) => [
              styles.iconButton,
              { opacity: enabled ? (pressed ? 0.6 : 1) : 0.4 },
            ]}
          >
            <NativeIcon name={icon} color={c.ink} size={18} />
          </Pressable>
        ),
      )}
    </Capsule>
  );
}

const styles = StyleSheet.create({
  rail: { flexDirection: "column" },
  capsule: {
    alignSelf: "flex-start",
    flexDirection: "row",
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 24,
    overflow: "hidden",
  },
  iconButton: { width: 44, height: 44, alignItems: "center", justifyContent: "center" },
});
