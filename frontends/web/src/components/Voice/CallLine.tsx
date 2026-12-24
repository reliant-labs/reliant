// Copyright (c) 2026 Reliant Labs

/**
 * One spoken line on the call screen: the newest is large, so it can be
 * checked at a glance while talking; the one before it is in full ink, and
 * older ones are quieter.
 */

import { ContentBlockType, DisplayStyle, MessageRole } from "../../gen/reliant/v1/chat_pb";
import { cn } from "../../lib/utils";
import type { Message } from "../../types/chat";
import { SpokenText } from "./SpokenMarker";

export type LineAge = "newest" | "last" | "older";

export const isSpoken = (m: Pick<Message, "displayStyle">): boolean => m.displayStyle === DisplayStyle.TRANSCRIPT;

/** How old each spoken row of a timeline is, by its index; other rows have no age. */
export function lineAges(spoken: readonly boolean[]): Map<number, LineAge> {
  const at = spoken.flatMap((yes, i) => (yes ? [i] : []));
  return new Map(at.map((row, n) => [row, n === at.length - 1 ? "newest" : n === at.length - 2 ? "last" : "older"]));
}

/** `readingBack`: the person scrolled up, to read: no line is quiet then. */
export function CallLine({ message, age, readingBack }: { message: Message; age: LineAge; readingBack: boolean }) {
  const you = message.role === MessageRole.USER;
  return (
    <div data-testid="call-line" data-age={age}>
      <p className="text-meta text-muted-foreground">{you ? "You" : "Reliant"}</p>
      <SpokenText
        messageId={message.id}
        text={message.contentBlocks?.find((b) => b.type === ContentBlockType.TEXT)?.content ?? ""}
        className={cn(age === "newest" ? "text-xl font-medium lg:text-2xl" : "text-copy", age === "older" && !readingBack && "text-muted-foreground")}
      />
    </div>
  );
}
