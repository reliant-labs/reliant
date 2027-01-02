import type { ReactNode } from "react";
import { Modal, Platform, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import { SafeAreaProvider, SafeAreaView } from "react-native-safe-area-context";
import { useLargeText } from "../lib/large-text";
import { usePalette } from "../lib/theme";

export type ChatSheetProps = {
  visible: boolean;
  onClose: () => void;
  onDismiss?: () => void;
  title: string;
  onBack?: () => void;
  rightAction?: ReactNode;
  /** "Cancel" where closing throws away what was typed. */
  closeLabel?: "Done" | "Cancel";
  testID?: string;
  scroll?: boolean;
  children: ReactNode;
};

/** UIKit adapts the sheet to the window; its content measures its own safe area. */
export function ChatSheet({
  visible,
  onClose,
  onDismiss,
  title,
  onBack,
  rightAction,
  closeLabel = "Done",
  testID,
  scroll = true,
  children,
}: ChatSheetProps) {
  const colors = usePalette();
  const ios = Platform.OS === "ios";
  const largeText = useLargeText();
  // At large text sizes the title goes under the buttons and scrolls away with
  // the content: pinned, it could leave a small screen no room for the rest.
  const heading = (
    <Text
      accessibilityRole="header"
      numberOfLines={largeText && !scroll ? 2 : undefined}
      style={[styles.title, !largeText && styles.fillTitle, { color: colors.ink }]}
    >
      {title}
    </Text>
  );
  return (
    <Modal
      visible={visible}
      animationType="slide"
      presentationStyle={ios ? "formSheet" : "fullScreen"}
      supportedOrientations={["portrait", "portrait-upside-down", "landscape"]}
      allowSwipeDismissal={ios}
      // iOS calls this after dismissing the whole sheet. A subpage's Back is
      // always explicit on iOS; Android hardware Back can return to its parent.
      onRequestClose={ios ? onClose : (onBack ?? onClose)}
      onDismiss={onDismiss}
    >
      <SafeAreaProvider style={styles.fill}>
        <SafeAreaView
          testID={testID}
          accessibilityViewIsModal
          style={[styles.fill, { backgroundColor: colors.background }]}
        >
          <View style={styles.header}>
            {onBack ? (
              <Pressable
                accessibilityRole="button"
                accessibilityLabel="Back"
                onPress={onBack}
                style={styles.headerButton}
              >
                <Text style={{ color: colors.action }}>Back</Text>
              </Pressable>
            ) : null}
            {largeText ? <View style={styles.fillTitle} /> : heading}
            {rightAction ?? (
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={closeLabel}
                onPress={onClose}
                style={styles.headerButton}
              >
                <Text style={{ color: colors.action, fontWeight: "600" }}>{closeLabel}</Text>
              </Pressable>
            )}
          </View>
          {scroll ? (
            <ScrollView
              keyboardShouldPersistTaps="handled"
              automaticallyAdjustKeyboardInsets={ios}
              contentContainerStyle={styles.content}
            >
              {largeText ? heading : null}
              {children}
            </ScrollView>
          ) : (
            <>
              {largeText ? <View style={styles.pinnedTitle}>{heading}</View> : null}
              <View style={styles.fill}>{children}</View>
            </>
          )}
        </SafeAreaView>
      </SafeAreaProvider>
    </Modal>
  );
}

const styles = StyleSheet.create({
  fill: { flex: 1, minHeight: 0 },
  header: {
    minHeight: 56,
    flexDirection: "row",
    alignItems: "center",
    paddingHorizontal: 20,
    gap: 12,
  },
  headerButton: { minWidth: 44, minHeight: 44, justifyContent: "center", alignItems: "center" },
  fillTitle: { flex: 1 },
  pinnedTitle: { paddingHorizontal: 20 },
  title: { paddingVertical: 8, fontSize: 17, fontWeight: "600" },
  content: { paddingHorizontal: 20, paddingBottom: 24, gap: 8 },
});
