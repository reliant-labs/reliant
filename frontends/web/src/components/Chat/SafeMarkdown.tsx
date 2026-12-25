// Copyright (c) 2026 Reliant Labs

/**
 * Markdown an agent or a workflow wrote — an ask_user question and its
 * options, an inbox notice — rendered without ever becoming HTML we did not
 * build.
 *
 * react-markdown turns Markdown into React elements, not an HTML string, and
 * with no rehype-raw it does not parse raw HTML (`skipHtml` drops it). Only
 * http(s) and mailto links become links; any other target (javascript:, a
 * relative path) stays text. Images are not loaded: this is text, and a
 * remote image would be a request to wherever its writer pointed it. A bare
 * URL is still a link (remark-gfm's autolink literals), as it was when this
 * text was shown plain (LinkifiedText).
 *
 * A link click opens through openLink (the system browser in Electron, a new
 * tab on the web, the embedded browser for a dev URL) and stops there: a link
 * inside a clickable option opens the link without selecting the option.
 *
 * `inline` parses only inline Markdown (bold, italics, code, links): for an
 * option's label and a one-line row summary, where a list, a heading or a
 * code block would break the line. Block syntax there stays as typed, so a
 * label "1. Yes" keeps its "1.", and line breaks fold into spaces.
 *
 * Not Chat/MarkdownRenderer: that one resolves file paths against a worktree,
 * which neither a question nor a notice has.
 */

import { memo, useMemo, type MouseEvent, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { openLink } from "../../lib/open-link";
import { CHAT_LINK_CLASS } from "./LinkifiedText";

/**
 * Turns off micromark's block constructs, leaving paragraphs and inline
 * syntax. The names are micromark's construct names (CommonMark's, plus
 * remark-gfm's table and footnote definition).
 */
function remarkInlineOnly(this: { data: () => unknown }) {
  const data = this.data() as { micromarkExtensions?: unknown[] };
  (data.micromarkExtensions ??= []).push({
    disable: {
      null: [
        "blockQuote",
        "codeFenced",
        "codeIndented",
        "definition",
        "headingAtx",
        "htmlFlow",
        "list",
        "setextUnderline",
        "thematicBreak",
        "table",
        "gfmFootnoteDefinition",
      ],
    },
  });
}

const BLOCK_PLUGINS = [remarkGfm];
const INLINE_PLUGINS = [remarkGfm, remarkInlineOnly];

/** True for a link target this renderer opens: http(s) or mailto. */
function isSafeHref(href: string | undefined): href is string {
  return !!href && /^(https?:|mailto:)/i.test(href);
}

function linkComponent(worktreeId: string | undefined): Components["a"] {
  return function SafeLink({ href, children }) {
    if (!isSafeHref(href)) return <>{children}</>;
    return (
      <a
        href={href}
        target="_blank"
        rel="noopener noreferrer"
        className={CHAT_LINK_CLASS}
        onClick={(e: MouseEvent) => {
          e.stopPropagation();
          e.preventDefault();
          void openLink(href, worktreeId);
        }}
      >
        {children}
      </a>
    );
  };
}

const image: Components["img"] = ({ alt }) => (
  <span className="text-muted-foreground">{alt ? `[image: ${alt}]` : "[image]"}</span>
);

const inlineCode = ({ children }: { children?: ReactNode }) => (
  <code className="rounded-md bg-background px-1 py-0.5 font-mono text-code">{children}</code>
);

const heading: Components["h1"] = ({ children }) => <p className="my-1 font-semibold">{children}</p>;

const BLOCK_COMPONENTS: Components = {
  img: image,
  code: ({ className, children }) =>
    className ? <code className="font-mono text-code">{children}</code> : inlineCode({ children }),
  pre: ({ children }) => (
    <pre className="my-1.5 overflow-x-auto rounded-md border border-border/60 bg-background p-2 font-mono text-code">
      {children}
    </pre>
  ),
  p: ({ children }) => <p className="my-1 first:mt-0 last:mb-0">{children}</p>,
  ul: ({ children }) => <ul className="my-1 list-disc pl-5">{children}</ul>,
  ol: ({ children }) => <ol className="my-1 list-decimal pl-5">{children}</ol>,
  blockquote: ({ children }) => (
    <blockquote className="my-1 border-l-2 border-border pl-3 text-muted-foreground">{children}</blockquote>
  ),
  h1: heading,
  h2: heading,
  h3: heading,
  h4: heading,
  h5: heading,
  h6: heading,
};

const INLINE_COMPONENTS: Components = {
  img: image,
  code: inlineCode,
  // A paragraph is a run of text in the line; the newline react-markdown puts
  // between two of them folds into a space.
  p: ({ children }) => <>{children}</>,
  br: () => <> </>,
};

export interface SafeMarkdownProps {
  /** The Markdown. */
  text: string;
  /** Inline Markdown only (see the file comment); the default is block. */
  inline?: boolean;
  /** Worktree whose embedded browser opens a dev URL (see openLink). */
  worktreeId?: string;
}

/**
 * The rendered Markdown, with no wrapper of its own: the caller's element
 * sets the type and color (a block caller's element is a div, never a p, so
 * a paragraph or a list may sit in it). Memoized: react-markdown parses on
 * every render.
 */
export const SafeMarkdown = memo(function SafeMarkdown({ text, inline = false, worktreeId }: SafeMarkdownProps) {
  // One link component per worktree, so a re-render does not remount links.
  const components = useMemo<Components>(
    () => ({ ...(inline ? INLINE_COMPONENTS : BLOCK_COMPONENTS), a: linkComponent(worktreeId) }),
    [inline, worktreeId],
  );
  return (
    <ReactMarkdown remarkPlugins={inline ? INLINE_PLUGINS : BLOCK_PLUGINS} components={components} skipHtml>
      {text}
    </ReactMarkdown>
  );
});
