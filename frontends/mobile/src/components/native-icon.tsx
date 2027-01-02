import { SymbolView, type AndroidSymbol, type SFSymbol } from "expo-symbols";
import { Platform, Pressable, StyleSheet, Text, useWindowDimensions, View } from "react-native";
import { usePalette } from "../lib/theme";

// iOS uses the system glyphs at the expected optical weight. The native app
// is iOS-first; other preview platforms have a legible non-native fallback.
const fallback: Partial<Record<SFSymbol, string>> = {
  "line.3.horizontal": "≡",
  "line.3.horizontal.decrease": "≡",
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
  "arrowshape.turn.up.left": "↩",
  "arrow.up.circle": "↑",
  "arrow.up.right": "↗",
  "building.2": "▦",
  "square.stack.3d.up": "▤",
  "bubble.left.and.bubble.right": "▢",
  "chevron.up.chevron.down": "⇅",
  bell: "○",
  tray: "▱",
  folder: "▰",
  "folder.badge.plus": "▰",
  gearshape: "⚙",
  "text.bubble": "▢",
  paperclip: "↪",
  clock: "◷",
  "exclamationmark.circle": "!",
  "ellipsis.bubble": "…",
  photo: "▧",
  doc: "▤",
  trash: "×",
  archivebox: "▤",
  "square.and.arrow.down": "↓",
  "arrow.down.right.and.arrow.up.left": "⇲",
};

// Android draws Material Symbols, to match the Material tab bar beside them.
const material: Partial<Record<SFSymbol, AndroidSymbol>> = {
  "line.3.horizontal": "menu",
  "sidebar.leading": "left_panel_open",
  "square.and.pencil": "edit_square",
  "chevron.left": "chevron_left",
  "chevron.right": "chevron_right",
  "chevron.down": "keyboard_arrow_down",
  "chevron.up": "keyboard_arrow_up",
  xmark: "close",
  "arrow.up": "arrow_upward",
  "arrow.down.to.line": "vertical_align_bottom",
  plus: "add",
  magnifyingglass: "search",
  ellipsis: "more_horiz",
  "slider.horizontal.3": "tune",
  "pause.fill": "pause",
  "stop.fill": "stop",
  "play.fill": "play_arrow",
  checkmark: "check",
  "checkmark.circle.fill": "check_circle",
  "checkmark.shield": "verified_user",
  "exclamationmark.triangle.fill": "warning",
  "exclamationmark.circle": "error",
  "exclamationmark.circle.fill": "error",
  "questionmark.circle": "help",
  "arrow.uturn.backward": "undo",
  "arrowshape.turn.up.left": "reply",
  "arrow.up.circle": "arrow_circle_up",
  "arrow.up.right": "open_in_new",
  "building.2": "apartment",
  "square.stack.3d.up": "layers",
  "bubble.left.and.bubble.right": "forum",
  "chevron.up.chevron.down": "unfold_more",
  bell: "notifications",
  tray: "inbox",
  folder: "folder",
  "folder.badge.plus": "create_new_folder",
  gearshape: "settings",
  "text.bubble": "chat",
  paperclip: "attach_file",
  clock: "schedule",
  "ellipsis.bubble": "sms",
  photo: "image",
  doc: "description",
  "rectangle.portrait.and.arrow.right": "logout",
  "chart.bar": "bar_chart",
  "chart.pie": "pie_chart",
  desktopcomputer: "computer",
  "list.bullet": "list",
  "person.crop.rectangle": "account_box",
  "point.3.connected.trianglepath.dotted": "account_tree",
  pencil: "edit",
  "person.2": "group",
  "doc.on.doc": "content_copy",
  "square.and.arrow.up": "share",
  safari: "open_in_browser",
  "arrow.right": "arrow_forward",
  eye: "visibility",
  "eye.slash": "visibility_off",
  "pencil.and.outline": "edit_note",
  wrench: "build",
  terminal: "terminal",
  "doc.text": "article",
  globe: "language",
  "gauge.with.dots.needle.33percent": "speed",
  ladybug: "bug_report",
  tag: "sell",
  trash: "delete",
  archivebox: "archive",
  "envelope.badge": "mark_email_unread",
  "arrow.triangle.branch": "call_split",
  "square.and.arrow.down": "download",
  "arrow.down.right.and.arrow.up.left": "compress",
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
  const { fontScale } = useWindowDimensions();
  const tint = color ?? palette.ink;
  const symbol = Platform.OS === "android" ? material[name] : undefined;
  const glyph = (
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
  );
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
      ) : symbol ? (
        <SymbolView
          name={{ android: symbol }}
          // The glyph is text, which grows with the font setting inside a box
          // that does not; an icon keeps its size, as the system's do.
          size={size / Math.max(1, fontScale)}
          tintColor={tint}
          style={{ width: size, height: size }}
          fallback={glyph}
        />
      ) : (
        glyph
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
