import { Pressable, StyleSheet, View } from "react-native";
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
  const Capsule = glassWidth ? GlassCapsule : View;
  return (
    <Capsule
      style={[
        styles.capsule,
        glassWidth
          ? { width: glassWidth, alignItems: "center", borderWidth: 0 }
          : { backgroundColor: c.surface, borderColor: c.border },
      ]}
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
    </Capsule>
  );
}

const styles = StyleSheet.create({
  capsule: {
    alignSelf: "flex-start",
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 24,
    overflow: "hidden",
  },
  iconButton: { width: 44, height: 44, alignItems: "center", justifyContent: "center" },
});
