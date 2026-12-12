// Copyright (c) 2026 Reliant Labs

/**
 * A notice's body (INBOX_ITEM_KIND_NOTICE): Markdown a workflow or an agent
 * wrote, rendered without ever becoming HTML we did not build.
 *
 * react-markdown turns Markdown into React elements, not an HTML string, and
 * with no rehype-raw it does not parse raw HTML (`skipHtml` drops it). Its
 * default urlTransform removes javascript: and other unsafe schemes from
 * links. Images are not loaded: a notice is text, and a remote image would be
 * a request to wherever its writer pointed it. Links open in a new tab with
 * no opener.
 *
 * Not Chat/MarkdownRenderer: that one resolves file paths against a worktree
 * and opens the embedded browser, neither of which a notice has.
 */

import { memo } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

const REMARK_PLUGINS = [remarkGfm];

const heading: Components["h1"] = ({ children }) => <p className="my-1 font-semibold">{children}</p>;

const COMPONENTS: Components = {
  a: ({ href, children }) => (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer nofollow"
      className="text-primary-ink underline underline-offset-2 hover:no-underline"
    >
      {children}
    </a>
  ),
  img: ({ alt }) => <span className="text-muted-foreground">{alt ? `[image: ${alt}]` : "[image]"}</span>,
  code: ({ className, children }) =>
    className ? (
      <code className="font-mono text-code">{children}</code>
    ) : (
      <code className="rounded-md bg-background px-1 py-0.5 font-mono text-code">{children}</code>
    ),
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

/** Memoized on the body: react-markdown parses on every render. */
export const NoticeBody = memo(function NoticeBody({ body }: { body: string }) {
  return (
    <div className="min-w-0 break-words text-ui text-foreground" data-testid="inbox-notice-body">
      <ReactMarkdown remarkPlugins={REMARK_PLUGINS} components={COMPONENTS} skipHtml>
        {body}
      </ReactMarkdown>
    </div>
  );
});
