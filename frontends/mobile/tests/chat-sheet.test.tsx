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
