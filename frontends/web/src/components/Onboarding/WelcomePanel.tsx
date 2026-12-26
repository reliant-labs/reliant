// Copyright (c) 2026 Reliant Labs

/**
 * The first-run welcome, at the top of Projects for a person with no project or
 * app yet (welcomeState.ts): what Reliant does, what Reliant Cloud gives them
 * and what it costs, then what to do first. It stands in for the page's quieter
 * cards and its empty state, so it is the one place to start from. A person with
 * no computer can still deploy from the one in front of them with their own
 * agent (ForgeFirstRun), which the empty state led with: it opens under the card.
 */

import type React from "react";
import { useEffect, useId, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { Activity, AppWindow, Database, FolderPlus, Globe, X } from "lucide-react";

import Button, { buttonClasses } from "@/components/forge-ui/button";
import { trackEvent } from "@/lib/analytics";
import { newChatPath, withSearch } from "@/lib/paths";
import { CHAT_WITHOUT_PROJECT_LABEL } from "@/components/Projects/projectCopy";
import { openAddProject } from "@/store/addProjectDialogStore";

import { ForgeFirstRun } from "../ForgeShell/ForgeFirstRun";
import { canOfferTour, useStartTour } from "./TourOffer";
import { isJourneyAvailable } from "./journeys/registry";

const CLOUD_POINTS = [
  { icon: Globe, title: "A live web address", body: "Open it and share it, or use your own domain with HTTPS." },
  { icon: Database, title: "A database", body: "Managed Postgres, so your app can save what people do in it." },
  { icon: Activity, title: "Logs, errors and rollback", body: "See what went wrong, with logs, errors and traces, and go back to an earlier release." },
];

export const WELCOME_FREE_COPY =
  "Free: any number of static sites (pages with no server) in one organization, within storage and traffic limits. A server or a database needs billing turned on.";

type WelcomeAction = "build_app" | "add_code" | "sample_app" | "chat" | "own_agent";

export function WelcomePanel({
  needsComputer,
  hasComputer,
  onBuild,
  onDismiss,
}: {
  /** Chats cannot run yet, so Build an app goes to setting a computer up first. */
  needsComputer: boolean;
  /** There is a computer, it just cannot run chats right now. */
  hasComputer: boolean;
  onBuild: () => void;
  onDismiss: () => void;
}) {
  const navigate = useNavigate();
  const startTour = useStartTour("welcome", "forge");
  const chatHref = withSearch(newChatPath(), { general: 1 });
  const [ownAgent, setOwnAgent] = useState(false);
  const ownAgentId = useId();

  const shown = useRef(false);
  useEffect(() => {
    if (shown.current) return;
    shown.current = true;
    trackEvent("welcome_shown", { needsComputer });
  }, [needsComputer]);

  const choose = (action: WelcomeAction) => trackEvent("welcome_action_chosen", { action });
  const openChat = (event: React.MouseEvent<HTMLAnchorElement>) => {
    choose("chat");
    // A modified click (new tab) is the browser's.
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
    event.preventDefault();
    void navigate({ href: chatHref });
  };

  return (
    <div className="flex flex-col gap-3">
      <section aria-labelledby="welcome-title" data-testid="welcome" className="flex flex-col gap-5 rounded-2xl border border-border bg-card p-5 sm:p-6">
        <div className="flex items-start gap-3">
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <p className="text-meta font-medium text-brand-violet">Welcome to Reliant</p>
            <h2 id="welcome-title" className="text-title text-foreground">
              Build an app and put it online
            </h2>
            <p className="max-w-2xl text-copy text-muted-foreground">Tell Reliant’s AI agents what you want in a chat, and they write and change the code.</p>
          </div>
          <button
            type="button"
            onClick={() => {
              trackEvent("welcome_dismissed", {});
              onDismiss();
            }}
            aria-label="Dismiss welcome"
            title="Dismiss"
            data-testid="welcome-dismiss"
            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>

        <div className="flex flex-col gap-2">
          <h3 className="text-ui font-medium text-foreground">Reliant Cloud hosts what you build</h3>
          <ul className="grid gap-2 sm:grid-cols-3">
            {CLOUD_POINTS.map(({ icon: Icon, title, body }) => (
              <li key={title} className="flex flex-col gap-1 rounded-xl border border-border/60 bg-background p-3">
                <span className="flex items-center gap-2 text-ui font-medium text-foreground">
                  <Icon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  {title}
                </span>
                <span className="text-ui text-muted-foreground">{body}</span>
              </li>
            ))}
          </ul>
          <p className="text-ui text-muted-foreground" data-testid="welcome-free">
            {WELCOME_FREE_COPY}
          </p>
        </div>

        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="primary"
              leftIcon={<AppWindow className="h-4 w-4" aria-hidden="true" />}
              onClick={() => {
                choose("build_app");
                onBuild();
              }}
              data-testid="welcome-build-app"
            >
              Build an app
            </Button>
            <Button
              variant="outline"
              leftIcon={<FolderPlus className="h-4 w-4" aria-hidden="true" />}
              onClick={() => {
                choose("add_code");
                openAddProject();
              }}
              data-testid="welcome-add-code"
            >
              Bring existing code
            </Button>
            {canOfferTour() && isJourneyAvailable("forge") && (
              <Button
                variant="ghost"
                onClick={() => {
                  choose("sample_app");
                  startTour();
                }}
                data-testid="welcome-sample-app"
              >
                Look around a sample app
              </Button>
            )}
            <a href={chatHref} onClick={openChat} className={`no-color ${buttonClasses({ variant: "ghost" })}`} data-testid="welcome-chat">
              {CHAT_WITHOUT_PROJECT_LABEL}
            </a>
          </div>
          {needsComputer && (
            <p className="text-meta text-muted-foreground" data-testid="welcome-computer">
              {hasComputer
                ? "Your computer can’t run chats right now. Build an app takes you to it, and says why."
                : "Agents build on a computer: yours is free, a cloud machine is a paid plan. Build an app helps you connect one first."}{" "}
              <button
                type="button"
                aria-expanded={ownAgent}
                aria-controls={ownAgentId}
                onClick={() => {
                  if (!ownAgent) choose("own_agent");
                  setOwnAgent(!ownAgent);
                }}
                className="rounded-md font-medium text-primary-ink underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                data-testid="welcome-own-agent"
              >
                Or deploy with a coding agent you already use
              </button>
            </p>
          )}
        </div>
      </section>
      <div id={ownAgentId}>{needsComputer && ownAgent && <ForgeFirstRun testId="projects-deploy-first-app" />}</div>
    </div>
  );
}
