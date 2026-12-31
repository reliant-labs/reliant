import { useCallback, useEffect, useMemo, useRef, type RefObject } from "react";
import {
  View,
  type FlatList,
  type FlatListProps,
  type LayoutChangeEvent,
  type NativeScrollEvent,
} from "react-native";

type Row = { id: string };
type CellProps = React.ComponentProps<NonNullable<FlatListProps<Row>["CellRendererComponent"]>>;
type Frame = { y: number; height: number };
type Anchor = { id: string; progress: number; gap: number };

/** Preserve a message, not an old pixel offset, when its text wraps differently. */
export function useTranscriptViewport<T extends Row>(
  list: RefObject<FlatList<T> | null>,
  followLatest: RefObject<boolean>,
  restoreIndex: (id: string) => void,
  enabled: boolean,
) {
  const frames = useRef(new Map<string, Frame>());
  const viewport = useRef({ width: 0, height: 0 });
  const anchor = useRef<Anchor>(null);
  const resize = useRef<{ anchor: Anchor | null }>(null);
  const frame = useRef<number | null>(null);
  const cancelResize = useCallback(() => {
    if (frame.current !== null) cancelAnimationFrame(frame.current);
    frame.current = null;
    resize.current = null;
    anchor.current = null;
  }, []);
  useEffect(() => cancelResize, [cancelResize]);

  const recordSize = useCallback(
    (width: number, height: number) => {
      if (!enabled || width <= 0 || height <= 0) return false;
      const previous = viewport.current;
      viewport.current = { width, height };
      if (!previous.width || (width === previous.width && height === previous.height)) return false;
      const reflowed = previous.width !== width;
      if (!reflowed && !followLatest.current) return true;
      resize.current ??= { anchor: anchor.current };
      if (frame.current === null) {
        frame.current = requestAnimationFrame(() => {
          frame.current = null;
          const pending = resize.current;
          resize.current = null;
          if (!pending) return;
          if (followLatest.current) {
            list.current?.scrollToEnd({ animated: false });
            return;
          }
          const target = pending.anchor;
          if (!target) return;
          const cell = frames.current.get(target.id);
          if (cell) {
            list.current?.scrollToOffset({
              offset: Math.max(0, cell.y + target.progress * cell.height - target.gap),
              animated: false,
            });
          } else {
            restoreIndex(target.id);
          }
        });
      }
      return true;
    },
    [followLatest, enabled, list, restoreIndex],
  );

  const onLayout = useCallback(
    ({ nativeEvent: { layout } }: LayoutChangeEvent) => {
      recordSize(layout.width, layout.height);
    },
    [recordSize],
  );

  const onScroll = useCallback(
    ({ layoutMeasurement, contentOffset }: NativeScrollEvent) => {
      if (!enabled) return false;
      if (recordSize(layoutMeasurement.width, layoutMeasurement.height) || resize.current)
        return true;
      let first: (Frame & { id: string }) | undefined;
      for (const [id, cell] of frames.current) {
        if (
          cell.height <= 0 ||
          cell.y + cell.height <= contentOffset.y ||
          cell.y >= contentOffset.y + layoutMeasurement.height
        )
          continue;
        if (!first || cell.y < first.y) first = { id, ...cell };
      }
      if (first) {
        const inset = contentOffset.y - first.y;
        anchor.current = {
          id: first.id,
          progress: Math.min(1, Math.max(0, inset / first.height)),
          gap: Math.max(0, -inset),
        };
      }
      return false;
    },
    [enabled, recordSize],
  );

  // Keep the cell type stable across viewport/progress changes; FlatList still
  // receives its own onLayout and focus events and owns normal virtualization.
  const CellRendererComponent = useMemo(() => {
    function TranscriptCell({ children, item, style, onLayout, onFocusCapture }: CellProps) {
      const id = item.id;
      useEffect(
        () => () => {
          frames.current.delete(id);
        },
        [id],
      );
      return (
        <View
          style={style}
          onFocusCapture={onFocusCapture}
          onLayout={(event) => {
            const { y, height } = event.nativeEvent.layout;
            frames.current.set(id, { y, height });
            onLayout?.(event);
          }}
        >
          {children}
        </View>
      );
    }
    return TranscriptCell;
  }, []);

  return {
    cancelResize,
    onLayout,
    onScroll,
    CellRendererComponent: enabled ? CellRendererComponent : undefined,
  };
}
