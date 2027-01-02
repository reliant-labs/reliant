import { isLiquidGlassAvailable } from "expo-glass-effect";
import { StyleSheet, Text, View, type TextProps, type ViewProps } from "react-native";

import { ScrollEdge } from "../../modules/scroll-edge";
import { usePalette } from "../lib/theme";
import { InputSurface } from "./text-field";

/**
 * Controls that float over the bottom of the scroll view beside them. What
 * scrolls under them is blurred by the system where it can be, and fades into
 * the background below them, or behind them where nothing blurs it. Touches
 * between the controls reach the list.
 */
export function ScrollDock({
  bottomInset = 0,
  style,
  children,
  ...props
}: ViewProps & {
  /** Screen below the controls, such as the tab bar's. */
  bottomInset?: number;
}) {
  const c = usePalette();
  const blurred = ScrollEdge && isLiquidGlassAvailable();
  const Dock = blurred ? ScrollEdge! : View;
  return (
    <Dock
      {...props}
      pointerEvents="box-none"
      style={[styles.dock, { paddingBottom: bottomInset }, style]}
    >
      <View
        pointerEvents="none"
        style={[
          StyleSheet.absoluteFill,
          // From the middle of the message box down, where the blur is weakest.
          blurred && { top: undefined, height: bottomInset + 40 },
          {
            backgroundImage: blurred
              ? `linear-gradient(to bottom, ${c.background}00, ${c.background}CC 40px, ${c.background}CC)`
              : `linear-gradient(to bottom, ${c.background}00, ${c.background}E6 32px, ${c.background})`,
          },
        ]}
      />
      {children}
    </Dock>
  );
}

/** A line of text in the dock, on a surface of its own: the transcript passes behind it. */
export function DockNote({ style, ...props }: TextProps) {
  return (
    <InputSurface style={styles.note}>
      <Text {...props} style={[styles.noteText, style]} />
    </InputSurface>
  );
}

const styles = StyleSheet.create({
  // Against the bottom, so a dock measured too tall never leaves a gap under them.
  dock: { position: "absolute", left: 0, right: 0, bottom: 0, justifyContent: "flex-end" },
  note: { width: "100%", maxWidth: 720, alignSelf: "center", borderRadius: 18 },
  noteText: { paddingHorizontal: 14, paddingVertical: 8 },
});
