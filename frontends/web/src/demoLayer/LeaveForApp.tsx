// Copyright (c) 2026 Reliant Labs

/**
 * What the public demo shows in place of an account surface: no sign-in or
 * sign-up form, no onboarding, billing, checkout or settings that imply an
 * account, only a short reason and the way to do it for real, "Sign up free"
 * on the real app (signup.ts). The same content as a page (a replaced route,
 * in the shell when the route is a shell page, centered on its own when it is
 * not) and as a dialog (a replaced dialog, or a write the demo refused).
 */

import { useEffect, type ComponentType } from "react";
import { useNavigate } from "@tanstack/react-router";
import { ArrowUpRight, Building2, CreditCard, FolderPlus, GitBranch, Lock, LogIn, Plug, Rocket, Settings, UserPlus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { PageMain, ShellPageHeader, useShellFrame } from "@/components/Layout/shell/shellFrame";
import type { AccountDialogProps, AccountEntry } from "@/lib/demoLayer";
import { homePath } from "@/lib/paths";

import { signupHref, trackAccountEntry, trackSignupClick, type CtaPlacement } from "./signup";
import { useDemoLayerState } from "./state";

interface EntryCopy {
  title: string;
  body: string;
  icon: ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
}

/** Each account surface's reason, in the visitor's words. */
export const ENTRY_COPY: Readonly<Record<AccountEntry, EntryCopy>> = {
  "sign-in": {
    title: "Sign in on Reliant",
    body: "This demo has no accounts: you're looking around a sample workspace. Sign up free on Reliant to use your own.",
    icon: LogIn,
  },
  onboarding: {
    title: "Set up Reliant on your own account",
    body: "Setup connects your machines, models and repositories, so it happens in your own account. This demo is already set up with sample data.",
    icon: Rocket,
  },
  billing: {
    title: "Usage and billing live in your account",
    body: "Plans, credits and invoices belong to your organization. A sample workspace has nothing to bill.",
    icon: CreditCard,
  },
  settings: {
    title: "Settings live in your account",
    body: "Machines, model providers, members and preferences are set up in your own Reliant account.",
    icon: Settings,
  },
  connectors: {
    title: "Connect your own accounts on Reliant",
    body: "GitHub, Slack and other connections link to accounts of yours, so they are made after you sign up.",
    icon: Plug,
  },
  invite: {
    title: "Invitations open in Reliant",
    body: "An invitation joins you to a real organization. Sign up or sign in on Reliant to accept it.",
    icon: UserPlus,
  },
  "add-project": {
    title: "Add your own project",
    body: "In your own account you add a repository or a folder, and agents work on it. This demo shows a sample project.",
    icon: FolderPlus,
  },
  "new-workspace": {
    title: "Workspaces run on your machines",
    body: "A workspace is a branch checked out on one of your machines. Sign up free to give agents your own.",
    icon: GitBranch,
  },
  "create-org": {
    title: "Create your organization on Reliant",
    body: "An organization holds your team, projects and billing, so it is created in your own account.",
    icon: Building2,
  },
  write: {
    title: "This demo is read-only",
    body: "Everything here is sample data, so nothing you do is saved. Sign up free to do it on your own projects.",
    icon: Lock,
  },
};

function SignUpButton({ placement, size = "md" }: { placement: CtaPlacement; size?: "sm" | "md" | "lg" }) {
  return (
    <Button
      href={signupHref(placement)}
      target="_blank"
      rel="noopener"
      size={size}
      rightIcon={<ArrowUpRight className="h-4 w-4" aria-hidden="true" />}
      onClick={() => trackSignupClick(placement)}
      data-testid="demo-signup"
    >
      Sign up free
    </Button>
  );
}

function EntryBody({ entry }: { entry: AccountEntry }) {
  const { title, body, icon: Icon } = ENTRY_COPY[entry];
  return (
    <div className="flex flex-col items-start gap-3">
      <span className="flex size-10 items-center justify-center rounded-xl border border-border bg-background text-muted-foreground">
        <Icon className="size-5" aria-hidden />
      </span>
      <h1 className="text-section text-foreground">{title}</h1>
      <p className="text-ui text-muted-foreground">{body}</p>
    </div>
  );
}

/** A replaced route's page. */
export function LeaveForAppPage({ entry }: { entry: AccountEntry }) {
  const { inShell } = useShellFrame();
  const navigate = useNavigate();
  useEffect(() => trackAccountEntry(entry), [entry]);

  const card = (
    <section className="forge-ui flex w-full max-w-[var(--form-max)] flex-col gap-5 rounded-xl border border-border bg-card p-6" data-testid="demo-leave-for-app" data-entry={entry}>
      <EntryBody entry={entry} />
      <div className="flex flex-wrap items-center gap-2">
        <SignUpButton placement={entry} />
        <Button variant="outline" onClick={() => void navigate({ href: homePath() })} data-testid="demo-leave-back">
          Back to the demo
        </Button>
      </div>
    </section>
  );

  if (inShell) {
    return (
      <div className="flex h-full min-h-0 w-full flex-col">
        <ShellPageHeader>
          <span className="truncate text-ui font-medium text-foreground">{ENTRY_COPY[entry].title}</span>
        </ShellPageHeader>
        <PageMain className="min-h-0 flex-1 overflow-y-auto px-8 pb-12 pt-6 max-md:px-4">{card}</PageMain>
      </div>
    );
  }
  return (
    <PageMain className="flex min-h-dvh w-full items-center justify-center bg-background p-4">{card}</PageMain>
  );
}

/** The route component for `entry`. */
export function leaveForAppRoute(entry: AccountEntry): ComponentType {
  function DemoAccountRoute() {
    return <LeaveForAppPage entry={entry} />;
  }
  DemoAccountRoute.displayName = `DemoAccountRoute(${entry})`;
  return DemoAccountRoute;
}

/** A replaced dialog (Add project, New workspace, Create organization) or a refused write's. */
export function LeaveForAppDialog({ entry, open, onClose }: AccountDialogProps) {
  useEffect(() => {
    if (open) trackAccountEntry(entry);
  }, [open, entry]);
  return (
    <Modal
      open={open}
      onClose={onClose}
      size="sm"
      footer={
        <>
          <Button variant="outline" onClick={onClose} data-testid="demo-leave-close">
            Keep exploring
          </Button>
          <SignUpButton placement={entry} />
        </>
      }
    >
      <div data-testid="demo-leave-dialog" data-entry={entry}>
        <EntryBody entry={entry} />
      </div>
    </Modal>
  );
}

/** The layer's own dialog: a refused write's (state.ts onWriteRefused). Mounted once, at the root. */
export function DemoLayerOverlay() {
  const dialog = useDemoLayerState((state) => state.dialog);
  const close = useDemoLayerState((state) => state.closeDialog);
  return <LeaveForAppDialog entry={dialog ?? "write"} open={dialog !== null} onClose={close} />;
}
