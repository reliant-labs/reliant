import MarkdownIt from "markdown-it";
import { Fragment, memo, useMemo, type ReactNode } from "react";
import { Linking, ScrollView, StyleSheet, Text, View } from "react-native";
import { usePalette, type Palette } from "../lib/theme";
import { CodeBlock } from "./code-block";

// HTML is text, never an embedded view. Images render their alt text only.
const markdown = new MarkdownIt({ html: false, linkify: true, breaks: false });

type Token = ReturnType<typeof markdown.parse>[number];
type Node = { token: Token; children: Node[] };
function tree(tokens: Token[]): Node[] {
  const root: Node[] = [];
  const stack: Node[][] = [root];
  for (const token of tokens) {
    if (token.nesting === -1) {
      if (stack.length > 1) stack.pop();
    } else {
      const node: Node = { token, children: token.children ? tree(token.children) : [] };
      stack[stack.length - 1].push(node);
      if (token.nesting === 1) stack.push(node.children);
    }
  }
  return root;
}

export function safeMarkdownUrl(value: string): string | undefined {
  try {
    const url = new URL(value);
    return (url.protocol === "https:" || url.protocol === "http:") &&
      url.hostname &&
      !url.username &&
      !url.password
      ? url.href
      : undefined;
  } catch {
    return undefined;
  }
}

function inline(nodes: Node[], colors: Palette): ReactNode[] {
  return nodes.map(({ token, children }, index) => {
    const content = children.length ? inline(children, colors) : token.content;
    switch (token.type) {
      case "text":
        return <Fragment key={index}>{token.content}</Fragment>;
      case "softbreak":
        return <Fragment key={index}> </Fragment>;
      case "hardbreak":
        return <Fragment key={index}>{"\n"}</Fragment>;
      case "image":
        return <Fragment key={index}>{content}</Fragment>;
      case "code_inline":
        return (
          <Text key={index} style={[styles.inlineCode, { backgroundColor: colors.surface }]}>
            {token.content}
          </Text>
        );
      case "strong_open":
        return (
          <Text key={index} style={styles.strong}>
            {content}
          </Text>
        );
      case "em_open":
        return (
          <Text key={index} style={styles.em}>
            {content}
          </Text>
        );
      case "s_open":
        return (
          <Text key={index} style={styles.strike}>
            {content}
          </Text>
        );
      case "link_open": {
        const url = safeMarkdownUrl(String(token.attrGet("href") ?? ""));
        return (
          <Text
            key={index}
            accessibilityRole={url ? "link" : undefined}
            onPress={
              url
                ? () => {
                    void Linking.openURL(url).catch(() => undefined);
                  }
                : undefined
            }
            style={url ? { color: colors.action, textDecorationLine: "underline" } : undefined}
          >
            {content}
          </Text>
        );
      }
      default:
        return <Fragment key={index}>{content}</Fragment>;
    }
  });
}

function blocks(nodes: Node[], colors: Palette): ReactNode[] {
  return nodes.map(({ token, children }, index) => {
    switch (token.type) {
      case "inline":
        return (
          <Text key={index} selectable style={[styles.text, { color: colors.ink }]}>
            {inline(children, colors)}
          </Text>
        );
      case "paragraph_open":
        return (
          <View key={index} style={styles.paragraph}>
            {blocks(children, colors)}
          </View>
        );
      case "heading_open":
        return (
          <Text
            key={index}
            selectable
            accessibilityRole="header"
            style={[
              styles.text,
              styles.heading,
              {
                color: colors.ink,
                fontSize: token.tag === "h1" ? 22 : token.tag === "h2" ? 20 : 18,
              },
            ]}
          >
            {children.flatMap((child) => inline(child.children, colors))}
          </Text>
        );
      case "fence":
      case "code_block":
        return (
          <CodeBlock
            key={index}
            content={token.content}
            language={token.info.trim().split(/\s+/)[0] || undefined}
          />
        );
      case "blockquote_open":
        return (
          <View key={index} style={[styles.quote, { borderColor: colors.border }]}>
            {blocks(children, colors)}
          </View>
        );
      case "bullet_list_open":
      case "ordered_list_open": {
        const start = Number(token.attrGet("start") ?? 1);
        return (
          <View key={index} style={styles.list}>
            {children.map((child, i) => (
              <View key={i} style={styles.listItem}>
                <Text selectable style={[styles.text, { color: colors.ink }]}>
                  {token.type === "bullet_list_open" ? "•" : `${start + i}.`}
                </Text>
                <View style={styles.listContent}>{blocks(child.children, colors)}</View>
              </View>
            ))}
          </View>
        );
      }
      case "table_open":
        return (
          <ScrollView key={index} horizontal>
            <View style={[styles.table, { borderColor: colors.border }]}>
              {blocks(children, colors)}
            </View>
          </ScrollView>
        );
      case "thead_open":
      case "tbody_open":
        return <View key={index}>{blocks(children, colors)}</View>;
      case "tr_open":
        return (
          <View key={index} style={[styles.tableRow, { borderColor: colors.border }]}>
            {blocks(children, colors)}
          </View>
        );
      case "th_open":
        return (
          <View key={index} style={[styles.cell, { backgroundColor: colors.surface }]}>
            <Text selectable style={[styles.text, styles.strong, { color: colors.ink }]}>
              {children.flatMap((child) => inline(child.children, colors))}
            </Text>
          </View>
        );
      case "td_open":
        return (
          <View key={index} style={styles.cell}>
            {blocks(children, colors)}
          </View>
        );
      case "hr":
        return <View key={index} style={[styles.rule, { borderColor: colors.border }]} />;
      default:
        return <Fragment key={index}>{blocks(children, colors)}</Fragment>;
    }
  });
}

/** Parse every update independently, including incomplete streaming input. */
export const AgentMarkdown = memo(function AgentMarkdown({ content }: { content: string }) {
  const colors = usePalette();
  const nodes = useMemo(() => tree(markdown.parse(content, {})), [content]);
  return <View style={styles.root}>{blocks(nodes, colors)}</View>;
});

const styles = StyleSheet.create({
  root: { gap: 8, minWidth: 0 },
  text: { fontSize: 16, lineHeight: 24 },
  paragraph: { minWidth: 0 },
  heading: { fontWeight: "700" },
  strong: { fontWeight: "700" },
  em: { fontStyle: "italic" },
  strike: { textDecorationLine: "line-through" },
  inlineCode: { fontFamily: "monospace" },
  quote: { borderLeftWidth: 3, paddingLeft: 12 },
  list: { gap: 4 },
  listItem: { flexDirection: "row", gap: 8 },
  listContent: { flex: 1, gap: 4 },
  table: { borderWidth: StyleSheet.hairlineWidth },
  tableRow: { flexDirection: "row", borderBottomWidth: StyleSheet.hairlineWidth },
  cell: { width: 160, padding: 6 },
  rule: { borderTopWidth: StyleSheet.hairlineWidth },
});
