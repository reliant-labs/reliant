/**
 * A message's content in the order it happened: runs of text, of reasoning and
 * of tool calls. This is what keeps a call made between two paragraphs between
 * them, on web and native alike.
 */
import { CONTENT_BLOCK, type TranscriptBlock } from "./transcript-message";

export interface SegmentCall<B> {
  id: string;
  name: string;
  /** The TOOL_CALL block, or the TOOL_RESULT block of a call that never arrived. */
  block: B;
}

export type ContentSegment<B> =
  | { kind: "text"; text: string; blocks: B[] }
  /** Readable reasoning. Never REDACTED_THINKING: that is an encrypted payload. */
  | { kind: "thinking"; text: string }
  | { kind: "tools"; calls: SegmentCall<B>[] };

/**
 * Blocks in index order, consecutive ones of a kind joined. A call appears
 * once, and not at all while it has no name (still being identified). Empty
 * text placeholders and blank reasoning produce nothing.
 */
export function contentSegments<B extends TranscriptBlock>(blocks: readonly B[]): ContentSegment<B>[] {
  const sorted = [...blocks].sort((a, b) => (a.index ?? 0) - (b.index ?? 0));
  const segments: ContentSegment<B>[] = [];
  const seen = new Set<string>();
  const addCall = (call: SegmentCall<B>) => {
    if (!call.name) return;
    const last = segments[segments.length - 1];
    if (last?.kind === "tools") last.calls.push(call);
    else segments.push({ kind: "tools", calls: [call] });
  };
  for (const block of sorted) {
    if (block.type === CONTENT_BLOCK.TOOL_CALL) {
      const id = block.toolCallId || block.id || `streaming-tool-${block.index ?? seen.size}`;
      if (seen.has(id)) continue;
      seen.add(id);
      addCall({ id, name: block.toolName || "", block });
    } else if (block.type === CONTENT_BLOCK.TOOL_RESULT) {
      const id = block.toolCallId;
      if (!id || seen.has(id)) continue;
      seen.add(id);
      addCall({ id, name: block.toolName || "", block });
    } else if (block.type === CONTENT_BLOCK.TEXT) {
      const text = block.content || "";
      if (!text) continue;
      const last = segments[segments.length - 1];
      if (last?.kind === "text") {
        last.text += text;
        last.blocks.push(block);
      } else segments.push({ kind: "text", text, blocks: [block] });
    } else if (block.type === CONTENT_BLOCK.THINKING) {
      const thought = block.content?.trim() ? block.content : "";
      if (!thought) continue;
      const last = segments[segments.length - 1];
      if (last?.kind === "thinking") last.text += `\n\n${thought}`;
      else segments.push({ kind: "thinking", text: thought });
    }
  }
  return segments;
}
