import { isPersonMessage } from "@reliantlabs/app-core/transcript-message";
import { liveFoldIndex } from "@reliantlabs/app-core/transcript-timeline";
import {
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
  type ReactElement,
  type Ref,
} from "react";
import { FlatList, StyleSheet, Text, View } from "react-native";

import { DisplayStyle, MessageRole, type Chat } from "../gen/reliant/v1/chat_pb";
import { chatRecency } from "../lib/agent-history";
import { usePalette } from "../lib/theme";
import type { OpenAgentThread } from "../lib/use-agent-threads";
import type { TranscriptRow } from "../lib/use-transcript-rows";
import { Action } from "./action";
import { AgentMarkdown } from "./agent-markdown";
import { ChatRunningIndicator } from "./chat-running-indicator";
import { MessageActions } from "./message-actions";
import { MessageAttachment } from "./message-attachment";
import { SpawnActivityRow } from "./spawn-activity";
import {
  scrollToListEnd,
  transcriptHorizontalPadding,
  transcriptMaxWidth,
  useTranscriptViewport,
} from "./use-transcript-viewport";
import { WorkActivityFold, type FetchToolBodies } from "./work-activity";

export type TranscriptNavigation = {
  canJumpToBottom: boolean;
  jumpToBottom: () => void;
};
export type TranscriptListHandle = {
  /** Go to the newest row at once, and stay with it. */
  followLatest: () => void;
};

/**
 * The transcript of a chat, or of one of its sub-agents: its rows, and how it
 * follows the newest, loads older ones and keeps its place when resized.
 */
