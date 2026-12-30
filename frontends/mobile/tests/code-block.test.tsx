import { expect, it } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import { CodeBlock } from "../src/components/code-block";

it("preserves selectable fence content even when tagged JSON", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<CodeBlock language="json" content={'{"x":1}'} />);
  });
  const text = tree.root.findAllByType(Text).find((node) => node.props.selectable);
  expect(text?.props.children).toBe('{"x":1}');
  act(() => tree.unmount());
});

it("bounds a large preview and lets the reader reveal the complete content", async () => {
  const content = "x".repeat(13000);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<CodeBlock content={content} />);
  });
  expect(tree.root.findByProps({ selectable: true }).props.children.length).toBeLessThan(
    content.length,
  );
  act(() => tree.root.findByProps({ accessibilityRole: "button" }).props.onPress());
  expect(tree.root.findByProps({ selectable: true }).props.children).toBe(content);
  act(() => tree.unmount());
});
