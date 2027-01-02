// Copyright (c) 2026 Reliant Labs

/**
 * THE SHARE DIALOG: one for everything a person can share, opened by a Share
 * button.
 *
 *   project  who can open it: only its owner, or everyone in its org
 *   chat     the owner's share toggle, and one step back
 *
 * Sharing is a disclosure, so it says exactly what the org's members will and
 * will not see before the owner confirms it (control-plane
 * docs/design/org-sharing.md §2, §4). For a project that is the viewer's shape
 * of it (internal/projectproto ForViewer, and ListProjectsWithApps for a
 * viewer): its card, without the path on the owner's machine or its checkouts,
 * and repositories without their remotes. It never shares a chat that is not
 * shared itself (SharingService.SetProjectVisibility).
 *
 * A project is opened through useShareProjectDialog (ProjectShareState.tsx).
 */

import { useId, useState, type ReactNode } from "react";
import { Check, Lock, Users, X } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { useChat } from "@/hooks/chat-queries";
import { useSetChatShared, useSetProjectShared } from "@/hooks/sharing-queries";
import { useActiveOrg } from "@/hooks/useOrgs";
import { toast } from "@/lib/toast-manager";
import type { Project } from "@/store/projectStore";

import { shareErrorMessage } from "./shareErrors";
import { orgNameOf } from "./shareTargets";

export type ShareTarget = { type: "project"; project: Project } | { type: "chat"; chatId: string };

/** What a member of the org can see of a shared project, and what they cannot. */
export const SHARED_PROJECT_SEES = [
  "The project's name, description and git remote",
  "Its repositories by name, and the apps found in its code",
  "Its chats that you share, each one shared on its own",
  // "Team" memory, not all of it: an org can keep the facts agents learned to
  // their author (Settings › Memory); personal facts are never shared.
  "Its team memory, never your personal facts",
] as const;

export const SHARED_PROJECT_DOES_NOT_SEE = [
  "Any chat in it you have not shared",
  "Where it is on your machine, or which machines have it",
  "Anything they could act with: they cannot start a chat or a run in it, or change it",
] as const;

/** Sharing a project leaves its hosted apps as they are (deploy:read decides). */
export const PROJECT_APPS_NOTE = "Project sharing doesn’t limit who sees its apps.";

/** What a member of the org can see of a shared chat, and what they cannot. */
export const SHARED_CHAT_SEES = [
  "The conversation, as it happens",
  "Each tool call and its input: commands, file paths and edits",
  "Plans, tasks and questions",
  "What was said in voice calls",
] as const;

export const SHARED_CHAT_DOES_NOT_SEE = [
  "Tool results: file contents and command output",
  "Your machine, workspace or local path",
  "Anything they could act with: they cannot send, approve or answer",
] as const;

/** Mounted while open: each opening starts from what is stored. */
export function ShareDialog({ target, onClose }: { target: ShareTarget; onClose: () => void }) {
  if (target.type === "project") return <ProjectShare project={target.project} onClose={onClose} />;
  return <ChatShare chatId={target.chatId} onClose={onClose} />;
}

