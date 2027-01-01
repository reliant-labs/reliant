import { SymbolView, type SFSymbol } from "expo-symbols";
import { Platform, Pressable, StyleSheet, Text, View } from "react-native";
import { usePalette } from "../lib/theme";

// iOS uses the system glyphs at the expected optical weight. The native app
// is iOS-first; other preview platforms have a legible non-native fallback.
const fallback: Partial<Record<SFSymbol, string>> = {
  "line.3.horizontal": "≡",
  "sidebar.leading": "◫",
  "square.and.pencil": "✎",
  "chevron.left": "‹",
  "chevron.right": "›",
  "chevron.down": "⌄",
  xmark: "×",
  "arrow.up": "↑",
  "arrow.down.to.line": "↓",
  plus: "+",
  magnifyingglass: "⌕",
  ellipsis: "⋯",
  "slider.horizontal.3": "≡",
  "pause.fill": "Ⅱ",
  "stop.fill": "■",
  "play.fill": "▶",
  checkmark: "✓",
  "checkmark.circle.fill": "✓",
  "exclamationmark.triangle.fill": "▲",
  "exclamationmark.circle.fill": "!",
  "questionmark.circle": "?",
  "arrow.uturn.backward": "↶",
  "arrow.up.circle": "↑",
  "arrow.up.right": "↗",
  "building.2": "▦",
  "bubble.left.and.bubble.right": "▢",
  "chevron.up.chevron.down": "⇅",
  bell: "○",
  tray: "▱",
  folder: "▰",
  gearshape: "⚙",
  "text.bubble": "▢",
  paperclip: "↪",
  clock: "◷",
  "exclamationmark.circle": "!",
  "ellipsis.bubble": "…",
  photo: "▧",
  doc: "▤",
};

export function NativeIcon({
  name,
  color,
  size = 19,
}: {
  name: SFSymbol;
  color?: string;
  size?: number;
}) {
  const palette = usePalette();
  const tint = color ?? palette.ink;
  return (
    <View
      style={[styles.glyph, { width: size, height: size }]}
      accessible={false}
      accessibilityElementsHidden
      importantForAccessibility="no-hide-descendants"
      pointerEvents="none"
    >
      {Platform.OS === "ios" ? (
        <SymbolView
          name={name}
          size={size}
          weight="semibold"
          tintColor={tint}
          style={{ width: size, height: size }}
        />
      ) : (
        <Text
          style={{
            color: tint,
            fontSize: size,
            lineHeight: size,
            fontWeight: "600",
            textAlign: "center",
          }}
        >
          {fallback[name] ?? "•"}
        </Text>
      )}
    </View>
  );
}

export function NativeIconButton({
  name,
  label,
  onPress,
  expanded,
  hint,
  disabled = false,
  tone = "default",
  size = 19,
}: {
  name: SFSymbol;
  label: string;
  onPress: () => void;
  expanded?: boolean;
  hint?: string;
  disabled?: boolean;
  tone?: "default" | "accent" | "quiet" | "primary";
  size?: number;
}) {
  const c = usePalette();
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityHint={hint}
      accessibilityState={{ disabled, expanded }}
      disabled={disabled}
      onPress={onPress}
      style={({ pressed }) => [styles.tap, { opacity: pressed ? 0.66 : 1 }]}
    >
      <View
        style={[
          styles.button,
          {
            backgroundColor:
              tone === "primary"
                ? disabled
                  ? c.border
                  : c.ink
                : tone === "accent"
                  ? disabled
                    ? c.border
                    : c.action
                  : tone === "quiet"
                    ? "transparent"
                    : c.surface,
          },
        ]}
      >
        <NativeIcon
          name={name}
          size={size}
          color={
            disabled
              ? c.quiet
              : tone === "primary"
                ? c.background
                : tone === "accent"
                  ? c.onAction
                  : c.ink
          }
        />
      </View>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  glyph: { alignItems: "center", justifyContent: "center" },
  tap: { minWidth: 44, minHeight: 44, alignItems: "center", justifyContent: "center" },
  button: {
    width: 36,
    height: 36,
    borderRadius: 18,
    alignItems: "center",
    justifyContent: "center",
  },
});
