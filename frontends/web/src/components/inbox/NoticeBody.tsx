// Copyright (c) 2026 Reliant Labs

/**
 * A notice's body (INBOX_ITEM_KIND_NOTICE): Markdown a workflow or an agent
 * wrote, rendered by SafeMarkdown (no raw HTML, no images loaded, only http(s)
 * and mailto links, opened outside the app).
 */

import { SafeMarkdown } from "../Chat/SafeMarkdown";

export function NoticeBody({ body }: { body: string }) {
  return (
    <div className="min-w-0 break-words text-ui text-foreground" data-testid="inbox-notice-body">
      <SafeMarkdown text={body} />
    </div>
  );
}
