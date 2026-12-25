// Copyright (c) 2026 Reliant Labs

/**
 * /phone (`/m/phone` on a phone): start a call, choose the project it is for,
 * and every chat a call began, whatever its project. Opening it calls nobody.
 * The call itself is in its chat (Voice/).
 */

import { useEffect, useMemo } from "react";
import { Link } from "@tanstack/react-router";
import { ChevronDown, Loader2, Phone } from "lucide-react";

import type { Chat } from "../../api/client";
import { ChatState } from "../../gen/reliant/v1/chat_pb";
import { seedChatDetail } from "../../hooks/chat-queries";
import { usePhoneChats } from "../../hooks/phone-queries";
import { chatListFailed } from "../../lib/chatListRecovery";
import { useProjects } from "../../hooks/project-queries";
import { useUpdateStreamConnection } from "../../hooks/useUpdateStreamConnection";
import { chatPath, mobileChatPath, phonePath } from "../../lib/paths";
import { chatListIndicators } from "../../lib/runStatus";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { ChatActivity, useActivityStore } from "../../store/activityStore";
import { useChatStore } from "../../store/chatStore";
import ErrorBoundary from "../ErrorBoundary";
import Button from "../forge-ui/button";
import PageHeader from "../forge-ui/page_header";
import SkeletonLoader from "../forge-ui/skeleton_loader";
import { AreaShell } from "../Layout/AreaShell";
import { CHAT_ROW_DOT_CLASS, chatRowChip } from "../Layout/chatRowStatus";
import { ProjectMark } from "../Layout/ProjectMark";
import { MobileScreenBody, MobileScreenHeader } from "../Mobile/MobileChrome";
import { MobileMenuButton } from "../Mobile/MobileMenuButton";
import { ProjectSelector } from "../Projects/ProjectSelector";
import { fetchMicrophone } from "../Voice/microphone";
import { phoneTime } from "./phoneTime";
import { usePhoneCall, usePhoneProject } from "./usePhoneCall";

/**
 * Keeps the list live on the desktop, where the update stream is the chat
 * shell's (ModernApp) and this page is outside it: a new title, an agent that
 * finished. A phone's shell has its own.
 */
function useLivePhoneChats(): void {
  const loaded = useChatStore((s) => s.hasLoaded);
  useEffect(() => {
    if (!loaded) void useChatStore.getState().loadChats();
  }, [loaded]);
  useUpdateStreamConnection(loaded);
}

export function PhonePage() {
  useLivePhoneChats();
  return (
    <AreaShell areaPath={phonePath()} areaLabel="Phone" areaNoun="phone">
      <div className="mx-auto w-full max-w-[var(--form-max)]">
        <PageHeader title="Phone" />
        <PhoneView />
      </div>
    </AreaShell>
  );
}

export function MobilePhoneScreen() {
  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="mobile-phone-screen">
      <MobileScreenHeader title="Phone" leading={<MobileMenuButton />} />
      <MobileScreenBody>
        <ErrorBoundary layout="panel">
          <PhoneView />
        </ErrorBoundary>
      </MobileScreenBody>
    </div>
  );
}

