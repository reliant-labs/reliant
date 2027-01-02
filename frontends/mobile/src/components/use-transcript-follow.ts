import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import type { FlatList, NativeScrollEvent, NativeSyntheticEvent } from "react-native";

import { scrollToListEnd } from "./use-transcript-viewport";

/** Closer than this to the end counts as the end, when scrolling toward it. */
const NEAR_END = 72;
/** A finger moves about this much without meaning to scroll the other way. */
const TURN = 24;
/** How soon a glide starts after the finger lifts, if it does. */
const GLIDE_STARTS_WITHIN = 120;

/**
 * Keeps a transcript at its newest row while the person leaves it there. The
 * list is never moved under a finger or while it glides: what arrives then is
 * caught up with once it is still, and only if it was left at the end.
 */
export function useTranscriptFollow<T>(list: RefObject<FlatList<T> | null>) {
  /** Whether to go to the end when the list grows now. */
  const followLatest = useRef(true);
  const reading = useRef(false);
  const gesture = useRef<"drag" | "glide" | null>(null);
  const settling = useRef<ReturnType<typeof setTimeout> | null>(null);
  const leftAtEnd = useRef(true);
  // Judged by which way the list moves, because its end moves too: how far it
  // got before turning back, and where the end was when the gesture began.
  const turnedAt = useRef<number | null>(null);
  const goal = useRef(Infinity);
  const last = useRef({ y: 0, content: 0 });
  const fromEnd = useRef(0);
  const [canJumpToBottom, setCanJumpToBottom] = useState(false);

  const endGesture = useCallback(() => {
    if (settling.current) clearTimeout(settling.current);
    settling.current = null;
    gesture.current = null;
  }, []);
  useEffect(() => endGesture, [endGesture]);

  const leave = useCallback(() => {
    leftAtEnd.current = false;
    followLatest.current = false;
    turnedAt.current = null;
    setCanJumpToBottom(true);
  }, []);
  /** Opening a row grows it below the tap, so the list must not go to its end. */
  const hold = useCallback(() => {
    reading.current = true;
    leave();
  }, [leave]);
  const goToEnd = useCallback(
    (animated: boolean) => {
      endGesture();
      reading.current = false;
      leftAtEnd.current = true;
      followLatest.current = true;
      turnedAt.current = null;
      setCanJumpToBottom(false);
      scrollToListEnd(list.current, animated);
    },
    [endGesture, list],
  );

  const settle = useCallback(() => {
    if (!gesture.current) return;
    endGesture();
    followLatest.current = leftAtEnd.current;
    if (leftAtEnd.current && fromEnd.current > 1) scrollToListEnd(list.current, true);
  }, [endGesture, list]);

  /** Where the list is now, whoever moved it there. */
  function track({ contentOffset: { y }, contentSize, layoutMeasurement }: NativeScrollEvent) {
    if (reading.current) return;
    const end = contentSize.height - layoutMeasurement.height;
    const grown = contentSize.height - last.current.content;
    // Older rows put in above carry the list down with them, unlike new ones.
    if (gesture.current && grown > 0 && y - last.current.y > grown / 2) {
      goal.current += grown;
      if (turnedAt.current !== null) turnedAt.current += grown;
    }
    last.current = { y, content: contentSize.height };
    fromEnd.current = end - y;
    const turned = turnedAt.current;
    const near = y > (gesture.current ? Math.min(goal.current, end) : end) - NEAR_END;
    if (fromEnd.current <= 1) leftAtEnd.current = true;
    else if (turned === null) leftAtEnd.current = near || (leftAtEnd.current && !gesture.current);
    else if (y < turned - TURN) leftAtEnd.current = false;
    else if (y > turned + TURN && near) leftAtEnd.current = true;
    const furthest = leftAtEnd.current ? Math.max : Math.min;
    // Past the end it only springs back, which is not turning away.
    turnedAt.current = Math.min(furthest(turned ?? y, y), end);
    if (!gesture.current) followLatest.current = leftAtEnd.current;
    setCanJumpToBottom(!leftAtEnd.current);
  }

  const gestures = {
    onScrollBeginDrag({ nativeEvent }: NativeSyntheticEvent<NativeScrollEvent>) {
      const { contentOffset, contentSize, layoutMeasurement } = nativeEvent;
      endGesture();
      gesture.current = "drag";
      reading.current = false;
      followLatest.current = false;
      // The list may have moved without being tracked since the last gesture.
      last.current = { y: contentOffset.y, content: contentSize.height };
      goal.current = contentSize.height - layoutMeasurement.height;
      turnedAt.current = Math.min(contentOffset.y, goal.current);
    },
    onScrollEndDrag({ nativeEvent }: NativeSyntheticEvent<NativeScrollEvent>) {
      if (!gesture.current) return;
      gesture.current = "glide";
      const still = Math.abs(nativeEvent.velocity?.y ?? 0) < 0.01;
      if (still && fromEnd.current >= 0) settle();
      else settling.current = setTimeout(settle, GLIDE_STARTS_WITHIN);
    },
    onMomentumScrollBegin() {
      if (settling.current) clearTimeout(settling.current);
      settling.current = null;
    },
    onMomentumScrollEnd() {
      // The app's own scrolls end with this too, even under a finger.
      if (gesture.current === "glide") settle();
    },
    /** A tap on the status bar, which is no drag. */
    onScrollToTop: leave,
  };

  return { followLatest, gesture, canJumpToBottom, track, hold, goToEnd, gestures };
}
