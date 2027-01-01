import type { TopLevelDestination } from "@reliantlabs/app-core/navigation";
import { useColorScheme } from "react-native";
import { NavigationRail } from "../../modules/navigation-rail";
import { usePalette } from "../lib/theme";
import { tabs } from "./tabs";

export const SIDE_RAIL = { width: 48, margin: 24, inset: 84, androidWidth: 80 };

/** Material 3's own navigation rail, for windows too wide for a bottom bar. */
export function SideRail({
  selected,
  onSelect,
}: {
  selected: TopLevelDestination;
  onSelect: (id: TopLevelDestination) => void;
}) {
  const c = usePalette();
  return (
    <NavigationRail
      testID="side-rail"
      style={{ width: SIDE_RAIL.androidWidth }}
      dark={useColorScheme() === "dark"}
      items={tabs.map((tab) => ({ id: tab.id, label: tab.tabLabel }))}
      selected={selected}
      colors={{
        background: c.rail,
        indicator: c.selected,
        active: c.action,
        inactive: c.quiet,
      }}
      onSelect={({ nativeEvent }) => onSelect(nativeEvent.id as TopLevelDestination)}
    />
  );
}
