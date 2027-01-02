import { Pressable, StyleSheet } from "react-native";
import { usePalette } from "../lib/theme";
import { GlassCapsule } from "./glass-capsule";
import { NativeIcon } from "./native-icon";

export type TranscriptJumps = {
  canJumpToBottom: boolean;
  onJumpToBottom: () => void;
};

export function TranscriptJumpControls({
  canJumpToBottom,
  onJumpToBottom,
  glassWidth,
}: TranscriptJumps & {
  /** Set beside the app's own tab rail: the same glass, at the same width. */
  glassWidth?: number;
}) {
  const c = usePalette();
  return (
    <GlassCapsule
      style={[styles.capsule, glassWidth ? { width: glassWidth, alignItems: "center" } : null]}
    >
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Scroll to bottom"
        accessibilityState={{ disabled: !canJumpToBottom }}
        disabled={!canJumpToBottom}
        onPress={onJumpToBottom}
        style={({ pressed }) => [
          styles.iconButton,
          { opacity: canJumpToBottom ? (pressed ? 0.6 : 1) : 0.4 },
        ]}
      >
        <NativeIcon name="arrow.down.to.line" color={c.ink} size={18} />
      </Pressable>
    </GlassCapsule>
  );
}

const styles = StyleSheet.create({
  capsule: {
    alignSelf: "center",
    borderRadius: 24,
    overflow: "hidden",
  },
  iconButton: { width: 44, height: 44, alignItems: "center", justifyContent: "center" },
});
