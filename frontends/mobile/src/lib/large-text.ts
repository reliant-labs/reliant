import { useWindowDimensions } from "react-native";

/**
 * Whether the system text size is large enough that a row of controls leaves
 * text too little width: the largest standard iOS size (1.35) and Android's
 * "Largest" (1.3, which arrives as a float just under it) and everything
 * above, including every accessibility size.
 */
export function useLargeText(): boolean {
  return useWindowDimensions().fontScale > 1.25;
}
