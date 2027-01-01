// Copyright (c) 2026 Reliant Labs

import { SafeMarkdown } from "./SafeMarkdown";

/**
 * What a person quoted in a message of theirs: the "> " lines, drawn as a
 * quote, with code in it as code. SafeMarkdown builds no raw HTML and loads no
 * image. The bubble's own whitespace is off between blocks and on in a
 * paragraph, where a line break is one the person made.
 */
export function MessageQuote({ text, worktreeId }: { text: string; worktreeId?: string }) {
  return (
    <div className="my-1.5 whitespace-normal first:mt-0 last:mb-0 [&>blockquote]:border-foreground/30 [&_p]:whitespace-pre-wrap">
      <SafeMarkdown text={text} worktreeId={worktreeId} />
    </div>
  );
}
