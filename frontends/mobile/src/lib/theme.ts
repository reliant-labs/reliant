import { useColorScheme } from "react-native";

// Neutral system-like surfaces; Reliant blue is reserved for explicit actions.
// Keep state colors readable in both appearances.
const light = {
  background: "#FDFDFF",
  rail: "#F5F5FA",
  ink: "#181920",
  quiet: "#62646E",
  border: "#E1E2E8",
  surface: "#F0F0F5",
  action: "#135CC5",
  onAction: "#FDFDFF",
  selected: "#E6EDFA",
  attention: "#7C4A09",
  attentionSurface: "#FBF2E4",
  success: "#276745",
  danger: "#AC3029",
  chart: "#2C7D8C",
};
const dark: typeof light = {
  background: "#191A20",
  rail: "#202128",
  ink: "#F4F2EF",
  quiet: "#B6B7C2",
  border: "#3C3D46",
  surface: "#292A32",
  action: "#8CBAFF",
  onAction: "#101E35",
  selected: "#263653",
  attention: "#FFD088",
  attentionSurface: "#42331F",
  success: "#91D4AD",
  danger: "#FFA49F",
  chart: "#7CC7D4",
};
export type Palette = typeof light;
export const usePalette = () => (useColorScheme() === "dark" ? dark : light);