export function TranscriptList({
  ref,
  id,
  rows,
  chat,
  running,
  runLabel,
  active,
  preservePositionOnResize,
  bottomInset = 0,
  fetchBodies,
  older,
  empty,
  header,
  onReplyToPart,
  onBranch,
  onOpenThread,
  onNavigationChange,
}: {
  ref?: Ref<TranscriptListHandle>;
  /** Names this transcript to `onNavigationChange`. */
  id: string;
  rows: TranscriptRow[];
  chat: Chat;
  running: boolean;
  /** Said under the last row, unless a fold there already shows the work. */
  runLabel?: string;
  active: boolean;
  preservePositionOnResize: boolean;
  /** What covers the bottom of the list, for its rows to end above. */
  bottomInset?: number;
  fetchBodies?: FetchToolBodies;
  /** Set while there are earlier messages to load. */
  older?: { load: () => void; loading?: boolean; failed?: boolean };
  empty?: ReactElement;
  /** Scrolls with the rows, above the first one. */
  header?: ReactElement;
  /** What branches from this row's message, if it can be branched from. */
  onBranch?: (row: TranscriptRow) => (() => void) | undefined;
  /** What quotes part of this row’s message, if it can be answered. */
  onReplyToPart?: (row: TranscriptRow) => (() => void) | undefined;
  onOpenThread?: OpenAgentThread;
  onNavigationChange?: (id: string, navigation: TranscriptNavigation | null) => void;
}) {
  const colors = usePalette();
  const list = useRef<FlatList<TranscriptRow>>(null);
  const followLatest = useRef(true);
  const listSize = useRef<{ width: number; height: number }>(null);
  const contentHeight = useRef(0);
  const readingActivity = useRef(false);
  const userScrolling = useRef(false);
  const [canJumpToBottom, setCanJumpToBottom] = useState(false);
  const retry = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pendingJump = useRef<{ id: string; attempts: number } | null>(null);
  const cancelJump = useCallback(() => {
    if (retry.current) clearTimeout(retry.current);
    retry.current = null;
    pendingJump.current = null;
  }, []);
  useEffect(() => cancelJump, [cancelJump]);
  const holdTranscript = useCallback(() => {
    // Opening a fold, and then loading its tool details, should grow below
    // the tapped line rather than making the composer pull the list to its end.
    readingActivity.current = true;
    followLatest.current = false;
    setCanJumpToBottom(true);
  }, []);
  const rowsRef = useRef(rows);
  useEffect(() => {
    rowsRef.current = rows;
  }, [rows]);
  const restoreIndex = useCallback(
    (rowId: string) => {
      const index = rowsRef.current.findIndex((row) => row.id === rowId);
      if (index < 0) return;
      cancelJump();
      pendingJump.current = { id: rowId, attempts: 0 };
      list.current?.scrollToIndex({ index, animated: false, viewPosition: 0 });
    },
    [cancelJump],
  );
  const cancelIndexRecovery = useCallback(
    (rowId: string) => {
      if (pendingJump.current?.id === rowId) cancelJump();
    },
    [cancelJump],
  );
  const { cancelResize, onLayout, onScroll, onContentSizeChange, CellRendererComponent } =
    useTranscriptViewport(
      list,
      followLatest,
      restoreIndex,
      cancelIndexRecovery,
      preservePositionOnResize,
    );
  const updateScrollPosition = (nativeEvent: Parameters<typeof onScroll>[0], user: boolean) => {
    if (onScroll(nativeEvent)) return;
    if (readingActivity.current || (preservePositionOnResize && !user)) return;
    const { contentOffset, contentSize, layoutMeasurement } = nativeEvent;
    // The keyboard moved the end, not the person.
    const resized =
      listSize.current && Math.abs(listSize.current.height - layoutMeasurement.height) > 1;
    if (!user && resized) return;
    const atBottom = contentSize.height - layoutMeasurement.height - contentOffset.y < 72;
    followLatest.current = atBottom;
    setCanJumpToBottom(!atBottom);
  };
  const hasRows = rows.length > 0;
  const jumpToBottom = useCallback(() => {
    cancelJump();
    cancelResize();
    userScrolling.current = false;
    readingActivity.current = false;
    followLatest.current = true;
    setCanJumpToBottom(false);
    scrollToListEnd(list.current, true);
  }, [cancelJump, cancelResize]);
  useEffect(() => {
    onNavigationChange?.(id, hasRows ? { canJumpToBottom, jumpToBottom } : null);
  }, [id, onNavigationChange, canJumpToBottom, hasRows, jumpToBottom]);
  useEffect(() => () => onNavigationChange?.(id, null), [id, onNavigationChange]);
  useImperativeHandle(
    ref,
    () => ({
      followLatest() {
        cancelJump();
        cancelResize();
        userScrolling.current = false;
        setCanJumpToBottom(false);
        readingActivity.current = false;
        followLatest.current = true;
        scrollToListEnd(list.current, false);
      },
    }),
    [cancelJump, cancelResize],
  );

  const liveIndex = liveFoldIndex(rows, running, (row) => !!row.work);
  const liveWorkId = rows[liveIndex]?.work?.id;
  return (
    <FlatList
      ref={list}
      data={rows}
      ListHeaderComponent={
        older || header ? (
          <View>
            {header}
            {older?.failed ? (
              <Text
                accessibilityLiveRegion="polite"
                style={[styles.olderFailed, { color: colors.danger }]}
              >
                Couldn’t load older messages.
              </Text>
            ) : null}
            {older ? (
              <Action
                label={
                  older.loading
                    ? "Loading older messages…"
                    : older.failed
                      ? "Try again"
                      : "Load older messages"
                }
                disabled={older.loading}
                colors={colors}
                onPress={() => {
                  holdTranscript();
                  older.load();
                }}
              />
            ) : null}
          </View>
        ) : undefined
      }
      ListFooterComponent={
        runLabel && !liveWorkId ? (
          <ChatRunningIndicator label={runLabel} live={running && active} />
        ) : undefined
      }
      keyExtractor={(item) => item.id}
      contentContainerStyle={[styles.transcript, { paddingBottom: 16 + bottomInset }]}
      scrollIndicatorInsets={{ bottom: bottomInset }}
      keyboardShouldPersistTaps="handled"
      // Lets onLayout scroll to an end that is real only once the keyboard is up.
      scrollToOverflowEnabled
      maintainVisibleContentPosition={{ minIndexForVisible: 0 }}
      CellRendererComponent={CellRendererComponent}
      onLayout={(event) => {
        const { width, height } = event.nativeEvent.layout;
        const last = listSize.current;
        listSize.current = { width, height };
        onLayout(event);
        // The keyboard shortens the list without scrolling it. The native view
        // is still sliding to this height, so its own idea of the end is the
        // old one. A new width also rewraps the rows, and the viewport follows
        // that itself.
        if (followLatest.current && last?.width === width && last.height !== height)
          list.current?.scrollToOffset({
            offset: Math.max(0, contentHeight.current - height),
            animated: true,
          });
      }}
      onScrollBeginDrag={() => {
        cancelJump();
        cancelResize();
        readingActivity.current = false;
        userScrolling.current = true;
        followLatest.current = false;
      }}
      onScrollEndDrag={({ nativeEvent }) => {
        if (userScrolling.current) updateScrollPosition(nativeEvent, true);
        if (Math.abs(nativeEvent.velocity?.y ?? 0) < 0.01) userScrolling.current = false;
      }}
      onMomentumScrollEnd={({ nativeEvent }) => {
        if (userScrolling.current) updateScrollPosition(nativeEvent, true);
        userScrolling.current = false;
      }}
      // Resize, insertion, and programmatic jumps emit scroll events too.
      // Only an actual gesture should resume iOS live-follow.
      onScroll={({ nativeEvent }) => updateScrollPosition(nativeEvent, userScrolling.current)}
      onScrollToIndexFailed={({ index, averageItemLength }) => {
        const pending = pendingJump.current;
        if (!pending || pending.attempts >= 5) {
          cancelJump();
          return;
        }
        pending.attempts++;
        // Jump near the unmeasured row, let the list render there, then retry.
        list.current?.scrollToOffset({
          offset: Math.max(0, averageItemLength * index),
          animated: false,
        });
        if (retry.current) clearTimeout(retry.current);
        retry.current = setTimeout(() => {
          retry.current = null;
          if (pendingJump.current !== pending) return;
          const nextIndex = rowsRef.current.findIndex((row) => row.id === pending.id);
          if (nextIndex < 0) return cancelJump();
          list.current?.scrollToIndex({
            index: nextIndex,
            animated: false,
            viewPosition: 0,
          });
        }, 100);
      }}
      scrollEventThrottle={32}
      onContentSizeChange={(width, height) => {
        contentHeight.current = height;
        onContentSizeChange(width, height);
        if (followLatest.current) scrollToListEnd(list.current, false);
      }}
      onStartReached={() => {
        // A failed page waits for a tap: retrying here would repeat on every scroll.
        if (older && !older.failed && !followLatest.current) older.load();
      }}
      onStartReachedThreshold={0.25}
      ListEmptyComponent={empty}
      renderItem={({ item }) => {
        const isYou =
          isPersonMessage(item) &&
          (!item.authorUserId || (!chat.viewerAccess && item.authorUserId === chat.userId));
        const label =
          item.sender?.title ||
          item.authorName ||
          (isYou ? "You" : item.role === MessageRole.ASSISTANT ? "Agent" : "Participant");
        if (item.kind === "notice" || item.kind === "compaction") {
          const tone =
            item.displayStyle === DisplayStyle.WARNING
              ? colors.attention
              : item.displayStyle === DisplayStyle.SUCCESS
                ? colors.success
                : colors.quiet;
          return (
            <Text selectable style={[styles.systemNote, { color: tone }]}>
              {item.kind === "compaction"
                ? "Conversation continued from earlier context"
                : item.body}
            </Text>
          );
        }
        const time =
          item.body &&
          !item.continuation &&
          item.role === MessageRole.ASSISTANT &&
          item.kind === "message"
            ? chatRecency(item.createdAt)
            : "";
        const work = item.work ? (
          <WorkActivityFold
            work={item.work}
            isLive={active && item.work.id === liveWorkId}
            onInspect={holdTranscript}
            fetchBodies={fetchBodies}
          />
        ) : null;
        return (
          <View style={styles.message}>
            {!isYou &&
            item.role === MessageRole.USER &&
            (item.body || item.attachments.length > 0) ? (
              <Text style={[styles.author, { color: colors.quiet }]}>{label}</Text>
            ) : null}
            {item.attachments.length > 0 ? (
              <View style={[styles.attachments, isYou && styles.trailingAttachments]}>
                {item.attachments.map((attachment, index) => (
                  <MessageAttachment key={attachment.id || index} attachment={attachment} />
                ))}
              </View>
            ) : null}
            {item.body ? (
              <View style={isYou ? [styles.yours, { backgroundColor: colors.surface }] : undefined}>
                {item.role === MessageRole.ASSISTANT && item.kind === "message" ? (
                  <AgentMarkdown content={item.body} />
                ) : (
                  <Text selectable style={[styles.body, { color: colors.ink }]}>
                    {item.body}
                  </Text>
                )}
              </View>
            ) : null}
            {time || (item.role === MessageRole.USER && !item.work) ? (
              <MessageActions
                time={time}
                text={item.prose}
                trailing={isYou}
                onReplyToPart={onReplyToPart?.(item)}
                onBranch={onBranch?.(item)}
              />
            ) : null}
            {item.unconfirmed ? (
              <Text style={{ color: colors.danger }}>Send unconfirmed</Text>
            ) : null}
            {work}
            {item.question ? (
              <View style={{ gap: 8 }}>
                <Text style={{ color: colors.quiet }}>{item.question.status}</Text>
                {item.question.text ? <AgentMarkdown content={item.question.text} /> : null}
              </View>
            ) : null}
            {item.wait ? (
              <View accessibilityLabel={`${item.wait.title}: ${item.wait.status}`}>
                <Text style={{ color: colors.ink }}>{item.wait.title}</Text>
                <Text style={{ color: colors.quiet }}>{item.wait.status}</Text>
              </View>
            ) : null}
            {item.prompt ? <Text style={{ color: colors.ink }}>{item.prompt}</Text> : null}
            {item.spawn ? (
              <SpawnActivityRow spawn={item.spawn} active={active} onOpen={onOpenThread} />
            ) : null}
          </View>
        );
      }}
    />
  );
}

const styles = StyleSheet.create({
  transcript: {
    flexGrow: 1,
    paddingHorizontal: transcriptHorizontalPadding,
    paddingVertical: 16,
    gap: 16,
    width: "100%",
    maxWidth: transcriptMaxWidth,
    alignSelf: "center",
  },
  olderFailed: { textAlign: "center", fontSize: 13 },
  message: { gap: 6, maxWidth: "100%" },
  attachments: { flexDirection: "row", flexWrap: "wrap", gap: 6 },
  trailingAttachments: { justifyContent: "flex-end" },
  systemNote: { fontSize: 13, lineHeight: 19, paddingVertical: 4 },
  yours: {
    alignSelf: "flex-end",
    maxWidth: "90%",
    paddingHorizontal: 16,
    paddingVertical: 10,
    borderRadius: 16,
  },
  author: { fontSize: 12, fontWeight: "600", marginBottom: 3 },
  body: { fontSize: 16, lineHeight: 24 },
});
