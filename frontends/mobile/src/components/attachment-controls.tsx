import { useState } from "react";
import {
  ActionSheetIOS,
  Alert,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
  useColorScheme,
} from "react-native";
import type { AttachmentControlsState } from "../lib/use-attachments";
import { usePalette } from "../lib/theme";

export function useAttachmentPicker(state: AttachmentControlsState) {
  const scheme = useColorScheme();
  return () => {
    if (Platform.OS === "ios") {
      ActionSheetIOS.showActionSheetWithOptions(
        {
          options: ["Cancel", "Photo Library", "Choose File"],
          cancelButtonIndex: 0,
          userInterfaceStyle: scheme ?? undefined,
        },
        (index) => {
          if (index === 1) void state.pickPhotos();
          if (index === 2) void state.pickFiles();
        },
      );
    } else {
      Alert.alert("Add attachment", undefined, [
        { text: "Cancel", style: "cancel" },
        { text: "Photo Library", onPress: () => void state.pickPhotos() },
        { text: "Choose File", onPress: () => void state.pickFiles() },
      ]);
    }
  };
}

export function AttachmentControls({
  state,
  disabled = false,
  compact = false,
  hidePicker = false,
}: {
  state: AttachmentControlsState;
  disabled?: boolean;
  compact?: boolean;
  hidePicker?: boolean;
}) {
  const colors = usePalette();
  const [expanded, setExpanded] = useState(false);
  if (hidePicker && !state.pickerError && !state.attachments.length) return null;
  return (
    <View style={styles.container}>
      {!hidePicker && compact ? (
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Add attachment"
          accessibilityState={{ expanded, disabled }}
          disabled={disabled}
          onPress={() => setExpanded((value) => !value)}
          style={[styles.add, { borderColor: colors.border }]}
        >
          <Text style={[styles.addText, { color: colors.ink }]}>{expanded ? "×" : "+"}</Text>
        </Pressable>
      ) : null}
      {!hidePicker && (!compact || expanded) ? (
        <View style={styles.actions}>
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Attach files"
            disabled={disabled}
            style={styles.tap}
            onPress={() => {
              setExpanded(false);
              void state.pickFiles();
            }}
          >
            <Text style={{ color: disabled ? colors.quiet : colors.action }}>Attach file</Text>
          </Pressable>
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Attach photos or screenshots"
            disabled={disabled}
            style={styles.tap}
            onPress={() => {
              setExpanded(false);
              void state.pickPhotos();
            }}
          >
            <Text style={{ color: disabled ? colors.quiet : colors.action }}>Photos</Text>
          </Pressable>
        </View>
      ) : null}
      {state.pickerError ? (
        <Text accessibilityRole="alert" style={{ color: colors.danger }}>
          {state.pickerError}
        </Text>
      ) : null}
      {state.attachments.length ? (
        <ScrollView
          style={styles.drafts}
          contentContainerStyle={styles.container}
          keyboardShouldPersistTaps="handled"
          nestedScrollEnabled
        >
          {state.attachments.map((item) => (
            <View key={item.key} style={[styles.chip, { backgroundColor: colors.surface }]}>
              <View style={styles.details}>
                <Text numberOfLines={1} style={{ color: colors.ink }}>
                  {item.name}
                </Text>
                {item.status === "uploading" ? (
                  <Text style={{ color: colors.quiet }}>Uploading…</Text>
                ) : null}
                {item.error ? (
                  <Text accessibilityRole="alert" style={{ color: colors.danger }}>
                    {item.error}
                  </Text>
                ) : null}
              </View>
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={`Remove ${item.name}`}
                disabled={disabled}
                onPress={() => state.remove(item.key)}
                hitSlop={8}
              >
                <Text style={{ color: colors.ink }}>✕</Text>
              </Pressable>
            </View>
          ))}
        </ScrollView>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  container: { gap: 8 },
  actions: { flexDirection: "row", gap: 20 },
  add: {
    width: 44,
    height: 44,
    borderRadius: 22,
    borderWidth: 1,
    alignItems: "center",
    justifyContent: "center",
  },
  addText: { fontSize: 25, lineHeight: 29 },
  tap: { minHeight: 44, minWidth: 44, justifyContent: "center" },
  drafts: { flexGrow: 0, maxHeight: 124 },
  chip: { flexDirection: "row", alignItems: "center", gap: 12, padding: 8, borderRadius: 8 },
  details: { flex: 1 },
});
