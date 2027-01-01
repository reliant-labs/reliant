import { GlassView, isLiquidGlassAvailable } from "expo-glass-effect";
import { StyleSheet, View, type ViewProps } from "react-native";
import { usePalette } from "../lib/theme";

/**
 * The system's own glass, which also follows Reduce Transparency, with a solid
 * surface where there is none.
 */
export function GlassCapsule({ style, ...props }: ViewProps) {
  const c = usePalette();
  const glass = isLiquidGlassAvailable();
  const Surface = glass ? GlassView : View;
  return (
    <Surface
      {...props}
      style={[
        style,
        !glass && {
          backgroundColor: c.surface,
          borderColor: c.border,
          borderWidth: StyleSheet.hairlineWidth,
        },
      ]}
    />
  );
}
