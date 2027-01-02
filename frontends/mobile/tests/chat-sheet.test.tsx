import { expect, it, jest } from "@jest/globals";
import { Modal, ScrollView, Text } from "react-native";
import { SafeAreaProvider, SafeAreaView } from "react-native-safe-area-context";
import { act, create } from "react-test-renderer";
import { ChatSheet } from "../src/components/chat-sheet";

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({ background: "white", ink: "black", action: "blue" }),
}));

it("uses UIKit's form sheet and closes the whole sheet on native dismissal", async () => {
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
  const modal = tree.root.findByType(Modal);
  expect(modal.props.presentationStyle).toBe("formSheet");
  expect(modal.props.allowSwipeDismissal).toBe(true);
  expect(modal.props.transparent).toBeFalsy();
  expect(modal.findByType(SafeAreaProvider).findByType(SafeAreaView).props.testID).toBe("sheet");
  expect(modal.findByType(ScrollView).props.automaticallyAdjustKeyboardInsets).toBe(true);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Back" }).props.onPress());
  expect(back).toHaveBeenCalledTimes(1);
  expect(close).not.toHaveBeenCalled();
  await act(async () => modal.props.onRequestClose());
  expect(close).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("names its close button Done unless closing throws something away", async () => {
  const close = jest.fn();
  const sheet = (closeLabel?: "Cancel") => (
    <ChatSheet visible onClose={close} title="Rename chat" closeLabel={closeLabel}>
      <Text>Content</Text>
    </ChatSheet>
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(sheet());
  });
  const words = () => tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(words()).toContain("Done");
  await act(async () => tree.update(sheet("Cancel")));
  expect(words()).toContain("Cancel");
  expect(words()).not.toContain("Done");
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Cancel" }).props.onPress());
  expect(close).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
});
