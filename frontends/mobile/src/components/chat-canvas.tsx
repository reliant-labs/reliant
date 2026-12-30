import { Image, StyleSheet, View } from "react-native";

import { usePalette } from "../lib/theme";

// A transparent 20×20 tile with one small dot, repeated natively rather
// than creating a view for every dot. React Native implements repeat on
// Android with a bitmap shader as well as on iOS.
const dotTile = {
  uri: "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABQAAAAUCAYAAACNiR0NAAAAJElEQVR42mNgGAWjYIiA/////ydWLROxhpFiKFVdOApGwbAEACMdD/N9YZV9AAAAAElFTkSuQmCC",
  width: 20,
  height: 20,
};

/** Pane-local decorative background; mount behind the chat content. */
export function ChatCanvas() {
  const palette = usePalette();

  return (
    <View
      pointerEvents="none"
      accessible={false}
      importantForAccessibility="no-hide-descendants"
      style={[StyleSheet.absoluteFill, { backgroundColor: palette.background }]}
    >
      <Image
        accessible={false}
        source={dotTile}
        resizeMode="repeat"
        fadeDuration={0}
        style={[StyleSheet.absoluteFill, styles.dots, { tintColor: palette.ink }]}
      />
    </View>
  );
}

const styles = StyleSheet.create({
  dots: { width: "100%", height: "100%", opacity: 0.1 },
});
