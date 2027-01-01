import { requireNativeView } from "expo";
import type { ComponentType } from "react";
import type { ViewProps } from "react-native";

export type NavigationRailProps = ViewProps & {
  items: { id: string; label: string }[];
  selected: string;
  dark: boolean;
  colors: { background: string; indicator: string; active: string; inactive: string };
  onSelect: (event: { nativeEvent: { id: string } }) => void;
};

/** Android only: Material's NavigationRailView. */
export const NavigationRail: ComponentType<NavigationRailProps> =
  requireNativeView<NavigationRailProps>("ReliantNavigationRail");
