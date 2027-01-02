import {
  useMemo,
  useEffect,
  useCallback,
  memo,
  useState,
  useRef,
  useLayoutEffect,
  Fragment,
  type JSX,
} from "react";
import Tooltip from "../forge-ui/tooltip";
import { ContentBlockType, DisplayStyle, MessageRole } from "../../gen/reliant/v1/chat_pb";
import { SpokenText, SpokenMarker } from "../Voice/SpokenMarker";
import { isLiveTurn } from "../Voice/liveTranscript";
import { useComposerOnCall } from "../Voice/ComposerCallBar";
import { GitBranch, FolderSync, Copy, Check, MoreHorizontal, Reply, ThumbsUp, ThumbsDown } from "lucide-react";
import { cn } from "../../lib/utils";
import { tabSwitchProfiler } from "../../lib/tabSwitchProfiler";
import { ToolExecution, type ToolResultData } from "./ToolExecution";
import { ToolExecutionGroup } from "./ToolExecutionGroup";
import { ToolExecutionCollapsibleGroup } from "./ToolExecutionCollapsibleGroup";
import { fetchFullToolBodies } from "../../hooks/tool-result-queries";
import { isPresentImageTool, isReadOnlyTool, isRequestMachineTool, isSpawnTool, presentImageCaption } from "../../lib/toolFormatters";
import { SubAgentGroup } from "./SubAgentGroup";
import { RequestMachineCard, requestMachineReason } from "./tool-renderers/RequestMachineToolRenderer";
import { DraftAutomationCard, isDraftAutomationTool } from "./tool-renderers/DraftAutomationToolRenderer";
import { AskUserCard } from "./AskUserCard";
import { MessageAuthorLine } from "./MessageAuthorLine";
import { WaitForCard } from "./WaitForCard";
import { isWaitForTool } from "../../lib/waits";
import { ThoughtRow } from "./ThoughtRow";
import { MarkdownRenderer } from "./MarkdownRenderer";
import { ErrorMessage } from "./ErrorMessage";
import { MessageAttachments } from "./MessageAttachments";
import { MessageGeneratedImages } from "./MessageGeneratedImages";
import { MessageGeneratedVideos, isVideoMimeType } from "./MessageGeneratedVideos";
import { MessageTimestamp, useMessageBranching } from "./MessageChrome";
import { viewerSafeMessage } from "../../lib/viewerResults";
import { MessageActionsSheet, type MessageActionsSheetAction } from "./MessageActionsSheet";
import { useMessageFeedback, type MessageFeedbackValue } from "./messageFeedback";
import { CodeContextPill } from "./CodeContextPill";
import { MessageQuote } from "./MessageQuote";
import { ReplyToPartDialog } from "./ReplyToPartDialog";
import { useCanQuote } from "./quoteTarget";
import { quoteSource, splitQuotes } from "../../lib/quoteReply";
import { FailedSendStatus } from "./FailedSendStatus";
import { UndeliveredStatus } from "./UndeliveredStatus";
import { clientIdOfFailedSend, rowIdOfUndelivered } from "../../lib/pendingSends";
import type { Message } from "../../api/client";
import type { Approval } from "../../gen/reliant/v1/approval_pb";
import { useChatStore } from "../../store/chatStore"; // For getState() only
import {
  useChatIdOrActive,
  useToolResultsByCallId,
  useToolCallStates,
  useChat,
} from "../../store/chatStoreHooks";
import { useSurface, useCapability } from "../../lib/surfaceContext";
import { LONG_PRESS_SURFACE_CLASS, useLongPress } from "../../hooks/useLongPress";

// import { useChatNavigationStore } from "../../store/chatNavigationStore";
import { logger } from "../../lib/logger";
import { toast } from "../../lib/toast-manager";
import {
  getProcessedMessage,
  type ToolCallData,
  type ToolResultData as ProcessedToolResultData,
  type MessageSegment,
} from "../../lib/messageProcessor";
import * as chatActions from "../../hooks/chat-actions";
import { isQuietToolRun } from "./thread-views/transcriptPresentation";
import type { MessageSlice } from "./thread-views/simplifiedTurns";

type CopiedExecution = {
  call: Pick<ToolCallData, "id" | "input" | "inputElided" | "content_block_id">;
  result?: Pick<ProcessedToolResultData, "content" | "truncated" | "elided" | "block_id">;
};

function parseCopiedInput(raw: string | undefined): ToolCallData["input"] {
  if (!raw) return undefined;
  try {
    return JSON.parse(raw) as Record<string, unknown>;
  } catch {
    return raw;
  }
}

/**
 * Each execution's input and result as a copy writes them: the bodies a stub
 * read elided and the results a read previewed, fetched whole in one batch
 * (fetchFullToolBodies). Throws rather than copy a skeleton or a stub.
 */
async function fullBodiesOfExecutions(
  chatId: string | null | undefined,
  executions: CopiedExecution[],
): Promise<{ inputs: ToolCallData["input"][]; results: (string | undefined)[] }> {
  const elidedBlockIds: string[] = [];
  const truncatedCallIds: string[] = [];
  for (const { call, result } of executions) {
    if (call.inputElided) {
      if (!call.content_block_id) throw new Error("A tool call's input was left out and cannot be read");
      elidedBlockIds.push(call.content_block_id);
    }
    if (result?.elided) {
      if (!result.block_id) throw new Error("A tool result was left out and cannot be read");
      elidedBlockIds.push(result.block_id);
    } else if (result?.truncated) {
      truncatedCallIds.push(call.id);
    }
  }
  const needsFetch = elidedBlockIds.length > 0 || truncatedCallIds.length > 0;
  if (needsFetch && !chatId) throw new Error("Tool bodies cannot be read without the chat");
  const full = needsFetch && chatId
    ? await fetchFullToolBodies(chatId, { elidedBlockIds, truncatedCallIds })
    : { bodies: {}, fullResults: new Map<string, string>() };
  return {
    inputs: executions.map(({ call }) =>
      call.inputElided && call.content_block_id
        ? parseCopiedInput(full.bodies[call.content_block_id]?.input)
        : call.input,
    ),
    results: executions.map(({ call, result }) =>
      result?.elided && result.block_id
        ? full.bodies[result.block_id]?.content
        : result?.truncated
          ? full.fullResults.get(call.id)
          : result?.content,
    ),
  };
}

/**
 * The user bubble's clamp: eight lines, then "Show more". Expanded, it is a
 * scroll cap rather than a fit, so a pasted stack trace stays a bounded block
 * the user scrolls inside of. The cap is in `vh` so the bubble never outgrows
 * the viewport it scrolls within: the virtualized timeline scrolls the row,
 * not the bubble, so a taller cap leaves the tail unreachable.
 */
const USER_MESSAGE_CLAMP_CLASS = "line-clamp-[8]";
/** The same eight lines for a message with a quote: a line clamp does not count a code block's lines. */
const USER_MESSAGE_QUOTE_CLAMP_CLASS = "max-h-[8lh] overflow-hidden";
const USER_MESSAGE_EXPANDED_CLASS = "max-h-[50vh] overflow-y-auto";

