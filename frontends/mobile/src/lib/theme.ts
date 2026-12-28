import { useColorScheme } from "react-native";

// Native equivalents of the Reliant web theme: one canvas, neutral surfaces,
// and blue reserved for the selected chat and primary actions.
const light = {
  background: "#ffffff",
  ink: "#1c1c22",
  quiet: "#606071",
  border: "#dedee6",
  surface: "#f2f2f6",
  action: "#0864c3",
  selected: "#eaf3ff",
  danger: "#b12c28",
};
const dark: typeof light = {
  background: "#17171e",
  ink: "#f3f3f7",
  quiet: "#adadbf",
  border: "#383843",
  surface: "#24242e",
  action: "#0864c3",
  selected: "#1d3551",
  danger: "#ffa29e",
};
export type Palette = typeof light;
export const usePalette = () => (useColorScheme() === "dark" ? dark : light);
