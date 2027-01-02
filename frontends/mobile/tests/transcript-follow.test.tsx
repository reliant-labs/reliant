import { afterEach, beforeEach, describe, expect, it, jest } from "@jest/globals";
import { useLayoutEffect } from "react";
import type { FlatList } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { useTranscriptFollow } from "../src/components/use-transcript-follow";

const HEIGHT = 500;
const scrollToEnd = jest.fn();
const list = { current: { getNativeScrollRef: () => ({ scrollToEnd }) } } as unknown as {
  current: FlatList<unknown>;
};
let follow: ReturnType<typeof useTranscriptFollow>;
let tree: ReactTestRenderer;
let content: number;
let y: number;

function Probe() {
  const next = useTranscriptFollow(list);
  useLayoutEffect(() => {
    follow = next;
  });
  return null;
}
const event = (velocity = 0) =>
  ({
    nativeEvent: {
      contentOffset: { x: 0, y },
      contentSize: { width: 400, height: content },
      layoutMeasurement: { width: 400, height: HEIGHT },
      velocity: { x: 0, y: velocity },
    },
  }) as Parameters<typeof follow.gestures.onScrollEndDrag>[0];
const end = () => content - HEIGHT;
const moveTo = (...stops: number[]) =>
  act(() => {
    for (y of stops) follow.track(event().nativeEvent);
  });
const grab = () => act(() => follow.gestures.onScrollBeginDrag(event()));
const release = (velocity = 0) =>
  act(() => {
    follow.track(event().nativeEvent);
    follow.gestures.onScrollEndDrag(event(velocity));
  });
/** The agent writes: what the transcript does when its content grows. */
const grow = (by: number) =>
  act(() => {
    content += by;
    if (follow.followLatest.current) scrollToEnd({ animated: false });
  });

beforeEach(() => {
  jest.useFakeTimers();
  content = 2000;
  act(() => {
    tree = create(<Probe />);
  });
  moveTo(end());
  scrollToEnd.mockClear();
});
afterEach(() => {
  act(() => tree.unmount());
  jest.useRealTimers();
});

it("goes to each new row while nobody is scrolling", () => {
  grow(100);
  expect(scrollToEnd).toHaveBeenCalledTimes(1);
});

describe("under a finger", () => {
  it("never moves the list, and catches up once it is let go at the end", () => {
    grab();
    moveTo(y - 10);
    for (let i = 0; i < 5; i++) grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
    release();
    expect(scrollToEnd.mock.calls).toEqual([[{ animated: true }]]);
    grow(100);
    expect(scrollToEnd).toHaveBeenCalledTimes(2);
  });

  it("stays where a slow pull away leaves it", () => {
    grab();
    for (let i = 0; i < 20; i++) {
      moveTo(y - 3);
      grow(20);
    }
    release();
    grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
    expect(follow.canJumpToBottom).toBe(true);
  });

  it("does not take the spring back from past the end for leaving", () => {
    grab();
    moveTo(end() + 40, end() + 120);
    release(0);
    expect(scrollToEnd).not.toHaveBeenCalled();
    moveTo(end() + 50, end());
    act(() => follow.gestures.onMomentumScrollEnd());
    grow(100);
    expect(scrollToEnd).toHaveBeenCalledTimes(1);
    expect(follow.canJumpToBottom).toBe(false);
  });
});

describe("coming back to the end", () => {
  beforeEach(() => {
    grab();
    moveTo(900);
    release();
    expect(follow.canJumpToBottom).toBe(true);
  });

  it("reaches it even though the agent has moved it on since", () => {
    grab();
    const goal = end();
    grow(400);
    release(3);
    act(() => follow.gestures.onMomentumScrollBegin());
    moveTo(1100, 1300, goal - 20, goal);
    grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
    act(() => follow.gestures.onMomentumScrollEnd());
    expect(scrollToEnd.mock.calls).toEqual([[{ animated: true }]]);
  });

  it("does not follow from partway down", () => {
    grab();
    moveTo(1100, 1300);
    release();
    grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
    expect(follow.canJumpToBottom).toBe(true);
  });

  it("does not take older rows loading above for reaching it", () => {
    grab();
    moveTo(600, 300);
    content += 3000;
    moveTo(3290, 3100);
    release();
    grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
    expect(follow.canJumpToBottom).toBe(true);
  });

  it("does not take older rows loading after the finger lifts for reaching it", () => {
    grab();
    moveTo(300);
    release();
    content += 3000;
    moveTo(3300);
    grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
    expect(follow.canJumpToBottom).toBe(true);
  });

  it("goes by where the end is now, not where it last was", () => {
    // Nothing tells the list's owner about this while nobody is scrolling.
    grow(3000);
    grab();
    moveTo(1600, 2000);
    release();
    grow(100);
    expect(scrollToEnd).not.toHaveBeenCalled();
  });

  it("the jump button follows at once, even during a glide", () => {
    grab();
    release(3);
    act(() => follow.goToEnd(true));
    grow(100);
    expect(scrollToEnd.mock.calls).toEqual([[{ animated: true }], [{ animated: false }]]);
    act(() => jest.runAllTimers());
    expect(scrollToEnd).toHaveBeenCalledTimes(2);
  });
});

it("settles when the finger lifts moving, but no glide follows", () => {
  grab();
  moveTo(y - 5);
  grow(100);
  release(0.5);
  expect(scrollToEnd).not.toHaveBeenCalled();
  act(() => jest.runAllTimers());
  expect(scrollToEnd).toHaveBeenCalledTimes(1);
});

it("keeps an opened row where it was tapped", () => {
  act(() => follow.hold());
  grow(300);
  moveTo(end());
  grow(300);
  expect(scrollToEnd).not.toHaveBeenCalled();
  expect(follow.canJumpToBottom).toBe(true);
});
