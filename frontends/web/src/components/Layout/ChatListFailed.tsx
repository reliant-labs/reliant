// Copyright (c) 2026 Reliant Labs

import Button from "@/components/forge-ui/button";
import { cn } from "@/lib/utils";

/** In place of a chat list that could not be read (chatListFailed), so it never reads as an empty one. */
export function ChatListFailed({ onRetry, retrying, className }: { onRetry: () => void; retrying: boolean; className?: string }) {
  return (
    <div role="alert" className={cn("rounded-md border border-border px-3 py-2.5 text-meta", className)}>
      <p className="text-ui font-medium text-destructive-ink">Couldn't load your chats</p>
      <p className="mt-0.5 text-muted-foreground">Your chats are safe; the list didn't arrive.</p>
      <Button className="mt-2" variant="outline" size="sm" loading={retrying} onClick={onRetry}>
        Retry
      </Button>
    </div>
  );
}
