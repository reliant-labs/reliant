// Copyright (c) 2026 Reliant Labs

/**
 * The public demo's persistent call to action: a small card in the shell's
 * bottom-right corner, where the app's Setup Guide sits (the demo has nothing
 * to set up, and the guide's steps are an account's). Its "Take a tour" starts
 * the demo's tour (tour.tsx) itself. It takes the frame's
 * guide slot (AppShellFrame), so it is on every shell page and out of the way
 * while a tour is open, whose end card hands off instead.
 *
 * Open, it says what the visitor is looking at, holds "Sign up free" and the
 * telemetry notice. Folded (remembered for the tab), it is one "Try Reliant"
 * pill. On the welcome it does not show: the welcome carries its own.
 */

import { ArrowUpRight, Sparkles, X } from "lucide-react";
import { useRouterState } from "@tanstack/react-router";

import type { ShellGuideProps } from "@/components/Layout/shell/AppShell";
import { useGuideClearance } from "@/components/Onboarding/guideClearance";
import { useTourNavigation } from "@/components/Onboarding/useTourNavigation";
import { browserOptedOut, demoTelemetry, demoTelemetryNotice } from "@/lib/demoTelemetry";
import { cn } from "@/lib/utils";

import { signupHref, trackSignupClick } from "./signup";
import { useDemoLayerState } from "./state";
import { WELCOME_TOUR } from "./Welcome";

const ICON_BUTTON =
  "inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring";

const SIGNUP =
  "no-color inline-flex min-h-8 items-center justify-center gap-1.5 rounded-md bg-primary px-3 text-ui font-medium text-primary-foreground transition-colors hover:bg-primary/90 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

// The shell's onOpenTours opens the picker; the demo has one tour, so its card starts it.
export function TryReliantCard(_props: ShellGuideProps) {
  const tour = useTourNavigation();
  const folded = useDemoLayerState((state) => state.cardFolded);
  const setFolded = useDemoLayerState((state) => state.setCardFolded);
  const welcomed = useDemoLayerState((state) => state.welcomed);
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const onWelcome = !welcomed && (pathname === "/" || /^\/o\/[^/]+\/?$/.test(pathname));
  const bottom = useGuideClearance(!onWelcome);
  if (onWelcome) return null;

  const signup = (
    <a href={signupHref("card")} target="_blank" rel="noopener" onClick={() => trackSignupClick("card")} className={SIGNUP} data-testid="demo-card-signup">
      {folded ? "Try Reliant free" : "Sign up free"}
      <ArrowUpRight className="size-3.5" aria-hidden="true" />
    </a>
  );

  const notice = demoTelemetryNotice(demoTelemetry(), browserOptedOut());
  return (
    <div className="fixed right-4 z-40 flex max-w-[calc(100vw-2rem)] flex-col items-end font-sans" style={{ bottom }} data-testid="demo-card" data-state={folded ? "folded" : "open"}>
      {folded ? (
        <div className="flex items-center gap-1 rounded-full border border-border bg-popover p-1 pl-1 shadow-lg">
          <button type="button" onClick={() => setFolded(false)} className={cn(ICON_BUTTON, "rounded-full")} aria-label="About this demo" data-testid="demo-card-unfold">
            <Sparkles className="size-4" aria-hidden="true" />
          </button>
          {signup}
        </div>
      ) : (
        <section aria-label="About this demo" className="flex w-[20rem] max-w-full flex-col gap-3 rounded-xl border border-border bg-popover p-4 text-popover-foreground shadow-xl">
          <header className="flex items-start gap-2">
            <div className="min-w-0 flex-1">
              <h2 className="text-ui font-medium text-foreground">You&apos;re exploring a Reliant demo</h2>
              <p className="mt-1 text-meta text-muted-foreground">A sample workspace: nothing you do is saved.</p>
            </div>
            <button type="button" onClick={() => setFolded(true)} className={ICON_BUTTON} aria-label="Fold" data-testid="demo-card-fold">
              <X className="size-3.5" aria-hidden="true" />
            </button>
          </header>
          <div className="flex flex-wrap items-center gap-3">
            {signup}
            <button type="button" onClick={() => tour.startJourney(WELCOME_TOUR, "demo", { placement: "card" })} className="text-ui font-medium text-primary-ink underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring" data-testid="demo-card-tour">
              Take a tour
            </button>
          </div>
          {notice && <p className="text-meta text-muted-foreground" data-testid="demo-card-notice">{notice}</p>}
        </section>
      )}
    </div>
  );
}
