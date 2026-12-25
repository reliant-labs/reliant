/**
 * The draft a composer shows, and where it is saved.
 *
 * A chat has one draft, and each project one for its new chat. The project
 * and workspace selected in the app are not part of that: a link opens a chat
 * before they are selected, and they change before the chat on screen does.
 */

import { useWorkspaceStateStore } from "../../store/workspaceStateStore";

/** Where a draft is saved. A new chat's has no workspace. */
interface DraftPlace {
  projectId: string;
  worktreeId: string | null;
}

/** What is selected in the app. */
export interface DraftContext {
  projectId: string | undefined;
  worktreeId: string | null;
}

/** The chat's own project and workspace, once the chat is loaded. */
export interface DraftChat {
  projectId?: string;
  worktreeId?: string;
}

/** The saved text first, then the box's, on a line of its own. */
function joined(saved: string, text: string): string {
  if (!saved.trim() || saved === text) return text;
  return text.trim() ? `${saved}\n${text}` : saved;
}

export class ComposerDraft {
  private readonly chatId: string | undefined;
  /** Null until the project is known: nothing can be saved before. */
  private place: DraftPlace | null = null;
  /** Saved text found after the composer was in use, which its box does not show yet. Every save keeps it. */
  private waiting = "";

  constructor(chatId: string | undefined, chat: DraftChat | undefined, context: DraftContext) {
    this.chatId = chatId;
    this.place = this.placeFor(chat, context);
  }

  /** Whether a composer for `chatId` in `projectId` shows another draft than this. A project that arrives late is no other draft. */
  isOther(chatId: string | undefined, projectId: string | undefined): boolean {
    if (chatId !== this.chatId) return true;
    return !chatId && !!projectId && !!this.place && projectId !== this.place.projectId;
  }

  /** The saved text. */
  read(): string {
    return this.readAt(this.place);
  }

  /** Saves what the box shows. */
  save(text: string): void {
    this.saveAt(this.place, joined(this.waiting, text));
  }

  /** `text` was sent: takes it out of what is saved, unless that has changed since. */
  sent(text: string): void {
    if (this.read() === joined(this.waiting, text)) this.save("");
  }

  /**
   * The chat, project or workspace has arrived. The draft is saved in its own
   * place from now on, with `text`, the box's. What was saved there before
   * waits for `takeWaiting`.
   */
  arrived(chat: DraftChat | undefined, context: DraftContext, text: string): void {
    const from = this.place;
    const to = this.placeFor(chat, context) ?? from;
    if (!to) return;
    const moves = !from || !samePlace(from, to);
    const found = moves ? [this.readAt(to)] : [];
    if (moves) this.saveAt(from, "");
    this.place = to;
    // Drafts used to be saved under whatever workspace was selected, on a phone the project's main one.
    if (this.chatId && context.projectId) {
      const selected = { projectId: context.projectId, worktreeId: context.worktreeId };
      if (!samePlace(selected, to)) {
        found.push(this.readAt(selected));
        this.saveAt(selected, "");
      }
    }
    const saved = found.reduce(joined, "");
    if (!moves && !saved) return;
    this.waiting = saved === text ? this.waiting : joined(saved, this.waiting);
    this.save(text);
  }

  /** The saved text the box does not show yet, which the caller now puts before the box's. Null: there is none. */
  takeWaiting(): ((text: string) => string) | null {
    const { waiting } = this;
    this.waiting = "";
    return waiting ? (text) => joined(waiting, text) : null;
  }

  private placeFor(chat: DraftChat | undefined, context: DraftContext): DraftPlace | null {
    if (this.chatId && chat?.projectId) return { projectId: chat.projectId, worktreeId: chat.worktreeId ?? null };
    // Until the chat is loaded the draft stays where it is: what is selected may already be another chat's.
    if (this.place) return this.place;
    return context.projectId ? { projectId: context.projectId, worktreeId: this.chatId ? context.worktreeId : null } : null;
  }

  private readAt(place: DraftPlace | null): string {
    if (!place) return "";
    const store = useWorkspaceStateStore.getState();
    if (!this.chatId) return store.getNewChatDraft(place.projectId);
    return store.getWorktreeState(place.projectId, place.worktreeId).chatDrafts?.[this.chatId] ?? "";
  }

  private saveAt(place: DraftPlace | null, text: string): void {
    if (!place) return;
    const store = useWorkspaceStateStore.getState();
    const { projectId, worktreeId } = place;
    if (text.trim()) {
      if (this.chatId) store.setChatDraft(projectId, worktreeId, this.chatId, text);
      else store.setNewChatDraft(projectId, text);
    } else if (this.readAt(place)) {
      if (this.chatId) store.clearChatDraft(projectId, worktreeId, this.chatId);
      else store.clearNewChatDraft(projectId);
    }
  }
}

function samePlace(a: DraftPlace, b: DraftPlace): boolean {
  return a.projectId === b.projectId && a.worktreeId === b.worktreeId;
}
