// Copyright (c) 2026 Reliant Labs

/**
 * The public demo's first page, at the home (`/`), in the real shell: what
 * the visitor is looking at, and two ways in, "Take the tour" and "Explore on
 * your own". Exploring is remembered for the tab (state.ts), and the home is
 * the app's own from then on. The tour (tour.tsx) ends on How it was built and
 * leaves the visitor there; the welcome stays the home until they choose to
 * explore. A phone stays on it too (install.ts holdsPhoneHandoff) until then,
 * and exploring hands it to the phone surface, as the app does on any page.
 */

import type { ComponentType } from "react";
import { Link, useNavigate, useRouterState } from "@tanstack/react-router";
import { ArrowRight, Compass, Hammer } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { useTourNavigation } from "@/components/Onboarding/useTourNavigation";
import type { JourneyId } from "@/components/Onboarding/tourParam";
import { PageMain, ShellPageHeader } from "@/components/Layout/shell/shellFrame";
import { DEMO_BUILT_PATH, type RouteComponentLike } from "@/lib/demoLayer";
import { browserOptedOut, demoTelemetry, demoTelemetryNotice } from "@/lib/demoTelemetry";
import { trackEvent } from "@/lib/analytics";
import { mobilePathFor } from "@/lib/mobileRedirect";
import { isPhoneDevice } from "@/lib/phoneShape";

import { signupHref, trackSignupClick } from "./signup";
import { useDemoLayerState } from "./state";

/**
 * The journey "Take the tour" opens (Onboarding/JOURNEYS.md): the demo's
 * whole-product tour (tour.tsx). The welcome and the Try Reliant card start
 * it, and name it only here.
 */
export const WELCOME_TOUR: JourneyId = "demo";

export function DemoWelcome() {
  const navigate = useNavigate();
  const tour = useTourNavigation();
  const location = useRouterState({ select: (s) => s.location });
  const setWelcomed = useDemoLayerState((state) => state.setWelcomed);
  const notice = demoTelemetryNotice(demoTelemetry(), browserOptedOut());

  const takeTour = () => {
    trackEvent("demo_welcome_choice", { choice: "tour" });
    tour.startJourney(WELCOME_TOUR, "demo", { placement: "welcome" });
  };
  const explore = () => {
    trackEvent("demo_welcome_choice", { choice: "explore" });
    setWelcomed(true);
    // The phone kept the welcome (holdsPhoneHandoff); the home after it is the phone surface's.
    if (isPhoneDevice(location.searchStr)) void navigate({ href: mobilePathFor(location.pathname, location.searchStr), replace: true });
  };

  return (
    <div className="flex h-full min-h-0 w-full flex-col" data-testid="demo-welcome">
      <ShellPageHeader>
        <span className="truncate text-ui font-medium text-foreground">Welcome</span>
      </ShellPageHeader>
      <PageMain className="min-h-0 flex-1 overflow-y-auto px-8 pb-12 pt-10 max-md:px-4 max-md:pt-6">
        <div className="forge-ui mx-auto flex w-full max-w-[var(--form-max)] flex-col gap-8">
          <div className="flex flex-col gap-4">
            <p className="text-ui font-medium text-brand-violet">Live demo · sample data</p>
            <h1 className="text-title text-foreground">Ship any app. Agents keep it running.</h1>
            <p className="text-copy text-muted-foreground">
              This is Reliant, signed in to a sample workspace for a made-up online store called shop: its project,
              the agents&apos; chats and workflows, and the console of the app they deploy and watch. Look around
              freely. Everything is sample data, and nothing you do is saved.
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-3">
            <Button size="lg" leftIcon={<Compass className="h-4 w-4" aria-hidden="true" />} onClick={takeTour} data-testid="demo-welcome-tour">
              Take the tour
            </Button>
            <Button size="lg" variant="outline" rightIcon={<ArrowRight className="h-4 w-4" aria-hidden="true" />} onClick={explore} data-testid="demo-welcome-explore">
              Explore on your own
            </Button>
          </div>

          <Link
            to={DEMO_BUILT_PATH as never}
            className="inline-flex w-fit items-center gap-2 text-ui font-medium text-primary-ink underline-offset-2 hover:underline"
            data-testid="demo-welcome-built"
          >
            <Hammer className="h-4 w-4" aria-hidden="true" />
            See how the sample app was built
          </Link>

          <div className="flex flex-col gap-1 border-t border-border pt-4 text-meta text-muted-foreground">
            <p>
              Ready for your own?{" "}
              <a
                href={signupHref("welcome")}
                target="_blank"
                rel="noopener"
                onClick={() => trackSignupClick("welcome")}
                className="font-medium text-primary-ink underline-offset-2 hover:underline"
                data-testid="demo-welcome-signup"
              >
                Sign up free
              </a>
              , with your own API key or ChatGPT plan.
            </p>
            {notice && <p data-testid="demo-telemetry-notice">{notice}</p>}
          </div>
        </div>
      </PageMain>
    </div>
  );
}

/** The home: the welcome until the visitor chooses to explore, then the app's own (`own`). */
export function demoHomeRoute(own: RouteComponentLike | undefined): ComponentType {
  function DemoHome(props: Record<string, unknown>) {
    const welcomed = useDemoLayerState((state) => state.welcomed);
    if (welcomed && own) {
      const Own = own;
      return <Own {...props} />;
    }
    return <DemoWelcome />;
  }
  return DemoHome;
}
