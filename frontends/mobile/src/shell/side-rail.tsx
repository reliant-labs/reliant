import { GlassView, isLiquidGlassAvailable } from "expo-glass-effect";
import type { TopLevelDestination } from "@reliantlabs/app-core/navigation";
import { Pressable, StyleSheet, View, useColorScheme } from "react-native";
import { NativeIcon } from "../components/native-icon";
import { usePalette } from "../lib/theme";
import { tabs } from "./tabs";

// Measured from the system's vertical tab bar on the Duo, so the two read as
// one control when the phone turns: a 48 pt capsule 24 pt in from the corner,
// items every 50 pt, icons only.
export const SIDE_RAIL = { width: 48, margin: 24, inset: 84, androidWidth: 80 };

/**
 * The iPhone Duo's unfolded display held upright, the one posture where UIKit
 * has no side placement for its tab bar. The material is the system's own
 * glass, which also follows Reduce Transparency.
 */
export function SideRail({
  selected,
  onSelect,
}: {
  selected: TopLevelDestination;
  onSelect: (id: TopLevelDestination) => void;
}) {
  const c = usePalette();
  const dark = useColorScheme() === "dark";
  const glass = isLiquidGlassAvailable();
  const Surface = glass ? GlassView : View;
  return (
    <Surface
      testID="side-rail"
      accessibilityRole="tabbar"
      style={[
        styles.rail,
        !glass && {
          backgroundColor: c.surface,
          borderColor: c.border,
          borderWidth: StyleSheet.hairlineWidth,
        },
      ]}
    >
      {tabs.map((tab) => {
        const active = tab.id === selected;
        return (
          <Pressable
            key={tab.id}
            accessibilityRole="button"
            accessibilityLabel={tab.title}
            accessibilityState={{ selected: active }}
            accessibilityShowsLargeContentViewer
            accessibilityLargeContentTitle={tab.tabLabel}
            onPress={() => onSelect(tab.id)}
            style={({ pressed }) => [styles.item, { opacity: pressed ? 0.6 : 1 }]}
          >
            {active ? (
              <View
                style={[
                  styles.selection,
                  { backgroundColor: dark ? "rgba(0,0,0,0.42)" : "rgba(0,0,0,0.08)" },
                ]}
              />
            ) : null}
            <NativeIcon name={tab.sf} size={25} color={active ? c.action : c.ink} />
          </Pressable>
        );
      })}
    </Surface>
  );
}

const styles = StyleSheet.create({
  rail: {
    position: "absolute",
    right: SIDE_RAIL.margin,
    bottom: SIDE_RAIL.margin,
    width: SIDE_RAIL.width,
    paddingVertical: 6,
    borderRadius: SIDE_RAIL.width / 2,
  },
  item: { height: 50, alignItems: "center", justifyContent: "center" },
  selection: {
    position: "absolute",
    top: -3,
    bottom: -3,
    left: 2,
    right: 2,
    borderRadius: 22,
  },
});
