// Copyright (c) 2026 Reliant Labs

/**
 * "Set up chats": what the nav's Chats section and the top of Projects show a
 * person who cannot run a chat yet (U6, the daemonless home). One line on why
 * a chat needs a computer,
 * and one link to the step that fixes it (chatSetupPath): the wizard for a
 * person who has not onboarded, Settings › Machines for one who has.
 *
 * Quiet on purpose: one border, 14px text, an outline button. The nav's one
 * filled button is New chat, and this card is not an alarm.
 */

import type React from "react";
import { Laptop } from "lucide-react";

import { buttonClasses } from "@/components/forge-ui/button";
import { cn } from "@/lib/utils";
import { newChatPath, withSearch } from "@/lib/paths";
import { capabilities } from "@/services/controlPlane/capabilities";

import { chatSetupPath } from "./onboardingGatePolicy";

export const SET_UP_CHATS_COPY = "Agents need a computer: it's where they read and change your code";
/** The page card's second sentence: for a person with no machine, and for one whose machine cannot run chats. */
const CONNECT_ONE_COPY = "Use yours or one in the cloud. Your apps work without it.";
/** The same, on a build that hosts no sandboxes. */
const CONNECT_OWN_COPY = "Connect yours to start chatting. Your apps work without it.";
const MACHINE_NOT_READY_COPY = "Yours can't run chats right now: Machines says why. Your apps work without it.";

export function SetUpChatsCard({
  setup,
  variant,
  onNavigate,
  hasMachine = false,
  className,
}: {
  setup: "onboard" | "connect-machine";
  /** The person has a machine that cannot run chats (it failed, or never connected): the card never asks them to connect one. */
  hasMachine?: boolean;
  /** `nav`: compact, in the side nav's Chats section. `page`: a page's lead card. */
  variant: "nav" | "page";
  /** Opens a path in the app; a modified click (new tab) is left to the browser. */
  onNavigate: (href: string) => void;
  className?: string;
}) {
  const href = chatSetupPath(setup);
  const machineNotReady = hasMachine && setup === "connect-machine";
  const onClick = (event: React.MouseEvent<HTMLAnchorElement>) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
    event.preventDefault();
    onNavigate(href);
  };
  const link = (
    <a
      href={href}
      onClick={onClick}
      data-testid="set-up-chats-link"
      className={cn("no-color shrink-0", buttonClasses({ variant: "outline", size: "sm" }))}
    >
      {machineNotReady ? "Check machine" : "Set up"}
    </a>
  );

  const regularHref = withSearch(newChatPath(), { general: 1 });
  const regularLink = (
    <a href={regularHref} onClick={(event) => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
      event.preventDefault();
      onNavigate(regularHref);
    }} className="inline-block rounded-md px-3 py-2 text-ui text-primary-ink hover:bg-foreground/5">Chat without a project</a>
  );

  if (variant === "nav") {
    return (
      <section
        aria-label="Set up chats"
        data-testid="set-up-chats-card"
        className={cn("mx-2 mt-3 rounded-xl border border-border px-3 py-2.5", className)}
      >
        <p className="text-ui font-medium text-foreground">Set up chats</p>
        <p className="mt-0.5 text-ui text-muted-foreground">{SET_UP_CHATS_COPY}.</p>
        <div className="mt-2 flex flex-wrap items-center gap-1">{link}{regularLink}</div>
      </section>
    );
  }

  return (
    <section
      aria-label="Set up chats"
      data-testid="set-up-chats-card"
      className={cn("flex items-center gap-3 rounded-xl border border-border px-4 py-3", className)}
    >
      <Laptop className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="text-ui font-medium text-foreground">Set up chats</p>
        <p className="text-ui text-muted-foreground">
          {SET_UP_CHATS_COPY}. {machineNotReady ? MACHINE_NOT_READY_COPY : capabilities.cloudDaemons ? CONNECT_ONE_COPY : CONNECT_OWN_COPY}
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-1">{link}{regularLink}</div>
    </section>
  );
}