/**
 * Transcript reading type: the user bubble and the assistant's answer.
 *
 * Desktop reads at `text-copy` (16/26). The mobile root is 17px, so the
 * mobile surface spells the same 16px as `text-ui` with 1.6 leading
 * (16/25.6): `text-copy` there would read larger on a phone than on a
 * desktop. Both are rem, so the Appearance step still scales them.
 *
 * `--chat-prose-leading` reaches MarkdownRenderer's paragraphs, which set
 * their own leading.
 */
const MOBILE_PROSE_TYPE_CLASS = "text-ui leading-[1.6] [--chat-prose-leading:1.6]";
const DESKTOP_PROSE_TYPE_CLASS = "text-copy";

/**
 * The answer's reading measure. The transcript column grows with the window
 * (up to `--chat-column`); running text keeps ~80ch inside it so a line
 * stays readable, while code blocks, tables and images use the whole column.
 */
const PROSE_MEASURE_CLASS = "[&_:is(p,ul,ol,blockquote,h1,h2,h3,h4,h5,h6)]:max-w-[80ch]";

/** A 28px ghost icon button: the actions row's copy and branch. */
const ACTION_ICON_BUTTON_CLASS =
  "inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors duration-150 hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

interface ChatMessageProps {
  message: Message;
  approvals?: Approval[];
  hideToolExecutions?: boolean;
  isLatestMessage?: boolean;
  isStreaming?: boolean;
  chatId?: string; // Chat ID for branching functionality
  onSelectThread?: (threadId: string | null) => void;
  /**
   * Rendered as the sticky header above the timeline rather than in the flow.
   * Clamps to a single line, drops attachments and actions, and never
   * expands — the pin is a breadcrumb, not a copy of the message.
   */
  pinned?: boolean;
  /**
   * Render only part of an assistant message, for the simplified thread (see
   * `MessageSlice`). Absent: the whole message, as always.
   */
  slice?: MessageSlice;
  /**
   * False when a later row of the same turn follows: only the row that ends
   * the turn carries the actions row. For an answer, a later row of its own
   * thread; for a person's message, any answer at all. Absent: it does.
   */
  turnEnd?: boolean;
}

function sameSlice(a: MessageSlice | undefined, b: MessageSlice | undefined): boolean {
  if (a === b) return true;
  if (!a || !b || a.role !== b.role || Boolean(a.chrome) !== Boolean(b.chrome)) return false;
  if (Boolean(a.ungrouped) !== Boolean(b.ungrouped)) return false;
  return sameList(a.segmentIndexes, b.segmentIndexes) && sameList(a.callIds, b.callIds);
}

function sameList<T>(a: readonly T[] | undefined, b: readonly T[] | undefined): boolean {
  if (a === b) return true;
  if (!a || !b || a.length !== b.length) return false;
  return a.every((value, i) => value === b[i]);
}

// Re-export for components that import from here
type LocalToolResultData = ProcessedToolResultData;

interface ParsedContent {
  text?: string;
  toolExecutions?: Array<{
    call: ToolCallData;
    result?: LocalToolResultData;
    approval?: Approval;
  }>;
  // Ordered text/tool timeline — the canonical render order. Empty for older
  // pre-processed store entries that predate segments (handled at render).
  segments: MessageSegment[];
}

const CONTEXT_MARKER_PATTERN = /\[\[([^\]]+):(\d+)-(\d+)\]\]/g;

function renderTextWithContextPills(
  text: string,
  worktreeId?: string,
): Array<string | JSX.Element> {
  CONTEXT_MARKER_PATTERN.lastIndex = 0;
  const out: Array<string | JSX.Element> = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;

  while ((match = CONTEXT_MARKER_PATTERN.exec(text)) !== null) {
    const [marker, filePath, startLineStr, endLineStr] = match;
    const startLine = parseInt(startLineStr, 10);
    const endLine = parseInt(endLineStr, 10);

    if (match.index > lastIndex) {
      out.push(text.slice(lastIndex, match.index));
    }

    const fileName = filePath.split("/").pop() || filePath;
    out.push(
      <CodeContextPill
        key={`${filePath}:${startLine}-${endLine}:${match.index}`}
        context={{ filePath, fileName, startLine, endLine }}
        worktreeId={worktreeId}
        className="mx-1"
      />,
    );

    lastIndex = match.index + marker.length;
  }

  if (lastIndex < text.length) {
    out.push(text.slice(lastIndex));
  }

  return out;
}

interface EnhancedToolExecution {
  call: ToolCallData;
  result?: ToolResultData;
  approval?: Approval;
  status?:
    | "pending" // Queued but not started
    | "preparing" // LLM is writing the tool request
    | "requested" // LLM finished, ready for approval
    | "writing_input" // Legacy: use "preparing"
    | "executing" // Currently executing
    | "cancelling" // Cancellation requested
    | "cancelled" // Cancelled by user
    | "completed" // Successfully completed
    | "backgrounded" // Running in background
    | "denied" // Denied approval
    | "failed"; // Execution failed
  onCancel?: (id: string) => void;
  onConvertToBackground?: (id: string) => void;
}

