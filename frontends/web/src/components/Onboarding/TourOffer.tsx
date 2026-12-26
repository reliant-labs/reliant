// Copyright (c) 2026 Reliant Labs

/**
 * "Take a 2-minute tour": the tour, offered once to a person who has never
 * had one, on the pages they actually reach.
 *
 * Finishing onboarding deliberately drops nobody into the tour
 * (OnboardingFlow/leaveOnboarding.ts: first-week signups given it never sent
 * a chat), and a person with no machine skips onboarding altogether: their
 * home is Projects (the daemonless home), where the chat home's "Prefer a
 * quick tour first?" never shows. So without this the tour was only ever
 * reachable from Help › Take a tour.
 *
 * Quiet on purpose: a card on the page, never a modal and never opened for
 * them. Taking it opens the picker as an in-app pick (`?tour=pick:menu`),
 * with the forge journey selected for someone without a machine — it walks a
 * sample app and needs none. Either button records it in the tour store, so
 * it is never offered again: dismissing ends the tour as dismissing the
 * picker does (markTourCompleted), and taking it marks every journey it
 * offers "shown" (markJourneyShown) before the picker records the rest.
 *
 * Reliant's shell only: the forge brand has its own landing journey.
 */

import type React from "react";
import { useLocation, useNavigate, useSearch } from "@tanstack/react-router";
import { Compass } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { trackEvent } from "@/lib/analytics";
import { useAuthIdentity } from "@/lib/auth/use-auth";
import { isPhoneViewport } from "@/lib/mobileRedirect";
import { cn } from "@/lib/utils";
import { useTourStore, type TourState } from "@/store/tourStore";

import { hasUsableDaemonForOnboarding } from "../OnboardingFlow/usableDaemon";
import { trackJourneySkipped } from "./journeyAnalytics";
import { availableJourneys, isJourneyAvailable } from "./journeys/registry";
import { isTourFreeRoute } from "./tourFreeRoute";
import { JOURNEY_IDS, pickerParam, type JourneyId } from "./tourParam";
import { getTourShell } from "./tourShell";

/**
 * Whether the tour store holds nothing about any tour for this person: no
 * journey finished, skipped, offered or chosen at any version it can see, and
 * the picker never dismissed. Pure.
 */
export function noTourRecorded(state: Pick<TourState, "hasCompletedOnboarding" | "lastJourney" | "resumeStep" | "journeys">): boolean {
  if (state.hasCompletedOnboarding || state.lastJourney !== null || state.resumeStep !== null) return false;
  return JOURNEY_IDS.every((id) => {
    const record = state.journeys[id];
    return !record || (record.current === null && !record.completedOlder);
  });
}

/** The journey the offer opens the picker with: forge for someone with no machine, else the picker's own default. */
export function offerPreselect(daemons: Parameters<typeof hasUsableDaemonForOnboarding>[0] | undefined): JourneyId | undefined {
  // Still loading: no guess, the picker's default.
  if (!daemons || hasUsableDaemonForOnboarding(daemons)) return undefined;
  return isJourneyAvailable("forge") ? "forge" : undefined;
}

/** Whether this page load can offer a tour at all. */
export function canOfferTour(): boolean {
  return (
    getTourShell() === "reliant" &&
    // The tour defers on a phone ("open this on a computer"): nothing to offer there.
    !isPhoneViewport() &&
    availableJourneys().length > 0
  );
}

/** Open the tour picker as an in-app pick, recording every journey it offers as shown. */
export function useStartTour(from: "first_visit_offer" | "welcome", preselect: JourneyId | undefined): () => void {
  const navigate = useNavigate();
  return () => {
    trackEvent("onboarding_tour_chosen", { from });
    const store = useTourStore.getState();
    for (const journey of availableJourneys()) void store.markJourneyShown(journey.id);
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, tour: pickerParam("menu", preselect) }),
    } as never);
  };
}

export function TourOfferCard({ className }: { className?: string }) {
  const user = useAuthIdentity();
  // The tour store is loaded at sign-in (AuthInitializer); until it answers, nothing is known to be missing.
  const initialized = useTourStore((state) => state.isInitialized);
  const fresh = useTourStore(noTourRecorded);
  const offered = !!user && initialized && fresh && canOfferTour();
  return offered ? <TourOffer className={className} /> : null;
}

function TourOffer({ className }: { className?: string }) {
  const { pathname } = useLocation();
  const { tour } = useSearch({ strict: false }) as { tour?: unknown };
  const { data: daemons } = useDaemonList();
  const preselect = offerPreselect(daemons);
  const start = useStartTour("first_visit_offer", preselect);
  // A tour is open already, or the page owns the screen.
  if (tour !== undefined || isTourFreeRoute(pathname)) return null;

  const dismiss = () => {
    trackJourneySkipped("none", "offer");
    void useTourStore.getState().markTourCompleted();
  };

  const about: React.ReactNode =
    preselect === "forge"
      ? "Walk through a sample app’s console: one request across its services, its logs and an error. No machine needed."
      : "A short guided look around Reliant. Leave it at any step.";

  return (
    <section
      aria-label="Take a tour"
      data-testid="tour-offer"
      data-preselect={preselect ?? ""}
      className={cn("flex flex-wrap items-center gap-3 rounded-xl border border-border px-4 py-3", className)}
    >
      <Compass className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="text-ui font-medium text-foreground">Take a 2-minute tour</p>
        <p className="text-ui text-muted-foreground">{about}</p>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <Button variant="ghost" size="sm" onClick={dismiss} data-testid="tour-offer-dismiss">
          Not now
        </Button>
        <Button variant="outline" size="sm" onClick={start} data-testid="tour-offer-start">
          Start the tour
        </Button>
      </div>
    </section>
  );
}
