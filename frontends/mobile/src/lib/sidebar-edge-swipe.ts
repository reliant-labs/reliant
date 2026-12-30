import { useMemo } from "react";
import { PanResponder } from "react-native";

// Screen coordinates are intentional: a safe-area inset is not the screen edge.
const EDGE = 24;
const ACTIVATE = 18;
const COMPLETE = 48;
const VERTICAL_SLOP = 12;

/** Classify a single touch without taking ownership of taps or vertical scrolling. */
export function edgeSwipeMovement(startX: number, dx: number, dy: number, touches: number) {
  if (
    touches !== 1 ||
    startX < 0 ||
    startX > EDGE ||
    Math.abs(dy) > VERTICAL_SLOP ||
    dx < -VERTICAL_SLOP
  )
    return "reject";
  if (dx >= ACTIVATE && dx > Math.abs(dy) * 2) return "capture";
  return "wait";
}

export function useSidebarEdgeSwipe(enabled: boolean, onOpen: () => void) {
  return useMemo(() => makeResponder(enabled, onOpen), [enabled, onOpen]);
}

function makeResponder(enabled: boolean, onOpen: () => void) {
  let eligible = false;
  let startX = -1;
  return PanResponder.create({
    onStartShouldSetPanResponderCapture: (event) => {
      startX = event.nativeEvent.pageX;
      eligible = enabled && event.nativeEvent.touches.length === 1 && startX <= EDGE;
      return false;
    },
    onMoveShouldSetPanResponderCapture: (event, gesture) => {
      if (!eligible || !enabled) return false;
      const result = edgeSwipeMovement(
        startX,
        gesture.dx,
        gesture.dy,
        event.nativeEvent.touches.length,
      );
      if (result === "reject") eligible = false;
      return result === "capture";
    },
    onPanResponderMove: (event, gesture) => {
      if (
        edgeSwipeMovement(startX, gesture.dx, gesture.dy, event.nativeEvent.touches.length) ===
        "reject"
      )
        eligible = false;
    },
    onPanResponderRelease: (_event, gesture) => {
      if (eligible && enabled && gesture.dx >= COMPLETE && Math.abs(gesture.dy) <= VERTICAL_SLOP)
        onOpen();
      eligible = false;
    },
    onPanResponderTerminate: () => {
      eligible = false;
    },
    onPanResponderTerminationRequest: () => true,
  }).panHandlers;
}
