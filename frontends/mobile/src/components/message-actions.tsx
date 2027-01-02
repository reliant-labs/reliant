import * as Clipboard from "expo-clipboard";
import { useEffect, useRef, useState, type ComponentRef } from "react";
import { AccessibilityInfo, findNodeHandle, Pressable, StyleSheet, Text, View } from "react-native";

import { usePalette } from "../lib/theme";
import { useActionMenu, type MenuItem } from "./action-menu";
import { NativeIcon } from "./native-icon";

/**
 * The line under a message: when it was written, and a menu to copy it,
 * reply to part of it or branch from it. A button, because holding a message selects its text.
 */
export function MessageActions({
  time,
  text,
  trailing = false,
  onReplyToPart,
  onBranch,
}: {
  time?: string;
  /** What Copy copies: all the message says, not only the part above. */
  text: string;
  trailing?: boolean;
  onReplyToPart?: () => void;
  onBranch?: () => void;
}) {
  const c = usePalette();
  const menu = useActionMenu();
  const anchor = useRef<ComponentRef<typeof View>>(null);
  const [result, setResult] = useState("");
  useEffect(() => {
    if (!result) return;
    const timer = setTimeout(() => setResult(""), 2000);
    return () => clearTimeout(timer);
  }, [result]);
  async function copy() {
    const copied = await Clipboard.setStringAsync(text).catch(() => false);
    const said = copied ? "Copied" : "Couldn’t copy";
    setResult(said);
    AccessibilityInfo.announceForAccessibility(said);
  }
  const items: MenuItem[] = [];
  if (text) items.push({ label: "Copy message", icon: "doc.on.doc", onPress: () => void copy() });
  if (text.trim() && onReplyToPart)
    items.push({ label: "Reply to part", icon: "arrowshape.turn.up.left", onPress: onReplyToPart });
  if (onBranch)
    items.push({ label: "Branch from here", icon: "arrow.triangle.branch", onPress: onBranch });
  if (!time && !items.length) return null;
  return (
    <View style={[styles.line, trailing && styles.trailing]}>
      {time ? <Text style={[styles.meta, { color: c.quiet }]}>{time}</Text> : null}
      {items.length ? (
        <Pressable
          ref={anchor}
          accessibilityRole="button"
          accessibilityLabel="Message actions"
          hitSlop={8}
          onPress={() => menu.show({ items, anchor: findNodeHandle(anchor.current) ?? undefined })}
          style={({ pressed }) => [styles.button, { opacity: pressed ? 0.5 : 1 }]}
        >
          <NativeIcon name="ellipsis" size={16} color={c.quiet} />
        </Pressable>
      ) : null}
      {result ? <Text style={[styles.meta, { color: c.quiet }]}>{result}</Text> : null}
      {menu.element}
    </View>
  );
}

const styles = StyleSheet.create({
  line: { minHeight: 28, flexDirection: "row", alignItems: "center", gap: 6 },
  trailing: { flexDirection: "row-reverse" },
  meta: { fontSize: 12 },
  button: { width: 28, height: 28, alignItems: "center", justifyContent: "center" },
});
