import { Alert, Platform, Pressable, StyleSheet, Text, View } from "react-native";
import { usePalette } from "../lib/theme";
import { NativeIcon } from "./native-icon";

export function LibraryFooter({ logout }: { logout: () => void }) {
  const c = usePalette();
  function confirmSignOut() {
    if (Platform.OS === "web") {
      if (globalThis.confirm("Sign out of Reliant? Unsaved drafts on this device will be lost."))
        logout();
      return;
    }
    Alert.alert("Sign out of Reliant?", "Unsaved drafts on this device will be lost.", [
      { text: "Cancel", style: "cancel" },
      { text: "Sign out", style: "destructive", onPress: logout },
    ]);
  }
  return (
    <View style={[styles.footer, { borderColor: c.border }]}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Sign out"
        onPress={confirmSignOut}
        style={({ pressed }) => [styles.button, pressed && { backgroundColor: c.surface }]}
      >
        <NativeIcon name="rectangle.portrait.and.arrow.right" size={16} color={c.quiet} />
        <Text style={[styles.label, { color: c.quiet }]}>Sign out</Text>
      </Pressable>
    </View>
  );
}

const styles = StyleSheet.create({
  footer: { borderTopWidth: StyleSheet.hairlineWidth, paddingHorizontal: 12, paddingTop: 3 },
  button: {
    alignSelf: "flex-start",
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 7,
    paddingHorizontal: 10,
    borderRadius: 12,
  },
  label: { fontSize: 14, fontWeight: "500" },
});
