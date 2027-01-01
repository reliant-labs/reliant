import { memo, useMemo, useState } from "react";
import { isFromAgent } from "@reliantlabs/app-core/transcript-message";
import { ChevronRight, Bot } from "lucide-react";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import { AgentMessageKind, ContentBlockType } from "../../gen/reliant/v1/chat_pb";
import type { Message } from "../../api/client";
import { agentMessageSubject } from "../../lib/agentMessageSubject";
import { cn } from "../../lib/utils";
import { useOpenRun } from "../runs/useOpenRun";
import { MarkdownRenderer } from "./MarkdownRenderer";
import { WaitResultNotice } from "./WaitResultNotice";

/**
 * True for a message another agent wrote (spawn_send and the other mailbox
 * kinds). Such a message keeps role USER so the model sees a user turn, but it
 * is not the human's: it must not render as a user bubble, start a user turn
 * or become the pinned user header.
 */
export function isAgentMessage(message: Pick<Message, "sender">): boolean {
  return isFromAgent(message);
}

/**
 * True for a message another top-level run sent (send_to_run: a pr-fix
 * hand-off, a release captain's report). Its sender is that run's main
 * thread, in another chat, so it opens that run rather than a thread here.
 */
export function isRunMessage(message: Pick<Message, "sender">): boolean {
  return message.sender?.kind === AgentMessageKind.RUN_MESSAGE;
}

function textOf(message: Message): string {
  return (message.contentBlocks || [])
    .filter((block) => block.type === ContentBlockType.TEXT)
    .map((block) => block.content || "")
    .join("")
    .trim();
}

interface AgentMessageCardProps {
  message: Message;
  chatId?: string | null;
  onSelectThread?: (threadId: string | null) => void;
}

/**
 * A message from another agent: one compact line (its subject, and who sent
 * it), collapsed by default and expandable to the full body. Never a user
 * bubble. Agent-to-agent messages are routinely long reports, and showing
 * each in full buried the conversation the human is actually having.
 *
 * The line is the sender's `subject` (spawn_send requires one); a message
 * without one falls back to the first line of its body.
 *
 * A message from another run (send_to_run) says so — "from run <title>", with
 * a workflow icon — and its title opens that run: it is automation reporting
 * in, and must not read as the human or as one of this chat's own agents.
 */
export const AgentMessageCard = memo(function AgentMessageCard({
  message,
  chatId,
  onSelectThread,
}: AgentMessageCardProps) {
  // A wait's result is the server's, not an agent's: a notice of its own.
  if (isWaitResultMessage(message)) return <WaitResultNotice message={message} chatId={chatId} />;
  return <AgentMailCard message={message} onSelectThread={onSelectThread} />;
});

/**
 * True for a wait's result (wait_for): the server writes it into the waiting
 * thread's own mailbox, so it carries a sender, but no agent wrote it.
 */
export function isWaitResultMessage(message: Pick<Message, "sender">): boolean {
  return message.sender?.kind === AgentMessageKind.WAIT_RESULT;
}

function AgentMailCard({ message, onSelectThread }: Omit<AgentMessageCardProps, "chatId">) {
  const sender = message.sender;
  const body = useMemo(() => textOf(message), [message]);
  const subject = useMemo(() => agentMessageSubject(sender?.subject, body), [sender?.subject, body]);
  const [expanded, setExpanded] = useState(false);
  const fromRun = isRunMessage(message);
  const title = sender?.title || (fromRun ? "another run" : "another agent");
  const openRun = useOpenRun();
  const Icon = fromRun ? WorkflowsIcon : Bot;
  const openSender =
    sender?.threadId && fromRun
      ? () => void openRun(sender.threadId)
      : sender?.threadId && onSelectThread
        ? () => onSelectThread(sender.threadId)
        : undefined;

  return (
    <div
      data-testid="agent-message-card"
      data-sender={fromRun ? "run" : "agent"}
      className="message-content w-full min-w-0"
    >
      <div className="min-w-0 text-muted-foreground">
        <div className="flex min-h-7 min-w-0 items-center gap-1.5 text-ui touch:min-h-[44px]">
          <button
            type="button"
            onClick={() => setExpanded((value) => !value)}
            className="flex min-w-0 flex-1 items-center gap-2 rounded-md text-left transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            aria-expanded={expanded}
            title={expanded ? "Collapse message" : "Expand message"}
          >
            <Icon className="size-4 shrink-0" aria-hidden />
            <span data-testid="agent-message-subject" className="min-w-0 truncate">
              {subject || "Message"}
            </span>
            <ChevronRight
              className={cn("size-3.5 shrink-0 opacity-70 transition-transform", expanded && "rotate-90")}
              aria-hidden
            />
          </button>
          <span className="shrink-0">{fromRun ? "from run" : "from"}</span>
          {openSender ? (
            <button
              type="button"
              onClick={openSender}
              className="min-w-0 max-w-[40%] truncate text-foreground/80 hover:text-foreground hover:underline"
              title={`Open ${title}`}
            >
              {title}
            </button>
          ) : (
            <span className="min-w-0 max-w-[40%] truncate text-foreground/80">{title}</span>
          )}
        </div>
        {expanded && body && (
          <div data-testid="agent-message-body" className="mb-3 ml-2 mt-1 min-w-0 border-l border-border-subtle pl-4">
            <MarkdownRenderer content={body} isUser={false} className="w-full text-ui" />
          </div>
        )}
      </div>
    </div>
  );
}
