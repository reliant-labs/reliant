import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { StyleSheet, View } from "react-native";
import { TranscriptJumpControls } from "../src/components/transcript-jump-controls";

it.each(["rail", "inline"] as const)(
  "renders accessible %s actions with independent disabled states",
  async (placement) => {
    const bottom = jest.fn();
    const lastUser = jest.fn();
    const props = {
      canJumpToBottom: false,
      canJumpToLastUserMessage: true,
      onJumpToBottom: bottom,
      onJumpToLastUserMessage: lastUser,
    };
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(<TranscriptJumpControls placement={placement} {...props} />);
    });
    const buttons = tree.root.findAll(
      (node) =>
        node.props.accessibilityRole === "button" && typeof node.props.onPress === "function",
    );
    expect(buttons.map((button) => button.props.accessibilityLabel)).toEqual(
      placement === "rail"
        ? ["Scroll to last user message", "Scroll to bottom"]
        : ["Scroll to bottom", "Scroll to last user message"],
    );
    const bottomButton = buttons.find(
      (button) => button.props.accessibilityLabel === "Scroll to bottom",
    )!;
    const lastUserButton = buttons.find(
      (button) => button.props.accessibilityLabel === "Scroll to last user message",
    )!;
    expect(bottomButton.props.disabled).toBe(true);
    expect(bottomButton.props.accessibilityState.disabled).toBe(true);
    expect(lastUserButton.props.disabled).toBe(false);
    act(() => lastUserButton.props.onPress());
    expect(lastUser).toHaveBeenCalledTimes(1);
    expect(bottom).not.toHaveBeenCalled();
    const capsule = tree.root.findAllByType(View)[0];
    expect(StyleSheet.flatten(capsule.props.style).flexDirection).toBe(
      placement === "rail" ? "column" : "row",
    );
    act(() =>
      tree.update(<TranscriptJumpControls placement={placement} {...props} canJumpToBottom />),
    );
    act(() =>
      tree.root
        .findAll(
          (node) =>
            node.props.accessibilityLabel === "Scroll to bottom" &&
            typeof node.props.onPress === "function",
        )[0]
        .props.onPress(),
    );
    expect(bottom).toHaveBeenCalledTimes(1);
    act(() => tree.unmount());
  },
);
