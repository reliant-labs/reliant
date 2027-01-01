import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { TranscriptJumpControls } from "../src/components/transcript-jump-controls";

it("offers only the way back to the bottom, disabled while already there", async () => {
  const bottom = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<TranscriptJumpControls canJumpToBottom={false} onJumpToBottom={bottom} />);
  });
  const buttons = () =>
    tree.root.findAll(
      (node) =>
        node.props.accessibilityRole === "button" && typeof node.props.onPress === "function",
    );
  expect(buttons().map((button) => button.props.accessibilityLabel)).toEqual(["Scroll to bottom"]);
  expect(buttons()[0].props.disabled).toBe(true);
  expect(buttons()[0].props.accessibilityState.disabled).toBe(true);
  act(() => tree.update(<TranscriptJumpControls canJumpToBottom onJumpToBottom={bottom} />));
  expect(buttons()[0].props.disabled).toBe(false);
  act(() => buttons()[0].props.onPress());
  expect(bottom).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});
