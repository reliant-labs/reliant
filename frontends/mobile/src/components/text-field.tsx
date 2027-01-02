import { Color } from "expo-router";
import type { SFSymbol } from "expo-symbols";
import {
  Platform,
  StyleSheet,
  TextInput,
  View,
  type TextInputProps,
  type ViewProps,
} from "react-native";

import { usePalette } from "../lib/theme";
import { GlassCapsule } from "./glass-capsule";
import { NativeIcon } from "./native-icon";

/**
 * What text is typed on: the system's glass on iOS. Android has none, so there
 * it is Material's own field surface, in the colors the phone is set to.
 */
export function InputSurface({ style, ...props }: ViewProps) {
  const c = usePalette();
  if (Platform.OS !== "android") return <GlassCapsule {...props} style={style} />;
  const backgroundColor = Color.android.dynamic.surfaceContainerHigh ?? c.surface;
  return <View {...props} style={[style, { backgroundColor }]} />;
}

/** A text field on that surface. The composers lay out their own. */
export function TextField({ icon, style, ...props }: TextInputProps & { icon?: SFSymbol }) {
  const c = usePalette();
  return (
    <InputSurface style={styles.field}>
      {icon ? (
        <View style={styles.icon}>
          <NativeIcon name={icon} color={c.quiet} size={16} />
        </View>
      ) : null}
      <TextInput
        placeholderTextColor={c.quiet}
        {...props}
        // The padding is the input's, so a tap anywhere on the field focuses it.
        style={[styles.input, icon && styles.afterIcon, { color: c.ink }, style]}
      />
    </InputSurface>
  );
}

const styles = StyleSheet.create({
  field: { flexDirection: "row", alignItems: "center", borderRadius: 22 },
  icon: { paddingStart: 14 },
  input: {
    flex: 1,
    minWidth: 0,
    minHeight: 44,
    paddingHorizontal: 16,
    paddingVertical: 10,
    fontSize: 16,
  },
  afterIcon: { paddingStart: 8 },
});
