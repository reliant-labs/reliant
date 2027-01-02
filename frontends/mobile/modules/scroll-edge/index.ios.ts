import { requireNativeView } from "expo";
import type { ComponentType } from "react";
import type { ViewProps } from "react-native";

/** Blurs what scrolls under its children, from iOS 26. Put it beside the scroll view it floats over. */
export const ScrollEdge: ComponentType<ViewProps> | null =
  requireNativeView<ViewProps>("ReliantScrollEdge");
