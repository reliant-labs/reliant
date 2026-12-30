import { useState } from "react";
import { Platform, Pressable, StyleSheet, Text, View } from "react-native";
import { usePalette } from "../lib/theme";

// Keep very large tool results from laying out an unbounded native Text node by
// default. The complete original remains available on request.
const PREVIEW_LENGTH = 12000;

export function CodeBlock({ content, language }: { content: string; language?: string }) {
  const c = usePalette();
  const [showAll, setShowAll] = useState(false);
  const long = content.length > PREVIEW_LENGTH;
  const displayed = long && !showAll ? content.slice(0, PREVIEW_LENGTH) : content;
  return (
    <View style={[styles.container, { backgroundColor: c.surface, borderColor: c.border }]}>
      {language ? <Text style={[styles.language, { color: c.quiet }]}>{language}</Text> : null}
      <Text selectable style={[styles.code, { color: c.ink }]}>
        {displayed}
      </Text>
      {long ? (
        <Pressable
          accessibilityRole="button"
          accessibilityState={{ expanded: showAll }}
          onPress={() => setShowAll((value) => !value)}
          style={styles.toggle}
        >
          <Text style={{ color: c.action }}>{showAll ? "Show less" : "Show full content"}</Text>
        </Pressable>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  container: {
    minWidth: 0,
    maxWidth: "100%",
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 8,
    padding: 10,
  },
  language: { fontSize: 12, marginBottom: 6 },
  code: {
    fontFamily: Platform.select({ ios: "Menlo", default: "monospace" }),
    fontSize: 13,
    lineHeight: 19,
    flexShrink: 1,
  },
  toggle: { minHeight: 44, justifyContent: "center" },
});
