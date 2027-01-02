import { useCallback, useMemo, useRef, type RefObject } from "react";
import {
  View,
  type FlatList,
  type FlatListProps,
  type LayoutChangeEvent,
  type NativeScrollEvent,
} from "react-native";

type Row = { id: string };
type CellProps = React.ComponentProps<NonNullable<FlatListProps<Row>["CellRendererComponent"]>>;
type Frame = { y: number; height: number; width: number };
type Size = { width: number; height: number };
type Anchor = { id: string; progress: number; gap: number };
type Resize = { anchor: Anchor | null; offset?: number; recovering?: boolean };

export const transcriptHorizontalPadding = 16;
export const transcriptMaxWidth = 720;

function sameWidth(a: number, b: number) {
  // Layout events are pixel rounded, while scroll metrics can be fractional.
  return Math.abs(a - b) < 0.75;
}

/**
 * Go to the real end of the list. FlatList's own scrollToEnd leaves out the
 * padding and gap below the last row, and guesses at rows not yet drawn, so it
 * stops short.
 */
export function scrollToListEnd<T>(list: FlatList<T> | null, animated: boolean) {
  list?.getNativeScrollRef()?.scrollToEnd({ animated });
}

/** Preserve a message, not an old pixel offset, when its text wraps differently. */
export function useTranscriptViewport<T extends Row>(
  list: RefObject<FlatList<T> | null>,
  followLatest: RefObject<boolean>,
  restoreIndex: (id: string) => void,
  cancelIndexRecovery: (id: string) => void,
  enabled: boolean,
) {
  const frames = useRef(new Map<string, Frame>());
  const viewport = useRef<Size>({ width: 0, height: 0 });
  const anchor = useRef<Anchor>(null);
  const resize = useRef<Resize>(null);
  const nativeSize = useRef<Size | null>(null);
  const contentHeight = useRef(0);

  const cancelResize = useCallback(() => {
    resize.current = null;
    anchor.current = null;
  }, []);

  const correction = useCallback(() => {
    const pending = resize.current;
    const size = nativeSize.current;
    const { width, height } = viewport.current;
    if (!pending || !size || !sameWidth(size.width, width) || !sameWidth(size.height, height))
      return;
    if (followLatest.current) {
      resize.current = null;
      scrollToListEnd(list.current, false);
      return;
    }
    const target = pending.anchor;
    if (!target) {
      resize.current = null;
      return;
    }
    const cell = frames.current.get(target.id);
    if (!cell) {
      if (!pending.recovering) {
        pending.recovering = true;
        restoreIndex(target.id);
      }
      return;
    }
    const cellWidth = Math.min(width, transcriptMaxWidth) - transcriptHorizontalPadding * 2;
    if (!sameWidth(cell.width, cellWidth)) return;
    const desired = Math.max(0, cell.y + target.progress * cell.height - target.gap);
    const offset = Math.min(Math.max(0, contentHeight.current - height), desired);
    if (pending.offset === offset) return;
    pending.offset = offset;
    // The index seek was only a way to mount this row. Its queued retry must
    // not later align the row to the top and undo the exact correction.
    if (pending.recovering) cancelIndexRecovery(target.id);
    list.current?.scrollToOffset({ offset, animated: false });
  }, [cancelIndexRecovery, followLatest, list, restoreIndex]);

  const recordSize = useCallback(
    (width: number, height: number) => {
      if (!enabled || width <= 0 || height <= 0) return false;
      const previous = viewport.current;
      if (sameWidth(width, previous.width) && sameWidth(height, previous.height)) return false;
      viewport.current = { width, height };
      if (!previous.width) return false;
      const reflowed = !sameWidth(previous.width, width);
      if (!reflowed && !followLatest.current) return true;
      resize.current = { anchor: resize.current?.anchor ?? anchor.current };
      nativeSize.current = null;
      return true;
    },
    [followLatest, enabled],
  );

  const onLayout = ({ nativeEvent: { layout } }: LayoutChangeEvent) => {
    recordSize(layout.width, layout.height);
  };

  const onContentSizeChange = (_width: number, height: number) => {
    contentHeight.current = height;
    // The content event can precede the native scroll report. It must not apply
    // an offset using geometry from the display we are leaving.
    correction();
  };

  const onScroll = ({ layoutMeasurement, contentOffset, contentSize }: NativeScrollEvent) => {
    if (!enabled) return false;
    const resized = recordSize(layoutMeasurement.width, layoutMeasurement.height);
    nativeSize.current = layoutMeasurement;
    if (contentSize) contentHeight.current = contentSize.height;
    const pending = resize.current;
    if (pending) {
      // DeviceHub/iOS can suspend animation frames across a hinge change. The
      // real ScrollView report proves the new viewport exists; cell onLayout
      // supplies the new coordinates (whichever native event arrives last).
      if (pending.offset !== undefined && sameWidth(contentOffset.y, pending.offset)) {
        resize.current = null;
      } else {
        correction();
        return true;
      }
    }
    if (resized) return true;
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
  };

  // Keep the cell type stable across viewport/progress changes. Native frame
  // events can precede or follow the ScrollView's first report at the new size.
  const CellRendererComponent = useMemo(() => {
    function TranscriptCell({ children, item, style, onLayout, onFocusCapture }: CellProps) {
      const id = item.id;
      const mountCell = useCallback(
        (view: React.ComponentRef<typeof View> | null) => {
          if (!view) frames.current.delete(id);
        },
        [id],
      );
      return (
        <View
          ref={mountCell}
          style={style}
          onFocusCapture={onFocusCapture}
          onLayout={(event) => {
            const { y, height, width } = event.nativeEvent.layout;
            frames.current.set(id, { y, height, width });
            onLayout?.(event);
            if (resize.current?.anchor?.id === id) correction();
          }}
        >
          {children}
        </View>
      );
    }
    return TranscriptCell;
  }, [correction]);

  return {
    cancelResize,
    onLayout,
    onScroll,
    onContentSizeChange,
    CellRendererComponent: enabled ? CellRendererComponent : undefined,
  };
}