function PhoneView() {
  const list = usePhoneChats({ fresh: true });
  const { data, isFetching, refetch } = list;
  const chats = useMemo(() => (data?.chats ?? []).filter((c) => c.state !== ChatState.ARCHIVED), [data?.chats]);
  return (
    <>
      <StartCall />
      {chatListFailed(list) ? (
        <div role="alert" className="flex flex-col items-center gap-3 text-center text-ui">
          <p className="text-foreground">Couldn't load your phone chats. You can still call.</p>
          <Button variant="outline" size="sm" loading={isFetching} onClick={() => void refetch()}>
            Try again
          </Button>
        </div>
      ) : !data ? (
        <SkeletonLoader variant="list-item" count={3} />
      ) : !data.known ? (
        <Note>This server doesn't list phone chats on their own yet. They are with your other chats.</Note>
      ) : chats.length === 0 ? (
        <Note>No phone chats yet. The first time you call, you'll be asked to allow the microphone.</Note>
      ) : (
        <section aria-labelledby="phone-chats">
          <h2 id="phone-chats" className="border-b border-border pb-2 text-ui font-medium text-muted-foreground">
            Phone chats
          </h2>
          <ul data-testid="phone-chats">
            {chats.map((chat) => (
              <PhoneChatRow key={chat.id} chat={chat} />
            ))}
          </ul>
          {!data.complete && <p className="px-1 py-3 text-meta text-muted-foreground">Older phone chats aren't listed here. Search finds them.</p>}
        </section>
      )}
    </>
  );
}

const Note = ({ children }: { children: string }) => <p className="mx-auto max-w-sm text-center text-ui text-muted-foreground">{children}</p>;

function StartCall() {
  const phone = usePhoneCall();
  const { project, isLoading, unknown, choose } = usePhoneProject();
  const { available, onCall } = phone;
  useEffect(() => {
    if (available && !onCall) fetchMicrophone();
  }, [available, onCall]);
  if (!available) return <p className="py-10 text-center text-ui text-muted-foreground">{phone.refusal || "Calls need Reliant's cloud, and this app isn't connected to it."}</p>;
  const label = !onCall ? "Call Reliant" : phone.ready ? "Return to the call" : "On a call";
  return (
    <div className="flex flex-col items-center pb-10 pt-8 text-center">
      <button
        type="button"
        aria-labelledby="phone-call-label"
        data-testid="phone-call"
        disabled={!phone.ready}
        onPointerEnter={phone.prepare}
        onPointerDown={phone.prepare}
        onFocus={phone.prepare}
        onClick={phone.call}
        className="grid size-24 place-items-center rounded-full bg-primary text-primary-foreground transition-colors hover:bg-[hsl(var(--primary-hover))] focus:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:opacity-60"
      >
        <Phone className="size-9" strokeWidth={1.75} aria-hidden />
      </button>
      <p id="phone-call-label" className="mt-4 text-section text-foreground">
        {label}
      </p>
      {!onCall && (
        <>
          <p className="mt-1 max-w-sm text-ui text-muted-foreground">Ask a question, or say what you want done. Agents do the work while you talk.</p>
          <ProjectSelector
            mode="chat"
            selectedKey={project?.id ?? null}
            leadItems={[{ key: "none", label: "No project", selected: !project && !unknown, onSelect: () => choose(null), testId: "phone-no-project" }]}
            onSelect={(picked) => {
              if (picked.kind === "project") choose(picked.row.key);
            }}
            disabled={isLoading}
            trigger={(props) => (
              <button
                type="button"
                {...props}
                disabled={isLoading}
                data-testid="phone-project"
                className="mt-4 flex min-h-[44px] max-w-full items-center gap-2 rounded-md border border-border px-3 text-ui text-foreground hover:bg-foreground/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
              >
                {project ? (
                  <>
                    <ProjectMark name={project.name} id={project.id} />
                    <span className="text-muted-foreground">Project</span>
                    <span className="min-w-0 truncate">{project.name}</span>
                  </>
                ) : (
                  <span>{isLoading ? "Loading projects…" : unknown ? "Choose a project" : "No project"}</span>
                )}
                <ChevronDown className="size-4 shrink-0 text-muted-foreground" aria-hidden />
              </button>
            )}
          />
          {unknown && <p className="mt-2 max-w-sm text-ui text-muted-foreground">Couldn't load your projects. You can call without one.</p>}
          {!project && !isLoading && !unknown && (
            <p className="mt-2 max-w-sm text-ui text-muted-foreground">On this call Reliant can't see your files or use a sandbox. Pick a project for that.</p>
          )}
        </>
      )}
    </div>
  );
}

function PhoneChatRow({ chat }: { chat: Chat }) {
  const mobile = useSurface() === "mobile";
  const { projects } = useProjects();
  const activity = useActivityStore((s) => s.activities.get(chat.id) ?? ChatActivity.IDLE);
  const workingThreads = useActivityStore((s) => s.workingThreads.get(chat.id) ?? 0);
  const project = chat.generalChat ? undefined : projects.find((p) => p.id === chat.projectId);
  const chip = chatRowChip(chatListIndicators({ activity, workingThreads, unread: chat.unread }));
  return (
    <li className="border-b border-border-subtle last:border-b-0">
      <Link
        to={mobile ? mobileChatPath(chat.id) : chatPath(chat.id)}
        onClick={() => seedChatDetail(chat)}
        className="no-color flex min-h-[64px] w-full items-center gap-3 rounded-md px-1 py-2 text-left hover:bg-foreground/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <span className="min-w-0 flex-1">
          <span className={cn("block truncate text-ui text-foreground", chat.unread ? "font-semibold" : "font-medium")}>
            {chat.title || "Untitled chat"}
            {chat.unread && <span className="sr-only"> (unread)</span>}
          </span>
          <span className="mt-0.5 flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
            {project && <ProjectMark name={project.name} id={project.id} className="size-3.5" />}
            {(project || chat.generalChat) && <span className="min-w-0 truncate">{project?.name ?? "No project"}</span>}
            {chip && (
              <span className="flex shrink-0 items-center gap-1.5 text-foreground">
                {chip.tone === "running" ? (
                  <Loader2 className="size-3 text-info motion-safe:animate-spin" aria-hidden />
                ) : (
                  <span className={cn("size-2 rounded-full", CHAT_ROW_DOT_CLASS[chip.tone])} aria-hidden />
                )}
                {chip.label}
              </span>
            )}
          </span>
        </span>
        <span className="shrink-0 text-meta tabular-nums text-muted-foreground">{phoneTime(chat.lastActive)}</span>
      </Link>
    </li>
  );
}
