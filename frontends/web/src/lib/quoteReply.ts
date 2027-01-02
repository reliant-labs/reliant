// Copyright (c) 2026 Reliant Labs

/**
 * Replying to a part of a message: what was selected, as a Markdown quote.
 *
 * Two places a part is picked from. In the transcript it is a DOM selection
 * over rendered Markdown (`quotableSelection`), read back into Markdown so
 * that code stays code and a list stays a list. In the "Reply to part" dialog
 * it is a range of the message's own source (`markdownOfPart`). The rules for
 * that source, and for the quote itself, are app-core's: the phone app's too.
 *
 * A message's text is quotable where ChatMessage marks it with
 * `quoteSource(...)`; everything else (tool rows, cards, buttons) is not the
 * message's words and never ends up in a quote.
 */

import { quoteMarkdown } from "@reliantlabs/app-core/quote-reply";

export * from "@reliantlabs/app-core/quote-reply";

/** Marks an element as a message's own words. `plain`: shown as typed, line breaks included. */
export function quoteSource(chatId: string | null | undefined, messageId: string, plain = false) {
  return chatId
    ? { "data-quote-chat": chatId, "data-quote-message": messageId, "data-quote-plain": plain ? "" : undefined }
    : undefined;
}

// ── Rendered Markdown back to Markdown ─────────────────────────────────────

const BLOCK_TAGS = new Set("P DIV UL OL PRE TABLE BLOCKQUOTE HR H1 H2 H3 H4 H5 H6".split(" "));

/** Drawn with the message, but not its words. */
const NOT_WORDS = '[data-quote-skip], [hidden], [aria-hidden="true"], [role="tooltip"], .sr-only, button:not(.file-link), svg, style';

interface Reading {
  range: Range;
  /** Line breaks in the text are the writer's own, not HTML's whitespace. */
  plain: boolean;
}

function textInRange(node: Text, range: Range): string {
  if (!range.intersectsNode(node)) return "";
  const from = node === range.startContainer ? range.startOffset : 0;
  const to = node === range.endContainer ? range.endOffset : node.data.length;
  return node.data.slice(from, to);
}

/** Whether the range takes the element from its first character on. */
function fromItsStart(element: Element, range: Range): boolean {
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode() as Text | null; node; node = walker.nextNode() as Text | null) {
    const lead = node.data.search(/\S/);
    if (lead < 0) continue;
    return range.intersectsNode(node) && !(node === range.startContainer && range.startOffset > lead);
  }
  return false;
}

/** `text` between two marks, with the spaces at its ends outside them. */
function wrapped(text: string, mark: string): string {
  const [, before, inner, after] = /^(\s*)([\s\S]*?)(\s*)$/.exec(text)!;
  return inner ? `${before}${mark}${inner}${mark}${after}` : text;
}