function ProjectShare({ project, onClose }: { project: Project; onClose: () => void }) {
  const { orgs } = useActiveOrg();
  const orgName = orgNameOf(orgs, project.org_id);
  const shared = project.visibility === "org";
  const [everyone, setEveryone] = useState(shared);
  const who = useId();
  const [error, setError] = useState("");
  const sharing = useSetProjectShared();

  const confirm = async () => {
    setError("");
    try {
      if (everyone) {
        await sharing.share(project.id);
        toast.success(`Shared with ${orgName}`);
      } else {
        await sharing.unshare(project.id);
        toast.success("Stopped sharing");
      }
      onClose();
    } catch (err) {
      setError(shareErrorMessage(err, "Could not change who can read this project"));
    }
  };

  const option = (value: boolean, title: string, description: string, icon: ReactNode) => (
    <label className="flex cursor-pointer items-start gap-3 px-3 py-2.5 [&+&]:border-t [&+&]:border-border-subtle">
      <input
        type="radio"
        name={who}
        className="mt-1 size-4 accent-primary"
        // The choice in force takes the focus, so a stray Space changes nothing.
        autoFocus={shared === value}
        checked={everyone === value}
        onChange={() => setEveryone(value)}
      />
      <span className="flex min-w-0 flex-col">
        <span className="flex items-center gap-1.5 text-ui font-medium text-foreground">
          {icon}
          {title}
        </span>
        <span className="text-meta text-muted-foreground">{description}</span>
      </span>
    </label>
  );

  return (
    <Modal
      open
      onClose={onClose}
      title={`Share ${project.name}`}
      size="md"
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={sharing.isPending}>
            Cancel
          </Button>
          <Button
            variant={everyone ? "primary" : "outline"}
            onClick={() => void confirm()}
            disabled={everyone === shared || sharing.isPending}
            data-testid="share-project-confirm"
          >
            {sharing.isPending ? "Saving…" : everyone === shared ? "Save" : everyone ? `Share with ${orgName}` : "Stop sharing"}
          </Button>
        </div>
      }
    >
      <div className="space-y-4 text-ui">
        <fieldset>
          <legend className="mb-2 font-medium text-foreground">Who can open this project</legend>
          <div className="overflow-hidden rounded-lg border border-border">
            {option(false, "Only you", `Nobody else in ${orgName} can open it.`, <Lock className="size-3.5" aria-hidden="true" />)}
            {option(true, `Everyone in ${orgName}`, "Every member can open it, read-only. Anyone who leaves loses access.", <Users className="size-3.5" aria-hidden="true" />)}
          </div>
        </fieldset>
        {everyone && (
          <>
            <div className="grid gap-4 sm:grid-cols-2">
              <DisclosureList title="Members can see" items={SHARED_PROJECT_SEES} kind="sees" />
              <DisclosureList title="Members cannot see" items={SHARED_PROJECT_DOES_NOT_SEE} kind="hidden" />
            </div>
            <p className="text-meta text-muted-foreground">
              Sharing the project shares none of its chats: share each chat you want them to read from the chat itself. An
              admin of {orgName} can make the project private again.
            </p>
          </>
        )}
        {!everyone && shared && (
          <p className="text-meta text-muted-foreground">
            Members of {orgName} will no longer see this project or its team memory. Chats in it you shared stay shared until
            you stop sharing them. You can share it again at any time.
          </p>
        )}
        <p className="text-meta text-muted-foreground">{PROJECT_APPS_NOTE}</p>
        {error && <ShareError>{error}</ShareError>}
      </div>
    </Modal>
  );
}

function ChatShare({ chatId, onClose }: { chatId: string; onClose: () => void }) {
  const chat = useChat(chatId).data;
  const { orgs } = useActiveOrg();
  const orgName = orgNameOf(orgs, chat?.orgId);
  const shared = chat?.visibility === ResourceVisibility.ORG;
  const sharing = useSetChatShared();
  const [error, setError] = useState("");

  const confirm = async () => {
    setError("");
    try {
      if (shared) {
        await sharing.unshare(chatId);
        toast.success("Stopped sharing");
      } else {
        await sharing.share(chatId);
        toast.success(`Shared with ${orgName}`);
      }
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not change who can read this chat");
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={shared ? `Stop sharing with ${orgName}?` : `Share with ${orgName}`}
      description={
        shared
          ? `Members of ${orgName} will no longer see this chat. You can share it again at any time.`
          : `Every member of ${orgName} will be able to open this chat and follow it live, read-only. Anyone who leaves ${orgName} loses access.`
      }
      size="md"
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={sharing.isPending}>
            Cancel
          </Button>
          <Button
            variant={shared ? "outline" : "primary"}
            onClick={() => void confirm()}
            disabled={!chat || sharing.isPending}
            data-testid="share-chat-confirm"
          >
            {sharing.isPending ? "Saving…" : shared ? "Stop sharing" : `Share with ${orgName}`}
          </Button>
        </div>
      }
    >
      <div className="space-y-4 text-sm">
        {!shared && (
          <div className="grid gap-4 sm:grid-cols-2">
            <DisclosureList title="Members can see" items={SHARED_CHAT_SEES} kind="sees" />
            <DisclosureList title="Members cannot see" items={SHARED_CHAT_DOES_NOT_SEE} kind="hidden" />
          </div>
        )}
        {!shared && (
          <p className="text-xs text-muted-foreground">
            Tool inputs are shared as written, so a secret typed into a command is visible. An admin of {orgName} can
            make the chat private again.
          </p>
        )}
        {error && <ShareError>{error}</ShareError>}
      </div>
    </Modal>
  );
}

function ShareError({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-meta text-destructive-ink">
      {children}
    </p>
  );
}

/** One column of a disclosure: what members see, or do not. */
function DisclosureList({ title, items, kind }: { title: string; items: readonly string[]; kind: "sees" | "hidden" }) {
  const Icon = kind === "sees" ? Check : X;
  return (
    <div className="rounded-md border border-border/60 bg-background p-3">
      <p className="mb-2 text-xs font-medium text-muted-foreground">{title}</p>
      <ul className="space-y-1.5">
        {items.map((item) => (
          <li key={item} className="flex gap-2 text-xs text-foreground">
            <Icon className="mt-0.5 h-3.5 w-3.5 flex-shrink-0 text-muted-foreground" aria-hidden />
            <span>{item}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
