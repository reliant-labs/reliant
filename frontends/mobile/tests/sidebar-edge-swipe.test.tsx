import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { View } from "react-native";
import { edgeSwipeMovement, useSidebarEdgeSwipe } from "../src/lib/sidebar-edge-swipe";

jest.mock("react-native/Libraries/Interaction/PanResponder", () => ({
  __esModule: true,
  default: { create: (config: Record<string, unknown>) => ({ panHandlers: config }) },
}));

it("only recognizes a single inward, predominantly horizontal motion from the screen edge", () => {
  expect(edgeSwipeMovement(0, 18, 3, 1)).toBe("capture");
  expect(edgeSwipeMovement(24, 10, 2, 1)).toBe("wait");
  expect(edgeSwipeMovement(25, 50, 0, 1)).toBe("reject");
  expect(edgeSwipeMovement(0, 30, 13, 1)).toBe("reject");
  expect(edgeSwipeMovement(0, -15, 0, 1)).toBe("reject");
  expect(edgeSwipeMovement(0, 30, 0, 2)).toBe("reject");
});

it("opens only after a completed swipe, and respects disabled and cancelled gestures", () => {
  const open = jest.fn();
  function Harness({ enabled }: { enabled: boolean }) {
    return <View {...useSidebarEdgeSwipe(enabled, open)} />;
  }
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(<Harness enabled />);
  });
  const handlers = () => tree.root.findByType(View).props;
  const event = (x: number, touches = 1) => ({
    nativeEvent: { pageX: x, touches: Array(touches).fill({}) },
  });
  const motion = (dx: number, dy = 0) => ({ dx, dy });
  const start = (x = 0) => handlers().onStartShouldSetPanResponderCapture(event(x));
  const move = (dx: number, dy = 0) =>
    handlers().onMoveShouldSetPanResponderCapture(event(0), motion(dx, dy));
  const release = (dx: number, dy = 0) =>
    handlers().onPanResponderRelease(event(0, 0), motion(dx, dy));
  expect(start()).toBe(false);
  expect(move(20)).toBe(true);
  release(35);
  expect(open).not.toHaveBeenCalled();
  start();
  move(20);
  release(60);
  expect(open).toHaveBeenCalledTimes(1);
  start();
  expect(move(0, 20)).toBe(false);
  expect(move(60)).toBe(false);
  start(30);
  expect(move(60)).toBe(false);
  start();
  move(20);
  handlers().onPanResponderTerminate(event(0), motion(20));
  release(60);
  act(() => {
    tree.update(<Harness enabled={false} />);
  });
  start();
  expect(move(60)).toBe(false);
  release(60);
  expect(open).toHaveBeenCalledTimes(1);
});
