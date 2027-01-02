import { Pressable, StyleSheet, Text } from "react-native";
import type { Palette } from "../lib/theme";

export function Action({
  label,
  onPress,
  colors,
  prominent = false,
  disabled = false,
}: {
  label: string;
  onPress: () => void;
  colors: Palette;
  prominent?: boolean;
  disabled?: boolean;
}) {
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={{ disabled }}
      disabled={disabled}
      onPress={onPress}
      style={({ pressed }) => [
        styles.action,
        prominent && { backgroundColor: colors.action },
        { opacity: disabled ? 0.5 : pressed ? 0.72 : 1 },
      ]}
    >
      <Text style={[styles.label, { color: prominent ? colors.onAction : colors.ink }]}>
        {label}
      </Text>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  action: {
    minHeight: 44,
    justifyContent: "center",
    alignItems: "center",
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: 12,
  },
  label: { fontSize: 14, fontWeight: "600", textAlign: "center" },
});