function longestTicks(text: string): number {
  return Math.max(0, ...(text.match(/`+/g) ?? []).map((run) => run.length));
}

function inline(node: Node, reading: Reading): string {
  if (node instanceof Text) {
    const text = textInRange(node, reading.range);
    return reading.plain ? text : text.replace(/\s+/g, " ");
  }
  if (!(node instanceof Element) || !reading.range.intersectsNode(node)) return "";
  const as = node.getAttribute("data-quote-as");
  if (as !== null) return as;
  if (node.matches(NOT_WORDS)) return "";
  if (node.tagName === "BR") return "\n";
  if (node instanceof HTMLInputElement) return node.type === "checkbox" ? (node.checked ? "[x] " : "[ ] ") : "";
  if (node instanceof HTMLImageElement) return node.alt ? `[image: ${node.alt}]` : "";
  const text = Array.from(node.childNodes, (child) => inline(child, reading)).join("");
  switch (node.tagName) {
    case "CODE":
      return text.trim() ? wrapped(text, "`".repeat(longestTicks(text) + 1)) : text;
    case "STRONG":
      return wrapped(text, "**");
    case "EM":
      return wrapped(text, "*");
    case "DEL":
      return wrapped(text, "~~");
    case "A": {
      const href = node.getAttribute("href");
      return href && text.trim() && text.trim() !== href ? `[${text}](${href})` : text;
    }
    default:
      return text;
  }
}

/** The code alone: CodeBlock's header and its "Show all" button are inside the Markdown's own <pre> too. */
function codeBlock(pre: Element, { range }: Reading): string[] {
  const walker = document.createTreeWalker(pre.querySelector("code") ?? pre, NodeFilter.SHOW_TEXT);
  let code = "";
  while (walker.nextNode()) code += textInRange(walker.currentNode as Text, range);
  code = code.replace(/\n$/, "");
  if (!code.trim()) return [];
  const language = /(?:^|\s)language-(\S+)/.exec(pre.querySelector("code")?.className ?? "")?.[1] ?? "";
  const fence = "`".repeat(Math.max(3, longestTicks(code) + 1));
  return [`${fence}${language}\n${code}\n${fence}`];
}

function list(element: Element, reading: Reading): string[] {
  const first = Number(element.getAttribute("start") ?? 1);
  const items = Array.from(element.children)
    .filter((child) => child.tagName === "LI")
    .flatMap((item, index) => {
      const content = blocks(item, reading);
      if (content.length === 0) return [];
      const marker = element.tagName === "OL" ? `${first + index}. ` : "- ";
      const text = content.join(item.querySelector(":scope > p") ? "\n\n" : "\n");
      // Part of one item is a phrase, not a list.
      if (!fromItsStart(item, reading.range)) return [text];
      return [marker + text.replace(/\n(?!\n)/g, `\n${" ".repeat(marker.length)}`)];
    });
  return items.length ? [items.join("\n")] : [];
}

function table(element: Element, reading: Reading): string[] {
  const rows = Array.from(element.querySelectorAll("tr"));
  const read = (cell: Element, range: Range) =>
    Array.from(cell.childNodes, (child) => inline(child, { ...reading, range })).join("").trim();
  const picked = rows.filter((row) => Array.from(row.children).some((cell) => read(cell, reading.range)));
  if (picked.length === 0) return [];
  const cells = picked.flatMap((row) => Array.from(row.children)).filter((cell) => read(cell, reading.range));
  // Part of one cell is a phrase, not a table.
  if (cells.length === 1) return [read(cells[0], reading.range)];
  // Whole rows under their header, whatever of them was touched: a cell means nothing without its column.
  const whole = document.createRange();
  whole.selectNodeContents(element);
  const line = (row: Element) =>
    `| ${Array.from(row.children, (cell) => read(cell, whole).replace(/\|/g, "\\|")).join(" | ")} |`;
  const [header] = rows;
  return [
    [line(header), `|${" --- |".repeat(header.children.length)}`, ...picked.filter((row) => row !== header).map(line)].join("\n"),
  ];
}

function block(element: Element, reading: Reading): string[] {
  if (!reading.range.intersectsNode(element) || element.matches(NOT_WORDS)) return [];
  switch (element.tagName) {
    case "PRE":
      return codeBlock(element, reading);
    case "UL":
    case "OL":
      return list(element, reading);
    case "TABLE":
      return table(element, reading);
    case "HR":
      return ["---"];
    case "BLOCKQUOTE": {
      const text = blocks(element, reading).join("\n\n");
      return !text ? [] : [fromItsStart(element, reading.range) ? quoteMarkdown(text) : text];
    }
    case "P": {
      const text = Array.from(element.childNodes, (child) => inline(child, reading)).join("").trim();
      return text ? [text] : [];
    }
    case "H1":
    case "H2":
    case "H3":
    case "H4":
    case "H5":
    case "H6": {
      const text = Array.from(element.childNodes, (child) => inline(child, reading)).join("").trim();
      return !text ? [] : [fromItsStart(element, reading.range) ? `${"#".repeat(Number(element.tagName[1]))} ${text}` : text];
    }
    default:
      return blocks(element, reading);
  }
}

function blocks(parent: Element, reading: Reading): string[] {
  const out: string[] = [];
  let line = "";
  const endLine = () => {
    if (line.trim()) out.push(reading.plain ? line.replace(/^\n+|\s+$/g, "") : line.trim());
    line = "";
  };
  for (const child of parent.childNodes) {
    if (child instanceof Element && BLOCK_TAGS.has(child.tagName)) {
      endLine();
      out.push(...block(child, reading));
    } else line += inline(child, reading);
  }
  endLine();
  return out;
}

// ── The selection ──────────────────────────────────────────────────────────

export interface QuotableSelection {
  chatId: string;
  messageId: string;
  markdown: string;
  /** The selection cut to the message's words, one range for each run of them. */
  ranges: Range[];
}

/**
 * What the page's selection takes of ONE message's words, or null: nothing,
 * or the words of several messages, which a quote could not tell apart. A
 * selection that only reaches the start of the next message (a triple click
 * does) takes none of its words, so it is still one message's.
 */
export function quotableSelection(selection: Selection | null = window.getSelection()): QuotableSelection | null {
  if (!selection || selection.isCollapsed || selection.rangeCount === 0) return null;
  // With the cursor in a text field or an editor, what is selected there counts
  // (Firefox keeps the page's own selection beside it).
  if (document.activeElement?.closest('input, textarea, [contenteditable="true"], .monaco-editor')) return null;
  const selected = selection.getRangeAt(0);
  const found: Array<{ source: HTMLElement; range: Range; markdown: string }> = [];
  for (const source of document.querySelectorAll<HTMLElement>("[data-quote-message]")) {
    if (!selected.intersectsNode(source)) continue;
    const range = document.createRange();
    range.selectNodeContents(source);
    if (selected.compareBoundaryPoints(Range.START_TO_START, range) > 0) {
      range.setStart(selected.startContainer, selected.startOffset);
    }
    if (selected.compareBoundaryPoints(Range.END_TO_END, range) < 0) {
      range.setEnd(selected.endContainer, selected.endOffset);
    }
    const markdown = blocks(source, { range, plain: source.dataset.quotePlain !== undefined }).join("\n\n");
    if (markdown.trim()) found.push({ source, range, markdown });
  }
  const { quoteChat: chatId, quoteMessage: messageId } = found[0]?.source.dataset ?? {};
  if (!chatId || !messageId) return null;
  if (found.some(({ source }) => source.dataset.quoteMessage !== messageId || source.dataset.quoteChat !== chatId)) return null;
  return { chatId, messageId, markdown: found.map((part) => part.markdown).join("\n\n"), ranges: found.map((part) => part.range) };
}
