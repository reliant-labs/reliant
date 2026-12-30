import { expect, it, jest } from "@jest/globals";
import { StyleSheet, Text } from "react-native";
import { act, create } from "react-test-renderer";
import { ChatSheet } from "../src/components/chat-sheet";

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({ top: 50, bottom: 30, left: 0, right: 60 }),
}));
jest.mock("expo-status-bar", () => ({ useVerticalBarEdgeIOS: () => "trailing" }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({ background: "white", ink: "black", action: "blue" }),
}));

it("keeps the panel inside safe edges and routes native back to the subpage", async () => {
  const close = jest.fn();
  const back = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ChatSheet visible onClose={close} onBack={back} title="Model" testID="sheet">
        <Text>Content</Text>
      </ChatSheet>,
    );
  });
  const modal = tree.root.findByProps({ transparent: true });
  expect(modal.props.presentationStyle).not.toBe("pageSheet");
  expect(modal.props.onRequestClose).toBe(back);
  const panel = tree.root.findAllByProps({ testID: "sheet" }).find((node) => node.props.style)!;
  expect(StyleSheet.flatten(panel.props.style).maxHeight).toBeGreaterThan(0);
  const overlay = panel.parent!;
  expect(StyleSheet.flatten(overlay.props.style)).toMatchObject({
    paddingTop: 50,
    paddingBottom: 30,
    paddingRight: 60,
  });
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  expect(close).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});
