import { useRef, useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { ChatInput } from "./ChatInput";
import { mobileChatPath, mobileNewChatPath, mobileSettingsPath, settingsPath } from "@/lib/paths";
import { useChatStore } from "@/store/chatStore";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { getOrgScope } from "@/lib/orgScope";
import { openNewChat } from "@/store/openChat";

// Drafts survive a trip to provider setup, but never cross orgs or chats.
const drafts = new Map<string, string>();

/** A general conversation has no ambient project, workspace or work tools. */
export function GeneralChatComposer({ mobile = false, onReply, onStop, busy = false, draftKey, chatId, chatOrgId }: { mobile?: boolean; onReply?: (message: string, attachments?: string[], params?: Record<string, unknown>) => Promise<void>; onStop?: () => void; busy?: boolean; draftKey?: string; chatId?: string; chatOrgId?: string | null }) {
  const userId = useActiveOrgStore((state) => state.userId);
  const effectiveId = useActiveOrgStore((state) => state.effectiveId);
  const orgId = chatId ? chatOrgId ?? null : getOrgScope().orgId ?? effectiveId;
  const key = JSON.stringify([userId, orgId, draftKey ?? chatId ?? "new"]);
  const [localDraft, setLocalDraft] = useState({ key, text: drafts.get(key) ?? "" });
  const draft = localDraft.key === key ? localDraft.text : drafts.get(key) ?? "";
  const [error, setError] = useState("");
  const [sending, setSending] = useState(false);
  const inFlight = useRef(false);
  const navigate = useNavigate();

  const send = async (attachments?: string[], params?: Record<string, unknown>): Promise<boolean> => {
    const message = draft.trim();
    if ((!message && !attachments?.length) || inFlight.current || busy) return false;
    inFlight.current = true;
    setSending(true);
    setError("");
    try {
      if (onReply) {
        await onReply(message, attachments, params);
      } else {
        const chat = await useChatStore.getState().startChat(undefined, message, attachments, params, undefined, undefined, undefined, { generalChat: true });
        // A response may arrive after an account or organization switch. The
        // store already seeded the originating org; never open it in another.
        const currentOrg = getOrgScope().orgId ?? useActiveOrgStore.getState().effectiveId;
        if (useActiveOrgStore.getState().userId === userId && currentOrg === orgId) {
          useChatStore.getState().selectChat(chat, { deferPersist: true });
          if (mobile) await navigate({ to: mobileChatPath(chat.id) });
        }
      }
      // Do not erase text typed after this request began.
      if (drafts.get(key) === draft) drafts.delete(key);
      setLocalDraft((current) => current.key === key && current.text === draft ? { key, text: "" } : current);
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Couldn't start the chat. Try again.");
      return false;
    } finally {
      inFlight.current = false;
      setSending(false);
    }
  };

  return (
    <div className={onReply ? "bg-background" : "flex h-full min-h-0 flex-col bg-background"}>
      {!onReply && <div className="flex flex-1 flex-col items-center justify-center gap-4 px-4">
        <h1 className="text-title text-foreground">What can I help with?</h1>
        <button type="button" className="rounded-md border border-border px-4 py-2 text-ui text-foreground hover:bg-foreground/5" onClick={() => {
          if (mobile) void navigate({ to: mobileNewChatPath(), search: {} });
          else void openNewChat();
        }}>Start in a project</button>
      </div>}
      <div className="w-full">
        {error && (
          <div className="px-[var(--chat-gutter)]">
            <p role="alert" className="mx-auto max-w-[var(--chat-column)] pb-2 text-ui text-destructive-ink">
              {error}{/no api keys configured|api key configuration|no model.*available/i.test(error) && (
                <> <Link to={mobile ? mobileSettingsPath() : settingsPath("ai")} search={mobile ? { section: "ai" } : undefined} className="text-primary-ink underline">AI provider settings</Link></>
              )}
            </p>
          </div>
        )}
        <ChatInput scope="general" key={key} draft={draft} onDraftChange={(text) => { drafts.set(key, text); setLocalDraft({ key, text }); }} onSend={send} onStop={onStop} busy={busy} sending={sending} sessionId={`general:${key}`} orgId={orgId ?? null} chatId={chatId} />
      </div>
    </div>
  );
}
