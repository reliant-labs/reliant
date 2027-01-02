/**
 * Replying to a part of a message: the quote a reply starts with, as Markdown,
 * for web and native alike.
 */

/** A file reference inside a sent message ([[path:1-20]]), drawn there as a pill. */
const CONTEXT_MARKER = /\[\[([^\]]+):(\d+)-(\d+)\]\]/g;

/** Every line behind a ">". File references become code, which a quote can show. */
export function quoteMarkdown(markdown: string): string {
  return markdown
    .replace(CONTEXT_MARKER, (_, path: string, from: string, to: string) => `\`${path}:${from}-${to}\``)
    .replace(/\r\n?/g, "\n")
    .replace(/^\n+|\s+$/g, "")
    .split("\n")
    .map((line) => (line.trim() ? `> ${line}` : ">"))
    .join("\n");
}

/** The composer's text with a quote below it, and an empty line to go on writing in. */
export function withQuote(current: string, markdown: string): string {
  const before = current.replace(/\s+$/, "");
  return `${before ? `${before}\n\n` : ""}${quoteMarkdown(markdown)}\n\n`;
}

// ── Fences ─────────────────────────────────────────────────────────────────

type Fence = { mark: string; open: string };

/** The fence that is open after `line`, given the one open before it. */
function fenceAfter(line: string, fence: Fence | null): Fence | null {
  const match = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
  if (!match) return fence;
  const [, mark, rest] = match;
  if (!fence) return mark[0] === "`" && rest.includes("`") ? null : { mark, open: line };
  return mark[0] === fence.mark[0] && mark.length >= fence.mark.length && !rest.trim() ? null : fence;
}

/**
 * A range of a message's Markdown source, as Markdown of its own: a range that
 * starts or ends inside a fenced code block gets the missing fence, so part of
 * a code block is still code.
 */
export function markdownOfSlice(source: string, start: number, end: number): string {
  let fence: Fence | null = null;
  let at = 0;
  let from = start;
  for (const line of source.split("\n")) {
    const next = at + line.length + 1;
    if (start < next) {
      const after = fenceAfter(line, fence);
      // Inside the opening line itself: take the whole of it.
      if (!fence && after) from = at;
      // Inside the closing line: nothing of the code is left to take.
      else if (fence && !after) {
        fence = null;
        from = Math.min(next, end);
      }
      break;
    }
    fence = fenceAfter(line, fence);
    at = next;
  }
  const slice = (fence ? `${fence.open}\n` : "") + source.slice(from, end);
  let open: Fence | null = null;
  for (const line of slice.split("\n")) open = fenceAfter(line, open);
  return open ? `${slice.replace(/\n$/, "")}\n${open.mark}` : slice;
}

/**
 * What "Reply to part" quotes of a message: the range picked in its source, or
 * all of it when that holds no words.
 */
export function markdownOfPart(source: string, start: number, end: number): string {
  const part = end > start ? markdownOfSlice(source, start, end) : "";
  return part.trim() ? part : source;
}

// ── A sent message's quotes ────────────────────────────────────────────────

export interface MessagePart {
  quote: boolean;
  text: string;
}

/**
 * A person's message split into what they typed and what they quoted: runs of
 * lines that start with ">". A ">" inside a fenced code block of their own is
 * code. The blank lines around a quote are dropped from the parts beside it.
 */
export function splitQuotes(text: string): MessagePart[] {
  const parts: MessagePart[] = [];
  let fence: Fence | null = null;
  for (const line of text.split("\n")) {
    const quote = !fence && /^ {0,3}>/.test(line);
    if (!quote) fence = fenceAfter(line, fence);
    const last = parts[parts.length - 1];
    if (last && last.quote === quote) last.text += `\n${line}`;
    else parts.push({ quote, text: line });
  }
  if (!parts.some((part) => part.quote)) return [{ quote: false, text }];
  return parts
    .map((part) => (part.quote ? part : { ...part, text: part.text.replace(/^(?:[ \t]*\n)+|\s+$/g, "") }))
    .filter((part) => part.text.trim());
}
