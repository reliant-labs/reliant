import { TriangleAlert } from "lucide-react";
import Button from "@/components/forge-ui/button";

/**
 * What the thread view shows in place of the timeline when the thread's
 * history could not be read. An empty timeline would say the thread has no
 * messages, which nobody knows.
 */
export function ThreadLoadError({ retrying, onRetry }: { retrying: boolean; onRetry: () => void }) {
  return (
    <div
      role="alert"
      data-testid="thread-load-error"
      className="flex h-full items-center justify-center p-6"
      // Under floating chrome the frame runs beneath both bars; center in the
      // part of it that is visible. 0 where docked.
      style={{ paddingTop: "var(--chat-top-inset, 0px)", paddingBottom: "var(--chat-bottom-inset, 0px)" }}
    >
      <div className="max-w-sm space-y-4 text-center">
        <TriangleAlert className="mx-auto h-8 w-8 text-muted-foreground" aria-hidden="true" />
        <p className="text-sm text-foreground">This thread couldn&apos;t be loaded.</p>
        <Button variant="outline" loading={retrying} onClick={onRetry}>
          Try again
        </Button>
      </div>
    </div>
  );
}