function ChatMessageComponent({
  message,
  approvals = [],
  hideToolExecutions = false,
  isLatestMessage = false,
  isStreaming = false,
  chatId: propChatId,
  onSelectThread,
  pinned = false,
  slice: sliceProp,
  turnEnd = true,
}: ChatMessageProps) {
  const isUser = message.role === MessageRole.USER;
  // A voice call's spoken turn (AppendVoiceTranscript): a normal turn, marked.
  const spoken = message.displayStyle === DisplayStyle.TRANSCRIPT;
  // Said on a call that is on, and not saved yet: nothing to branch from or rate.
  const liveTurn = isLiveTurn(message);
  const onCall = useComposerOnCall(propChatId);
  // A slice only ever cuts an assistant message.
  const slice = isUser ? undefined : sliceProp;
  const sliceRole = slice?.role;
  // Prefer chatId from props (command center), fallback to chat navigation store
  const chatId = useChatIdOrActive(propChatId);

  // PERFORMANCE: Track message render timing
  const renderStartRef = useRef<number | undefined>(undefined);
  const renderCountRef = useRef(0);
  renderCountRef.current++;

  if (!renderStartRef.current && tabSwitchProfiler.isEnabled()) {
    renderStartRef.current = performance.now();
  }

  // Normalized tool-result index for this chat; joined into the message's
  // tool calls at read time via the reference-keyed processMessage memo below.
  const toolResultsByCallId = useToolResultsByCallId(chatId || "");

  // Get worktree_id from chat data for file link context
  const currentChat = useChat(chatId || "");
  const chatWorktreeId = currentChat?.worktreeId;
  const [copied, setCopied] = useState(false);
  const [fontKey, setFontKey] = useState(0);
  const [isExpanded, setIsExpanded] = useState(false);
  const [isOverflowing, setIsOverflowing] = useState(false);
  const {
    available: branchAvailable,
    openBranchMenu,
    branchInPlace: handleBranchChat,
    branchToExistingWorkspace: handleBranchToExistingWorkspace,
    branchUi,
  } = useMessageBranching(chatId, message.id);
  const surface = useSurface();
  const isMobile = surface === "mobile";
  const canBranch = useCapability("chatBranching") && branchAvailable;
  // The reply's own chat, not the one on screen: a branch shows its parent's
  // messages, whose spans carry the parent's id (messageFeedback.ts).
  const feedbackConversationId = message.chatId || chatId || "";
  const { value: feedback, rate } = useMessageFeedback({
    messageId: message.id,
    conversationId: feedbackConversationId,
    threadId: message.thread,
  });
  const [showActionsSheet, setShowActionsSheet] = useState(false);
  const canReply = useCanQuote(chatId);
  const [replyingToPart, setReplyingToPart] = useState(false);
  // On a phone, pressing and holding a message opens its actions sheet: the
  // touch stand-in for the desktop toolbar. Wired before the early returns
  // (Rules of Hooks); the handlers are spread onto the message only on mobile.
  const openActionsSheet = useCallback(() => {
    if (typeof navigator !== "undefined" && typeof navigator.vibrate === "function") {
      navigator.vibrate(10);
    }
    setShowActionsSheet(true);
  }, []);
  const longPressHandlers = useLongPress(openActionsSheet);
  const contentRef = useRef<HTMLDivElement>(null);

  // Listen for font changes and force re-render
  useEffect(() => {
    const handleFontChange = () => {
      setFontKey((prev) => prev + 1);
    };
    window.addEventListener("font-changed", handleFontChange);
    return () => window.removeEventListener("font-changed", handleFontChange);
  }, []);

  // OPTIMIZED: Memoize approvals by content_block_id to avoid re-filtering on every render
  const approvalsByContentBlockId = useMemo(() => {
    const map = new Map<string, Approval>();
    for (const approval of approvals) {
      if (approval.entityId) {
        map.set(approval.entityId, approval);
      }
    }
    return map;
  }, [approvals]);

  // Helper to find approval - matches by content_block_id (unique identifier for each content block)
  // This handles both: 1) approvals embedded by backend, 2) approvals that arrive via WebSocket after message
  const getApprovalStatus = useCallback(
    (contentBlockId: string): Approval | undefined => {
      return approvalsByContentBlockId.get(contentBlockId);
    },
    [approvalsByContentBlockId],
  );

  const handleCopy = async () => {
    try {
      // Copy formatted content instead of raw JSON
      let contentToCopy = "";

      if (sliceRole === "prose") {
        // The message's prose, every slice of it — the chrome stands for the
        // whole message — but never the work folded between its slices.
        contentToCopy += parsed.segments
          .flatMap((segment) => (segment.kind === "text" && segment.text.trim() ? [segment.text] : []))
          .join("\n\n");
      } else if (parsed.text) {
        // Include full text with code contexts for copy
        contentToCopy += parsed.text + "\n\n";
      }

      if (!slice && parsed.toolExecutions && parsed.toolExecutions.length > 0) {
        // The transcript may hold a call's input as a skeleton, its result as
        // a stub (both elided by a stub read) or a large result as a preview:
        // copy the bodies, read whole in one batch, never what labelled the row.
        // A viewer of another member's shared chat copies each call's input
        // and never its result, however the result reached this client.
        const viewer = isViewer;
        const executions = viewer
          ? parsed.toolExecutions.map((execution) => ({ ...execution, result: undefined }))
          : parsed.toolExecutions;
        const { inputs, results } = await fullBodiesOfExecutions(chatId, executions);
        executions.forEach((execution, index) => {
          const input = inputs[index];
          // Format tool call with parameters like Claude does
          let toolCallText = `Tool: ${execution.call.name}`;
          if (
            input &&
            typeof input === "object" &&
            input !== null
          ) {
            const params = Object.entries(input)
              .map(([key, value]) => {
                if (typeof value === "string") {
                  return `${key}: ${value}`;
                } else if (typeof value === "object") {
                  return `${key}: ${JSON.stringify(value)}`;
                } else {
                  return `${key}: ${value}`;
                }
              })
              .join(", ");

            // Check if the formatted parameters would be too long or cluttered
            const totalLength = params.length;
            const hasLongStrings = Object.values(input).some(
              (val) => typeof val === "string" && val.length > 50,
            );
            const hasComplexObjects = Object.values(input).some(
              (val) =>
                typeof val === "object" &&
                val !== null &&
                Object.keys(val).length > 3,
            );

            // If parameters are too long, complex, or would be cluttered, just show the tool name
            if (totalLength > 100 || hasLongStrings || hasComplexObjects) {
              toolCallText += "()";
            } else {
              toolCallText += `(${params})`;
            }
          } else {
            toolCallText += "()";
          }

          contentToCopy += `${toolCallText}\n`;
          const resultContent = results[index];
          if (viewer) {
            contentToCopy += "Result withheld: it stays on the owner's machine\n";
          } else if (resultContent) {
            contentToCopy += resultContent + "\n";
          } else {
            contentToCopy += "No output available\n";
          }
          if (index < executions.length - 1) {
            contentToCopy += "\n";
          }
        });
      }

      // If no formatted content, fall back to text from contentBlocks
      if (!slice && !contentToCopy.trim()) {
        contentToCopy = (message.contentBlocks || [])
          .filter((b) => b.type === ContentBlockType.TEXT)
          .map((b) => b.content || "")
          .join("");
      }

      await navigator.clipboard.writeText(contentToCopy.trim());
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch (error) {
      logger.error("Failed to copy message:", error);
      // A copy that would need a body it could not read copies nothing.
      void toast.error(error);
    }
  };

  // Parsed content via the reference-keyed processMessage memo. The memo
  // recomputes only when the message object, the chat's tool-result index, or
  // the approvals list changes reference (all fresh on immutable content
  // change, stable otherwise) — so this stays fast on tab switches / re-renders
  // without a hand-maintained store cache, and never renders stale results.
  // A viewer of another member's shared chat never sees a tool's result:
  // every view of the message below (rows, cards, media, copy) reads it
  // through viewerSafeMessage.
  const isViewer = !!currentChat?.viewerAccess;
  const parsed = useMemo((): ParsedContent => {
    const processed = viewerSafeMessage(getProcessedMessage(message, toolResultsByCallId, approvals), isViewer);
    return {
      text: processed.text,
      toolExecutions: processed.toolExecutions?.map((exec) => ({
        call: exec.call,
        result: exec.result,
        approval: exec.approval,
      })),
      segments: processed.segments,
    };
  }, [message, approvals, toolResultsByCallId, isViewer]);

  // A person's message, with what they quoted in it apart.
  const userParts = useMemo(() => (isUser && parsed.text ? splitQuotes(parsed.text) : []), [isUser, parsed.text]);
  const hasQuote = userParts.some((part) => part.quote);

  // The segments this row renders: all of them, or the slice's.
  const visibleSegments = (() => {
    const all = parsed.segments.map((segment, segIdx) => ({ segment, segIdx }));
    if (!slice) return all;
    const wanted = new Set(slice.segmentIndexes);
    return all.filter(({ segIdx }) => wanted.has(segIdx));
  })();

  // Check for overflow after rendering - runs on text changes, font changes, and initial render
  // PERFORMANCE: Use requestAnimationFrame to batch DOM reads and avoid forced synchronous layout
  useEffect(() => {
    if (!contentRef.current || isExpanded) {
      setIsOverflowing(false);
      return;
    }

    const element = contentRef.current;
    let rafId: number;

    // Check overflow using requestAnimationFrame to batch with browser's layout pass
    // This avoids forcing a synchronous layout reflow
    const checkOverflow = () => {
      rafId = requestAnimationFrame(() => {
        if (element) {
          // Reading scrollHeight here is batched with the browser's layout.
          // The clamp hides the overflow, so clipped text is the difference.
          const isCurrentlyOverflowing =
            element.scrollHeight > element.clientHeight + 1;
          setIsOverflowing(isCurrentlyOverflowing);
        }
      });
    };

    // Check after a brief delay to let React finish rendering
    // Using setTimeout + rAF ensures we're in the next frame after layout
    const timeoutId = setTimeout(checkOverflow, 0);

    // Also check after a delay for async font loading
    const fontTimeoutId = setTimeout(checkOverflow, 100);

    return () => {
      cancelAnimationFrame(rafId);
      clearTimeout(timeoutId);
      clearTimeout(fontTimeoutId);
    };
  }, [parsed.text, fontKey, isExpanded]);

  // Subscribe to tool call states for real-time updates
  // OPTIMIZED: Use stable selector to prevent re-renders when unrelated chats change
  const toolCallStates = useToolCallStates(chatId || "");

  // Enhance tool executions with status and cancel functionality
  const enhancedToolExecutions = useMemo(():
    | EnhancedToolExecution[]
    | undefined => {
    if (!parsed.toolExecutions || !chatId) return parsed.toolExecutions;

    const result = parsed.toolExecutions.map(
      (execution): EnhancedToolExecution => {
        // Get the live tool call state from the store. Keyed by the LLM
        // tool_use id (execution.call.id, e.g. "toolu_01..."), which is what
        // the backend addresses tool status by. Note this is a DIFFERENT
        // identifier space from the content_block_id the approval lookup just
        // below uses — status and approvals are not interchangeable keys.
        const toolCallState = toolCallStates.get(execution.call.id);

        // Prefer embedded approval, but fall back to separate approvals list
        // Match approvals by content_block_id (unique identifier for content blocks)
        // This handles the race where approval arrives after the message
        const approval =
          execution.approval ||
          (execution.call.content_block_id
            ? getApprovalStatus(execution.call.content_block_id)
            : undefined);

        // A spawn's child workflow (= the thread its card previews) comes off
        // the content block on reload, where the snapshot joins it from the
        // durable row. Live, that block was persisted before the spawn ran
        // and never has it; the spawn's own status event does. Fill the gap
        // so every reader of call.childWorkflowId sees the same fact either
        // way.
        const childWorkflowId =
          execution.call.childWorkflowId ?? toolCallState?.childWorkflowId;
        const call =
          childWorkflowId === execution.call.childWorkflowId
            ? execution.call
            : { ...execution.call, childWorkflowId };

        return {
          ...execution,
          call,
          approval, // Use resolved approval (embedded or from approvals array)
          status: toolCallState?.status,
          onCancel: async (toolCallId: string) => {
            if (chatId) {
              await useChatStore.getState().cancelToolCall(chatId, toolCallId);
            }
          },
          onConvertToBackground: async (toolCallId: string) => {
            if (chatId) {
              await chatActions.convertToolCallToBackground(toolCallId);
            }
          },
        };
      },
    );

    // Every ask_user call stays, blocking or not: it renders as its own card
    // (AskUserCard), below, and never as nothing.
    return result;
  }, [parsed.toolExecutions, chatId, toolCallStates, getApprovalStatus]);

  // Index the enhanced executions by their tool-call id so each ordered
  // segment can look up the enriched version (with live status / approval /
  // cancel handlers) while preserving the message's text↔tool interleaving.
  const enhancedById = useMemo(() => {
    const map = new Map<string, EnhancedToolExecution>();
    for (const exec of enhancedToolExecutions ?? []) {
      map.set(exec.call.id, exec);
    }
    return map;
  }, [enhancedToolExecutions]);

  // Task processing moved to chatStore.ts for better performance
  // - Real-time updates: handled in WebSocket handler
  // - Loaded messages: handled in loadMessages
  // This eliminates 300+ redundant useEffect calls when loading a chat

  // PERFORMANCE: Track when message finishes rendering
  // NOTE: Must be before early return to satisfy Rules of Hooks
  useLayoutEffect(() => {
    if (renderStartRef.current && tabSwitchProfiler.isEnabled()) {
      renderStartRef.current = undefined; // Reset for next render
    }
  });


  const hasAttachments = Boolean(message.attachments?.length);

  // Hide messages that have no useful content at all.
  // When hideToolExecutions is true, treat tool executions as if they don't
  // exist — except the questions to the user (ask_user, request_machine),
  // whose cards render whatever the tool rows show.
  const hasUserCards = Boolean(
    enhancedToolExecutions?.some(
      (exec) =>
        exec.call.name === "ask_user" ||
        isRequestMachineTool(exec.call.name) ||
        (isWaitForTool(exec.call.name) && !exec.result?.is_error) ||
        (!isViewer && isDraftAutomationTool(exec.call.name) && !!exec.result && !exec.result.is_error),
    ),
  );
  // A prose slice without the chrome is text alone: no actions, timestamp or
  // attachments (those are the message's last prose slice's).
  const hasChrome = !slice || Boolean(slice.chrome);
  // A slice judges visibility from its own segments. work / surfaced rows
  // only know once they have rendered, so they are checked after the helpers.
  const hasVisibleContent = slice
    ? sliceRole !== "prose" ||
      (hasChrome && hasAttachments) ||
      visibleSegments.some(({ segment }) => segment.kind !== "tools" && Boolean(segment.text))
    : parsed.text ||
      parsed.segments.some((segment) => segment.kind === "thinking") ||
      hasAttachments ||
      hasUserCards ||
      (!hideToolExecutions &&
        enhancedToolExecutions &&
        enhancedToolExecutions.length > 0);

  if (!hasVisibleContent) {
    return null;
  }

  // Decide grouping: if more than 1 execution, show single grouped component
  const shouldGroup = (enhancedToolExecutions?.length || 0) > 1;

  // Render one contiguous run of tool executions (a single "tools" segment).
  // keyPrefix keeps React keys unique across segments.
  const renderToolRun = (
    executions: EnhancedToolExecution[],
    keyPrefix: string,
  ): JSX.Element | null => {
    if (executions.length === 0) return null;
    const row = (exec: EnhancedToolExecution, idx: number) => (
      <ToolExecution
        key={exec.call.content_block_id || `${keyPrefix}-exec-${idx}`}
        toolCall={exec.call}
        toolResult={exec.result}
        status={exec.status}
        onCancel={exec.onCancel}
        onConvertToBackground={exec.onConvertToBackground}
        approval={exec.approval}
        chatId={chatId || undefined}
        showRichContent
        onSelectThread={onSelectThread}
      />
    );
    // Mobile keeps original run order and ownership. Only successful, settled
    // work may recede into one group row; approvals, errors and live work
    // stay directly visible. Sub-agents started together (2+) are one
    // SubAgentGroup, as on desktop, where the first of them ran: it stays
    // open while any runs, and a failed agent stays visible when it closes.
    if (isMobile) {
      const mobileAgents = executions.filter((exec) => isSpawnTool(exec.call.name));
      const groupMobileAgents = mobileAgents.length > 1;
      return (
        <div className="tool-executions-container my-2 flex flex-col gap-0.5">
          {isQuietToolRun(executions) ? (
            <ToolExecutionGroup executions={executions} messageId={message.id}
              chatId={chatId || undefined} showRichContent onSelectThread={onSelectThread} />
          ) : (
            executions.map((exec, idx) => {
              if (!groupMobileAgents || !isSpawnTool(exec.call.name)) return row(exec, idx);
              if (exec !== mobileAgents[0]) return null;
              return (
                <SubAgentGroup key={`${keyPrefix}-agents`} executions={mobileAgents} messageId={message.id}
                  chatId={chatId || undefined} showRichContent onSelectThread={onSelectThread} />
              );
            })
          )}
        </div>
      );
    }
    // The run's read-only calls (2+) read as one "Explored 5 files 3
    // searches" row; its other calls, when the message made more than one,
    // as one group row — unless that group would be its fold's only row
    // (`ungrouped`): the fold is already the group. Each group sits where its
    // first call ran; a lone call is its own quiet row. Rows sit tight: the
    // prose around gets the space.
    // Sub-agents started together (2+) are one SubAgentGroup, wherever the
    // first of them ran: "12 agents · 8 done · 3 running · 1 failed".
    const agents = executions.filter((exec) => isSpawnTool(exec.call.name));
    const groupAgents = agents.length > 1;
    const rest = groupAgents ? executions.filter((exec) => !isSpawnTool(exec.call.name)) : executions;
    const readOnly = rest.filter((exec) => isReadOnlyTool(exec.call.name));
    const others = rest.filter((exec) => !isReadOnlyTool(exec.call.name));
    const groupReadOnly = readOnly.length > 1;
    const groupOthers = shouldGroup && others.length > 1 && !slice?.ungrouped;
    const nodes: JSX.Element[] = [];
    executions.forEach((exec, idx) => {
      if (groupAgents && isSpawnTool(exec.call.name)) {
        if (exec === agents[0]) {
          nodes.push(
            <SubAgentGroup key={`${keyPrefix}-agents`} executions={agents} messageId={message.id}
              chatId={chatId || undefined} showRichContent onSelectThread={onSelectThread} />,
          );
        }
        return;
      }
      const readOnlyCall = isReadOnlyTool(exec.call.name);
      if (readOnlyCall ? !groupReadOnly : !groupOthers) {
        nodes.push(row(exec, idx));
      } else if (exec === readOnly[0]) {
        nodes.push(
          <ToolExecutionCollapsibleGroup key={`${keyPrefix}-readonly`} executions={readOnly} messageId={message.id}
            chatId={chatId || undefined} showRichContent onSelectThread={onSelectThread} />,
        );
      } else if (exec === others[0]) {
        nodes.push(
          <ToolExecutionGroup key={`${keyPrefix}-group`} executions={others} messageId={message.id}
            chatId={chatId || undefined} showRichContent onSelectThread={onSelectThread} />,
        );
      }
    });
    return <div className="tool-executions-container my-2 flex flex-col gap-0.5">{nodes}</div>;
  };

  const renderTextSegment = (text: string, segIdx: number): JSX.Element | null => {
    if (!text) return null;
    if (spoken) {
      return (
        <div key={`${message.id}-seg-${segIdx}`} {...quoteSource(chatId, message.id, true)}>
          <SpokenText
            messageId={message.id}
            text={text}
            className={cn(isMobile ? MOBILE_PROSE_TYPE_CLASS : DESKTOP_PROSE_TYPE_CLASS, "max-w-[80ch]")}
          />
        </div>
      );
    }
    return (
      <div key={`${message.id}-seg-${segIdx}`} className="w-full" {...quoteSource(chatId, message.id)}>
        {text.trim().startsWith("Error:") ? (
          <ErrorMessage content={text} />
        ) : (
          <div className="relative">
            <MarkdownRenderer
              content={text}
              isUser={false}
              isStreaming={isStreaming}
              worktreeId={chatWorktreeId}
              className={cn(isMobile ? MOBILE_PROSE_TYPE_CLASS : DESKTOP_PROSE_TYPE_CLASS, PROSE_MEASURE_CLASS, "w-full")}
            />
          </div>
        )}
      </div>
    );
  };

  const renderToolsSegment = (
    executions: EnhancedToolExecution[],
    segIdx: number,
  ): JSX.Element | null => {
    const keyBase = `${message.id}-seg-${segIdx}`;
    // A prose row carries no tools. A fold's work row and a surfaced call's
    // row render what they were given exactly as the detailed transcript
    // does: the simplified pass decides which calls go where.
    if (sliceRole === "prose") return null;

    // request_machine is a question to the user, not a record of
    // work: it renders as its own card, outside the tool rows and
    // even when tool rows are hidden (NO_MACHINE_CHATS.md §3).
    const machineRequestCards = executions
      .filter((exec) => isRequestMachineTool(exec.call.name))
      .map((exec) => (
        <RequestMachineCard
          key={`${keyBase}-request-machine-${exec.call.id}`}
          chatId={chatId || undefined}
          reason={requestMachineReason(exec.call.input)}
        />
      ));
    // An ask_user is a question to the user too, shown on its own
    // card whatever the tool rows show.
    const askUserCards = executions
      .filter((exec) => exec.call.name === "ask_user")
      .map((exec) => (
        <AskUserCard
          key={`${keyBase}-ask-user-${exec.call.id}`}
          chatId={chatId || undefined}
          toolCallId={exec.call.id}
          input={exec.call.input}
          finished={exec.result !== undefined}
        />
      ));
    // A drafted automation is a decision for the user too: its card
    // ("Review & create") shows once the draft is back and valid. It is not a
    // viewer's decision.
    const draftCards = executions
      .filter((exec) => !isViewer && isDraftAutomationTool(exec.call.name) && exec.result && !exec.result.is_error)
      .map((exec) => (
        <DraftAutomationCard
          key={`${keyBase}-draft-automation-${exec.call.id}`}
          chatId={chatId || undefined}
          input={exec.call.input}
        />
      ));
    // A wait_for parks the chat on a condition: its card says on what, until
    // when, and offers Cancel. A refused call keeps its tool row (the error).
    const isWaitCard = (exec: EnhancedToolExecution) => isWaitForTool(exec.call.name) && !exec.result?.is_error;
    const waitCards = executions.filter(isWaitCard).map((exec) => (
      <WaitForCard
        key={`${keyBase}-wait-for-${exec.call.id}`}
        chatId={chatId || undefined}
        toolCallId={exec.call.id}
        input={exec.call.input}
        result={exec.result?.content}
      />
    ));
    const userCards = [...machineRequestCards, ...askUserCards, ...waitCards, ...draftCards];
    if (hideToolExecutions) {
      return userCards.length > 0 ? <Fragment key={keyBase}>{userCards}</Fragment> : null;
    }
    const runExecutions = executions.filter(
      (exec) => !isRequestMachineTool(exec.call.name) && exec.call.name !== "ask_user" && !isWaitCard(exec),
    );
    // Images the tools in this run generated. Rendered AFTER the
    // tool card and OUTSIDE it: the card explains how the image was
    // made (and is collapsed by default), the image is the result.
    // Emitting them per-segment rather than once at the end of the
    // message keeps text -> image -> text ordering intact when a
    // turn generates an image and then keeps talking.
    //
    // present_image is the agent showing the user a file on purpose, with an
    // optional caption, so each of its calls is its own captioned set.
    const presented = runExecutions.filter(
      (exec) => isPresentImageTool(exec.call.name) && (exec.result?.attachments?.length ?? 0) > 0,
    );
    const runAttachments = runExecutions
      .filter((exec) => !isPresentImageTool(exec.call.name))
      .flatMap((exec) => exec.result?.attachments ?? []);
    const runVideos = runAttachments.filter((a) => isVideoMimeType(a.mimeType));
    const runImages = runAttachments.filter((a) => !isVideoMimeType(a.mimeType));
    const media = (
      <>
        {runImages.length > 0 && <MessageGeneratedImages attachments={runImages} />}
        {runVideos.length > 0 && <MessageGeneratedVideos attachments={runVideos} />}
        {presented.map((exec) => (
          <MessageGeneratedImages
            key={`${keyBase}-presented-${exec.call.id}`}
            attachments={exec.result?.attachments ?? []}
            caption={presentImageCaption(exec.call.input)}
          />
        ))}
      </>
    );

    return (
      <Fragment key={keyBase}>
        {renderToolRun(runExecutions, keyBase)}
        {userCards}
        {media}
      </Fragment>
    );
  };

  // A slice that names calls renders only those of its tools segments.
  const sliceCalls = slice?.callIds ? new Set(slice.callIds) : null;

  // Tool-run segments show during streaming too (preparing state).
  const renderSegment = (segment: MessageSegment, segIdx: number): JSX.Element | null => {
    if (segment.kind === "text") {
      return sliceRole === "surfaced" ? null : renderTextSegment(segment.text, segIdx);
    }
    if (segment.kind === "thinking") {
      return sliceRole === "surfaced" ? null : (
        <div key={`${message.id}-seg-${segIdx}`} className="my-2">
          <ThoughtRow text={segment.text} />
        </div>
      );
    }
    const executions = segment.executions
      .filter((exec) => !sliceCalls || sliceCalls.has(exec.call.id))
      .map((exec) => enhancedById.get(exec.call.id))
      .filter((e): e is EnhancedToolExecution => e !== undefined);
    return renderToolsSegment(executions, segIdx);
  };

  // A fold's work rows and a surfaced call's row carry none of a message's
  // chrome (avatar, timestamp, actions): they are part of the turn's work,
  // not a message of their own.
  if (sliceRole === "work" || sliceRole === "surfaced") {
    const rendered = visibleSegments.map(({ segment, segIdx }) => renderSegment(segment, segIdx));
    if (rendered.every((node) => node === null)) return null;
    return (
      <div
        className={cn(
          "space-y-1",
          // A surfaced row stands in the transcript: aligned with prose.
          sliceRole === "surfaced" && "message-content w-full",
          isMobile && "select-text",
        )}
        data-testid={`message-${message.id}-${sliceRole}`}
      >
        {rendered}
      </div>
    );
  }

  const isOptimistic = message.id.startsWith("optimistic-");
  const unsaved = isOptimistic || liveTurn;
  // A send that failed for good: still local-only (no branching from it), but
  // shown at full strength with a "Not sent" line rather than as pending.
  const failedClientMessageId = clientIdOfFailedSend(message.id);
  // Likewise a chat member's message the agent never read ("Not delivered").
  const undeliveredRowId = rowIdOfUndelivered(message.id);
  const neverSaved = failedClientMessageId !== null || undeliveredRowId !== null;
  const fullTimestampText = message.createdAt
    ? new Date(message.createdAt).toLocaleString()
    : "";
  // Thumbs up/down: on an answer that has finished, once per turn (the row
  // that ends it), and only on a stored message the score can name.
  const canRate =
    !isUser &&
    turnEnd &&
    !(isLatestMessage && isStreaming) &&
    !unsaved &&
    !neverSaved &&
    feedbackConversationId !== "";
  const feedbackOptions: { value: MessageFeedbackValue; label: string; icon: typeof ThumbsUp }[] = [
    { value: 1, label: "Good response", icon: ThumbsUp },
    { value: 0, label: "Bad response", icon: ThumbsDown },
  ];
  // What "Reply to part" picks from: the message's words as written, all of
  // them, since the actions stand for the whole message.
  const replyText = isUser
    ? parsed.text
    : parsed.segments.flatMap((segment) => (segment.kind === "text" && segment.text.trim() ? [segment.text] : [])).join("\n\n") ||
      parsed.text;
  const canReplyToPart = canReply && !!replyText?.trim();
  // Mobile-only: the bottom sheet substitute for the actions row. Built from
  // the same handlers the desktop buttons call, so branch/copy behavior never
  // diverges between surfaces — only the affordance to reach them does.
  const mobileMessageActions: MessageActionsSheetAction[] = isMobile
    ? [
        {
          key: "copy",
          label: copied ? "Copied" : "Copy message",
          icon: copied ? <Check className="h-4 w-4" /> : <Copy className="h-4 w-4" />,
          onSelect: () => void handleCopy(),
        },
        ...(canReplyToPart
          ? [
              {
                key: "reply-to-part",
                label: "Reply to part",
                icon: <Reply className="h-4 w-4" />,
                // Once this sheet is gone: each of the two locks the page's scrolling.
                onSelect: () => requestAnimationFrame(() => setReplyingToPart(true)),
              },
            ]
          : []),
        ...(canBranch ? [{
          key: "branch",
          label: "Branch in place",
          icon: <GitBranch className="h-4 w-4" />,
          disabled: unsaved,
          onSelect: () => void handleBranchChat(),
        },
        {
          key: "branch-existing",
          label: "Branch to existing workspace",
          icon: <FolderSync className="h-4 w-4" />,
          disabled: unsaved,
          onSelect: handleBranchToExistingWorkspace,
        }] : []),
        ...(canRate
          ? feedbackOptions.map(({ value, label, icon: Icon }) => ({
              key: value === 1 ? "feedback-up" : "feedback-down",
              label,
              icon: <Icon className={cn("h-4 w-4", feedback === value && "fill-current")} />,
              pressed: feedback === value,
              onSelect: () => rate(value),
            }))
          : []),
      ]
    : [];

  const copyButton = (
    <Tooltip content={copied ? "Copied" : "Copy message"} side="top" delay={300} triggerClassName="inline-flex">
      <button
        onClick={(e) => {
          e.stopPropagation();
          void handleCopy();
        }}
        aria-label={copied ? "Copied" : "Copy message"}
        className={cn(ACTION_ICON_BUTTON_CLASS, copied && "text-success-ink")}
        type="button"
      >
        {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
      </button>
    </Tooltip>
  );

  const replyButton = canReplyToPart && (
    <Tooltip content="Reply to part" side="top" delay={300} triggerClassName="inline-flex">
      <button
        onClick={(e) => {
          e.stopPropagation();
          setReplyingToPart(true);
        }}
        aria-label="Reply to part of message"
        aria-haspopup="dialog"
        className={ACTION_ICON_BUTTON_CLASS}
        type="button"
      >
        <Reply className="h-3.5 w-3.5" />
      </button>
    </Tooltip>
  );

  const branchButton = branchAvailable && (
    <Tooltip
      content={
        neverSaved
          ? failedClientMessageId
            ? "This message wasn't sent"
            : "This message wasn't delivered"
          : unsaved
            ? "Waiting for message to save"
            : "Branch from this message"
      }
      side="top"
      delay={300}
      triggerClassName="inline-flex"
    >
      <button
        onClick={(e) => {
          e.stopPropagation();
          openBranchMenu(e);
        }}
        disabled={unsaved}
        aria-label="Branch from message"
        data-contextual-tip="branch-button"
        className={cn(ACTION_ICON_BUTTON_CLASS, unsaved && "cursor-not-allowed opacity-50")}
        type="button"
      >
        <GitBranch className="h-3.5 w-3.5" />
      </button>
    </Tooltip>
  );

  // A chosen thumb is filled and in the foreground, not a status colour: a
  // rating is a selection, not a success or an error (web-styling).
  const feedbackButtons =
    canRate &&
    feedbackOptions.map(({ value, label, icon: Icon }) => (
      <Tooltip key={value} content={label} side="top" delay={300} triggerClassName="inline-flex">
        <button
          onClick={(e) => {
            e.stopPropagation();
            rate(value);
          }}
          aria-label={label}
          aria-pressed={feedback === value}
          className={cn(ACTION_ICON_BUTTON_CLASS, feedback === value && "text-foreground")}
          type="button"
        >
          <Icon className={cn("h-3.5 w-3.5", feedback === value && "fill-current")} />
        </button>
      </Tooltip>
    ));

  const timestamp = message.createdAt ? (
    <MessageTimestamp at={message.createdAt} className="px-1 text-meta leading-none" />
  ) : null;

  // The pin is a breadcrumb of a message that already exists below; it gets no
  // actions at all. Nor does a prose slice without the chrome: the message's
  // last prose slice carries the actions row. Mobile reaches them through the
  // sheet.
  const hasToolbar = !pinned && hasChrome;
  const showActions = hasToolbar && !isMobile;
  // The turn the composer would reply to keeps its actions on screen, once its
  // answer has finished streaming (never under a streaming answer); older
  // turns reveal theirs on hover or focus. The row is in the flow, so
  // revealing it moves nothing.
  const actionsAtRest = isLatestMessage && !isStreaming;
  const hiddenUntilHover = !actionsAtRest && "opacity-0 group-hover:opacity-100 group-focus-within:opacity-100";
  // One actions row per exchange, under its answer: a row that a later row of
  // the same turn follows carries none. A prompt keeps its own only until an
  // answer to it appears.
  const showAssistantActions = showActions && turnEnd && !(isLatestMessage && isStreaming);

  // §2.5: under the answer, copy and branch, the thumbs, then the time.
  const assistantActions = (
    <div
      className={cn(
        "message-actions mt-1 flex h-7 items-center gap-1 whitespace-nowrap text-meta text-muted-foreground transition-opacity duration-150",
        hiddenUntilHover,
      )}
    >
      {copyButton}
      {replyButton}
      {branchButton}
      {feedbackButtons}
      {timestamp}
    </div>
  );

  const showUserActions = showActions && turnEnd && !neverSaved;

  // Every other message (and every prose slice of one, whose copy and branch
  // stand for the whole message) floats the same actions over its top-right
  // corner on hover or focus. Older answers, a turn's earlier messages and
  // answered prompts used to have no way to reach copy, branch or the time;
  // floating, the toolbar reserves no space and moves nothing. Never on the
  // row still being written.
  const floatingActions =
    !isMobile &&
    !pinned &&
    !isStreaming &&
    !neverSaved &&
    !(isUser ? showUserActions : showAssistantActions) && (
      <div
        data-testid="message-actions-floating"
        className={cn(
          // Over a prompt it sits in the turn's 30px opening space, clear of
          // the bubble's text; an answer's prose keeps an 80ch measure, so the
          // corner of its row is empty.
          isUser ? "-top-8" : "-top-3",
          "message-actions pointer-events-none absolute right-0 z-10 flex h-8 items-center gap-0.5 whitespace-nowrap rounded-xl border border-border bg-popover px-1 text-meta text-muted-foreground opacity-0 shadow-sm transition-opacity duration-150",
          "group-hover:pointer-events-auto group-hover:opacity-100 group-focus-within:pointer-events-auto group-focus-within:opacity-100",
        )}
      >
        {copyButton}
        {replyButton}
        {!isUser && branchButton}
        {timestamp}
      </div>
    );

  // §2.3: under the bubble, copy then the time.
  const userActions = (
    <div
      className={cn(
        "message-actions flex h-7 items-center gap-1 whitespace-nowrap text-meta text-muted-foreground transition-opacity duration-150",
        hiddenUntilHover,
      )}
    >
      {copyButton}
      {replyButton}
      {timestamp}
    </div>
  );

  const proseTypeClass = isMobile ? MOBILE_PROSE_TYPE_CLASS : DESKTOP_PROSE_TYPE_CLASS;

  const userTurn = pinned ? (
    // The pinned breadcrumb: one line of the bubble, full width.
    <div className="user-message-content w-full cursor-default rounded-2xl bg-bubble px-3 py-1 text-ui text-foreground">
      {parsed.text && (
        <div className="line-clamp-1 whitespace-pre-wrap break-words">
          {/* The one line is the person's own words, not what they quoted. */}
          {renderTextWithContextPills(userParts.find((part) => !part.quote)?.text ?? parsed.text, chatWorktreeId)}
        </div>
      )}
    </div>
  ) : (
    // A neutral bubble on the right: no border, shadow, tint or avatar.
    <div className="flex flex-col items-end gap-2">
      {/* Whose words these are, once more than one person writes here. */}
      <MessageAuthorLine chatId={chatId ?? undefined} message={message} />
      {spoken && !pinned && <SpokenMarker />}
      {hasAttachments && (
        <MessageAttachments attachments={message.attachments} isUser={isUser} className="justify-end" />
      )}
      {parsed.text && (
        <div
          className={cn(
            "user-message-content rounded-2xl bg-bubble px-4 py-2.5 text-foreground",
            // max-w-full on the narrowest column: a cross-axis item of an
            // items-end column sizes to its content, which a long URL makes
            // as wide as the URL; capped, the text wraps inside the bubble.
            // 70% on desktop: the column is wide now, and a bubble across
            // most of it stops reading as the person's side of the talk.
            isMobile ? cn("max-w-[90%]", LONG_PRESS_SURFACE_CLASS) : "max-w-[70%]",
          )}
          {...(isMobile ? longPressHandlers : {})}
        >
          <div
            ref={contentRef}
            {...quoteSource(chatId, message.id, true)}
            className={cn(
              proseTypeClass,
              "whitespace-pre-wrap break-words",
              !isMobile && (isExpanded
                  ? USER_MESSAGE_EXPANDED_CLASS
                  : hasQuote
                    ? USER_MESSAGE_QUOTE_CLAMP_CLASS
                    : USER_MESSAGE_CLAMP_CLASS),
            )}
          >
            {hasQuote
              ? userParts.map((part, index) =>
                  part.quote ? (
                    <MessageQuote key={index} text={part.text} worktreeId={chatWorktreeId ?? undefined} />
                  ) : (
                    <div key={index}>{renderTextWithContextPills(part.text, chatWorktreeId)}</div>
                  ),
                )
              : renderTextWithContextPills(parsed.text, chatWorktreeId)}
          </div>
          {!isMobile && (isOverflowing || isExpanded) && (
            <button
              type="button"
              aria-expanded={isExpanded}
              onClick={() => setIsExpanded((open) => !open)}
              className="mt-1 block text-meta text-muted-foreground hover:text-foreground"
            >
              {isExpanded ? "Show less" : "Show more"}
            </button>
          )}
        </div>
      )}
      {/* A failed send takes the actions row's place, always visible. */}
      {failedClientMessageId && chatId ? (
        <FailedSendStatus chatId={chatId} clientMessageId={failedClientMessageId} />
      ) : undeliveredRowId && chatId ? (
        <UndeliveredStatus chatId={chatId} rowId={undeliveredRowId} />
      ) : (
        showUserActions && userActions
      )}
    </div>
  );

  // The phone's actions row, where the desktop one would be: the time and a
  // button that opens the sheet (long-press on any message opens it too).
  // Not under what is said while the call is on: the sheet is still a press and hold away.
  const mobileActionsRow = isMobile && !(spoken && onCall) && hasToolbar && turnEnd && !isStreaming && !neverSaved && (
    <div
      data-testid="message-actions-mobile"
      className={cn("mt-1 flex h-8 items-center gap-1 text-meta text-muted-foreground", isUser && "justify-end")}
    >
      {timestamp}
      <button
        type="button"
        aria-label="Message actions"
        aria-haspopup="dialog"
        aria-expanded={showActionsSheet}
        onClick={() => setShowActionsSheet(true)}
        className={cn(
          // The button itself is the 44px touch target (as every mobile
          // control is, and as e2e/mobile.spec.ts measures it); the negative
          // margins give it a 32px footprint, so the row stays 32px tall.
          "flex size-11 -m-1.5 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        )}
      >
        <MoreHorizontal className="h-4 w-4" />
      </button>
    </div>
  );

  return (
    <div
      className={cn(
        "group copy-toast relative min-w-0",
        copied && "copied",
        isOptimistic && !neverSaved && "opacity-60",
      )}
      data-testid={hasChrome ? `message-${message.id}` : `message-${message.id}-prose`}
    >
      {isUser ? (
        userTurn
      ) : (
        // The answer: unboxed prose at the full column width.
        <div
          className={cn("message-content group/assistant relative w-full", isMobile && !pinned && LONG_PRESS_SURFACE_CLASS)}
          {...(isMobile && !pinned ? longPressHandlers : {})}
        >
          {/* Ordered content: text and tool runs interleaved exactly as
              they occurred in the message, so a mid-message tool call
              renders between paragraphs, not after all the prose. */}
          {spoken && !pinned && <SpokenMarker />}
          {visibleSegments.map(({ segment, segIdx }) => renderSegment(segment, segIdx))}

          {hasAttachments && hasChrome && (
            <MessageAttachments
              attachments={message.attachments}
              isUser={isUser}
              className={!parsed.text ? "pt-1" : ""}
            />
          )}

          {showAssistantActions && assistantActions}
        </div>
      )}

      {floatingActions}
      {mobileActionsRow}

      {replyingToPart && chatId && replyText && (
        <ReplyToPartDialog chatId={chatId} text={replyText} onClose={() => setReplyingToPart(false)} />
      )}

      {/* Branch options menu and its modals */}
      {branchUi}

      {/* Long-press on any message, or its actions button, opens the sheet. */}
      {isMobile && !pinned && (
        <MessageActionsSheet
          isOpen={showActionsSheet}
          onClose={() => setShowActionsSheet(false)}
          actions={mobileMessageActions}
          timestampLabel={fullTimestampText || undefined}
        />
      )}
    </div>
  );
}

// OPTIMIZED: React.memo with custom comparison to prevent unnecessary re-renders
// Custom comparison prevents re-renders when only message reference changes
// but actual content hasn't changed (common during store updates)
export const ChatMessage = memo(ChatMessageComponent, (prev, next) => {
  // Return TRUE if props are equal (skip re-render)
  // Return FALSE if props changed (do re-render)

  // Fast path: if message object reference is the same, only check other props
  if (prev.message === next.message) {
    return (
      prev.isLatestMessage === next.isLatestMessage &&
      prev.isStreaming === next.isStreaming &&
      prev.chatId === next.chatId &&
      prev.hideToolExecutions === next.hideToolExecutions &&
      prev.onSelectThread === next.onSelectThread &&
      prev.approvals === next.approvals &&
      prev.turnEnd === next.turnEnd &&
      sameSlice(prev.slice, next.slice)
    );
  }

  // Message reference changed - check individual fields
  if (prev.message.id !== next.message.id) return false;
  if (prev.message.updatedAt !== next.message.updatedAt) return false;
  if (prev.message.contentBlocks !== next.message.contentBlocks) return false;
  if (prev.message.attachments !== next.message.attachments) return false;
  if (prev.isLatestMessage !== next.isLatestMessage) return false;
  if (prev.isStreaming !== next.isStreaming) return false;
  if (prev.chatId !== next.chatId) return false;
  if (prev.hideToolExecutions !== next.hideToolExecutions) return false;
  if (prev.onSelectThread !== next.onSelectThread) return false;
  if (prev.turnEnd !== next.turnEnd) return false;
  if (!sameSlice(prev.slice, next.slice)) return false;

  // Check approvals - if same reference, skip deep comparison
  if (prev.approvals === next.approvals) return true;

  // Deep compare approvals array - only re-render if actual approval data changed
  const prevApprovals = prev.approvals || [];
  const nextApprovals = next.approvals || [];

  if (prevApprovals.length !== nextApprovals.length) return false;

  // If lengths match, compare approval IDs and statuses
  for (let i = 0; i < prevApprovals.length; i++) {
    if (
      prevApprovals[i].id !== nextApprovals[i].id ||
      prevApprovals[i].status !== nextApprovals[i].status
    ) {
      return false;
    }
  }

  // All checks passed - props are equal, skip re-render
  return true;
});