import { useVerticalBarEdgeIOS } from "expo-status-bar";
import type { ReactNode } from "react";
import {
  I18nManager,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  useWindowDimensions,
  View,
} from "react-native";
import { SafeAreaProvider, useSafeAreaInsets } from "react-native-safe-area-context";
import { usePalette } from "../lib/theme";

export type ChatSheetProps = {
  visible: boolean;
  onClose: () => void;
  title: string;
  onBack?: () => void;
  rightAction?: ReactNode;
  testID?: string;
  scroll?: boolean;
  children: ReactNode;
};

/** A bounded, status-safe modal for chat settings and their subpages. */
export function ChatSheet(props: ChatSheetProps) {
  const insets = useSafeAreaInsets();
  const { width, height } = useWindowDimensions();
  return (
    <Modal
      visible={props.visible}
      transparent
      animationType="fade"
      statusBarTranslucent
      onRequestClose={props.onBack ?? props.onClose}
    >
      <SafeAreaProvider initialMetrics={{ frame: { x: 0, y: 0, width, height }, insets }}>
        <SheetContents {...props} />
      </SafeAreaProvider>
    </Modal>
  );
}

function SheetContents({
  onClose,
  onBack,
  title,
  rightAction,
  testID,
  scroll = true,
  children,
}: ChatSheetProps) {
  const colors = usePalette();
  const insets = useSafeAreaInsets();
  const { height } = useWindowDimensions();
  const verticalEdge = useVerticalBarEdgeIOS();
  // A vertical iOS status bar occupies a side edge rather than the top.
  const edgeOnLeft = verticalEdge === (I18nManager.isRTL ? "trailing" : "leading");
  const left = Math.max(insets.left, verticalEdge && edgeOnLeft ? 24 : 0);
  const right = Math.max(insets.right, verticalEdge && !edgeOnLeft ? 24 : 0);
  return (
    <View
      style={[
        styles.overlay,
        {
          paddingTop: Math.max(insets.top, 12),
          paddingBottom: Math.max(insets.bottom, 12),
          paddingLeft: Math.max(left, 12),
          paddingRight: Math.max(right, 12),
        },
      ]}
    >
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Dismiss sheet"
        onPress={onClose}
        style={StyleSheet.absoluteFill}
      />
      <View
        testID={testID}
        accessibilityViewIsModal
        style={[
          styles.panel,
          {
            backgroundColor: colors.background,
            maxHeight: Math.max(0, height - Math.max(insets.top, 12) - Math.max(insets.bottom, 12)),
          },
        ]}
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
          <Text
            accessibilityRole="header"
            numberOfLines={1}
            style={[styles.title, { color: colors.ink }]}
          >
            {title}
          </Text>
          {rightAction ?? (
            <Pressable
              accessibilityRole="button"
              accessibilityLabel="Done"
              onPress={onClose}
              style={styles.headerButton}
            >
              <Text style={{ color: colors.action, fontWeight: "600" }}>Done</Text>
            </Pressable>
          )}
        </View>
        {scroll ? (
          <ScrollView keyboardShouldPersistTaps="handled" contentContainerStyle={styles.content}>
            {children}
          </ScrollView>
        ) : (
          children
        )}
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  overlay: { flex: 1, justifyContent: "flex-end", backgroundColor: "rgba(0,0,0,0.5)" },
  panel: {
    width: "100%",
    maxWidth: 640,
    alignSelf: "center",
    borderRadius: 20,
    overflow: "hidden",
    flexShrink: 1,
  },
  header: {
    minHeight: 56,
    flexDirection: "row",
    alignItems: "center",
    paddingHorizontal: 20,
    gap: 12,
  },
  headerButton: { minHeight: 44, justifyContent: "center" },
  title: { flex: 1, fontSize: 17, fontWeight: "600" },
  content: { paddingHorizontal: 20, paddingBottom: 24, gap: 8 },
});
